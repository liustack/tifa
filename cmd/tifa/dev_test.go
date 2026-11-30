package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/internal/config"
)

func TestFingerprintFollowsEveryFile(t *testing.T) {
	files := map[string][]byte{"main.go": []byte("package main"), "routes.tsx": []byte("a")}
	same := map[string][]byte{"routes.tsx": []byte("a"), "main.go": []byte("package main")}
	if fingerprint(files) != fingerprint(same) {
		t.Fatal("the same files give different fingerprints")
	}
	for name, other := range map[string]map[string][]byte{
		"content": {"main.go": []byte("package main"), "routes.tsx": []byte("b")},
		"name":    {"main.go": []byte("package main"), "routes.ts": []byte("a")},
		"split":   {"main.go": []byte("package mainr"), "outes.tsx": []byte("a")},
	} {
		if fingerprint(files) == fingerprint(other) {
			t.Errorf("%s change keeps the fingerprint", name)
		}
	}
}

// Convention violations reach the browser overlay with their positions, one per line.
func TestDevAnalyzeReportsViolations(t *testing.T) {
	root, err := filepath.Abs(testApp("duppath"))
	if err != nil {
		t.Fatal(err)
	}
	p := &devPipeline{root: root}
	_, err = p.Analyze(context.Background())
	if err == nil || !strings.Contains(err.Error(), ".go:") {
		t.Fatalf("got %v, want violations with file and line", err)
	}
}

func TestDevAnalyzeIsStable(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "internal", "codegen", "testdata", "shop"))
	if err != nil {
		t.Fatal(err)
	}
	// The fixture has pages, so their exports are read with the Vite of test/apps/pages.
	pages, err := filepath.Abs(filepath.Join("..", "..", "test", "apps", "pages"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	if _, err := os.Stat(filepath.Join(pages, "node_modules", "vite")); err != nil {
		t.Skip("run pnpm install --frozen-lockfile in test/apps/pages first")
	}
	front, err := bundle.NewDev(pages, 0, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, front: front}
	first, err := p.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Analyze(context.Background())
	if err != nil || second != first || first == "" {
		t.Fatalf("fingerprints %q and %q, %v", first, second, err)
	}
}

func TestDevListensOnTheDefaultAddr(t *testing.T) {
	if got := newDevCmd().Flags().Lookup("addr").DefValue; got != config.DefaultAddr {
		t.Fatalf("--addr defaults to %q, want %q", got, config.DefaultAddr)
	}
}

// A terminal that closes sends SIGHUP, which stops tifa dev as Ctrl-C does. nohup starts a program
// with SIGHUP ignored, and then tifa dev keeps ignoring it: asking Go for the signal would turn it
// back on.
func TestDevStopSignals(t *testing.T) {
	was := signal.Ignored(syscall.SIGHUP)
	sink := make(chan os.Signal, 1)
	t.Cleanup(func() {
		signal.Stop(sink)
		if was {
			signal.Ignore(syscall.SIGHUP)
		} else {
			signal.Reset(syscall.SIGHUP)
		}
	})
	for _, tc := range []struct {
		name    string
		ignored bool
		want    []os.Signal
	}{
		{"terminal", false, []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}},
		{"nohup", true, []os.Signal{os.Interrupt, syscall.SIGTERM}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Reset would leave SIGHUP ignored when this test run was started under nohup, and
			// asking for the signal turns it on whatever it was.
			if tc.ignored {
				signal.Ignore(syscall.SIGHUP)
			} else {
				signal.Notify(sink, syscall.SIGHUP)
			}
			if got := stopSignals(); !slices.Equal(got, tc.want) {
				t.Fatalf("stopSignals() = %v, want %v", got, tc.want)
			}
		})
	}
}

// copyTestApp copies the app in dir into a new folder, with a link to its node_modules when it has
// one, and points the replace of go.mod at this repository.
func copyTestApp(t *testing.T, dir string) string {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		src := filepath.Join(dir, e.Name())
		switch e.Name() {
		case ".tifa", "bin":
		case "node_modules":
			abs, err := filepath.Abs(src)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(abs, filepath.Join(dst, e.Name())); err != nil {
				t.Fatal(err)
			}
		default:
			if e.IsDir() {
				err = os.CopyFS(filepath.Join(dst, e.Name()), os.DirFS(src))
			} else {
				var data []byte
				if data, err = os.ReadFile(src); err == nil {
					err = os.WriteFile(filepath.Join(dst, e.Name()), data, 0o644)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	gomod := filepath.Join(dst, "go.mod")
	data, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	data = regexp.MustCompile(`(?m)^replace github.com/liustack/tifa => .*$`).ReplaceAll(data, []byte("replace github.com/liustack/tifa => "+repo))
	if err := os.WriteFile(gomod, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

// The content step scans content/ again each time, also right after the first analysis: an app
// without collections that gets a folder under content/ is told that nothing declares it.
func TestDevContentScansAFolderWithoutCollections(t *testing.T) {
	root := copyTestApp(t, filepath.Join("..", "..", "test", "apps", "api"))
	front, err := bundle.NewDev(root, 0, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, front: front}
	if _, err := p.Analyze(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "content", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Content(context.Background(), false, []string{"content/notes"}); err == nil || !strings.Contains(err.Error(), "content/notes: no collection reads this folder") {
		t.Fatalf("Content = %v, want the folder no collection reads", err)
	}
}

// A conversion that failed, the first one included, does not hold on to the Markdown it failed
// on: the next content step converts what content/ holds then.
func TestDevContentScansAgainAfterAFailedConversion(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	src := filepath.Join("..", "..", "test", "apps", "content")
	if _, err := os.Stat(filepath.Join(src, "node_modules", "vite")); err != nil {
		t.Skip("run pnpm install --frozen-lockfile in test/apps/content first")
	}
	root := copyTestApp(t, src)
	post := filepath.Join(root, "content", "blog", "en", "202609", "second", "index.md")
	text, err := os.ReadFile(post)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(post, append(slices.Clip(text), "\n![x](./missing.png)\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	front, err := bundle.NewDev(root, port, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, front: front}
	ctx := context.Background()
	if _, err := p.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bundle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Content(ctx, true, nil); err == nil || !strings.Contains(err.Error(), "image ./missing.png not found") {
		t.Fatalf("first Content = %v, want the missing image", err)
	}
	if err := os.WriteFile(post, text, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Content(ctx, false, []string{"content/blog/en/202609/second/index.md"}); err != nil {
		t.Fatalf("Content after the fix: %v", err)
	}
}

// tifa dev trusts the disk and not its memory of what it wrote: a generated file that something
// else changed or deleted comes back with the next bundle, though no route changed.
func TestDevBundleWritesBackGeneratedFilesChangedOnDisk(t *testing.T) {
	root := copyTestApp(t, filepath.Join("..", "..", "test", "apps", "api"))
	front, err := bundle.NewDev(root, 0, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, front: front}
	ctx := context.Background()
	if _, err := p.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bundle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	mainGo := filepath.Join(root, codegen.Dir, "main.go")
	want, err := os.ReadFile(mainGo)
	if err != nil {
		t.Fatal(err)
	}
	var otherFile string
	for name := range p.files {
		if name != "main.go" {
			otherFile = name
			break
		}
	}
	if otherFile == "" {
		t.Fatal("the app generates only main.go")
	}
	wantOther, err := os.ReadFile(filepath.Join(root, codegen.Dir, otherFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainGo, []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, codegen.Dir, otherFile)); err != nil {
		t.Fatal(err)
	}
	// A rebuild that changed no route: the analysis finds the same files, the bundle runs.
	if _, err := p.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bundle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(mainGo); err != nil || string(got) != string(want) {
		t.Errorf(".tifa/main.go = %q, %v, want it written back", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, codegen.Dir, otherFile)); err != nil || string(got) != string(wantOther) {
		t.Errorf(".tifa/%s = %q, %v, want it written back", otherFile, got, err)
	}
}

// A rebuild of Go files alone bundles nothing, and still puts back a generated file that changed
// on the disk before the program is built.
func TestDevGoBuildWritesBackGeneratedFilesChangedOnDisk(t *testing.T) {
	root := copyTestApp(t, filepath.Join("..", "..", "test", "apps", "api"))
	front, err := bundle.NewDev(root, 0, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, exe: filepath.Join(t.TempDir(), "app"), front: front}
	ctx := context.Background()
	if _, err := p.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bundle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	mainGo := filepath.Join(root, codegen.Dir, "main.go")
	want, err := os.ReadFile(mainGo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainGo, []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.GoBuild(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(mainGo); err != nil || string(got) != string(want) {
		t.Errorf(".tifa/main.go = %q, %v, want it written back", got, err)
	}
}

// tifa dev does not start anything when it cannot make sure that what it starts ends with it:
// a fallback would leave go build, Node or the app running after tifa dev is killed.
func TestDevStopsWhenItCannotBindItsChildren(t *testing.T) {
	failed := errors.New("AssignProcessToJobObject: Access is denied.")
	defer func(old func() error) { bindChildren = old }(bindChildren)
	bindChildren = func() error { return failed }
	root := t.TempDir()
	_, _, err := run(t, "dev", "--addr", "127.0.0.1:0", "--dir", root)
	if !errors.Is(err, failed) || !strings.Contains(err.Error(), "tifa dev could not tie") {
		t.Fatalf("dev: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, devOutput)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dev built the app: %v", err)
	}
}

// The styles step checks the stylesheets for public files again, as a bundle does: a url() of a
// public file brings its warning, and the warning goes with the url().
func TestDevStylesWarnsOfPublicFilesInStylesheets(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"app/site.css":    "body { color: red }\n",
		"public/logo.png": "png",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	front, err := bundle.NewDev(root, 0, io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	p := &devPipeline{root: root, front: front, files: map[string][]byte{"client.ts": nil}}
	warned := func() bool { return strings.Contains(strings.Join(p.Warnings(), "\n"), "logo.png") }
	for _, tc := range []struct {
		css  string
		want bool
	}{{"body { background: url(/logo.png) }\n", true}, {"body { color: red }\n", false}} {
		if err := os.WriteFile(filepath.Join(root, "app/site.css"), []byte(tc.css), 0o644); err != nil {
			t.Fatal(err)
		}
		// Without a bundle before, the stylesheets themselves are not checked.
		_ = p.Styles(context.Background())
		if warned() != tc.want {
			t.Fatalf("with %q the warnings are %q", tc.css, p.Warnings())
		}
	}
}

// tifa dev saves and bundles again and again, so the line about the dot files left out is printed
// when it is new and not on every save.
func TestDevPublicHintIsPrintedOnce(t *testing.T) {
	dir := apiApp(t)
	writeFile(t, filepath.Join(dir, "public", ".foo"), "x")
	var out bytes.Buffer
	p := &devPipeline{root: dir, warn: &out}
	for range 3 {
		if err := p.publicHint(); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Count(out.String(), "build.public_dotfiles"); got != 1 {
		t.Errorf("printed %d times:\n%s", got, out.String())
	}
	if w := p.Warnings(); len(w) != 1 || !strings.Contains(w[0], ".foo") {
		t.Errorf("warnings %q", w)
	}
	writeFile(t, filepath.Join(dir, "public", ".bar"), "x")
	if err := p.publicHint(); err != nil || strings.Count(out.String(), "build.public_dotfiles") != 2 {
		t.Errorf("a new name prints again: %v\n%s", err, out.String())
	}
}
