package tifa_test

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa"
)

// packageDoc reads the documentation of the package in dir as go doc and pkg.go.dev read it.
func packageDoc(t *testing.T, dir, importPath string) *doc.Package {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, p := range pkgs {
		for _, f := range p.Files {
			files = append(files, f)
		}
	}
	p, err := doc.NewFromFiles(fset, files, importPath)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// go doc and pkg.go.dev show no methods for an alias of a type of another package. The methods of
// *tifa.Ctx are the first thing an app author looks up, so each one must be in the documentation
// of package tifa, with a comment.
func TestDocShowsTheMethodsOfCtx(t *testing.T) {
	p := packageDoc(t, ".", "github.com/liustack/tifa")
	i := slices.IndexFunc(p.Types, func(d *doc.Type) bool { return d.Name == "Ctx" })
	if i < 0 {
		t.Fatal("go doc shows no type Ctx")
	}
	documented := map[string]bool{}
	for _, m := range p.Types[i].Methods {
		documented[m.Name] = m.Doc != ""
	}
	ctx := reflect.TypeFor[*tifa.Ctx]()
	for m := range ctx.Methods() {
		if hasDoc, ok := documented[m.Name]; !ok {
			t.Errorf("go doc tifa.Ctx does not list the method %s: is Ctx an alias again?", m.Name)
		} else if !hasDoc {
			t.Errorf("tifa.Ctx.%s has no doc comment", m.Name)
		}
	}
}
