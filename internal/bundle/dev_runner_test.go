package bundle

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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
