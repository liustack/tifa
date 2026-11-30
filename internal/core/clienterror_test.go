package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
)

// clientErrorExits are the exported functions of this package that may return a ClientError, and
// so must reach an app through Public: tifa.Ctx.Bind and BindQuery, server.BindForm and
// server.LoadInput convert what they return. TestServerConvertsEveryClientError in server checks
// each of them.
var clientErrorExits = []string{"Bind", "BindForm", "BindQuery", "LoadInput"}

// A new exported function that may return a ClientError would hand an app an error it cannot
// match with errors.As(err, &tifa.Error{}): the server would answer 500 for a mistake of the client.
// This finds the exported functions that call clientError, directly or through functions of this
// package, by reading the code, and fails when the list changes.
func TestClientErrorLeavesOnlyThroughKnownExits(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// calls[f] are the names f calls, as plain identifiers or as the selector of a method or a
	// function of this package. Names are not unique across receivers, which can only add callers.
	calls := map[string]map[string]bool{}
	for _, f := range pkgs["core"].Files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			names := calls[fn.Name.Name]
			if names == nil {
				names = map[string]bool{}
				calls[fn.Name.Name] = names
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					names[n.Name] = true
				case *ast.SelectorExpr:
					names[n.Sel.Name] = true
				}
				return true
			})
		}
	}
	reaches := map[string]bool{"clientError": true}
	for changed := true; changed; {
		changed = false
		for fn, names := range calls {
			if reaches[fn] {
				continue
			}
			for name := range names {
				if reaches[name] {
					reaches[fn], changed = true, true
					break
				}
			}
		}
	}
	var exits []string
	for fn := range maps.Keys(reaches) {
		if ast.IsExported(fn) {
			exits = append(exits, fn)
		}
	}
	slices.Sort(exits)
	if !slices.Equal(exits, clientErrorExits) {
		t.Errorf("the exported functions that may return a ClientError are %v, want %v.\n"+
			"Pass what a new one returns through Public where tifa or server calls it, then add it here "+
			"and to TestServerConvertsEveryClientError.", exits, clientErrorExits)
	}
}
