package bundle

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/ssr"
)

// runnerApp is an application whose server entry renders what app/page/label.ts makes of
// app/page/value.ts, through the module runner of tifa dev.
func runnerApp(t *testing.T) string {
	t.Helper()
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/value.ts": "export const value = 'one'\n",
		"app/page/label.ts": "import { value } from './value'\nexport const label = () => 'label ' + value\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport { label } from '../app/page/label'\n" +
			"declare const __TIFA_ASSETS__: string\n" +
			"(globalThis as any).startRender = () => { (globalThis as any).renderResult = '<p>' + label() + '</p>' + __TIFA_ASSETS__.length }\n",
	})
	return root
}

// runnerBuild runs a bundle step of d with the module runner and returns the update it wrote into
// build.json.
func runnerBuild(t *testing.T, d *Dev, root string, changed ...string) (ssr.DevRunner, ssr.DevUpdate) {
	t.Helper()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, changed); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".tifa", "dist", "ssr.js")); !os.IsNotExist(err) {
		t.Fatalf("the module runner left an SSR bundle: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "build.json"))
	if err != nil {
		t.Fatal(err)
	}
	var b Build
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	if b.Dev == nil {
		t.Fatalf("build.json has no dev field: %s", data)
	}
	return ssr.DevRunner{Addr: b.Dev.Runner.Addr, Token: b.Dev.Runner.Token},
		ssr.DevUpdate{Epoch: b.Dev.Epoch, Generation: b.Dev.Generation, Changed: b.Dev.Changed, Assets: b.Head}
}

func render(t *testing.T, pool *ssr.Pool) string {
	t.Helper()
	html, err := pool.Render(context.Background(), ssr.Input{URL: "/"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return html
}

// A dev VM drops the modules that changed and those that import them, and imports the entry
// again: a module that imports one that changed never keeps what the old one exported.
func TestDevRunnerVMsTakeEveryChange(t *testing.T) {
	root := runnerApp(t)
	d, err := NewDev(root, freePort(t), io.Discard, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runner, update := runnerBuild(t, d, root)
	if !strings.Contains(update.Epoch, ":") || strings.HasSuffix(update.Epoch, ":") {
		t.Errorf("epoch %q names no run of the dependency optimizer", update.Epoch)
	}
	pool, err := ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assets := len(update.Assets)
	if got, want := render(t, pool), "<p>label one</p>"; !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "</p>"+strconv.Itoa(assets)) {
		t.Fatalf("first render gives %q, want %q and the length of the assets, %d", got, want, assets)
	}

	writeTree(t, root, map[string]string{"app/page/value.ts": "export const value = 'two'\n"})
	_, update = runnerBuild(t, d, root, "app/page/value.ts")
	if !slices.ContainsFunc(update.Changed, func(id string) bool { return strings.HasSuffix(id, "/app/page/value.ts") }) {
		t.Fatalf("the update names %q as changed, want app/page/value.ts", update.Changed)
	}
	if err := pool.Update(update); err != nil {
		t.Fatal(err)
	}
	if got, want := render(t, pool), "<p>label two</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("render after the change gives %q, want %q", got, want)
	}
}

// A server module that imports a module whose name is known only at run time works with the
// module runner, but the SSR bundle of tifa build cannot load it: tifa dev warns of it, as the
// build of the SSR bundle does.
func TestDevRunnerWarnsOfImportsAtRunTime(t *testing.T) {
	root := runnerApp(t)
	writeTree(t, root, map[string]string{
		"app/page/label.ts": "import { value } from './value'\nexport const label = () => 'label ' + value\n" +
			"export const later = (name: string) => import(name)\nexport const known = () => import('./value')\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runnerBuild(t, d, root)
	warnings := d.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "app/page/label.ts") || !strings.Contains(warnings[0], "at run time") {
		t.Fatalf("warnings %q, want one about the import of app/page/label.ts at run time", warnings)
	}
}

// A module that leaves the graph of the server render and comes back after it changed is new in
// the VMs: they do not keep the instance they imported before it left.
func TestDevRunnerModuleThatComesBack(t *testing.T) {
	root := runnerApp(t)
	d, err := NewDev(root, freePort(t), io.Discard, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runner, update := runnerBuild(t, d, root)
	pool, err := ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	step := func(files map[string]string, changed, want string) {
		t.Helper()
		writeTree(t, root, files)
		_, update := runnerBuild(t, d, root, changed)
		if err := pool.Update(update); err != nil {
			t.Fatal(err)
		}
		if got := render(t, pool); !strings.HasPrefix(got, want) {
			t.Fatalf("after %s changed the render gives %q, want %q", changed, got, want)
		}
	}
	if got, want := render(t, pool), "<p>label one</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("first render gives %q, want %q", got, want)
	}
	step(map[string]string{"app/page/label.ts": "export const label = () => 'label none'\n"}, "app/page/label.ts", "<p>label none</p>")
	step(map[string]string{"app/page/value.ts": "export const value = 'two'\n"}, "app/page/value.ts", "<p>label none</p>")
	step(map[string]string{"app/page/label.ts": "import { value } from './value'\nexport const label = () => 'label ' + value\n"},
		"app/page/label.ts", "<p>label two</p>")
}

// preloaded reads what the runner endpoint gives a VM that loads: the requests it has answers to, in
// the frame ssr.devServer.preload reads.
func preloaded(t *testing.T, runner ssr.DevRunner) []string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+runner.Addr+"/preload", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tifa-Token", runner.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET /preload: %v %v", res.Status, err)
	}
	var keys []string
	for i := 0; len(body) > 0; i++ {
		var fields [4]string
		for j := range fields {
			n := int(binary.BigEndian.Uint32(body))
			fields[j], body = string(body[4:4+n]), body[4+n:]
		}
		keys = append(keys, fields[0])
	}
	return keys
}

// A VM that loads after the app restarted with the modules as they were gets the answers the endpoint
// kept, and one whose module changed gets the new module: an answer is kept only while its module
// still has the transform it came from.
func TestDevRunnerPreloadsOnlyWhatStillHolds(t *testing.T) {
	root := runnerApp(t)
	d, err := NewDev(root, freePort(t), io.Discard, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runner, update := runnerBuild(t, d, root)
	if got := preloaded(t, runner); len(got) != 0 {
		t.Fatalf("nothing was fetched yet and %d answers are kept", len(got))
	}
	pool, err := ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	hasValue := func() bool {
		return slices.ContainsFunc(preloaded(t, runner), func(key string) bool { return strings.Contains(key, "value.ts") })
	}
	if !hasValue() {
		t.Fatalf("the modules the first VM imported are not kept: %q", preloaded(t, runner))
	}
	// The app restarts: a new pool loads from the answers.
	restarted, err := ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := render(t, restarted), "<p>label one</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("the VM that loaded from the answers renders %q, want %q", got, want)
	}
	restarted.Close()

	writeTree(t, root, map[string]string{"app/page/value.ts": "export const value = 'two'\n"})
	_, update = runnerBuild(t, d, root, "app/page/value.ts")
	if hasValue() {
		t.Fatalf("the answer for a module that changed is kept: %q", preloaded(t, runner))
	}
	restarted, err = ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if got, want := render(t, restarted), "<p>label two</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("a VM that loaded after the change renders %q, want %q", got, want)
	}
	// The test gives Build the changed file itself, so Vite's own watcher can see the write later, on
	// macOS above all, and drop the transform once more, and the answer with it. The next VM that loads
	// fetches the module again, and its answer is kept.
	for deadline := time.Now().Add(5 * time.Second); !hasValue(); {
		if time.Now().After(deadline) {
			t.Fatalf("the new module is not kept for the next VM: %q", preloaded(t, runner))
		}
		time.Sleep(100 * time.Millisecond)
		again, err := ssr.NewDevPool(runner, update, config.Default().SSR)
		if err != nil {
			t.Fatal(err)
		}
		render(t, again)
		again.Close()
	}
}

// A package that a package manager replaces with another version while tifa dev runs, as pnpm add
// pkg@version does, is the new version in the next render: the dependency optimizer of the ssr
// environment, which keeps what it optimized from node_modules, runs again.
func TestDevRunnerTakesAnUpgradedPackage(t *testing.T) {
	root := runnerApp(t)
	// node_modules of its own, with the packages of the tests and one more, which the test upgrades.
	shared, err := os.Readlink(filepath.Join(root, "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == ".vite" {
			continue
		}
		if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(shared, e.Name()), filepath.Join(root, "node_modules", e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	version := func(v string) {
		t.Helper()
		writeTree(t, root, map[string]string{
			"package.json": `{"name": "app", "private": true, "type": "module", "dependencies": {"tifa-test-version": "` + v + `"}}` + "\n",
			"node_modules/tifa-test-version/package.json": `{"name": "tifa-test-version", "version": "` + v + `", "type": "module", "main": "index.js"}` + "\n",
			"node_modules/tifa-test-version/index.js":     "export const version = '" + v + "'\n",
		})
	}
	version("1.0.0")
	writeTree(t, root, map[string]string{
		"app/page/value.ts": "export { version as value } from 'tifa-test-version'\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runner, update := runnerBuild(t, d, root)
	pool, err := ssr.NewDevPool(runner, update, config.Default().SSR)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got, want := render(t, pool), "<p>label 1.0.0</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("first render gives %q, want %q", got, want)
	}
	version("2.0.0")
	_, update = runnerBuild(t, d, root, "package.json")
	if err := pool.Update(update); err != nil {
		t.Fatal(err)
	}
	if got, want := render(t, pool), "<p>label 2.0.0</p>"; !strings.HasPrefix(got, want) {
		t.Fatalf("render after the upgrade gives %q, want %q", got, want)
	}
}

// A read of import.meta.env.VITE_* is one warning of tifa dev, which Warnings lists, and Vite's dev
// server does not print it again as its ssr environment ends, as it does when it restarts.
func TestDevRunnerWarnsOnceOfAViteEnvRead(t *testing.T) {
	root := runnerApp(t)
	writeTree(t, root, map[string]string{"app/page/value.ts": "export const value = import.meta.env.VITE_SHOP_KEY\n"})
	output := &slowOutput{}
	d, err := NewDev(root, freePort(t), output, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	runnerBuild(t, d, root)
	warned := func(when string) {
		t.Helper()
		if got := d.Warnings(); len(got) != 1 || !strings.Contains(got[0], "import.meta.env.VITE_SHOP_KEY is fixed when the build runs") {
			t.Fatalf("%s: Warnings %q", when, got)
		}
	}
	warned("first build")
	// A package.json that appears restarts the dev server.
	writeTree(t, root, map[string]string{"package.json": `{"name": "app", "private": true, "type": "module"}` + "\n"})
	runnerBuild(t, d, root, "package.json")
	warned("after the restart")
	if out := output.String(); strings.Contains(out, "VITE_SHOP_KEY") {
		t.Fatalf("Vite printed the warning too:\n%s", out)
	}
}
