package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/config"
)

// withPnpm makes tifa new find pnpm 10.33.0 on PATH, or no pnpm, and npm 11.6.2.
func withPnpm(t *testing.T, found bool) {
	version := ""
	if found {
		version = "10.33.0"
	}
	withVersions(t, version, "11.6.2")
}

// withVersions makes tifa new find these versions of pnpm and npm on PATH, none when one is "".
func withVersions(t *testing.T, pnpmV, npmV string) {
	old := managerVersion
	managerVersion = func(m packageManager) (string, error) {
		v := map[packageManager]string{pnpm: pnpmV, npm: npmV}[m]
		if v == "" {
			return "", exec.ErrNotFound
		}
		return v, nil
	}
	t.Cleanup(func() { managerVersion = old })
}

// A new app installs with pnpm: the steps and README.md say pnpm, and package.json names the pnpm
// on PATH in packageManager, so CI and other machines use the same one.
func TestNewUsesPnpm(t *testing.T) {
	withPnpm(t, true)
	dir := filepath.Join(t.TempDir(), "app")
	out, _, err := run(t, "new", dir)
	if err != nil {
		t.Fatal(err)
	}
	readme := readText(t, filepath.Join(dir, "README.md"))
	if !strings.Contains(out, "\n  pnpm install\n") || strings.Contains(out, " npm install") || strings.Contains(out, "uses npm") {
		t.Errorf("the steps do not say pnpm install:\n%s", out)
	}
	if !strings.Contains(readme, "`pnpm typecheck`") || strings.Contains(readme, "`npm ") {
		t.Errorf("README.md does not say pnpm:\n%s", readme)
	}
	var pkg struct {
		PackageManager string `json:"packageManager"`
	}
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(dir, "package.json"))), &pkg); err != nil || pkg.PackageManager != "pnpm@10.33.0" {
		t.Errorf("packageManager = %q (%v), want pnpm@10.33.0", pkg.PackageManager, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".npmrc")); !os.IsNotExist(err) {
		t.Error("a pnpm app has a .npmrc")
	}
}

// Without pnpm, or with one too old for minimumReleaseAge, tifa new makes an npm app and says
// why in one line: every file of the app that names a command names npm's, .npmrc holds back new
// versions as pnpm-workspace.yaml does, and package.json names the npm on PATH.
func TestNewUsesNpmWithoutPnpm(t *testing.T) {
	for pnpmV, why := range map[string]string{"": "pnpm not found", "10.15.1": "pnpm is 10.15.1, older than 10.16"} {
		t.Run("pnpm "+pnpmV, func(t *testing.T) {
			withVersions(t, pnpmV, "11.6.2")
			dir := filepath.Join(t.TempDir(), "app")
			out, _, err := run(t, "new", dir)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, why+", so this app uses npm. pnpm is recommended: npm install -g pnpm\n") {
				t.Errorf("the output does not say why npm:\n%s", out)
			}
			if !strings.Contains(out, "\n  npm install\n") || strings.Contains(out, "pnpm install") {
				t.Errorf("the steps do not say npm install:\n%s", out)
			}
			for file, want := range map[string]string{
				"README.md":                "`npm run typecheck`",
				"AGENTS.md":                "| `npm install` |",
				".github/workflows/ci.yml": "run: npm ci --ignore-scripts",
				".npmrc":                   "\nmin-release-age=3\n",
				"package.json":             `"packageManager": "npm@11.6.2"`,
			} {
				text := readText(t, filepath.Join(dir, file))
				if !strings.Contains(text, want) || strings.Contains(text, "pnpm") {
					t.Errorf("%s does not have %q, or names pnpm:\n%s", file, want, text)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "pnpm-workspace.yaml")); !os.IsNotExist(err) {
				t.Error("an npm app has a pnpm-workspace.yaml")
			}
		})
	}
}

// Without pnpm and npm, tifa new writes nothing and says to install Node.
func TestNewNeedsNpmOrPnpm(t *testing.T) {
	withVersions(t, "", "")
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err == nil || !strings.Contains(err.Error(), "install Node") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the folder was made")
	}
}

func TestNewWritesAnApp(t *testing.T) {
	withPnpm(t, true)
	dir := filepath.Join(t.TempDir(), "My-App")
	out, _, err := run(t, "new", dir)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	for _, want := range []string{"go mod tidy", "pnpm install", "go tool tifa dev", "go mod edit -replace", "http://127.0.0.1:9527"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not mention %q:\n%s", want, out)
		}
	}
	var files []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	})
	want := []string{
		".claude/skills/tifa/SKILL.md",
		".claude/skills/tifa/references/build-and-deploy.md", ".claude/skills/tifa/references/errors-and-404.md", ".claude/skills/tifa/references/i18n.md",
		".claude/skills/tifa/references/rendering.md", ".claude/skills/tifa/references/routing-and-data.md", ".claude/skills/tifa/references/structure.md",
		".claude/skills/tifa/references/testing.md",
		".gitattributes", ".github/workflows/ci.yml", ".gitignore", ".vscode/settings.json", "AGENTS.md", "CLAUDE.md", "README.md",
		"app/about/page.tsx", "app/healthz/route.go", "app/healthz/route_test.go", "app/hooks.go", "app/hooks_test.go", "app/layout.tsx", "app/page.tsx", "app/route.go", "app/route_test.go", "app/styles.css",
		"app/todos/todo+/page.tsx", "app/todos/todo+/route.go", "app/todos/todo+/route_test.go",
		"app/todos/todo.go", "app/todos/todo_test.go",
		"db.go", "db_test.go", "go.mod", "migrate_test.go", "migrations/001_init.sql", "options.go", "package.json",
		"pnpm-workspace.yaml", "schema.sql",
		"sessions.go", "sessions_test.go", "tifa.yaml", "tsconfig.json", "vite.config.ts",
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("files %q, want %q", files, want)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	gomod := read("go.mod")
	for _, line := range []string{"module My-App\n", "\tgithub.com/liustack/tifa v0.0.0\n", "\tgithub.com/liustack/sqlite v", "\tgithub.com/pressly/goose/v3 v3.30.", "tool github.com/liustack/tifa/cmd/tifa\n", "\nignore node_modules\n"} {
		if !strings.Contains(gomod, line) {
			t.Errorf("go.mod has no line %q:\n%s", line, gomod)
		}
	}
	if !strings.Contains(read("db.go"), "package myapp\n") || !strings.Contains(read("app/todos/todo.go"), "\t\"My-App\"\n") ||
		!strings.Contains(read("app/todos/todo.go"), "myapp.DB.") {
		t.Errorf("the root package is not myapp:\n%s\n%s", read("db.go"), read("app/todos/todo.go"))
	}
	// The todos domain lives next to its pages, and the pages import it.
	if !strings.Contains(read("app/todos/todo.go"), "package todos\n") || !strings.Contains(read("app/route.go"), `"My-App/app/todos"`) {
		t.Errorf("the pages do not import the todos domain in app/todos:\n%s\n%s", read("app/todos/todo.go"), read("app/route.go"))
	}
	for _, name := range files {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		src := read(name)
		if formatted, err := format.Source([]byte(src)); err != nil || string(formatted) != src {
			t.Errorf("%s is not gofmt'ed Go: %v", name, err)
		}
	}
	if !strings.Contains(read("app/layout.tsx"), "{ title: 'My-App' }") || !strings.Contains(read("package.json"), `"name": "myapp"`) {
		t.Errorf("the page does not show the app name:\n%s", read("app/layout.tsx"))
	}
	// Installing the npm packages of a fresh clone writes .tifa/, so editors see its types.
	if want := `"prepare": "go tool tifa gen"`; !strings.Contains(read("package.json"), want) {
		t.Errorf("package.json does not have %s:\n%s", want, read("package.json"))
	}
	// The check writes the generated types first, so it never reads types a route.go change left behind.
	if want := `"typecheck": "go tool tifa gen && tsc --noEmit"`; !strings.Contains(read("package.json"), want) {
		t.Errorf("package.json does not have %s:\n%s", want, read("package.json"))
	}
	// The database the app opens by default, the staging folder of its backup, and the account
	// cache cf writes into the folder it runs in, stay out of version control.
	for _, pattern := range []string{"*.db\n", "*.db-wal\n", "*.db-shm\n", "*.db-replica/\n", ".cloudflare/\n"} {
		if !strings.Contains(read(".gitignore"), pattern) {
			t.Errorf(".gitignore does not ignore %q:\n%s", pattern, read(".gitignore"))
		}
	}
	// git on Windows, with its default core.autocrlf=true, would check the files out with CRLF line
	// ends. The program embeds some of them (the files of migrations/, and the hashes of the files
	// in .tifa/dist/inputs.json), so it would differ from one built from the same commit elsewhere.
	if !strings.Contains(read(".gitattributes"), "* text=auto eol=lf\n") {
		t.Errorf(".gitattributes does not keep LF line ends:\n%s", read(".gitattributes"))
	}
}

// The new app installs the npm packages the end-to-end tests build with.
func TestNewAppUsesTheTestedPackages(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	type pkg struct {
		Name            string
		Dependencies    map[string]string
		DevDependencies map[string]string
	}
	read := func(name string) pkg {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var p pkg
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return p
	}
	got, tested := read(filepath.Join(dir, "package.json")), read(filepath.Join("..", "..", "test", "apps", "pages", "package.json"))
	if got.Name != "app" || !reflect.DeepEqual(got.Dependencies, tested.Dependencies) || !reflect.DeepEqual(got.DevDependencies, tested.DevDependencies) {
		t.Fatalf("package.json %+v, want the packages of test/apps/pages %+v", got, tested)
	}
}

func TestNewNamesTheRootPackage(t *testing.T) {
	cases := []struct{ module, pkg, title, npm string }{
		{"example.com/shop", "shop", "shop", "shop"},
		{"example.com/shop/v2", "shop", "shop", "shop"},
		{"example.com/Order_Desk", "orderdesk", "Order_Desk", "orderdesk"},
		{"example.com/_desk", "desk", "_desk", "desk"},
		{"gopkg.in/yaml.v3", "yaml", "yaml", "yaml"},
		{"example.com/app", "app", "app", "app"},
		{"example.com/atomic", "atomic", "atomic", "atomic"},
		{"desk", "desk", "desk", "desk"},
		{"example.com/fmt", "fmt", "fmt", "fmt"},
		{"example.com/std", "std", "std", "std"},
		// the name of a route package is fine: a file may import a package named like its own
		{"example.com/todo", "todo", "todo", "todo"},
		{"example.com/domain", "domain", "domain", "domain"},
		{"example.com/" + strings.Repeat("a", 300), strings.Repeat("a", 300), strings.Repeat("a", 300), strings.Repeat("a", 214)},
	}
	for _, tc := range cases {
		app, err := appNames(tc.module, false)
		if err != nil || app.Package != tc.pkg || app.Title != tc.title || app.NPM != tc.npm {
			t.Errorf("%s: %+v, %v, want package %s, title %s and npm name %s", tc.module, app, err, tc.pkg, tc.title, tc.npm)
		}
	}
	for _, bad := range []string{
		"example.com/123", "example.com/main", "example.com/Main", "example.com/type", "example.com/a b", "example.com/-", "",
		// invalid major version suffixes
		"example.com/shop/v1", "example.com/shop/v0", "example.com/shop/v02", "gopkg.in/desk",
		// paths the standard library or the go command keeps, in any case
		"fmt", "net/http", "uuid", "time/clock", "Fmt", "Net/http", "UUID", "std", "all", "tool", "work", "cmd",
		// a vendor element makes the go command refuse to import the path
		"example.com/vendor", "example.com/vendor/desk", "vendor/desk",
	} {
		if _, err := appNames(bad, false); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// The Go files under app/ import the root package by its own name, as Go code usually does.
func TestNewAppImportsTheRootPackageByItsName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir, "--module", "example.com/myapp"); err != nil {
		t.Fatal(err)
	}
	var checked []string
	err := filepath.WalkDir(filepath.Join(dir, "app"), func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, name)
		rel = filepath.ToSlash(rel)
		for _, spec := range file.Imports {
			root := spec.Path.Value == `"example.com/myapp"`
			if root && spec.Name != nil {
				t.Errorf("%s imports the root package as %s", rel, spec.Name.Name)
			}
			if root {
				checked = append(checked, rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The hooks open DB, the todos domain and the health check use it. The pages import the
	// domain, and tests open a database.
	want := []string{"app/healthz/route.go", "app/healthz/route_test.go", "app/hooks.go", "app/hooks_test.go", "app/route_test.go", "app/todos/todo+/route_test.go", "app/todos/todo.go", "app/todos/todo_test.go"}
	if !reflect.DeepEqual(checked, want) {
		t.Fatalf("the root package is imported by %q, want %q", checked, want)
	}
}

// The root package of a new app is what the whole app shares and imports nothing of app/, so
// app/hooks.go may import any domain.
func TestNewRootPackageImportsNothingOfApp(t *testing.T) {
	for _, empty := range []bool{false, true} {
		dir := t.TempDir()
		a, err := appNames("example.com/myapp", false)
		if err != nil {
			t.Fatal(err)
		}
		a.Empty = empty
		if err := writeApp(dir, a); err != nil {
			t.Fatal(err)
		}
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(names) == 0 {
			t.Fatalf("no Go files at the root: %v", err)
		}
		for _, name := range names {
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range file.Imports {
				if strings.HasPrefix(spec.Path.Value, `"example.com/myapp/app`) {
					t.Errorf("%s imports %s", filepath.Base(name), spec.Path.Value)
				}
			}
		}
	}
}

// A root package named like something the Go files under app/ use next to it would not compile,
// so tifa new refuses it and says what it clashes with.
func TestNewRefusesARootPackageThatClashes(t *testing.T) {
	for module, clash := range map[string]string{
		"example.com/todos":   "the package app/todos",
		"example.com/Todos":   "the package app/todos",
		"example.com/tifa":    "the package github.com/liustack/tifa",
		"example.com/Context": "the package context",
		"example.com/error":   "the predeclared name error",
		"example.com/db":      "app/route_test.go",
	} {
		_, err := appNames(module, false)
		if err == nil || !strings.Contains(err.Error(), clash) || !strings.Contains(err.Error(), "--module") {
			t.Errorf("%s: %v, want an error naming %q and --module", module, err, clash)
		}
	}
	// The name comes from the folder unless --module gives it, and the error says which to change.
	dir := filepath.Join(t.TempDir(), "todos")
	if _, _, err := run(t, "new", dir); err == nil || !strings.Contains(err.Error(), "app/todos") || !strings.Contains(err.Error(), "name the folder differently") {
		t.Errorf("tifa new todos: %v, want an error about app/todos that asks for another folder name", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("tifa new todos wrote %s: %v", dir, err)
	}
	dir = filepath.Join(t.TempDir(), "desk")
	_, _, err := run(t, "new", dir, "--module", "example.com/todos")
	if err == nil || !strings.Contains(err.Error(), "change the last element of --module") || strings.Contains(err.Error(), "folder") {
		t.Errorf("tifa new --module example.com/todos: %v, want an error that asks for another last element of --module only", err)
	}
}

// A package named init cannot be imported by its name, since init may only be a function.
func TestNewRefusesInit(t *testing.T) {
	for _, module := range []string{"init", "example.com/init", "example.com/Init"} {
		if _, err := appNames(module, false); err == nil || !strings.Contains(err.Error(), "init") {
			t.Errorf("%s: %v, want an error about init", module, err)
		}
	}
}

// TestRootNameClashesMatchTheTemplate generates apps with root packages of many names and builds
// them: each name of rootNameClashes, and init, must break the build, and every other name the
// Go files that import the root package use, plus some common ones, must build, vet and be taken
// by tifa new. It runs the go command for each name, so it runs with the end-to-end tests.
func TestRootNameClashesMatchTheTemplate(t *testing.T) {
	if os.Getenv("TIFA_E2E") == "" {
		t.Skip("set TIFA_E2E=1 to build an app per root package name")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	goCmd := func(t *testing.T, dir string, args ...string) error {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return nil
	}
	app := func(module, pkg string) newApp {
		return newApp{Module: module, Package: pkg, Title: pkg, NPM: pkg, Go: "1.27.0", Version: "v0.0.0", PM: pnpm, PMVersion: "10.33.0", ReactRouter: bundle.TestedReactRouter}
	}
	// Tidy one app, and give each app below its go.mod and go.sum, which do not depend on the name.
	base := filepath.Join(t.TempDir(), "base")
	if err := writeApp(base, app("example.com/base", "base")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"mod", "edit", "-replace", tifaModule + "=" + repo}, {"mod", "tidy"}} {
		if err := goCmd(t, base, args...); err != nil {
			t.Fatal(err)
		}
	}
	gomod, err := os.ReadFile(filepath.Join(base, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gosum, err := os.ReadFile(filepath.Join(base, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	build := func(t *testing.T, a newApp) error {
		dir := filepath.Join(t.TempDir(), "app")
		if err := writeApp(dir, a); err != nil {
			t.Fatal(err)
		}
		mod := strings.Replace(string(gomod), "module example.com/base\n", "module "+a.Module+"\n", 1)
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.sum"), gosum, 0o644); err != nil {
			t.Fatal(err)
		}
		// vet type checks the tests too, build checks the rest as the app is shipped.
		if err := goCmd(t, dir, "vet", "./..."); err != nil {
			return err
		}
		return goCmd(t, dir, "build", "./...")
	}
	for _, name := range candidateRootNames(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			module := "example.com/" + name
			_, clashes := rootNameClashes[name]
			if clashes || name == "init" {
				if _, err := appNames(module, false); err == nil {
					t.Errorf("tifa new takes %s", module)
				}
				if err := build(t, app(module, name)); err == nil {
					t.Errorf("a root package named %s builds, so it does not clash", name)
				}
				return
			}
			a, err := appNames(module, false)
			if err != nil {
				t.Fatalf("tifa new refuses %s: %v", module, err)
			}
			if err := build(t, a); err != nil {
				t.Errorf("a root package named %s does not build, add it to rootNameClashes: %v", name, err)
			}
		})
	}
}

// candidateRootNames returns the names a root package could clash with: every name a Go file of
// the template that imports the root package uses, with the names of its imports, and common
// names besides. Only names tifa new can derive from a module path are kept.
func candidateRootNames(t *testing.T) []string {
	const module = "example.com/tifanewroot"
	names := map[string]bool{"init": true}
	for _, name := range strings.Fields("c r s app todo shop desk order orders store money domain root false iota unsafe sqlite atomic") {
		names[name] = true
	}
	for name := range rootNameClashes {
		names[name] = true
	}
	err := fs.WalkDir(newapp, "newapp", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(name, ".go.tmpl") {
			return err
		}
		src, err := renderFile(newapp, name, newApp{Module: module, Package: "tifanewroot"})
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(file.Imports, func(spec *ast.ImportSpec) bool { return spec.Path.Value == strconv.Quote(module) }) {
			return nil
		}
		for _, spec := range file.Imports {
			names[path.Base(strings.Trim(spec.Path.Value, `"`))] = true
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				names[id.Name] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for name := range names {
		if regexp.MustCompile(`^[a-z][a-z0-9]*$`).MatchString(name) && !token.IsKeyword(name) && name != "main" && name != "tifanewroot" {
			list = append(list, name)
		}
	}
	slices.Sort(list)
	return list
}

func TestNewQuotesTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my app")
	out, _, err := run(t, "new", dir, "--module", "example.com/desk")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "cd '"+dir+"'\n") {
		t.Fatalf("the cd step does not quote %q:\n%s", dir, out)
	}
	if got := cdOperand("it's"); got != `'it'\''s'` {
		t.Fatalf("cdOperand: %s", got)
	}
	for dir, want := range map[string]string{"plain/dir-1.x": "plain/dir-1.x", "-P": "./-P", "-": "./-", "-a b": "'./-a b'", "/abs/-P": "/abs/-P"} {
		if got := cdOperand(dir); got != want {
			t.Errorf("cdOperand(%q) = %s, want %s", dir, got, want)
		}
	}
}

func TestNewTellsADevelopmentBuild(t *testing.T) {
	versioned := &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.3.1", Sum: "h1:abc="}}
	cases := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"go run @version", versioned, "v0.3.1"},
		{"go build in a checkout", &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.0.0-20261014151129-dc5832c595aa"}}, ""},
		{"go build with changes", &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.0.0-20261014151129-dc5832c595aa+dirty"}}, ""},
		{"go run in a checkout", &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "(devel)"}}, ""},
		{"replaced tool", &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "(devel)", Replace: &debug.Module{Path: "/src/tifa", Version: "(devel)"}}}, ""},
		{"replaced by another version", &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.3.1", Sum: "h1:abc=", Replace: &debug.Module{Path: "example.com/fork", Version: "v0.3.2", Sum: "h1:def="}}}, ""},
		{"test binary", &debug.BuildInfo{Main: debug.Module{Path: "github.com/liustack/tifa/cmd/tifa.test"}}, ""},
	}
	for _, tc := range cases {
		if got := releaseVersion(tc.info); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	dir := filepath.Join(t.TempDir(), "app")
	out, _, err := run(t, "new", dir)
	if err != nil {
		t.Fatal(err)
	}
	// The replace step edits the go.mod of the new app, so it comes after cd.
	cd, replace, tidy := strings.Index(out, "\n  cd "), strings.Index(out, "\n  go mod edit -replace "+tifaModule+"="), strings.Index(out, "\n  go mod tidy")
	if cd < 0 || replace < cd || tidy < replace {
		t.Fatalf("the steps are not cd, replace, tidy:\n%s", out)
	}
}

func TestNewRefusesAFolderWithFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "new", dir, "--module", "example.com/notes"); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("new into a folder with files: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("new wrote into a folder with files: %v", entries)
	}
	empty := t.TempDir()
	if _, _, err := run(t, "new", empty, "--module", "example.com/empty"); err != nil {
		t.Fatalf("new into an empty folder: %v", err)
	}
}

func TestStdRootsListTheStandardLibrary(t *testing.T) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(strings.TrimSpace(string(out)), "src"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "testdata" && !slices.Contains(stdRoots, e.Name()) {
			t.Errorf("stdRoots lacks %s of the standard library", e.Name())
		}
	}
}

// tifa.yaml lists every setting commented out, so as written it loads the defaults, and its header
// points to the settings doc and to the config command of the program. Turned on, it
// loads them too, except ssr.vms, whose default depends on the machine, and deploy.release_command,
// which both show an example, and the block deploy.auto, which is on once it is there.
func TestNewTifaYAMLListsEverySetting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tifa.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"docs/reference/settings.md", "./bin/app config"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("tifa.yaml does not name %s", want)
		}
	}
	// deploy.front has no default, and tifa new writes cloudflare, the recommended one.
	written := config.Default()
	written.Deploy.Front = "cloudflare"
	if c, _, err := config.Project(data); err != nil || !reflect.DeepEqual(c, written) {
		t.Fatalf("tifa.yaml as written: %+v, %v, want the defaults with front cloudflare", c, err)
	}
	settingLine := regexp.MustCompile(`^(?:# )?( *)([a-z0-9_]+):`)
	var lines, keys []string
	var found []struct {
		indent int
		name   string
	}
	for _, line := range strings.Split(string(data), "\n") {
		if m := settingLine.FindStringSubmatch(line); m != nil {
			line = strings.TrimPrefix(line, "# ")
			found = append(found, struct {
				indent int
				name   string
			}{len(m[1]), m[2]})
		}
		lines = append(lines, line)
	}
	// A key is a setting when no deeper key follows it, and its path is the keys above it.
	var path []string
	for i, f := range found {
		path = append(path[:f.indent/2], f.name)
		if i+1 == len(found) || found[i+1].indent <= f.indent {
			keys = append(keys, strings.Join(path, "."))
		}
	}
	if !reflect.DeepEqual(keys, config.Keys()) {
		t.Fatalf("tifa.yaml lists %q, want %q", keys, config.Keys())
	}
	c, _, err := config.Project([]byte(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatalf("tifa.yaml with the settings turned on: %v", err)
	}
	// ssr.vms is sized for the machine, so the file shows an example.
	want := written
	want.SSR.VMs = c.SSR.VMs
	// deploy.release_command runs nothing by default, so the file shows the migrate command of the app.
	want.Deploy.ReleaseCommand = []string{"migrate"}
	// The block deploy.auto turns deploys on by being there, with the branch the file shows, and
	// its connect shows direct, which deploy.connect gives when it is left out.
	want.Deploy.Auto = config.Auto{On: true, Branch: "main", Needs: "ci.yml", Connect: "direct"}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("tifa.yaml with the settings turned on: %+v, want the defaults %+v", c, want)
	}
}

// AGENTS.md guides coding agents and links to the docs of tifa, and CLAUDE.md points at it.
func TestNewWritesAgentNotes(t *testing.T) {
	withPnpm(t, true)
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	claude, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil || string(claude) != "@AGENTS.md\n" {
		t.Fatalf("CLAUDE.md: %q, %v", claude, err)
	}
	agents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agents), "| `pnpm install` |") {
		t.Errorf("AGENTS.md does not use the commands of pnpm:\n%s", agents)
	}
	// One command runs every check, so the notes name no other way to run them.
	if !strings.Contains(string(agents), "| `go tool tifa check` |") || strings.Contains(string(agents), "typecheck") || strings.Contains(string(agents), "| `go test") {
		t.Errorf("AGENTS.md does not give go tool tifa check as the one check command:\n%s", agents)
	}
	text := string(agents)
	if !strings.Contains(text, "`go tool tifa docs`") {
		t.Error("AGENTS.md does not tell the agent to run go tool tifa docs")
	}
	// The docs are those of the installed version, so the notes do not send the agent to GitHub.
	if strings.Contains(text, "blob/main") {
		t.Error("AGENTS.md links to the docs on the main branch")
	}
	refs := regexp.MustCompile("`(docs/[a-z/-]+\\.md)`").FindAllStringSubmatch(text, -1)
	if len(refs) == 0 {
		t.Fatal("AGENTS.md names no doc")
	}
	for _, ref := range refs {
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(ref[1]))); err != nil {
			t.Errorf("AGENTS.md names %s: %v", ref[1], err)
		}
	}
}

// The part of AGENTS.md that tifa manages sits between two marker lines, so a later tifa can
// replace it and leave what the user wrote around it. Nothing does yet. The markers are alone on their lines, appear
// once each and come in order, and the notes about the app itself are outside them.
func TestNewAgentNotesHaveOneManagedBlock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	var begin, end []int // the numbers of the lines
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		switch strings.TrimSpace(line) {
		case "<!-- tifa:begin -->":
			begin = append(begin, i)
		case "<!-- tifa:end -->":
			end = append(end, i)
		}
		if strings.Contains(line, "tifa:begin") && line != "<!-- tifa:begin -->" || strings.Contains(line, "tifa:end") && line != "<!-- tifa:end -->" {
			t.Errorf("line %d holds a marker that is not alone on its line: %q", i+1, line)
		}
	}
	if len(begin) != 1 || len(end) != 1 || begin[0] >= end[0] {
		t.Fatalf("markers: begin at lines %v, end at lines %v, want one of each in order", begin, end)
	}
	inside := strings.Join(lines[begin[0]+1:end[0]], "\n")
	outside := strings.Join(lines[:begin[0]], "\n") + "\n" + strings.Join(lines[end[0]+1:], "\n")
	for _, want := range []string{"## Commands", "## Routes", "## Hooks", "`go tool tifa docs`", "`go tool tifa check`", "Coming from another framework"} {
		if !strings.Contains(inside, want) {
			t.Errorf("the managed block has no %q", want)
		}
	}
	if !strings.HasPrefix(string(data), "# Notes for coding agents\n") || !strings.Contains(outside, "## This app") || strings.Contains(inside, "## This app") {
		t.Errorf("the title and the notes about this app belong outside the managed block:\n%s", data)
	}
}

// The go line of a new app is the language version of the Go that built tifa. A toolchain built
// from the Go tip reports a development version, which is still a valid go line.
func TestNewGoLine(t *testing.T) {
	for in, want := range map[string]string{
		"go1.27.2":  "1.27.0",
		"go1.27rc1": "1.27.0",
		"go1.27":    "1.27.0",
		"devel go1.27-3a2b1c4d5e Mon Nov 16 10:00:00 2026 +0000": "1.27",
		"go1.27-devel_3a2b1c4d5e Mon Nov 16 10:00:00 2026 +0000": "1.27",
	} {
		got, err := goDirective(in)
		if err != nil || got != want {
			t.Errorf("goDirective(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	if got, err := goDirective("devel +abcdef"); err == nil {
		t.Errorf("an unknown Go version gave %q", got)
	}
}

// The app installs only package versions a few days old, so a package that is compromised and pulled
// within days never reaches it. The age is in minutes, and the packages Tifa pins are older.
func TestNewAppSetsAMinimumReleaseAge(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "myapp")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "pnpm-workspace.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\nminimumReleaseAge: 4320\n") {
		t.Errorf("pnpm-workspace.yaml:\n%s", data)
	}
}

// VS Code shows the name of the file on each editor tab, and every folder of an app has a page.tsx
// or a route.go, so the tabs of a new app label these files with their folder. The file must stay
// in version control: it is for everyone who opens the app.
func TestNewLabelsTheRepeatedFileNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatalf("new: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".vscode", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]map[string]string
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf(".vscode/settings.json is not JSON: %v\n%s", err, data)
	}
	patterns := settings["workbench.editor.customLabels.patterns"]
	for _, name := range []string{"page.tsx", "layout.tsx", "route.go", "route_test.go", "route.gen.ts"} {
		if got := patterns["**/app/**/"+name]; got != "${dirname}/${filename}.${extname}" {
			t.Errorf("the label of %s is %q, want the folder and the file name", name, got)
		}
	}
	if len(patterns) != 5 {
		t.Errorf("patterns %v, want the five repeated file names only", patterns)
	}
	ignore, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if strings.Contains(string(ignore), "vscode") {
		t.Errorf(".gitignore ignores .vscode:\n%s", ignore)
	}
}

// --empty writes the skeleton: the root files and the sessions table, a root Layout and a one line
// page, with no todo list anywhere.
func TestNewEmptyWritesTheSkeleton(t *testing.T) {
	withPnpm(t, true)
	dir := filepath.Join(t.TempDir(), "My-App")
	if _, _, err := run(t, "new", dir, "--empty"); err != nil {
		t.Fatalf("new --empty: %v", err)
	}
	var files []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			if !strings.HasPrefix(filepath.ToSlash(rel), ".claude/") {
				files = append(files, filepath.ToSlash(rel))
			}
		}
		return err
	})
	want := []string{
		".gitattributes", ".github/workflows/ci.yml", ".gitignore", ".vscode/settings.json", "AGENTS.md", "CLAUDE.md", "README.md",
		"app/healthz/route.go", "app/healthz/route_test.go", "app/hooks.go", "app/hooks_test.go", "app/layout.tsx", "app/page.tsx", "app/styles.css",
		"db.go", "db_test.go", "go.mod", "migrate_test.go", "migrations/001_init.sql", "options.go", "package.json",
		"pnpm-workspace.yaml", "schema.sql",
		"sessions.go", "sessions_test.go", "tifa.yaml", "tsconfig.json", "vite.config.ts",
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("files %q, want %q", files, want)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if schema := read("schema.sql"); strings.Contains(schema, "todos") || !strings.Contains(schema, "CREATE TABLE sessions") {
		t.Errorf("schema.sql is not the sessions table alone:\n%s", schema)
	}
	if init := read("migrations/001_init.sql"); strings.Contains(init, "todos") || !strings.Contains(init, "CREATE TABLE IF NOT EXISTS sessions") || !strings.Contains(init, "-- +goose Up\n") {
		t.Errorf("migrations/001_init.sql is not the sessions table alone:\n%s", init)
	}
	if page := read("app/page.tsx"); strings.Count(page, "\n") > 3 || !strings.Contains(page, "<h1>My-App</h1>") {
		t.Errorf("app/page.tsx is not a one line page:\n%s", page)
	}
	for _, name := range files {
		text := read(name)
		if name == "AGENTS.md" {
			// The managed block holds examples that name todos, which tifa agents writes for every app.
			_, text, _ = strings.Cut(text, "<!-- tifa:end -->")
		}
		if strings.Contains(strings.ToLower(text), "todo") {
			t.Errorf("%s still talks about the todo list:\n%s", name, text)
		}
		if strings.HasSuffix(name, ".go") {
			if formatted, err := format.Source([]byte(text)); err != nil || string(formatted) != text {
				t.Errorf("%s is not gofmt'ed Go: %v", name, err)
			}
		}
	}
}

// The install step runs the prepare script, which runs go tool tifa gen and writes the types of
// .tifa/, so the next steps say to open the editor after it: before, the imports of ./route.gen are red.
func TestNewSaysWhenToOpenTheEditor(t *testing.T) {
	withPnpm(t, true)
	out, _, err := run(t, "new", filepath.Join(t.TempDir(), "app"))
	if err != nil {
		t.Fatal(err)
	}
	steps, rest, ok := strings.Cut(out, "\n\npnpm install runs")
	if !ok || !strings.Contains(steps, "\n  pnpm install\n") || !strings.Contains(rest, "Open the editor after it") {
		t.Errorf("the output does not say pnpm install runs go tool tifa gen before the editor:\n%s", out)
	}
}

// withRelease makes tifa new take itself for the release version.
func withRelease(t *testing.T, version string) {
	old := readBuildInfo
	readBuildInfo = func() *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: version, Sum: "h1:abc="}}
	}
	t.Cleanup(func() { readBuildInfo = old })
}

// withSteps records the commands tifa new runs, and makes the one named fail fail.
func withSteps(t *testing.T, fail string) *[]string {
	var ran []string
	old, oldProbe := runNewStep, gitProbe
	gitProbe = func(string) (bool, bool) { return true, false }
	runNewStep = func(dir string, out, errOut io.Writer, name string, args ...string) error {
		step := strings.Join(append([]string{name}, args...), " ")
		ran = append(ran, step)
		if !filepath.IsAbs(dir) {
			t.Errorf("%s runs in %s, not an absolute folder", step, dir)
		}
		if step == fail {
			return errors.New("dial tcp: lookup proxy.golang.org: no such host")
		}
		return nil
	}
	t.Cleanup(func() { runNewStep, gitProbe = old, oldProbe })
	return &ran
}

// A released tifa new downloads the Go modules and installs the npm packages itself, so the only
// step left is tifa dev.
func TestNewTidiesAndInstalls(t *testing.T) {
	t.Setenv("CI", "")
	withPnpm(t, true)
	withRelease(t, "v0.9.0")
	ran := withSteps(t, "")
	dir := filepath.Join(t.TempDir(), "app")
	out, _, err := run(t, "new", dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"go mod tidy", "pnpm install", "git init", "git add -A", "git commit -q -m Initial commit from tifa new"}; !reflect.DeepEqual(*ran, want) {
		t.Errorf("ran %q, want %q", *ran, want)
	}
	_, next, _ := strings.Cut(out, "\nNext:\n")
	if want := "  cd " + cdOperand(dir) + "\n  go tool tifa dev     # http://" + config.DefaultAddr + "\n"; next != want {
		t.Errorf("next steps %q, want %q:\n%s", next, want, out)
	}
}

// Offline, the app is written, and tifa new says which step failed and prints the steps that are
// left, from that one on, and exits with 0.
func TestNewPrintsTheStepsLeftWhenOffline(t *testing.T) {
	t.Setenv("CI", "")
	withPnpm(t, true)
	withRelease(t, "v0.9.0")
	for fail, left := range map[string]string{
		"go mod tidy":  "  go mod tidy\n  pnpm install\n  " + gitStep + "\n  go tool tifa dev",
		"pnpm install": "  pnpm install\n  " + gitStep + "\n  go tool tifa dev",
	} {
		ran := withSteps(t, fail)
		dir := filepath.Join(t.TempDir(), "app")
		out, _, err := run(t, "new", dir)
		if err != nil {
			t.Fatalf("%s failed: %v", fail, err)
		}
		if (*ran)[len(*ran)-1] != fail {
			t.Errorf("%s failed, and tifa new went on to %q", fail, *ran)
		}
		if !strings.Contains(out, fail+" failed") || !strings.Contains(out, "no such host") || !strings.Contains(out, "\n  cd "+cdOperand(dir)+"\n"+left) {
			t.Errorf("%s failed: the output does not name it and the steps left:\n%s", fail, out)
		}
		if _, err := os.Stat(filepath.Join(dir, "tifa.yaml")); err != nil {
			t.Errorf("%s failed: the app is not there: %v", fail, err)
		}
	}
}

// In CI, and with a development build of tifa, whose go.mod needs a replace first, tifa new runs
// nothing and prints every step.
func TestNewRunsNothingInCIOrFromACheckout(t *testing.T) {
	withPnpm(t, true)
	for name, ci := range map[string]string{"CI": "true", "checkout": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CI", ci)
			if name == "CI" {
				withRelease(t, "v0.9.0")
			}
			ran := withSteps(t, "")
			out, _, err := run(t, "new", filepath.Join(t.TempDir(), "app"))
			if err != nil || len(*ran) > 0 || !strings.Contains(out, "\n  go mod tidy\n  pnpm install\n  "+gitStep+"\n") {
				t.Errorf("%v, ran %q:\n%s", err, *ran, out)
			}
		})
	}
}

// The README of an app with the todo list says how to take the list out, and every file that
// keeps a trace of it is named. An app made with --empty has none of that.
func TestNewREADMEListsWhatTheTodoListLeavesBehind(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	readme := readText(t, filepath.Join(dir, "README.md"))
	for _, want := range []string{"tifa new --empty", "app/todos/", "app/about/", "app/route.go", "app/route_test.go", "app/page.tsx", "app/layout.tsx", "app/styles.css", "AGENTS.md", "migrations/002_drop_todos.sql"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not mention %s:\n%s", want, readme)
		}
	}
	// The files that mention a todo must all be in that list.
	for file, want := range map[string]string{"app/layout.tsx": "app/layout.tsx", "app/styles.css": "app/styles.css", "AGENTS.md": "AGENTS.md"} {
		if !strings.Contains(strings.ToLower(readText(t, filepath.Join(dir, file))), "todo") || !strings.Contains(readme, want) {
			t.Errorf("%s no longer mentions a todo, or README.md does not name it", file)
		}
	}

	empty := filepath.Join(t.TempDir(), "empty")
	if _, _, err := run(t, "new", empty, "--empty"); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, filepath.Join(empty, "README.md")); strings.Contains(got, "app/todos") || strings.Contains(got, "app/about") {
		t.Errorf("README.md of an empty app mentions the todo list:\n%s", got)
	}
}

// tifa new skips the repository, with a line that says why, when git is not on PATH or the folder
// is inside a git work tree, and goes on with the other steps.
func TestNewSkipsTheRepositoryWithoutGitOrInsideOne(t *testing.T) {
	t.Setenv("CI", "")
	withPnpm(t, true)
	withRelease(t, "v0.9.0")
	for name, c := range map[string]struct {
		hasGit, inTree bool
		say            string
	}{
		"no git":    {false, false, "git is not on PATH"},
		"work tree": {true, true, "already inside a git work tree"},
	} {
		t.Run(name, func(t *testing.T) {
			ran := withSteps(t, "")
			gitProbe = func(string) (bool, bool) { return c.hasGit, c.inTree }
			out, _, err := run(t, "new", filepath.Join(t.TempDir(), "app"))
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"go mod tidy", "pnpm install"}; !reflect.DeepEqual(*ran, want) {
				t.Errorf("ran %q, want %q", *ran, want)
			}
			if !strings.Contains(out, "Skipped git init: ") || !strings.Contains(out, c.say) {
				t.Errorf("no line that says why:\n%s", out)
			}
		})
	}
}

// A commit that fails, for want of user.name and user.email, leaves the repository made, says to
// commit yourself, and exits with 0.
func TestNewLeavesTheRepositoryWhenTheCommitFails(t *testing.T) {
	t.Setenv("CI", "")
	withPnpm(t, true)
	withRelease(t, "v0.9.0")
	ran := withSteps(t, "git commit -q -m Initial commit from tifa new")
	out, _, err := run(t, "new", filepath.Join(t.TempDir(), "app"))
	if err != nil {
		t.Fatal(err)
	}
	if (*ran)[len(*ran)-1] != "git commit -q -m Initial commit from tifa new" {
		t.Errorf("ran %q", *ran)
	}
	if !strings.Contains(out, "git commit failed") || !strings.Contains(out, "nothing committed") || !strings.Contains(out, "user.email") {
		t.Errorf("the output does not say to commit yourself:\n%s", out)
	}
}

// With a real git, the first commit holds the files the .gitignore of the app lets through, and
// nothing it hides.
func TestNewMakesTheFirstCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("CI", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com"} {
		t.Setenv(k, v)
	}
	withPnpm(t, true)
	withRelease(t, "v0.9.0")
	withSteps(t, "")
	gitProbe = realGitProbe
	runNewStep = func(dir string, out, errOut io.Writer, name string, args ...string) error {
		if name != "git" {
			return nil
		}
		return runIn(dir, out, errOut, nil, name, args...)
	}
	dir := filepath.Join(t.TempDir(), "app")
	if _, _, err := run(t, "new", dir); err != nil {
		t.Fatal(err)
	}
	// Files the install would write and .gitignore hides.
	if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	log, err := exec.Command("git", "-C", dir, "log", "--format=%s").Output()
	if err != nil || strings.TrimSpace(string(log)) != "Initial commit from tifa new" {
		t.Fatalf("log %q: %v", log, err)
	}
	files, err := exec.Command("git", "-C", dir, "ls-files").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tifa.yaml", ".gitignore", ".gitattributes", "app/route.go"} {
		if !strings.Contains("\n"+string(files), "\n"+want+"\n") {
			t.Errorf("%s is not in the first commit:\n%s", want, files)
		}
	}
	if status, _ := exec.Command("git", "-C", dir, "status", "--porcelain").Output(); len(status) > 0 {
		t.Errorf("the work tree is not clean after the commit:\n%s", status)
	}
}
