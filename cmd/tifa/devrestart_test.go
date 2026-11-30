package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liustack/tifa/internal/devserver"
)

// fakeProgram writes an empty file at dir/name and returns its path.
func fakeProgram(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// cacheWatch is a tifaWatch of a tifa that go tool tifa started from the build cache in cache,
// built from the code of a replace, which runs exe. tool is what go tool -n tifa answers, and the
// calls of it are counted.
func cacheWatch(t *testing.T, root, exe string, tool func() (string, error)) (*tifaWatch, *int) {
	t.Helper()
	calls := 0
	cache := filepath.Dir(filepath.Dir(exe))
	return &tifaWatch{
		root: root,
		exe:  exe,
		info: &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.0.0", Replace: &debug.Module{Path: "../tifa", Version: "(devel)"}}},
		args: []string{"dev"},
		cwd:  root,
		getenv: func(name string) string {
			if name == "GOCACHE" {
				return cache
			}
			return ""
		},
		toolPath: func(_ context.Context, dir string) (string, error) {
			calls++
			if dir != root {
				t.Errorf("go tool -n tifa ran in %s, want the app root %s", dir, root)
			}
			return tool()
		},
	}, &calls
}

// The tifa that go tool tifa runs is checked against the program of this tifa dev: the same file
// is no change, also under another path, and another one is a *devserver.Stop that names it.
func TestDevTifaWatchSeesAnotherTool(t *testing.T) {
	cache := t.TempDir()
	exe := fakeProgram(t, filepath.Join(cache, "26"), "tifa")
	other := fakeProgram(t, filepath.Join(cache, "84"), "tifa")
	root := t.TempDir()

	tool := exe
	w, calls := cacheWatch(t, root, exe, func() (string, error) { return tool, nil })
	if err := w.check(context.Background()); err != nil {
		t.Fatalf("the same program: %v", err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "tifa")
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
		tool = link
		if err := w.check(context.Background()); err != nil {
			t.Fatalf("the same program under another path: %v", err)
		}
	}

	tool = other
	err := w.check(context.Background())
	var stop *devserver.Stop
	var change *tifaChange
	if !errors.As(err, &stop) || !errors.As(err, &change) {
		t.Fatalf("another program: got %v, want a *devserver.Stop with a *tifaChange", err)
	}
	if change.exe != other {
		t.Fatalf("the change names %s, want %s", change.exe, other)
	}
	if *calls != 3-btoi(runtime.GOOS == "windows") {
		t.Fatalf("go tool -n tifa ran %d times", *calls)
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// When go tool -n tifa fails, the check says so as an error of the build, which the next save
// tries again, and does not restart.
func TestDevTifaWatchShowsWhyItCannotTell(t *testing.T) {
	cache := t.TempDir()
	exe := fakeProgram(t, filepath.Join(cache, "26"), "tifa")
	w, _ := cacheWatch(t, t.TempDir(), exe, func() (string, error) {
		return "", errors.New("go tool -n tifa: go.mod:3: unknown directive: requir")
	})
	err := w.check(context.Background())
	if err == nil || errors.As(err, new(*devserver.Stop)) || !strings.Contains(err.Error(), "unknown directive") {
		t.Fatalf("got %v, want the error of go tool -n tifa", err)
	}
}

// A tifa built in a Tifa checkout with go run is not the tool of the app, whatever the app
// pins, so it has nothing to compare and never restarts.
func TestDevTifaWatchLeavesACheckoutBuildAlone(t *testing.T) {
	cache := t.TempDir()
	exe := fakeProgram(t, filepath.Join(cache, "26"), "tifa")
	w, calls := cacheWatch(t, t.TempDir(), exe, func() (string, error) { return "/elsewhere/tifa", nil })
	w.info = &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "(devel)"}}
	if err := w.check(context.Background()); err != nil || *calls != 0 {
		t.Fatalf("got %v after %d runs of go tool -n tifa, want nothing", err, *calls)
	}
}

// An installed tifa runs itself when it is the release the app pins, with no replace. It is
// changed once go.mod pins another, as a tifa started then would hand the command to the tool
// of the app, and the change names that tool.
func TestDevTifaWatchOfAnInstalledTifa(t *testing.T) {
	app := writeMod(t, "v0.3.0", toolLine)
	tool := fakeProgram(t, t.TempDir(), "tifa")
	calls := 0
	w := &tifaWatch{
		root:   app,
		exe:    filepath.Join(t.TempDir(), "bin", "tifa"),
		info:   releaseInfo("v0.3.0"),
		args:   []string{"dev"},
		cwd:    app,
		getenv: func(name string) string { return map[string]string{"GOCACHE": t.TempDir(), "GOWORK": "off"}[name] },
		toolPath: func(context.Context, string) (string, error) {
			calls++
			return tool, nil
		},
	}
	if err := w.check(context.Background()); err != nil || calls != 0 {
		t.Fatalf("got %v after %d runs of go tool -n tifa, want nothing", err, calls)
	}
	mod := "module example.com/app\n\ngo 1.27.0\n\nrequire github.com/liustack/tifa v0.4.0\n\n" + toolLine
	if err := os.WriteFile(filepath.Join(app, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	var change *tifaChange
	if err := w.check(context.Background()); !errors.As(err, &change) || change.exe != tool {
		t.Fatalf("got %v, want a change to %s", err, tool)
	}
}

// The message names both versions when they are releases, and the code of the replace when both
// come from it.
func TestDevTifaChangeSaysWhatChanged(t *testing.T) {
	replaced := &debug.BuildInfo{Main: debug.Module{Path: tifaModule, Version: "v0.0.0", Replace: &debug.Module{Path: "../..", Version: "(devel)"}}}
	for _, tc := range []struct {
		from, to *debug.BuildInfo
		want     string
	}{
		{releaseInfo("v0.9.1"), releaseInfo("v0.9.2"), "Tifa changed from v0.9.1 to v0.9.2 while tifa dev ran"},
		{replaced, replaced, "Tifa changed while tifa dev ran (the code at ../..)"},
		{releaseInfo("v0.9.1"), replaced, "Tifa changed from v0.9.1 to the code at ../.. while tifa dev ran"},
		{releaseInfo("v0.9.1"), nil, "Tifa changed from v0.9.1 to another build while tifa dev ran"},
	} {
		c := &tifaChange{from: describeTifa(tc.from), to: describeTifa(tc.to)}
		if got := c.Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// The tifa dev that replaces this one gets the same flags, and the address this one listens on
// when --addr was not given, so that open pages find it where they found this one.
func TestDevRestartKeepsTheFlagsAndTheAddress(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"--dir", "my app"}, []string{"dev", "--dir=my app", "--addr=127.0.0.1:9528"}},
		{[]string{"--addr", "0.0.0.0:8000"}, []string{"dev", "--addr=0.0.0.0:8000"}},
	} {
		cmd := newDevCmd()
		if err := cmd.ParseFlags(tc.args); err != nil {
			t.Fatal(err)
		}
		if got := restartArgs(cmd, "127.0.0.1:9528"); !slices.Equal(got, tc.want) {
			t.Errorf("restartArgs after %q = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// A change found by the check ends the analysis with the *devserver.Stop, not with what the old
// analysis would say about the code: those are the errors that looked like the app's fault.
func TestDevAnalyzeStopsWhenTifaChanged(t *testing.T) {
	root, err := filepath.Abs(testApp("duppath"))
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	exe := fakeProgram(t, filepath.Join(cache, "26"), "tifa")
	other := fakeProgram(t, filepath.Join(cache, "84"), "tifa")
	w, _ := cacheWatch(t, root, exe, func() (string, error) { return other, nil })
	p := &devPipeline{root: root, tifa: w}
	_, err = p.Analyze(context.Background())
	if !errors.As(err, new(*devserver.Stop)) || strings.Contains(err.Error(), ".go:") {
		t.Fatalf("got %v, want the *devserver.Stop alone", err)
	}
}

// restartHelperEnv makes the test binary restart itself as tifa dev does, see TestMain: "first"
// prints its process ID and restarts with the value "second", which prints its process ID and
// its arguments, then waits for a stop request and exits with status 7.
const restartHelperEnv = "TIFA_TEST_RESTART"

func restartHelper() {
	if os.Getenv(restartHelperEnv) == "first" {
		fmt.Printf("first %d\n", os.Getpid())
		env := envWith(os.Environ(), restartHelperEnv, "second")
		err := restartDev(os.Args[0], []string{"-test.run=^$", "dev", "--addr=127.0.0.1:9528"}, env)
		var exit *exitError
		if errors.As(err, &exit) {
			os.Exit(exit.code)
		}
		if err != nil {
			fmt.Println("restart:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctx, stop, err := stopContext(context.Background())
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer stop()
	fmt.Printf("second %d %s\n", os.Getpid(), strings.Join(os.Args[1:], " "))
	select {
	case <-ctx.Done():
		os.Exit(7)
	case <-time.After(time.Minute):
		os.Exit(1)
	}
}

// The new tifa dev gets the arguments, and a stop request for the process ID that tifa dev had
// before the restart, the one that its terminal, go tool and the lock knew, reaches it. Its exit
// status is the one of the command. On Unix it keeps the process ID.
func TestDevRestartReplacesTheProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), restartHelperEnv+"=first")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	// A helper that never prints its line would hold the scan below for ever.
	hung := time.AfterFunc(30*time.Second, func() { cmd.Process.Kill() })
	defer hung.Stop()
	lines := bufio.NewScanner(out)
	var first, second []string
	for second == nil && lines.Scan() {
		fields := strings.Fields(lines.Text())
		switch {
		case len(fields) > 1 && fields[0] == "first":
			first = fields
		case len(fields) > 1 && fields[0] == "second":
			second = fields
		default:
			t.Fatalf("unexpected line %q", lines.Text())
		}
	}
	if first == nil || second == nil {
		t.Fatalf("got first %q and second %q", first, second)
	}
	if want := []string{"-test.run=^$", "dev", "--addr=127.0.0.1:9528"}; !slices.Equal(second[2:], want) {
		t.Fatalf("the new one got %q, want %q", second[2:], want)
	}
	if runtime.GOOS != "windows" && first[1] != second[1] {
		t.Fatalf("the process ID went from %s to %s", first[1], second[1])
	}
	pid, err := strconv.Atoi(first[1])
	if err != nil {
		t.Fatal(err)
	}
	release, err := requestStop(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("got %v, want exit status 7", err)
	}
}

// The environment of the new tifa dev has one entry for the marker: syscall.Exec gives a program
// that reads the first of two, so an old value would win.
func TestDevRestartEnvHasOneMarker(t *testing.T) {
	got := envWith([]string{"A=1", forwardedEnv + "=", "B=2", forwardedEnv + "=0"}, forwardedEnv, "1")
	if want := []string{"A=1", "B=2", forwardedEnv + "=1"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
