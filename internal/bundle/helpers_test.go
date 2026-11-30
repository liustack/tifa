package bundle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/liustack/beastjs"
	beastjsurl "github.com/liustack/beastjs/url"
)

// testModules is the npm packages these tests use, Vite among them, installed from
// testdata/package.json. Tests that need them skip without them or without node.
func testModules(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "testdata", "node_modules")
	if _, err := os.Stat(filepath.Join(dir, "vite", "package.json")); err != nil {
		t.Skipf("needs npm packages: run pnpm install --frozen-lockfile in internal/bundle/testdata (%v)", err)
	}
	return dir
}

// installedVersion is the version of the npm package name in testModules.
func installedVersion(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testModules(t), name, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct{ Version string }
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatal(err)
	}
	return pkg.Version
}

// installedReact is how the warnings of a build name the installed package name of React, such as
// "react-dom 19.3.0", so the tests hold with the React the scheduled job installs.
func installedReact(t *testing.T, name string) string {
	t.Helper()
	return name + " " + installedVersion(t, name)
}

// testdata is the directory that holds testModules.
func testdata(t *testing.T) string {
	t.Helper()
	return filepath.Dir(testModules(t))
}

// copyTestdata copies testdata/<name> into a fresh directory. With modules it links testModules
// into that directory, as an application would have them.
func copyTestdata(t *testing.T, name string, modules bool) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", name))); err != nil {
		t.Fatal(err)
	}
	if modules {
		if err := os.Symlink(testModules(t), filepath.Join(root, "node_modules")); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, contents := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// newVM makes a VM for a test that compiles or runs a real bundle, with no memory limit and no
// eval timeout. A new beastjs VM has 128 MiB and 10 s, which a large bundle (MUI, core-js) can pass
// on a slow CI runner, and the test timeout of go test already stops a run that never ends.
func newVM() (*beastjs.VM, error) {
	vm, err := beastjs.NewVM()
	if err != nil {
		return nil, err
	}
	vm.SetMemoryLimit(^uintptr(0))
	if err := vm.SetEvalTimeout(0); err != nil {
		return nil, errors.Join(err, vm.Close())
	}
	return vm, nil
}

// evalModule runs code, a bundle, in vm as an ES module, as the server loads it: compiled in a VM
// of its own, which a module needs, and run until its top-level await is done.
func evalModule(vm *beastjs.VM, code string) error {
	compiler, err := newVM()
	if err != nil {
		return err
	}
	bytecode, err := compiler.Compile(code, beastjs.EvalModule)
	if err = errors.Join(err, compiler.Close()); err != nil {
		return err
	}
	_, err = vm.EvalBytecode(bytecode)
	return err
}

// evalResult runs a bundle in a fresh beastjs VM, drains microtasks and returns
// globalThis.result.
func evalResult(t *testing.T, code string) string {
	t.Helper()
	return evalResultWith(t, code, nil)
}

// evalResultWith is evalResult in a VM that setup, if it is not nil, has prepared before the
// bundle runs.
func evalResultWith(t *testing.T, code string, setup func(*beastjs.VM)) string {
	t.Helper()
	vm, err := newVM()
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	// Every VM of the server has the engine's URL before the bundle runs, and the host script
	// takes its prototype.
	if err := beastjsurl.Register(vm); err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(vm)
	}
	if err := evalModule(vm, code); err != nil {
		t.Fatalf("evaluate bundle: %v", err)
	}
	if _, err := vm.ExecutePendingJobs(); err != nil {
		t.Fatal(err)
	}
	value, err := vm.Eval("String(globalThis.result)", beastjs.EvalGlobal)
	if err != nil {
		t.Fatal(err)
	}
	return value.(string)
}

// nodeWithInput is the command that runs a module script on node in dir, with args after the
// script and input on its standard input, which the script reads with text(process.stdin) of
// node:stream/consumers (readFileSync(0) fails with EAGAIN when the input is not all there yet).
// Sources and other long texts go this way and not as an argument: Linux refuses an argument of
// more than 128 KiB and macOS arguments of more than 1 MiB together ("argument list too long").
func nodeWithInput(dir, script string, input []byte, args ...string) *exec.Cmd {
	return nodeWithInputContext(context.Background(), dir, script, input, args...)
}

// nodeWithInputContext is nodeWithInput for a script that ctx may stop.
func nodeWithInputContext(ctx context.Context, dir, script string, input []byte, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "node", append([]string{"--input-type=module", "-e", script}, args...)...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(input)
	return cmd
}
