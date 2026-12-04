package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/token"
	"go/version"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"text/template"

	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/toolenv"
	"github.com/spf13/cobra"
	"golang.org/x/mod/module"
)

// newapp holds the files of a new app. Each ends in .tmpl, so the go command neither builds the
// Go files nor takes go.mod for a module. gitignore.tmpl becomes .gitignore,
// vscode-settings.json.tmpl becomes .vscode/settings.json and github-ci.yml.tmpl becomes
// .github/workflows/ci.yml.
//
//go:embed newapp
var newapp embed.FS

const tifaModule = "github.com/liustack/tifa"

type newApp struct {
	Module  string // the module path in go.mod
	Package string // the name of the root package, which the Go files under app/ import
	Title   string // the last element of the module path, the page title
	NPM     string // the name in package.json
	Go      string // the go line of go.mod
	GoMinor string // the minor of the go line, such as 1.27: CI installs the newest patch of it
	Version string // the tifa version in go.mod
	// PM is the package manager of the app, pnpm or npm, which its README.md, AGENTS.md and CI
	// workflow name.
	PM packageManager
	// PMVersion is the version of PM in the packageManager of package.json: the one on PATH when
	// tifa new ran.
	PMVersion string
	// ReactRouter is the version of @tanstack/react-router in package.json, the one tifa is
	// tested with.
	ReactRouter string
	// Written says which tifa wrote the notes and the skill: Tifa v0.0.5, or a development build of Tifa.
	Written string
	// Empty is set by --empty: the skeleton without the todo list.
	Empty bool
	// DB is set when the app has a database: the notes then tell about db.go, the test database and
	// the backup. tifa new makes such an app. tifa agents reads it from the app.
	DB bool
	// Node is set when the app has a package.json, which the CI workflow installs from.
	Node bool
	// PnpmVersion is the major version pnpm/action-setup gets when package.json has no
	// packageManager that names pnpm. Empty when it does.
	PnpmVersion string
}

// runNewStep runs a step of tifa new, go mod tidy or the install, in the folder of the new app.
// Tests replace it.
var runNewStep = func(dir string, out, errOut io.Writer, name string, args ...string) error {
	// The install runs the prepare script of the app, which runs go: a tool, not the build.
	var env []string
	if name != "go" {
		env = toolenv.Tool(os.Environ())
	}
	return runIn(dir, out, errOut, env, name, args...)
}

// gitStep is the step of tifa new that makes the git repository, as it is printed when it is left
// to you.
const gitStep = `git init && git add -A && git commit -m "Initial commit from tifa new"`

const firstCommitMessage = "Initial commit from tifa new"

// gitProbe says whether git is on PATH and whether parent is already inside a git work tree. Tests
// replace it.
var gitProbe = realGitProbe

func realGitProbe(parent string) (hasGit, inWorkTree bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return false, false
	}
	c := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	c.Dir = parent
	out, err := c.Output()
	return true, err == nil && strings.TrimSpace(string(out)) == "true"
}

// makeRepository runs git init and makes the first commit of the new app in dir, which holds the
// files git add -A takes, as the .gitignore of the app decides. It skips both, with one line to
// say why, when git is missing or dir is inside a git work tree. A commit that fails, most often
// for want of user.name and user.email, leaves the repository made and nothing committed.
func makeRepository(dir string, out, errOut io.Writer) {
	hasGit, inWorkTree := gitProbe(filepath.Dir(dir))
	switch {
	case !hasGit:
		fmt.Fprintln(out, "\nSkipped git init: git is not on PATH.")
		return
	case inWorkTree:
		fmt.Fprintln(out, "\nSkipped git init: the folder is already inside a git work tree.")
		return
	}
	fmt.Fprintln(out, "==> git init")
	if err := runNewStep(dir, out, errOut, "git", "init"); err != nil {
		fmt.Fprintf(out, "\ngit init failed: %v\nThe app is written. Run git init yourself.\n", err)
		return
	}
	if err := runNewStep(dir, out, errOut, "git", "add", "-A"); err != nil {
		fmt.Fprintf(out, "\ngit add failed: %v\nThe repository is made with nothing committed. Commit yourself.\n", err)
		return
	}
	if err := runNewStep(dir, out, errOut, "git", "commit", "-q", "-m", firstCommitMessage); err != nil {
		fmt.Fprintf(out, "\ngit commit failed: %v\nThe repository is made with nothing committed. Set user.name and user.email if they are missing, then commit yourself.\n", err)
	}
}

func newNewCmd() *cobra.Command {
	var modulePath string
	var empty bool
	cmd := &cobra.Command{
		Use:   "new <dir>",
		Short: "Create a new application in an empty directory",
		Long: `new writes a small working app into dir: a todo list stored in SQLite, with the database
and the options in the root package, the hooks in app/hooks.go, the todos domain next to its
pages under app/, tests, tifa.yaml, notes for coding agents (AGENTS.md) and the Tifa skill in
.claude/skills/tifa, the same files tifa agents writes. Then it runs go mod tidy and
pnpm install in dir, which download the Go and npm dependencies, and makes a git repository
there with the first commit, "Initial commit from tifa new", of the files the .gitignore of the
app does not hide. So go tool tifa dev is the only step left. It skips git when git is not on PATH
or dir is inside a git work tree, and says so. When the commit fails, for want of user.name and
user.email, the repository stays made with nothing committed. Without pnpm ` + pnpmMinimum + ` or later on PATH it uses npm and says so: pnpm is
recommended. package.json names the one it used in packageManager.

When a step fails, as it does offline, the app stays written and new prints the steps that are
left, the git step included, and exits with 0. In CI (CI set), and from a tifa built in a
checkout, whose go.mod needs a replace first, it runs nothing and prints every step.

With --empty the app is a skeleton with no todo list: the same root files and the sessions
table, a root Layout and a home page of one line.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			fromFolder := modulePath == ""
			if fromFolder {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				modulePath = filepath.Base(abs)
			}
			app, err := appNames(modulePath, fromFolder)
			if err != nil {
				return err
			}
			app.Empty = empty
			app.DB = true
			out := cmd.OutOrStdout()
			if app.PM, app.PMVersion, err = newPackageManager(out); err != nil {
				return err
			}
			app.Node = true // package.json names the package manager in packageManager, which CI reads
			if app.Go, err = goDirective(runtime.Version()); err != nil {
				return err
			}
			app.GoMinor = goMinor(app.Go)
			info := readBuildInfo()
			if app.Version = releaseVersion(info); app.Version == "" {
				app.Version = "v0.0.0"
			}
			app.Written = writtenBy(info)
			if err := writeApp(dir, app); err != nil {
				return err
			}
			if _, err := syncAgents(dir, app); err != nil {
				return err
			}
			fmt.Fprintf(out, "created %s in %s\n", app.Module, dir)
			fmt.Fprintf(out, "wrote AGENTS.md and the Tifa skill in %s for coding agents\n", defaultSkillsDir)
			install := string(app.PM) + " install"
			left := []string{"go mod tidy", install, gitStep}
			switch {
			case app.Version == "v0.0.0":
				fmt.Fprintf(out, "\nThis tifa is not a released version, so go.mod requires %s v0.0.0: the replace step below points it at your tifa checkout.\n", tifaModule)
				left = append([]string{"go mod edit -replace " + tifaModule + "=<path to your tifa checkout>"}, left...)
			case inCI():
				fmt.Fprintln(out, "\nCI is set, so the steps below are left to you.")
			default:
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				for len(left) > 0 {
					if left[0] == gitStep {
						makeRepository(abs, out, cmd.ErrOrStderr())
						left = left[1:]
						continue
					}
					fmt.Fprintf(out, "==> %s\n", left[0])
					fields := strings.Fields(left[0])
					if err := runNewStep(abs, out, cmd.ErrOrStderr(), fields[0], fields[1:]...); err != nil {
						fmt.Fprintf(out, "\n%s failed: %v\nThe app is written. Fix the cause, often a missing network, and run the steps from that one on.\n", left[0], err)
						break
					}
					left = left[1:]
				}
			}
			fmt.Fprintf(out, "\nNext:\n  cd %s\n", cdOperand(dir))
			for _, step := range left {
				fmt.Fprintf(out, "  %s\n", step)
			}
			fmt.Fprintf(out, "  go tool tifa dev     # http://%s\n", config.DefaultAddr)
			if slices.Contains(left, install) {
				fmt.Fprintf(out, "\n%s runs go tool tifa gen, which writes the types of .tifa/. Open the editor after it: before, the imports of ./route.gen show errors.\n", install)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&modulePath, "module", "", "module path of the app (default: the name of dir)")
	cmd.Flags().BoolVar(&empty, "empty", false, "write a skeleton without the todo list")
	return cmd
}

// appNames derives the names of the app from its module path. The root package is the last
// element without the major version suffix, lowercased, with its letters and digits only, so
// example.com/Order-Desk/v2 is the package orderdesk. That is a valid npm name as well.
// fromFolder tells whether the module path is the name of the folder, with no --module, so an
// error asks for what the user can change.
func appNames(modulePath string, fromFolder bool) (newApp, error) {
	if err := module.CheckImportPath(modulePath); err != nil {
		return newApp{}, fmt.Errorf("%q is not a module path, pass one with --module: %w", modulePath, err)
	}
	prefix, _, ok := module.SplitPathVersion(modulePath)
	if !ok {
		return newApp{}, fmt.Errorf("%s ends in an invalid major version suffix: a module path ends in /v2 or a later major version, or in .vN for gopkg.in", modulePath)
	}
	if problem := importProblem(modulePath); problem != "" {
		return newApp{}, fmt.Errorf("tifa new does not take the module path %s: %s", modulePath, problem)
	}
	title, pkg := deriveNames(prefix)
	// The Go files under app/ import the root package by its name, and Go does not take init as
	// the name of an imported package.
	if !token.IsIdentifier(pkg) || token.IsKeyword(pkg) || pkg == "main" || pkg == "init" {
		return newApp{}, fmt.Errorf("the module path %s ends in %q, which makes the package name %q: a package name must start with a letter and may not be a keyword, main or init, so pass --module with another last element", modulePath, title, pkg)
	}
	if clash, ok := rootNameClashes[pkg]; ok {
		fix := "change the last element of --module"
		if fromFolder {
			fix = "name the folder differently or pass --module with another last element"
		}
		return newApp{}, fmt.Errorf("the module path %s makes the root package %s, and the Go files under app/ that import it already use %s for %s: %s", modulePath, pkg, pkg, clash, fix)
	}
	npm := pkg
	if len(npm) > 214 { // the longest npm name
		npm = npm[:214]
	}
	return newApp{Module: modulePath, Package: pkg, Title: title, NPM: npm, ReactRouter: bundle.TestedReactRouter}, nil
}

// deriveNames returns the title (the last element of the module path without its major version
// suffix) and the root package name made from it: lowercased, with its letters and digits only.
func deriveNames(prefix string) (title, pkg string) {
	title = path.Base(prefix)
	pkg = strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' || '0' <= r && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(title))
	return title, pkg
}

// rootNameClashes lists the names a root package may not have, each with what already uses it.
// The Go files under app/ that import the root package refer to it by its name, so that name
// must not mean anything else where they use it: a package they import, a predeclared name they
// use, or a parameter or variable in whose scope they use the root package.
// TestRootNameClashesMatchTheTemplate checks that every name here breaks the build of a new app,
// and that the other names in those files do not.
var rootNameClashes = map[string]string{
	// imported packages
	"todos":    "the package app/todos",
	"tifa":     "the package github.com/liustack/tifa",
	"tifatest": "the package github.com/liustack/tifa/tifatest",
	"context":  "the package context",
	"sql":      "the package database/sql",
	"errors":   "the package errors",
	"strings":  "the package strings",
	"filepath": "the package path/filepath",
	"httptest": "the package net/http/httptest",
	"reflect":  "the package reflect",
	"testing":  "the package testing",
	"os":       "the package os",
	"cobra":    "the package github.com/spf13/cobra",
	// predeclared names
	"append": "the predeclared name append",
	"bool":   "the predeclared name bool",
	"error":  "the predeclared name error",
	"int64":  "the predeclared name int64",
	"len":    "the predeclared name len",
	"nil":    "the predeclared name nil",
	"string": "the predeclared name string",
	"true":   "the predeclared name true",
	// parameters and variables in whose scope the root package is used
	"c":     "the parameter of GET in app/healthz/route.go",
	"ctx":   "a parameter of the functions in app/todos/todo.go",
	"id":    "a parameter of the functions in app/todos/todo.go",
	"title": "a parameter of the functions in app/todos/todo.go",
	"done":  "a parameter of the functions in app/todos/todo.go",
	"t":     "a parameter of useTestDB in app/route_test.go and the tests under app/todos",
	"db":    "a variable of useTestDB in app/route_test.go and the tests under app/todos",
	"err":   "a variable of useTestDB in app/route_test.go and the tests under app/todos",
	"b":     "a variable of OnStart in app/hooks.go",
	"root":  "the parameter of OnCommand in app/hooks.go",
	"path":  "a variable of the test in app/hooks_test.go",
	"old":   "a variable of the test in app/hooks_test.go",
}

// importProblem tells why the go command would not import the package at the root of a module
// with this path and what to pass instead, or returns "". The generated main imports it for the
// options, and app/hooks.go and the todos domain import it for the database from the start.
func importProblem(modulePath string) string {
	elems := strings.Split(modulePath, "/")
	if slices.ContainsFunc(elems, func(e string) bool { return strings.EqualFold(e, "vendor") }) {
		return "the go command refuses import paths with a vendor element, so pass --module with a path without one"
	}
	if first := elems[0]; !strings.Contains(first, ".") && slices.ContainsFunc(stdRoots, func(r string) bool { return strings.EqualFold(r, first) }) {
		return fmt.Sprintf("a path that starts with %s, in any case, may name a package of the standard library or a package pattern of the go command, so pass --module with a path that starts with a domain, such as example.com/%s", first, modulePath)
	}
	return ""
}

// stdRoots are the first elements of the standard library import paths, from the src folder of
// Go 1.27, and the package patterns of the go command. The list is fixed because a tifa built with
// -trimpath does not know where the standard library is.
var stdRoots = strings.Fields(`all std tool work
	archive arena bufio builtin bytes cmd cmp compress container context crypto database debug
	embed encoding errors expvar flag fmt go hash html image index internal io iter log maps math
	mime net os path plugin reflect regexp runtime simd slices sort strconv strings structs sync
	syscall testing text time unicode unique unsafe uuid vendor weak`)

// releaseVersion returns the version of the tifa module this command was built from when the
// go command downloaded it, as with go run or go install of github.com/liustack/tifa/cmd/tifa@v,
// or the tool of an app that requires that version. A command built in a checkout, or from a
// replaced module, gets "": its version names no module the new app can download.
func releaseVersion(info *debug.BuildInfo) string {
	if info == nil || info.Main.Path != tifaModule || info.Main.Replace != nil || info.Main.Sum == "" {
		return ""
	}
	return info.Main.Version
}

// cdOperand writes dir as the operand of cd in a POSIX shell: quoted when it holds more than
// letters, digits and / . _ -, and after ./ when it starts with -, which cd would take for an
// option.
func cdOperand(dir string) string {
	if strings.HasPrefix(dir, "-") {
		dir = "./" + dir
	}
	if strings.IndexFunc(dir, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || strings.ContainsRune("/._-", r))
	}) < 0 {
		return dir
	}
	return "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
}

// writeApp writes the files of app into dir, which must be missing or empty.
func writeApp(dir string, app newApp) error {
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case len(entries) > 0:
		return fmt.Errorf("%s is not empty: tifa new only writes into a new or empty directory", dir)
	}
	return fs.WalkDir(newapp, "newapp", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		out, err := renderFile(newapp, name, app)
		if err != nil {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(name, "newapp/"), ".tmpl")
		if app.Empty && todoFile(rel) {
			return nil
		}
		// The age limit of the package manager: pnpm reads pnpm-workspace.yaml and npm .npmrc.
		if rel == "pnpm-workspace.yaml" && app.PM != pnpm || rel == "npmrc" && app.PM != npm {
			return nil
		}
		// A folder or file whose name starts with a dot is left out of an embedded folder.
		switch rel {
		case "gitignore":
			rel = ".gitignore"
		case "gitattributes":
			rel = ".gitattributes"
		case "npmrc":
			rel = ".npmrc"
		case "vscode-settings.json":
			rel = ".vscode/settings.json"
		case "github-ci.yml":
			rel = ciPath
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, out, 0o644)
	})
}

// todoFile reports whether rel, a path of newapp without .tmpl, belongs to the todo list that an
// app made with --empty leaves out.
func todoFile(rel string) bool {
	switch rel {
	case "app/about/page.tsx", "app/route.go", "app/route_test.go":
		return true
	}
	return strings.HasPrefix(rel, "app/todos/")
}

// renderFile runs the template name of files with app.
func renderFile(files fs.FS, name string, app newApp) ([]byte, error) {
	text, err := fs.ReadFile(files, name)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(name).Option("missingkey=error").Funcs(template.FuncMap{"docsIndex": appDocsIndex}).Parse(string(text))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, app); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// goDirective gives the version for the go line of go.mod of the Go toolchain that built tifa,
// such as 1.27.0 for go1.27.2. A toolchain built from the Go tip reports devel go1.27-<commit>
// <date> or go1.27-devel_<commit> <date>, which stands for the language version of the release in
// the making, 1.27. It has no patch version yet, so the line is 1.27.
func goDirective(runtimeVersion string) (string, error) {
	fields := strings.Fields(runtimeVersion)
	devel := len(fields) > 1 && fields[0] == "devel"
	if devel {
		fields = fields[1:]
	}
	if len(fields) > 0 {
		name, suffix, _ := strings.Cut(fields[0], "-")
		devel = devel || strings.HasPrefix(suffix, "devel")
		if lang := version.Lang(name); lang != "" {
			if devel {
				return strings.TrimPrefix(lang, "go"), nil
			}
			return strings.TrimPrefix(lang, "go") + ".0", nil
		}
	}
	return "", fmt.Errorf("tifa new cannot tell the Go language version of %q, the Go this tifa was built with", runtimeVersion)
}
