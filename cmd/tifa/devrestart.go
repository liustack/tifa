package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/liustack/tifa/internal/devserver"
	"github.com/spf13/cobra"
)

// A running tifa dev analyzes the app and generates its code with the Tifa it was built from. A
// go get or tifa upgrade of github.com/liustack/tifa, or an edit of the Tifa that a replace in
// go.mod points at, makes the app build with another one, whose types the old analysis no longer
// knows: every save then failed with errors that looked like the app's fault, while tifa build
// passed. So before each analysis tifa dev asks which tifa a tifa dev started now would run, and
// when that is another program it stops and starts that one in its place.

// tifaWatch tells whether the app still builds with the Tifa of this tifa dev.
type tifaWatch struct {
	root   string           // the app root
	exe    string           // the program of this tifa dev
	info   *debug.BuildInfo // what it was built from
	args   []string         // its command line, without the program, for forwardTarget
	cwd    string           // the folder it started in, for forwardTarget
	getenv func(string) string
	// toolPath gives the program that go tool tifa runs in the app root, see goToolPath.
	toolPath func(ctx context.Context, root string) (string, error)
}

// newTifaWatch is the tifaWatch of this process for the app at root.
func newTifaWatch(root string) (*tifaWatch, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("tifa dev cannot find its own program, which it restarts when the Tifa of the app changes: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	info, _ := debug.ReadBuildInfo()
	return &tifaWatch{root: root, exe: exe, info: info, args: os.Args[1:], cwd: cwd, getenv: os.Getenv, toolPath: goToolPath}, nil
}

// check returns nil while the app builds with this tifa, a *devserver.Stop with a *tifaChange
// once a tifa dev started now would run another program, and an error when it cannot tell.
//
// A tifa that the go command started from its build cache is the tool of the app when it was
// built from the module the app requires: a release, or the code of a replace. It is still that
// tool while go tool -n tifa, which builds the tool when the cache lacks it, names its program.
// Any change of what the tool is built from, the module version, the code behind a replace, a
// go.work or the Go toolchain, gives another program. A tifa run from the cache that was built in
// a checkout of Tifa, with go run, is not the tool of the app, and there is nothing to compare.
// A tifa installed elsewhere runs itself only when the app pins its release (see forwardTarget),
// and it changed once a tifa started now would forward.
func (w *tifaWatch) check(ctx context.Context) error {
	if runByGoCommand(w.exe, w.getenv) {
		if !builtAsTool(w.info) {
			return nil
		}
		path, err := w.toolPath(ctx, w.root)
		if err != nil {
			return err
		}
		if sameProgram(path, w.exe) {
			return nil
		}
		return w.changed(path)
	}
	if _, forwards := forwardTarget(w.args, w.cwd, w.info, w.getenv); !forwards {
		return nil
	}
	path, err := w.toolPath(ctx, w.root)
	if err != nil {
		return err
	}
	return w.changed(path)
}

func (w *tifaWatch) changed(path string) error {
	// A program that cannot be read says nothing of its version, which only the message uses.
	to, _ := buildinfo.ReadFile(path)
	return &devserver.Stop{Err: &tifaChange{from: describeTifa(w.info), to: describeTifa(to), exe: path}}
}

// builtAsTool says whether info is the build info of the tifa command built as the tool of an
// app: from a release of the module, or from the code of a replace.
func builtAsTool(info *debug.BuildInfo) bool {
	return info != nil && info.Main.Path == tifaModule && (info.Main.Replace != nil || releaseVersion(info) != "")
}

// sameProgram says whether the paths a and b name one file.
func sameProgram(a, b string) bool {
	if a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b) {
		return true
	}
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}

// goToolPath runs go tool -n tifa in root, which builds the tool of the app when Go's build cache
// lacks it, and returns the path it prints: the program go tool tifa runs.
func goToolPath(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "tool", "-n", "tifa")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("checking which Tifa the app builds with: go tool -n tifa: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	path := strings.TrimSpace(string(out))
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("checking which Tifa the app builds with: go tool -n tifa printed %q, not the path of a program", path)
	}
	return path, nil
}

// describeTifa says which Tifa info is the build of, for a message.
func describeTifa(info *debug.BuildInfo) string {
	if v := releaseVersion(info); v != "" {
		return v
	}
	if info != nil && info.Main.Path == tifaModule && info.Main.Replace != nil {
		return "the code at " + info.Main.Replace.Path
	}
	return "another build"
}

// tifaChange is the error of a tifa dev whose app builds with another Tifa than its own.
type tifaChange struct {
	from, to string   // what each Tifa is, see describeTifa
	exe      string   // the program of the new one
	args     []string // its command line, set once the old tifa dev stopped, see restartArgs
}

func (c *tifaChange) Error() string {
	if c.from == c.to {
		return fmt.Sprintf("Tifa changed while tifa dev ran (%s)", c.from)
	}
	return fmt.Sprintf("Tifa changed from %s to %s while tifa dev ran", c.from, c.to)
}

// restartArgs is the command line of the tifa dev that takes over from this one: the flags of
// cmd, and the address this one listens on, addr, when --addr was not given, so that open pages
// find the new one where they found this one.
func restartArgs(cmd *cobra.Command, addr string) []string {
	args := forwardArgs(cmd)
	if !cmd.Flags().Changed("addr") {
		args = append(args, "--addr="+addr)
	}
	return args
}

// envWith returns env with key set to value, and no other entry for key: a program started with
// syscall.Exec takes the first of two, where exec.Cmd takes the last.
func envWith(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}
