package main

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/config"
	"github.com/spf13/cobra"
)

func TestMissingDependencyHint(t *testing.T) {
	for _, stderr := range []string{
		"main.go:4:2: missing go.sum entry for module providing package github.com/spf13/cobra",
		"main.go:4:2: no required module provides package github.com/spf13/cobra; to add it:",
		"go: updates to go.mod needed; to update it:\n\tgo mod tidy",
	} {
		if hint := missingDependencyHint(stderr); !strings.Contains(hint, "go get -tool github.com/liustack/tifa/cmd/tifa") {
			t.Errorf("hint for %q = %q", stderr, hint)
		}
	}
	if hint := missingDependencyHint("main.go:1: syntax error"); hint != "" {
		t.Errorf("hint for a syntax error = %q", hint)
	}
}

func TestExecutablesGoToBin(t *testing.T) {
	if got := defaultOutput("/app", "example.com/team/shop", "linux"); got != filepath.Join("/app", "bin", "shop") {
		t.Errorf("tifa build writes %s", got)
	}
	if devOutput != "bin" {
		t.Errorf("tifa dev writes into %s", devOutput)
	}
}

// An app with pages bundles TanStack Router, so its version is checked. An app without pages
// bundles nothing.
func TestBuildChecksTanStackOfAppsWithPages(t *testing.T) {
	root := t.TempDir() // no node_modules: the check fails on the missing router
	if err := checkTanStack(root, true); err == nil || !strings.Contains(err.Error(), "@tanstack/react-router is not installed") {
		t.Errorf("pages: %v", err)
	}
	if err := checkTanStack(root, false); err != nil {
		t.Errorf("no pages: %v", err)
	}
}

// An app with pages bundles React DOM, whose string renderer the Vite plugin rewrites, so its
// version is checked. The app tifa new writes installs the minimum version.
func TestBuildChecksReactOfAppsWithPages(t *testing.T) {
	root := t.TempDir() // no node_modules: the check fails on the missing react
	if err := checkReact(root, true); err == nil || !strings.Contains(err.Error(), "react is not installed") {
		t.Errorf("pages: %v", err)
	}
	if err := checkReact(root, false); err != nil {
		t.Errorf("no pages: %v", err)
	}
	pkg, err := os.ReadFile(filepath.Join("newapp", "package.json.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"react", "react-dom"} {
		if want := `"` + name + `": "` + bundle.MinReact + `"`; !strings.Contains(string(pkg), want) {
			t.Errorf("tifa new does not write %s", want)
		}
	}
	// The types follow the minor version of React, not its patches.
	minor := bundle.MinReact[:strings.LastIndex(bundle.MinReact, ".")]
	for _, name := range []string{"@types/react", "@types/react-dom"} {
		if want := `"` + name + `": "` + minor + `.`; !strings.Contains(string(pkg), want) {
			t.Errorf("tifa new does not write %s of React %s", name, minor)
		}
	}
}

// writeGoApp writes files, given by slash-separated paths, into a new app root with a go.mod.
func writeGoApp(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module example.com/app\n\ngo 1.27\n"
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// tifa build adds -w to the -ldflags of GOFLAGS, and adds nothing when they already say what to
// do with the DWARF debug info (-w or -s), or when they are for a package pattern, which tifa
// cannot match against the main package.
func TestLdflagsAddWToThoseOfGOFLAGS(t *testing.T) {
	for _, tc := range []struct {
		goflags string
		want    []string
	}{
		{"", []string{"-ldflags=-w"}},
		{"-mod=mod -trimpath", []string{"-ldflags=-w"}},
		{"-ldflags=", []string{"-ldflags=-w"}},
		{"-ldflags=-X=main.version=v1", []string{"-ldflags=-X=main.version=v1 -w"}},
		{"--ldflags=-X=main.version=v1", []string{"-ldflags=-X=main.version=v1 -w"}},
		{"'-ldflags= -X=main.version=v1'", []string{"-ldflags=-X=main.version=v1 -w"}},
		{"'-ldflags=-X main.version=v1'", []string{"-ldflags=-X main.version=v1 -w"}},
		{`"-ldflags=-X 'main.version=v 1'"`, []string{"-ldflags=-X 'main.version=v 1' -w"}},
		// As in the go command, the last -ldflags wins.
		{"-ldflags=-s -ldflags=-X=main.version=v1", []string{"-ldflags=-X=main.version=v1 -w"}},
		{"-ldflags=-w", nil},
		{"-ldflags=-s", nil},
		{"'-ldflags=-X main.version=v1 --s=true'", nil},
		{"-ldflags=-w=0", nil},
		{"-ldflags=-w=false", nil},
	} {
		got, err := ldflags(tc.goflags, true, "")
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("GOFLAGS %s: %q, %v, want %q", tc.goflags, got, err, tc.want)
		}
	}
	if _, err := ldflags("'-ldflags=-w", true, ""); err == nil || !strings.Contains(err.Error(), "GOFLAGS") {
		t.Errorf("an unterminated quote: %v", err)
	}
}

// GOFLAGS can also be in the file go env -w writes, which the go command reads as well.
func TestBuildFlagsReadTheGoEnvFile(t *testing.T) {
	goenv := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(goenv, []byte("GOFLAGS=-ldflags=-X=main.version=v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", goenv)
	t.Setenv("GOFLAGS", "")
	got, err := buildFlags(t.Context(), t.TempDir(), config.Build{}, "")
	if want := []string{"-trimpath", "-ldflags=-X=main.version=v1 -w"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

// With build.debug_info on, tifa build leaves out -w and -trimpath and keeps the flags of GOFLAGS and
// its own.
func TestBuildFlagsWithDebugInfoKeepTheDebugInfo(t *testing.T) {
	t.Setenv("GOFLAGS", "-ldflags=-X=main.version=v1")
	got, err := buildFlags(t.Context(), t.TempDir(), config.Build{DebugInfo: true}, "-X a.b=c")
	if want := []string{"-ldflags=-X=main.version=v1 -X a.b=c"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

// tifa build passes -trimpath unless build.debug_info keeps the paths for a debugger or GOFLAGS
// already says what to do with them.
func TestBuildFlagsTrimPaths(t *testing.T) {
	for _, tc := range []struct {
		goflags   string
		debugInfo bool
		want      []string
	}{
		{"", false, []string{"-trimpath", "-ldflags=-w"}},
		{"-mod=mod", false, []string{"-trimpath", "-ldflags=-w"}},
		{"", true, nil},
		{"-trimpath", false, []string{"-ldflags=-w"}},
		{"--trimpath", false, []string{"-ldflags=-w"}},
		{"-trimpath=false", false, []string{"-ldflags=-w"}},
		{"-mod=mod -trimpath=0", false, []string{"-ldflags=-w"}},
	} {
		t.Setenv("GOFLAGS", tc.goflags)
		got, err := buildFlags(t.Context(), t.TempDir(), config.Build{DebugInfo: tc.debugInfo}, "")
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("GOFLAGS %q, debug info %t: %q, %v, want %q", tc.goflags, tc.debugInfo, got, err, tc.want)
		}
	}
}

// The program tifa build makes has no DWARF debug info and no path of the machine that built it
// unless build.debug_info keeps them, and keeps the -ldflags of GOFLAGS. Its panics still give the
// file and line of each frame, which come from the line table the runtime keeps in every Go
// program, with the path in the module in place of the folder. tifa dev leaves out the debug info
// the same way, but keeps the full paths (see devBuildFlags).
func TestBuildLeavesOutTheDebugInfo(t *testing.T) {
	root := writeGoApp(t, map[string]string{
		".tifa/main.go": `package main

import "os"

var version = "dev"

func main() {
	if len(os.Args) > 1 {
		panic("boom")
	}
	os.Stdout.WriteString(version)
}
`,
	})
	t.Setenv("GOFLAGS", "-ldflags=-X=main.version=v1")
	for _, tc := range []struct {
		name      string
		dev       bool
		debugInfo bool
	}{{"build", false, false}, {"build.debug_info", false, true}, {"dev", true, false}, {"dev build.debug_info", true, true}} {
		var flags []string
		var err error
		if tc.dev {
			flags, err = devBuildFlags(t.Context(), root, config.Build{DebugInfo: tc.debugInfo}, "")
		} else {
			flags, err = buildFlags(t.Context(), root, config.Build{DebugInfo: tc.debugInfo}, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(t.TempDir(), "app")
		if printed, err := goBuild(t.Context(), root, exe, flags, io.Discard, io.Discard); err != nil {
			t.Fatalf("%s: %v\n%s", tc.name, err, printed)
		}
		if got, want := hasDWARF(t, exe), tc.debugInfo; got != want {
			t.Errorf("%s: DWARF %t, want %t", tc.name, got, want)
		}
		binary, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		has := false
		for _, folder := range []string{root, real} {
			has = has || bytes.Contains(binary, []byte(folder)) || bytes.Contains(binary, []byte(filepath.ToSlash(folder)))
		}
		if got, want := has, tc.dev || tc.debugInfo; got != want {
			t.Errorf("%s: the program has the folder of the app %t, want %t", tc.name, got, want)
		}
		if tc.dev {
			continue
		}
		out, err := exec.Command(exe).Output()
		if err != nil || string(out) != "v1" {
			t.Errorf("%s: printed %q, %v, want the version of GOFLAGS", tc.name, out, err)
		}
		var stderr bytes.Buffer
		run := exec.Command(exe, "panic")
		run.Stderr = &stderr
		place := filepath.Join(".tifa", "main.go") + ":9 "
		if !tc.debugInfo {
			place = "/.tifa/main.go:9 "
		}
		if err := run.Run(); err == nil || !strings.Contains(stderr.String(), place) {
			t.Errorf("%s: panic without the place of panic(\"boom\"), %v:\n%s", tc.name, err, stderr.String())
		}
	}
}

// hasDWARF says whether the executable at path has a DWARF section of debug info, read as Mach-O
// on macOS and as ELF elsewhere. The Go linker compresses them and names the one of Mach-O
// __zdebug_info. ELF keeps the name .debug_info and marks the section as compressed.
func hasDWARF(t *testing.T, path string) bool {
	t.Helper()
	var names []string
	if runtime.GOOS == "darwin" {
		f, err := macho.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, s := range f.Sections {
			names = append(names, s.Name)
		}
	} else {
		f, err := elf.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, s := range f.Sections {
			names = append(names, s.Name)
		}
	}
	for _, name := range names {
		if strings.HasSuffix(name, "debug_info") {
			return true
		}
	}
	return false
}

// The -X flag of the languages reaches the program whatever GOFLAGS say about -w, -s and
// package patterns, and the flags of GOFLAGS stay.
func TestLdflagsAlwaysCarryTheExtraFlag(t *testing.T) {
	const x = "-X github.com/liustack/tifa.languagesFlag=list:zh-CN,en-US"
	for _, tc := range []struct {
		goflags string
		drop    bool
		want    string
	}{
		{"", true, "-ldflags=-w " + x},
		{"", false, "-ldflags=" + x},
		{"-ldflags=-X=main.version=v1", true, "-ldflags=-X=main.version=v1 -w " + x},
		{"-ldflags=-X=main.version=v1", false, "-ldflags=-X=main.version=v1 " + x},
		{"-ldflags=-w", true, "-ldflags=-w " + x},
		{"-ldflags=-s", true, "-ldflags=-s " + x},
		{"-ldflags=all=-X=main.version=v1", true, "-ldflags=-X=main.version=v1 -w " + x},
		{"-ldflags=-s -ldflags=all=-X=main.version=v1", true, "-ldflags=-X=main.version=v1 -w " + x},
	} {
		got, err := ldflags(tc.goflags, tc.drop, x)
		if err != nil || len(got) != 1 || got[0] != tc.want {
			t.Errorf("GOFLAGS %s, drop %t: %q, %v, want %q", tc.goflags, tc.drop, got, err, tc.want)
		}
	}
}

func TestLanguagesLDFlag(t *testing.T) {
	if got, want := languagesLDFlag(&analyze.Manifest{}), "-X github.com/liustack/tifa.languagesFlag=list:"; got != want {
		t.Errorf("no languages: %q, want %q", got, want)
	}
	m := &analyze.Manifest{I18n: &analyze.I18n{Languages: []string{"zh-CN", "de", "en-US"}}}
	if got, want := languagesLDFlag(m), "-X github.com/liustack/tifa.languagesFlag=list:zh-CN,de,en-US"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A pattern other than all cannot be told to match the main package, so it is an error and not
// a flag that is dropped.
func TestLdflagsRefuseAPackagePattern(t *testing.T) {
	for _, goflags := range []string{"-ldflags=example.com/...=-s", "-ldflags=-X=main.version=v1 -ldflags=./...=-X=main.version=v2"} {
		if _, err := ldflags(goflags, true, "-X a.b=c"); err == nil || !strings.Contains(err.Error(), "package pattern") {
			t.Errorf("GOFLAGS %s: %v", goflags, err)
		}
	}
}

// A module path with a major version suffix names the executable after the element before it,
// as go build does.
func TestDefaultExecutableNameSkipsTheMajorVersion(t *testing.T) {
	for module, want := range map[string]string{
		"example.com/me/shop/v2": "shop",
		"gopkg.in/shop.v3":       "shop",
		"shop":                   "shop",
	} {
		if got := defaultOutput("/app", module, "linux"); got != filepath.Join("/app", "bin", want) {
			t.Errorf("module %s: tifa build writes %s, want bin/%s", module, got, want)
		}
	}
}

// A relative -o means the place under the folder the user stands in, not under --dir.
func TestRelativeOutputIsAgainstTheWorkingDirectory(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	cwd, err := os.Getwd() // the temporary folder may be behind a link
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(cwd, "apps", "shop")
	got, err := outputPath("out/app", root, "example.com/shop", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cwd, "out", "app"); got != want {
		t.Errorf("-o out/app with --dir apps/shop writes %s, want %s", got, want)
	}
	got, err = outputPath("", root, "example.com/shop", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "bin", "shop"); got != want {
		t.Errorf("without -o tifa build writes %s, want %s", got, want)
	}
}

// Windows runs a program only when its file name ends in .exe, so a build for Windows writes
// bin/<name>.exe, and any other system gets the bare name. -o is taken as given.
func TestDefaultExecutableHasExeOnWindowsOnly(t *testing.T) {
	for goos, want := range map[string]string{"windows": "shop.exe", "linux": "shop", "darwin": "shop"} {
		if got := defaultOutput("/app", "example.com/shop", goos); got != filepath.Join("/app", "bin", want) {
			t.Errorf("GOOS=%s: tifa build writes %s, want bin/%s", goos, got, want)
		}
	}
	got, err := outputPath("out/app", "/app", "example.com/shop", "windows")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "app" {
		t.Errorf("-o out/app on windows writes %s, want the name as given", got)
	}
}

// The GOOS tifa build targets is the one the go command sees in the app, not the system tifa runs on.
func TestTargetSystemIsTheOneGoSees(t *testing.T) {
	t.Setenv("GOOS", "windows")
	got, err := goEnvOS(t.Context(), t.TempDir())
	if err != nil || got != "windows" {
		t.Errorf("GOOS=windows: %q, %v", got, err)
	}
}

// tifa build says which dot files of public/ it leaves out and where to name them, and says nothing
// when nothing is left out. A dot file that build.public_dotfiles names is copied and not listed.
func TestBuildSaysWhatPublicLeavesOut(t *testing.T) {
	dir := apiApp(t)
	var out bytes.Buffer
	if err := checkPublic(dir, &out); err != nil || out.Len() != 0 {
		t.Fatalf("nothing left out: %v, %q", err, out.String())
	}
	// A .DS_Store is left out without a word: Finder writes one into every folder it shows.
	writeFile(t, filepath.Join(dir, "public", ".DS_Store"), "x")
	if err := checkPublic(dir, &out); err != nil || out.Len() != 0 {
		t.Fatalf("only a .DS_Store: %v, %q", err, out.String())
	}
	writeFile(t, filepath.Join(dir, "public", ".env"), "x")
	writeFile(t, filepath.Join(dir, "public", ".nojekyll"), "")
	writeFile(t, filepath.Join(dir, "public", ".foo", "a.txt"), "x")
	writeFile(t, filepath.Join(dir, "tifa.yaml"), "build:\n  public_dotfiles: .nojekyll\n")
	if err := checkPublic(dir, &out); err != nil {
		t.Fatal(err)
	}
	want := "tifa: public: 2 dot files or folders in public/ are not copied: .env, .foo/. To copy one, list it in build.public_dotfiles in tifa.yaml.\n"
	if out.String() != want {
		t.Errorf("got\n%q\nwant\n%q", out.String(), want)
	}
}

// With many, the line lists the first few and counts the rest.
func TestBuildPublicHintListsTheFirstFew(t *testing.T) {
	dir := apiApp(t)
	for _, name := range []string{".a", ".b", ".c", ".d", ".e", ".f", ".g"} {
		writeFile(t, filepath.Join(dir, "public", name), "x")
	}
	var out bytes.Buffer
	if err := checkPublic(dir, &out); err != nil {
		t.Fatal(err)
	}
	want := "tifa: public: 7 dot files in public/ are not copied: .a, .b, .c, .d, .e and 2 more. To copy one, list it in build.public_dotfiles in tifa.yaml.\n"
	if out.String() != want {
		t.Errorf("got\n%q\nwant\n%q", out.String(), want)
	}
}

// A name in build.public_dotfiles that public/ lacks fails tifa check and tifa build, before the
// slow steps, with the key and the name. A name of the wrong shape fails with the key and the name too.
func TestBuildAndCheckRejectWrongDotFileNames(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{".nojekyll", `build.public_dotfiles: ".nojekyll" is not in public/`},
		{"README.md", `build.public_dotfiles: "README.md"`},
		{"../.env", `build.public_dotfiles: "../.env"`},
		{".a,,.b", "build.public_dotfiles"},
	} {
		for _, command := range []string{"check", "build"} {
			dir := apiApp(t)
			writeFile(t, filepath.Join(dir, "tifa.yaml"), "build:\n  public_dotfiles: '"+tc.value+"'\n")
			_, _, err := run(t, command, "--dir", dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s with %q: %v, want %q", command, tc.value, err, tc.want)
			}
		}
	}
}

// tifa dev follows build.debug_info as tifa build does, and never passes -trimpath.
func TestDevBuildFlags(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	for _, tc := range []struct {
		debugInfo bool
		want      []string
	}{{false, []string{"-ldflags=-w -X a.b=c"}}, {true, []string{"-ldflags=-X a.b=c"}}} {
		got, err := devBuildFlags(t.Context(), t.TempDir(), config.Build{DebugInfo: tc.debugInfo}, "-X a.b=c")
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("debug info %t: %q, %v, want %q", tc.debugInfo, got, err, tc.want)
		}
	}
}

// --debug-info of tifa build and tifa dev sets build.debug_info for the run, over tifa.yaml, to
// either value, and tifa dev passes it on when it starts again.
func TestDebugInfoFlagOverridesTheFile(t *testing.T) {
	for name, newCmd := range map[string]func() *cobra.Command{"build": newBuildCmd, "dev": newDevCmd} {
		for _, tc := range []struct {
			args []string
			file bool
			want bool
		}{
			{nil, false, false}, {nil, true, true},
			{[]string{"--debug-info"}, false, true},
			{[]string{"--debug-info=false"}, true, false},
		} {
			cmd := newCmd()
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatalf("%s %q: %v", name, tc.args, err)
			}
			if got := withDebugInfoFlag(cmd, config.Build{DebugInfo: tc.file}).DebugInfo; got != tc.want {
				t.Errorf("%s %q with file %t: %t, want %t", name, tc.args, tc.file, got, tc.want)
			}
		}
	}
	cmd := newDevCmd()
	if err := cmd.ParseFlags([]string{"--debug-info"}); err != nil {
		t.Fatal(err)
	}
	if got := restartArgs(cmd, "127.0.0.1:1"); !slices.Contains(got, "--debug-info=true") {
		t.Errorf("restartArgs = %q, want --debug-info=true", got)
	}
}

func TestSiteURLLDFlag(t *testing.T) {
	if got, want := siteURLLDFlag(&analyze.Manifest{}), "-X github.com/liustack/tifa.siteURLFlag=url:"; got != want {
		t.Errorf("no site.url: %q, want %q", got, want)
	}
	m := &analyze.Manifest{SiteURL: "https://shop.example.com"}
	if got, want := siteURLLDFlag(m), "-X github.com/liustack/tifa.siteURLFlag=url:https://shop.example.com"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// tifa build and tifa dev give the program the languages and the site URL in one -X list.
func TestProgramLDFlags(t *testing.T) {
	m := &analyze.Manifest{SiteURL: "https://shop.example.com", I18n: &analyze.I18n{Languages: []string{"de", "en"}}}
	want := "-X github.com/liustack/tifa.languagesFlag=list:de,en -X github.com/liustack/tifa.siteURLFlag=url:https://shop.example.com"
	if got := programLDFlags(m); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
