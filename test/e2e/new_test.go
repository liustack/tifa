package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// createNewApp runs tifa new in a temporary folder with args and follows the steps it prints,
// in their order. It returns the folder of the app.
func createNewApp(t *testing.T, args ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hello")
	out, err := exec.Command(cli(t), append([]string{"new", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("tifa new: %v\n%s", err, out)
	}
	// Follow the printed steps in their order. The CLI is built in this checkout, so the steps
	// point go.mod at it. The install step is replaced by the link below, and tifa dev by the build.
	const install = "pnpm install"
	_, next, found := strings.Cut(string(out), "\nNext:\n")
	if !found {
		t.Fatalf("tifa new printed no next steps:\n%s", out)
	}
	// A note on the editor follows the steps, after a blank line.
	next, _, _ = strings.Cut(next, "\n\n")
	// The workflow of the app runs the command that the tests of this package run on the app, and
	// then govulncheck, which needs the network and a newer database than any test could pin.
	workflow, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", "ci.yml"))
	if err != nil || !strings.HasSuffix(string(workflow), "      - run: go tool tifa check\n      # Stops the build when the Go standard library or a package the app calls has a known hole.\n      - run: go run golang.org/x/vuln/cmd/govulncheck@latest ./...\n") {
		t.Fatalf("the app has no workflow that ends with tifa check and govulncheck: %v\n%s", err, workflow)
	}
	var ran []string
	for _, line := range strings.Split(strings.TrimSpace(next), "\n") {
		step, _, _ := strings.Cut(line, "#")
		step = strings.TrimSpace(step)
		ran = append(ran, step)
		switch {
		case strings.HasPrefix(step, "cd "):
			if step != "cd "+dir {
				t.Fatalf("step %q does not enter %s", step, dir)
			}
		case step == install, step == "go tool tifa dev":
		case strings.HasPrefix(step, "git init"): // the first commit needs a git identity, which the test machine may lack
		default:
			step = strings.ReplaceAll(step, "<path to your tifa checkout>", repoRoot(t))
			args := strings.Fields(step)
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", step, err, out)
			}
		}
	}
	want := []string{"cd " + dir, "go mod edit -replace github.com/liustack/tifa=<path to your tifa checkout>", "go mod tidy", install, `git init && git add -A && git commit -m "Initial commit from tifa new"`, "go tool tifa dev"}
	if strings.Join(ran, "\n") != strings.Join(want, "\n") {
		t.Fatalf("steps %q, want %q", ran, want)
	}
	return dir
}

// TestNewApp creates an app with tifa new, follows the steps it prints, and checks that the app
// tests, builds and answers.
func TestNewApp(t *testing.T) {
	skipUnlessEnabled(t)
	modules := filepath.Join(repoRoot(t), "test", "apps", "pages", "node_modules")
	if _, err := os.Stat(modules); err != nil {
		t.Skip("run pnpm install --frozen-lockfile in test/apps/pages first")
	}
	dir := createNewApp(t)
	// npm packages may carry Go files, such as flatted, a dependency of eslint, which has no
	// go.mod of its own. The ignore line of go.mod keeps them out of ./... at any depth.
	broken := filepath.Join(dir, "web", "node_modules", "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "broken.go"), []byte("package broken\n\nthis does not compile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][]string{{"go", "vet", "./..."}, {"go", "test", "./..."}, {"go", "mod", "tidy", "-diff"}} {
		cmd := exec.Command(step[0], step[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(step, " "), err, out)
		}
	}
	// The app installs the packages of test/apps/pages, which TestNewAppUsesTheTestedPackages in
	// cmd/tifa checks.
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	exe := buildAt(t, dir)
	// The command migrate runs the migrations OpenDB runs, as deploy.release_command runs it before a
	// deploy starts the new release. A database that is not there it leaves to the service, which
	// makes it, or restores it with db.backup, when it starts.
	migrate := func(path string) string {
		t.Helper()
		cmd := exec.Command(exe, "migrate")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "DB_PATH="+path)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("migrate %s: %v\n%s", path, err, out)
		}
		return string(out)
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	if out := migrate(missing); !strings.Contains(out, "no database at "+missing) {
		t.Errorf("migrate of a missing database: %s", out)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("migrate made a database")
	}
	// The app opens its database at DB_PATH, by default app.db in the folder it runs in. An empty
	// file is an empty SQLite database: migrate runs every file on it, once, and the service then
	// finds nothing to run.
	db := filepath.Join(t.TempDir(), "todos.db")
	write(t, db, "")
	if out := migrate(db); !strings.Contains(out, "migrations: ran") || !strings.Contains(out, "001_init.sql") {
		t.Errorf("migrate of a new database ran no file: %s", out)
	}
	if out := migrate(db); strings.Contains(out, "migrations: ran") {
		t.Errorf("migrate ran a file again: %s", out)
	}
	t.Setenv("DB_PATH", db)
	base, _, output := start(t, exe)
	if status, _, body := get(t, base+"/"); status != 200 || !strings.Contains(body, "<title>hello</title>") || !strings.Contains(body, "Nothing to do") {
		t.Fatalf("GET /: %d\n%s\n%s", status, body, output)
	}
	if strings.Contains(output.String(), "migrations: ran") {
		t.Errorf("the service ran migrations that migrate ran:\n%s", output)
	}
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("the app did not open its database at DB_PATH: %v", err)
	}
	if status, _, body := request(t, "POST", base+"/", `{"title":"  "}`); status != 422 || strings.TrimSpace(body) != `{"error":"Unprocessable Entity","fields":{"title":"Write what needs doing."}}` {
		t.Fatalf("POST / with an empty title: %d %s", status, body)
	}
	if status, _, body := request(t, "POST", base+"/", `{"title":"  Water the plants "}`); status != 200 || strings.TrimSpace(body) != `{"id":1,"title":"Water the plants","done":false}` {
		t.Fatalf("POST /: %d %s", status, body)
	}
	if status, _, body := get(t, base+"/"); status != 200 || !strings.Contains(body, `<a href="/todos/1">Water the plants</a>`) {
		t.Fatalf("GET / after POST: %d\n%s", status, body)
	}
	if status, _, body := get(t, base+"/todos/1"); status != 200 || !strings.Contains(body, "<title>Water the plants</title>") || !strings.Contains(body, "Mark as done") {
		t.Fatalf("GET /todos/1: %d\n%s", status, body)
	}
	if status, _, body := request(t, "POST", base+"/todos/1", `{"done":true}`); status != 200 || strings.TrimSpace(body) != `{"id":1,"title":"Water the plants","done":true}` {
		t.Fatalf("POST /todos/1: %d %s", status, body)
	}
	if status, _, body := get(t, base+"/todos/1"); status != 200 || !strings.Contains(body, "Mark as not done") {
		t.Fatalf("GET /todos/1 after POST: %d\n%s", status, body)
	}
	for _, path := range []string{"/todos/2", "/todos/one"} {
		if status, _, body := get(t, base+path); status != 404 || !strings.Contains(body, "No such todo") {
			t.Fatalf("GET %s: %d\n%s", path, status, body)
		}
	}
	if status, _, body := request(t, "POST", base+"/todos/2", `{"done":true}`); status != 404 {
		t.Fatalf("POST /todos/2: %d %s", status, body)
	}
	if status, _, body := get(t, base+"/nowhere"); status != 404 || !strings.Contains(body, "Page not found") {
		t.Fatalf("GET /nowhere: %d\n%s", status, body)
	}
	if status, _, body := get(t, base+"/about"); status != 200 || !strings.Contains(body, "<h1>About</h1>") {
		t.Fatalf("GET /about: %d\n%s", status, body)
	}
	checkNewAppRefreshesInBrowser(t, base)
	if out, err := tifaCheck(t, dir); err != nil {
		t.Fatalf("tifa check: %v\n%s", err, out)
	}
	// tifa docs finds the docs of the checkout the app replaces tifa with.
	docs, err := exec.Command(cli(t), "docs", "--dir", dir).CombinedOutput()
	if err != nil || !strings.Contains(string(docs), "Docs: "+filepath.Join(repoRoot(t), "docs")) || !strings.Contains(string(docs), "docs/start/app.md - ") {
		t.Fatalf("tifa docs: %v\n%s", err, docs)
	}
	typecheck(t, dir)
}

// TestNewAppBacksUpItsDatabase runs the database backup of a new app, with db.backup set, against
// a fake S3 store: testdata/newapp_backup_test.go goes into package app of the app and runs
// there, on the code of db.go and app/hooks.go.
func TestNewAppBacksUpItsDatabase(t *testing.T) {
	skipUnlessEnabled(t)
	dir := createNewApp(t)
	src, err := os.ReadFile(filepath.Join("testdata", "newapp_backup_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "app", "backup_test.go"), string(src))
	cmd := exec.Command("go", "test", "-count=1", "-run", "Backup", "./app")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test in the app: %v\n%s", err, out)
	}
}

// TestNewAppMigrates runs testdata/newapp_migrate_test.go in the root package of a new app: what
// migrate in db.go does with goose, beyond the tests the app has, with migrations of its own.
func TestNewAppMigrates(t *testing.T) {
	skipUnlessEnabled(t)
	dir := createNewApp(t)
	src, err := os.ReadFile(filepath.Join("testdata", "newapp_migrate_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "migrate_more_test.go"), string(src))
	cmd := exec.Command("go", "test", "-count=1", "-run", "Migrate", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test in the app: %v\n%s", err, out)
	}
}

// The Go files under app/ import the root package by its own name. tifa new refuses a name that
// clashes there, and the names it takes compile: also the name of a package under app/, which a
// file may import from a package of the same name, and the name of a package of the standard
// library that those files do not import.
func TestNewAppRootPackageNames(t *testing.T) {
	skipUnlessEnabled(t)
	for _, module := range []string{"example.com/app", "example.com/todo", "example.com/fmt"} {
		t.Run(module, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "app")
			for _, step := range [][]string{
				{cli(t), "new", dir, "--module", module},
				{"go", "mod", "edit", "-replace", "github.com/liustack/tifa=" + repoRoot(t)},
				{"go", "mod", "tidy"},
				{"go", "vet", "./..."},
			} {
				cmd := exec.Command(step[0], step[1:]...)
				if step[0] == "go" {
					cmd.Dir = dir
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", strings.Join(step, " "), err, out)
				}
			}
		})
	}
}

// TestNewEmptyApp creates the skeleton with tifa new --empty and checks that it vets, tests,
// builds, starts and answers, with the sessions table and no todo list.
func TestNewEmptyApp(t *testing.T) {
	skipUnlessEnabled(t)
	modules := filepath.Join(repoRoot(t), "test", "apps", "pages", "node_modules")
	if _, err := os.Stat(modules); err != nil {
		t.Skip("run pnpm install --frozen-lockfile in test/apps/pages first")
	}
	dir := createNewApp(t, "--empty")
	for _, step := range [][]string{{"go", "vet", "./..."}, {"go", "test", "./..."}, {"go", "mod", "tidy", "-diff"}} {
		cmd := exec.Command(step[0], step[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(step, " "), err, out)
		}
	}
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	exe := buildAt(t, dir)
	db := filepath.Join(t.TempDir(), "app.db")
	t.Setenv("DB_PATH", db)
	base, _, output := start(t, exe)
	if status, _, body := get(t, base+"/"); status != 200 || !strings.Contains(body, "<title>hello</title>") || !strings.Contains(body, "<h1>hello</h1>") {
		t.Fatalf("GET /: %d\n%s\n%s", status, body, output)
	}
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("the app did not open its database at DB_PATH: %v", err)
	}
	if status, _, body := get(t, base+"/nowhere"); status != 404 || !strings.Contains(body, "Page not found") {
		t.Fatalf("GET /nowhere: %d\n%s", status, body)
	}
	if out, err := tifaCheck(t, dir); err != nil {
		t.Fatalf("tifa check: %v\n%s", err, out)
	}
	typecheck(t, dir)
}
