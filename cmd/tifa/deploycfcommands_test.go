package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// cfCalls are the functions that run cf, and how many arguments come before the cf arguments.
var cfCalls = map[string]int{"runCF": 1, "readCF": 1, "cfJSON": 2, "cfWrite": 2}

// cfCommandsInCode lists the cf commands the code of this package runs: the words of each call up to
// the first flag or value that is not a constant.
func cfCommandsInCode(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := call.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			skip, ok := cfCalls[fn.Name]
			if !ok || len(call.Args) <= skip {
				return true
			}
			var words []string
			for _, a := range call.Args[skip:] {
				lit, ok := a.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					break
				}
				w, _ := strconv.Unquote(lit.Value)
				if strings.HasPrefix(w, "-") {
					break
				}
				words = append(words, w)
			}
			if len(words) > 0 {
				cmds = append(cmds, strings.Join(words, " "))
			}
			return true
		})
	}
	slices.Sort(cmds)
	return slices.Compact(cmds)
}

// The fakes of cf in the tests answer whatever the code asks, so a command that cf renamed passes
// them: cf 1.0.0 renamed rulesets entrypoint update to replace, and setup failed on it. This asks
// the cf on the PATH about each command the code runs.
func TestCFCommandsExistInInstalledCF(t *testing.T) {
	cmds := cfCommandsInCode(t)
	if len(cmds) < 20 {
		t.Fatalf("found %d cf commands in the code, want at least 20: %q", len(cmds), cmds)
	}
	cf, err := exec.LookPath("cf")
	if err != nil {
		t.Skip("cf is not on the PATH")
	}
	for _, cmd := range cmds {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			out, _ := exec.Command(cf, append(strings.Fields(cmd), "--help")...).CombinedOutput()
			// cf heads the help of a command with its full name, and shows the help of the nearest
			// group for a name it does not know.
			head := regexp.MustCompile(`(?m)^cf ` + regexp.QuoteMeta(cmd) + `( |$)`)
			if !head.Match(out) {
				t.Errorf("cf has no command %q", cmd)
			}
		})
	}
}
