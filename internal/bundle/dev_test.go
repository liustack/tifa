package bundle

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liustack/tifa/js"
)

// devApp is an application root for Dev: the generated files written by hand, a page component in
// TSX, the SSR host patches, and a Vite config with the tifa plugin and @vitejs/plugin-react.
func devApp(t *testing.T) string {
	t.Helper()
	modules := testModules(t)
	host, err := js.Runtime.ReadFile("runtime/host.js")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"vite.config.ts": "import react from '@vitejs/plugin-react'\nimport tifa from './.tifa/vite.js'\n" +
			"export default { plugins: [tifa(), react()] }\n",
		"app/page/view.tsx": "export default function View({ name }: { name: string }) {\n" +
			"  return <ul>{['a', 'b'].map((x) => <li key={x}>{name + x}</li>)}</ul>\n}\n",
		".tifa/runtime/host.js":   string(host),
		".tifa/runtime/client.ts": "export const clientOnly = 1\n",
		".tifa/client.ts":         "import View from '../app/page/view'\nconsole.log(View)\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport { renderToString } from 'react-dom/server.edge'\n" +
			"import { createElement } from 'react'\nimport View from '../app/page/view'\n" +
			"(globalThis as any).result = process.env.NODE_ENV + ' ' + renderToString(createElement(View, { name: 'n' }))\n",
		".tifa/vite/plugin.js": js.VitePlugin,
		".tifa/vite.js":        "import { tifa } from './vite/plugin.js'\nexport default () => tifa()\n",
	})
	if err := os.Symlink(modules, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return root
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// nodeChildren counts the node processes this test process started that are still running. It
// matches the command line, not the process name: on Linux Node names its main thread MainThread,
// and the process takes that name.
func nodeChildren(t *testing.T) int {
	t.Helper()
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep is not installed")
	}
	out, err := exec.Command("pgrep", "-P", strconv.Itoa(os.Getpid()), "-f", "^([^ ]*/)?node( |$)").Output()
	if err != nil && len(out) > 0 {
		t.Fatal(err)
	}
	return len(strings.Fields(string(out)))
}

// tifa dev runs Vite's dev server and the SSR builds on one Node process. The SSR bundle is still
// a production build: the browser modules use the development build of React, QuickJS the
// production one, and the page's JSX renders with it.
func TestDevRunsOneNodeProcess(t *testing.T) {
	root := devApp(t)
	before := nodeChildren(t)
	d, err := NewDev(root, freePort(t), io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if n := nodeChildren(t) - before; n != 1 {
		t.Errorf("tifa dev runs %d Node processes, want 1", n)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(code), "react-dom-server-legacy.browser.production.js") {
		t.Error("the production string renderer is not bundled")
	}
	if _, err := os.Stat(filepath.Join(root, ".tifa", "dist", "ssr.js.map")); err != nil {
		t.Errorf("the source map of the SSR bundle: %v", err)
	}
	if got, want := evalResult(t, string(code)), "production <ul><li>na</li><li>nb</li></ul>"; got != want {
		t.Errorf("SSR bundle gives %q, want %q", got, want)
	}
}

// tifa build makes a production build whatever NODE_ENV the shell has, so the JSX of the SSR
// bundle matches the React build in it.
func TestAppIgnoresInheritedNodeEnv(t *testing.T) {
	t.Setenv("NODE_ENV", "development")
	root := devApp(t)
	n := NewNode(root, io.Discard)
	defer n.Close()
	if _, err := App(n, root, filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("App: %v", err)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := evalResult(t, string(code)), "production <ul><li>na</li><li>nb</li></ul>"; got != want {
		t.Errorf("SSR bundle gives %q, want %q", got, want)
	}
}

// tifa dev runs Vite's dev server in development whatever NODE_ENV the shell has, so pages get
// React Fast Refresh, and the SSR bundle is a production build that renders.
func TestDevIgnoresInheritedNodeEnv(t *testing.T) {
	for _, env := range []string{"production", "development"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("NODE_ENV", env)
			root := devApp(t)
			d, err := NewDev(root, freePort(t), io.Discard, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
				t.Fatalf("Build: %v", err)
			}
			if !strings.Contains(d.head, "@react-refresh") {
				t.Errorf("the dev server runs without React Fast Refresh: %s", d.head)
			}
			code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := evalResult(t, string(code)), "production <ul><li>na</li><li>nb</li></ul>"; got != want {
				t.Errorf("SSR bundle gives %q, want %q", got, want)
			}
		})
	}
}

// An image a page imports gets the URL of Vite's dev server in the server render too, the one
// the browser modules use. A build inlines a small PNG, the dev server does not.
func TestDevSSRUsesTheDevServerURLsOfAssets(t *testing.T) {
	root := devApp(t)
	small := "\x89PNG small"
	writeTree(t, root, map[string]string{
		"app/page/small.png": small,
		"app/page/large.svg": `<svg xmlns="http://www.w3.org/2000/svg"><!--` + strings.Repeat("x", 8<<10) + `--></svg>`,
		".tifa/server.ts": "import small from '../app/page/small.png'\nimport large from '../app/page/large.svg'\n" +
			"(globalThis as any).result = small + ' ' + large\n",
	})
	port := freePort(t)
	d, err := NewDev(root, port, io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	got := evalResult(t, string(code))
	if want := DevBase + "app/page/small.png " + DevBase + "app/page/large.svg"; got != want {
		t.Fatalf("SSR bundle gives %q, want %q", got, want)
	}
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%sapp/page/small.png", port, DevBase))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != small {
		t.Errorf("the dev server answers %d %q", res.StatusCode, body)
	}
}

// The head of a dev page links the stylesheets the server render imports, from Vite's dev
// server, so the page is styled before its scripts run, as a built page is. Vite's client knows
// the links by data-vite-dev-id and updates them in place of adding a second copy.
func TestDevHeadLinksTheStylesheetsOfTheServerRender(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/page.css": ".page { color: red }\n",
		"app/page/view.tsx": "import './page.css'\nexport default function View() { return <p className=\"page\">p</p> }\n",
		".tifa/server.ts": "declare const __TIFA_ASSETS__: string\nimport View from '../app/page/view'\n" +
			"(globalThis as any).result = View + __TIFA_ASSETS__\n",
	})
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	d, err := NewDev(root, port, io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	link := `<link rel="stylesheet" href="` + DevBase + `app/page/page.css" data-vite-dev-id="` +
		filepath.Join(real, "app", "page", "page.css") + `">`
	if head := readBuild(t, root).Head; !strings.HasPrefix(head, link) {
		t.Errorf("build.json head %s, want it to start with %s", head, link)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); !strings.Contains(got, link) {
		t.Errorf("the SSR bundle has the head %s, want %s in it", got, link)
	}
	// A browser asks for a stylesheet with this Accept header, which tells Vite to send CSS.
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%sapp/page/page.css", port, DevBase), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/css,*/*;q=0.1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "color: red") ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/css") {
		t.Errorf("the dev server answers %d %s %q", res.StatusCode, res.Header.Get("Content-Type"), body)
	}
}

// aliasApp is devApp with the tsconfig.json of a tifa application, whose paths send @/components
// somewhere other than @/ does: the SSR bundle reports which message module it got. A shadcn
// component outside app/ also imports through @/.
func aliasApp(t *testing.T) string {
	t.Helper()
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"tsconfig.json": `{"extends": "./.tifa/tsconfig.json", "compilerOptions": {"paths": {` +
			`"@/*": ["./*"], "@/components/*": ["./custom/*"], "tifa/*": ["./.tifa/tifa/*"]}},` +
			` "include": ["**/*", ".tifa/**/*"]}`,
		".tifa/tsconfig.json":   `{"compilerOptions": {"module": "ESNext", "moduleResolution": "bundler", "jsx": "react-jsx"}}`,
		"custom/message.ts":     "export default 'tsconfig alias'\n",
		"components/message.ts": "export default 'root alias'\n",
		"lib/utils.ts":          "export const join = (a: string, b: string) => a + ' ' + b\n",
		"shadcn/ui/badge.ts":    "import { join } from '@/lib/utils'\nexport default join('badge', 'ok')\n",
		"app/page/view.tsx":     "import message from '@/components/message'\nimport badge from '@/shadcn/ui/badge'\nimport { clientOnly } from 'tifa/client'\nexport default message + ', ' + badge + ', ' + clientOnly\n",
		".tifa/tifa/client.ts":  "export * from '../runtime/client'\n",
		".tifa/client.ts":       "import view from '../app/page/view'\nconsole.log(view)\n",
		".tifa/server.ts":       "import view from '../app/page/view'\n(globalThis as any).result = view\n",
	})
	return root
}

const aliasResult = "tsconfig alias, badge ok, 1"

// The paths of the application's tsconfig.json decide what @/ and tifa/client import, in the
// browser bundle and the SSR bundle of tifa build, as they do for TypeScript.
func TestAppResolvesImportsByTheTsconfigPaths(t *testing.T) {
	root := aliasApp(t)
	n := NewNode(root, io.Discard)
	defer n.Close()
	if _, err := App(n, root, filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("App: %v", err)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); got != aliasResult {
		t.Errorf("SSR bundle gives %q, want %q", got, aliasResult)
	}
	browser, err := filepath.Glob(filepath.Join(root, ".tifa", "dist", "assets", "*.js"))
	if err != nil || len(browser) == 0 {
		t.Fatalf("no browser bundle: %v", err)
	}
	var all string
	for _, f := range browser {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all += string(data)
	}
	if !strings.Contains(all, "tsconfig alias") || strings.Contains(all, "root alias") {
		t.Errorf("the browser bundle does not import custom/message.ts")
	}
}

// Under tifa dev the SSR bundle and the modules of Vite's dev server follow the tsconfig paths.
func TestDevResolvesImportsByTheTsconfigPaths(t *testing.T) {
	root := aliasApp(t)
	port := freePort(t)
	d, err := NewDev(root, port, io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); got != aliasResult {
		t.Errorf("SSR bundle gives %q, want %q", got, aliasResult)
	}
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%sapp/page/view.tsx", port, DevBase))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), DevBase+"custom/message.ts") {
		t.Errorf("the dev server answers %d:\n%s", res.StatusCode, body)
	}
}

// tifa dev checks the unminified bundle the same way: no warning for a require in code that never
// runs or that a typeof require test guards, and a warning at its place in the source for one that
// stays. The build goes on either way.
func TestDevWarnsOfTheRequiresLeftInTheBundle(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/reader.cjs": "module.exports = function (name) {\n  if (false) return require(name).sep\n" +
			"  if (typeof require !== 'undefined') return require(name).sep\n  return '/'\n}\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport read from '../app/page/reader.cjs'\n" +
			"(globalThis as any).result = read('node:path')\n",
	})
	build := func() string {
		var output strings.Builder
		d, err := NewDev(root, freePort(t), &output, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
			t.Fatalf("Build: %v", err)
		}
		// What Node printed is complete once it exited.
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	if got := build(); strings.Contains(got, "reader.cjs") {
		t.Errorf("the build prints:\n%s", got)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); got != "/" {
		t.Fatalf("SSR bundle gives %q", got)
	}

	writeTree(t, root, map[string]string{
		"app/page/reader.cjs": "module.exports = function (name) {\n  if (name) return require(name).sep\n  return '/'\n}\n",
	})
	if got := build(); !strings.Contains(got, filepath.Join("app", "page", "reader.cjs")+":2:20: require loads") {
		t.Fatalf("the build prints:\n%s\nwant the place of the require", got)
	}
}

// slowOutput takes a millisecond for each write, as a terminal or a log file under load may.
type slowOutput struct {
	mu   sync.Mutex
	text strings.Builder
}

func (w *slowOutput) Write(p []byte) (int, error) {
	time.Sleep(time.Millisecond)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.Write(p)
}

func (w *slowOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

// The SSR worker thread prints through the main thread. Closing tifa dev right after a build
// must not lose what the worker printed, though Vite's dev server ends the process when stdin
// ends.
func TestDevPrintsAllTheSSRWorkerPrinted(t *testing.T) {
	const lines = 2000
	root := devApp(t)
	writeTree(t, root, map[string]string{"vite.config.ts": "import react from '@vitejs/plugin-react'\n" +
		"import tifa from './.tifa/vite.js'\n" +
		"const print = { name: 'print', applyToEnvironment: (env) => env.name === 'ssr', generateBundle() {\n" +
		"  process.stdout.write(('OUT'.padEnd(80, '.') + '\\n').repeat(" + strconv.Itoa(lines) + ") + 'OUT END\\n')\n" +
		"  process.stderr.write(('ERR'.padEnd(80, '.') + '\\n').repeat(" + strconv.Itoa(lines) + ") + 'ERR END\\n')\n" +
		"} }\n" +
		"export default { plugins: [tifa(), react(), print] }\n"})
	output := &slowOutput{}
	d, err := NewDev(root, freePort(t), output, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	_, buildErr := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil)
	if err := d.Close(); err != nil || buildErr != nil {
		t.Fatalf("build: %v, close: %v", buildErr, err)
	}
	got := output.String()
	for _, stream := range []string{"OUT", "ERR"} {
		if n := strings.Count(got, stream+"."); n != lines || !strings.Contains(got, stream+" END\n") {
			t.Errorf("%d lines of %s and its end %v, want %d", n, stream, strings.Contains(got, stream+" END\n"), lines)
		}
	}
}

// A thread that builds the SSR bundle again and again keeps memory of every build, so tifa dev
// builds every bundle on a new worker thread (replaceSSRWorker in js/vite/driver.mjs). The
// builds go on as before, also when a plugin keeps the old thread alive, which is then stopped.
func TestDevBuildsOnANewWorkerEveryBuild(t *testing.T) {
	shortCloseTimeout(t)
	root := devApp(t)
	threads := filepath.Join(root, "threads.txt")
	writeTree(t, root, map[string]string{"vite.config.ts": "import react from '@vitejs/plugin-react'\n" +
		"import tifa from './.tifa/vite.js'\nimport fs from 'node:fs'\nimport { isMainThread, threadId } from 'node:worker_threads'\n" +
		"const thread = { name: 'thread', applyToEnvironment: (env) => env.name === 'ssr', generateBundle() {\n" +
		"  if (isMainThread) return\n" +
		"  fs.appendFileSync(" + strconv.Quote(threads) + ", threadId + '\\n')\n" +
		"  globalThis.keepAlive ??= setInterval(() => {}, 60000)\n" +
		"} }\n" +
		"export default { plugins: [tifa(), react(), thread] }\n"})
	d, err := NewDev(root, freePort(t), io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 1; i <= 4; i++ {
		if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
			t.Fatalf("build %d: %v", i, err)
		}
	}
	text, err := os.ReadFile(threads)
	if err != nil {
		t.Fatal(err)
	}
	ids := strings.Fields(string(text))
	if len(ids) != 4 {
		t.Fatalf("%d SSR builds ran on a worker, want 4: %v", len(ids), ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] == ids[i-1] {
			t.Errorf("builds %d and %d ran on the same thread %s: %v", i, i+1, ids[i], ids)
		}
	}
}

// A plugin can end the SSR worker thread with an error nothing catches. That build fails, and once
// the plugin is fixed the next build runs on a new thread instead of failing with the same error.
func TestDevBuildsOnANewWorkerAfterTheThreadDied(t *testing.T) {
	shortCloseTimeout(t)
	root := devApp(t)
	broken := filepath.Join(root, "broken")
	writeTree(t, root, map[string]string{"broken": "", "vite.config.ts": "import react from '@vitejs/plugin-react'\n" +
		"import tifa from './.tifa/vite.js'\nimport fs from 'node:fs'\nimport { isMainThread } from 'node:worker_threads'\n" +
		"const crash = { name: 'crash', applyToEnvironment: (env) => env.name === 'ssr', buildStart() {\n" +
		"  if (isMainThread || !fs.existsSync(" + strconv.Quote(broken) + ")) return\n" +
		"  setImmediate(() => { throw new Error('the plugin broke') })\n" +
		"  return new Promise(() => {})\n" +
		"} }\n" +
		"export default { plugins: [tifa(), react(), crash] }\n"})
	d, err := NewDev(root, freePort(t), io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err == nil {
		t.Fatal("the build on the thread the plugin ended worked")
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("the build after the plugin was fixed: %v", err)
	}
}

// A Vite plugin can add tags to the head with transformIndexHtml. tifa build has no index.html,
// so it never carries them. tifa dev lets through only the Vite client and the React refresh
// runtime, and warns once of any other tag, naming it and saying production will not have it.
func TestDevWarnsOfHeadTagsThatProductionLacks(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{"vite.config.ts": "import react from '@vitejs/plugin-react'\n" +
		"import tifa from './.tifa/vite.js'\n" +
		"const meta = { name: 'meta', transformIndexHtml: () => [\n" +
		"  { tag: 'meta', attrs: { name: 'theme-color', content: '#fff' }, injectTo: 'head' },\n" +
		"  { tag: 'script', children: 'window.tracked = 1', injectTo: 'head' },\n" +
		"] }\n" +
		"export default { plugins: [tifa(), react(), meta] }\n"})
	output := &slowOutput{}
	d, err := NewDev(root, freePort(t), output, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	_, buildErr := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil)
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil || buildErr != nil {
		t.Fatalf("build: %v, close: %v", buildErr, err)
	}
	head := readBuild(t, root).Head
	for _, want := range []string{"/@vite/client", "@react-refresh"} {
		if !strings.Contains(head, want) {
			t.Errorf("head %s, want %s in it", head, want)
		}
	}
	for _, left := range []string{"theme-color", "window.tracked"} {
		if strings.Contains(head, left) {
			t.Errorf("head %s has %s, which tifa build does not carry", head, left)
		}
	}
	got := output.String()
	for _, want := range []string{`<meta name="theme-color"`, "window.tracked = 1"} {
		if n := strings.Count(got, want); n != 1 {
			t.Errorf("%d warnings name %s, want 1 in %q", n, want, got)
		}
	}
	if !strings.Contains(got, "tifa build") {
		t.Errorf("output %q does not say tifa build lacks the tags", got)
	}
}

// devBuild builds the dev output of root in a dev session of its own, as a start of tifa dev does.
func devBuild(t *testing.T, root string) {
	t.Helper()
	devBuildIn(t, root, testDevRunner)
}

// devBuildIn is devBuild with the module runner when runner is set, with an SSR bundle otherwise.
func devBuildIn(t *testing.T, root string, runner bool) {
	t.Helper()
	d, err := NewDev(root, freePort(t), io.Discard, nil, runner)
	if err != nil {
		t.Fatal(err)
	}
	_, buildErr := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil)
	if err := d.Close(); err != nil || buildErr != nil {
		t.Fatalf("build: %v, close: %v", buildErr, err)
	}
}

// ssr.js and its source map come from one build. A dev build without a map must not leave the
// map of an earlier build next to its bundle: the server would read places of other code.
func TestDevLeavesNoSourceMapOfAnEarlierBuild(t *testing.T) {
	root := devApp(t)
	devBuildIn(t, root, false)
	sourceMap := filepath.Join(root, ".tifa", "dist", "ssr.js.map")
	if _, err := os.Stat(sourceMap); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{
		"vite.config.ts": "import react from '@vitejs/plugin-react'\nimport tifa from './.tifa/vite.js'\n" +
			"export default { plugins: [tifa(), react()], environments: { ssr: { build: { sourcemap: false } } } }\n",
		"app/page/view.tsx": "const added = 1\n\nexport default function View({ name }: { name: string }) {\n" +
			"  return <ul>{['a', 'b'].map((x) => <li key={x}>{name + x + added}</li>)}</ul>\n}\n",
	})
	devBuildIn(t, root, false)
	if _, err := os.Stat(sourceMap); !os.IsNotExist(err) {
		t.Errorf("ssr.js.map of the earlier build: %v, want none", err)
	}
}

// import.meta.env.BASE_URL is "/" under tifa dev as it is in a build, so a library that builds
// URLs of the application from it (a search endpoint, a Markdown link) asks the application and
// not Vite's module prefix. Vite's own module URLs keep the prefix.
func TestDevBaseURLIsTheSiteRoot(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/base.ts": "export default import.meta.env.BASE_URL + 'api/search'\n",
		"app/page/view.ts": "import base from './base'\nexport default base\n",
		".tifa/client.ts":  "import view from '../app/page/view'\nconsole.log(view)\n",
		".tifa/server.ts":  "import view from '../app/page/view'\n(globalThis as any).result = view\n",
	})
	port := freePort(t)
	d, err := NewDev(root, port, io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%sapp/page/base.ts", port, DevBase))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), `"BASE_URL": "/"`) {
		t.Errorf("the dev server answers %d, want BASE_URL \"/\":\n%s", res.StatusCode, body)
	}
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); got != "/api/search" {
		t.Errorf("SSR bundle gives %q, want /api/search", got)
	}
}

// An edit of a plain stylesheet leaves the SSR bundle as it is when the bundle takes every
// stylesheet for its side effect alone. Styles then has the dev server transform the stylesheets
// the pages link, fails as the SSR build would for one that does not, and brings inputs.json up to
// date. A CSS module, or a stylesheet imported with a query, may put the text of a stylesheet into
// the bundle, so then no edit leaves it as it is.
func TestDevStylesChecksThePlainStylesheets(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/theme.css": ".theme { color: red }\n",
		"app/other.css":      ".other { color: red }\n",
		"app/page/page.css":  "@import './theme.css';\n.page { color: red }\n",
		"app/page/view.tsx":  "import './page.css'\nexport default function View() { return <p className=\"page\">p</p> }\n",
		".tifa/server.ts":    "import View from '../app/page/view'\n(globalThis as any).result = String(View)\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	dist := filepath.Join(root, ".tifa", "dist")
	if err := d.Styles(context.Background()); err == nil {
		t.Fatal("Styles before a Build worked")
	}
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	plain := d.PlainStyles()
	for rel, want := range map[string]bool{"app/page/page.css": true, "app/page/theme.css": false, "app/other.css": false, "app/card.module.css": false, "app/page/view.tsx": false, "app/page/page.scss": false} {
		if plain(rel) != want {
			t.Errorf("PlainStyles(%s) = %v, want %v", rel, !want, want)
		}
	}
	ssr, err := os.ReadFile(filepath.Join(dist, "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	// The SSR bundle imports page.css, which is an input of it, and not theme.css, whose text the
	// SSR build does not read.
	for rel, input := range map[string]bool{"app/page/page.css": true, "app/page/theme.css": false} {
		writeTree(t, root, map[string]string{rel: ".edited { color: blue }\n"})
		var want []string
		if input {
			want = []string{rel}
		}
		if changed, err := ChangedInputs(root, dist); err != nil || !slices.Equal(changed, want) {
			t.Fatalf("before Styles the changed inputs are %v %v, want %v", changed, err, want)
		}
		if err := d.Styles(context.Background()); err != nil {
			t.Fatalf("Styles after an edit of %s: %v", rel, err)
		}
		if changed, err := ChangedInputs(root, dist); err != nil || len(changed) > 0 {
			t.Fatalf("after Styles the changed inputs are %v %v", changed, err)
		}
	}
	// The SSR build of the edited stylesheets makes the same bundle.
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if again, err := os.ReadFile(filepath.Join(dist, "ssr.js")); err != nil || !bytes.Equal(again, ssr) {
		t.Fatalf("the SSR bundle changed with the stylesheets (%v)", err)
	}
	// A stylesheet that imports a file that is not there fails the check.
	rel := "app/page/page.css"
	writeTree(t, root, map[string]string{rel: "@import './missing.css';\n.page { color: red }\n"})
	if err := d.Styles(context.Background()); err == nil || !strings.Contains(err.Error(), "missing.css") {
		t.Fatalf("Styles with a missing import: %v", err)
	}
	writeTree(t, root, map[string]string{rel: "@import './theme.css';\n.page { color: green }\n"})
	if err := d.Styles(context.Background()); err != nil {
		t.Fatalf("Styles after the fix: %v", err)
	}

	for name, view := range map[string]string{
		"CSS module": "import styles from './card.module.css'\nexport default function View() { return <p className={styles.card}>p</p> }\n",
		"?inline":    "import './page.css'\nimport css from './theme.css?inline'\nexport default function View() { return <style>{css}</style> }\n",
		"?url":       "import './page.css'\nimport url from './theme.css?url'\nexport default function View() { return <link href={url} /> }\n",
	} {
		writeTree(t, root, map[string]string{"app/page/card.module.css": ".card { color: red }\n", "app/page/view.tsx": view})
		if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
			t.Fatalf("%s: Build: %v", name, err)
		}
		if d.PlainStyles()("app/page/page.css") {
			t.Errorf("%s: an edit of a plain stylesheet leaves the bundle as it is", name)
		}
	}
}

// Only the stylesheets that are modules of the SSR bundle are plain: a stylesheet a plugin reads
// into a module of the bundle is an input of it, and an edit of it needs the bundle.
func TestDevPlainStylesAreModulesOfTheBundle(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"vite.config.ts": "import fs from 'node:fs'\nimport { fileURLToPath } from 'node:url'\n" +
			"import react from '@vitejs/plugin-react'\nimport tifa from './.tifa/vite.js'\n" +
			"const tokens = {\n  name: 'tokens',\n" +
			"  resolveId(id) { return id === 'virtual:tokens' ? '\\0virtual:tokens' : null },\n" +
			"  load(id) {\n    if (id !== '\\0virtual:tokens') return null\n" +
			"    const file = fileURLToPath(new URL('./app/tokens.css', import.meta.url))\n    this.addWatchFile(file)\n" +
			"    return 'export const color = ' + JSON.stringify(/color: (\\w+)/.exec(fs.readFileSync(file, 'utf8'))[1])\n  },\n}\n" +
			"export default { plugins: [tokens, tifa(), react()] }\n",
		"app/tokens.css":    ":root { color: red }\n",
		"app/page/page.css": ".page { color: red }\n",
		"app/page/view.tsx": "import './page.css'\nimport { color } from 'virtual:tokens'\n" +
			"export default function View() { return <p className=\"page\" style={{ color }}>p</p> }\n",
		".tifa/server.ts": "import View from '../app/page/view'\n(globalThis as any).result = String(View)\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Build(context.Background(), filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !d.Reads()("app/tokens.css") {
		t.Fatal("the bundle did not read app/tokens.css")
	}
	plain := d.PlainStyles()
	if !plain("app/page/page.css") || plain("app/tokens.css") {
		t.Fatalf("PlainStyles: page.css %v, tokens.css %v, want true and false", plain("app/page/page.css"), plain("app/tokens.css"))
	}
}

// The SSR build leaves the text of a plain stylesheet out, so under tifa dev the dev server compiles
// the stylesheets the pages link while it runs, and a build fails on one that does not compile, as
// the SSR build failed before.
func TestDevBuildFailsOnABrokenStylesheet(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"app/page/page.css": "@import './missing.css';\n.page { color: red }\n",
		"app/page/view.tsx": "import './page.css'\nexport default function View() { return <p className=\"page\">p</p> }\n",
		".tifa/server.ts":   "import View from '../app/page/view'\n(globalThis as any).result = String(View)\n",
	})
	d, err := NewDev(root, freePort(t), io.Discard, nil, testDevRunner)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	public := filepath.Join(root, "public")
	for i := range 2 {
		if _, err := d.Build(context.Background(), public, nil, true, nil); err == nil || !strings.Contains(err.Error(), "missing.css") {
			t.Fatalf("build %d with a broken stylesheet: %v", i, err)
		}
	}
	writeTree(t, root, map[string]string{"app/page/page.css": ".page { color: red }\n"})
	if _, err := d.Build(context.Background(), public, nil, true, nil); err != nil {
		t.Fatalf("Build after the fix: %v", err)
	}
	writeTree(t, root, map[string]string{"app/page/page.css": "@import './gone.css';\n"})
	if _, err := d.Build(context.Background(), public, nil, true, nil); err == nil || !strings.Contains(err.Error(), "gone.css") {
		t.Fatalf("build with a stylesheet broken since the last: %v", err)
	}
}

// Where the SSR bundle holds the text of a stylesheet, an edit of one must not take the styles
// step, which leaves the bundle as it is: PlainStyles says no for the stylesheet and for what it
// imports, and a new bundle holds the edit. A plain stylesheet beside them does not change that,
// as the rule looks at every stylesheet of the bundle.
func TestDevStylesheetsInTheBundleTakeTheFullPath(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		// edited is the file the test edits, to the text next, which must reach ssr.js.
		edited, next, marker string
	}{
		{
			"CSS module",
			map[string]string{
				"app/page/card.module.css": ".card { color: red }\n",
				"app/page/view.tsx":        "import styles from './card.module.css'\nexport default function View() { return <p className={styles.card + ' ' + styles.fresh}>p</p> }\n",
			},
			"app/page/card.module.css", ".card { color: red }\n.fresh { color: blue }\n", "fresh",
		},
		{
			"?inline",
			map[string]string{
				"app/page/page.css": ".page { color: red }\n",
				"app/page/view.tsx": "import css from './page.css?inline'\nexport default function View() { return <style>{css}</style> }\n",
			},
			"app/page/page.css", ".page { color: blue }\n.edited { margin: 0 }\n", "edited",
		},
		{
			"?raw",
			map[string]string{
				"app/page/page.css": ".page { color: red }\n",
				"app/page/view.tsx": "import css from './page.css?raw'\nexport default function View() { return <style>{css}</style> }\n",
			},
			"app/page/page.css", ".page { color: blue }\n.edited { margin: 0 }\n", "edited",
		},
		{
			"file imported by a ?inline stylesheet",
			map[string]string{
				"app/page/theme.css": ".theme { color: red }\n",
				"app/page/page.css":  "@import './theme.css';\n.page { margin: 0 }\n",
				"app/page/view.tsx":  "import css from './page.css?inline'\nexport default function View() { return <style>{css}</style> }\n",
			},
			"app/page/theme.css", ".theme { color: red }\n.edited { margin: 0 }\n", "edited",
		},
		{
			"plain stylesheet beside a ?inline one",
			map[string]string{
				"app/page/plain.css": ".plain { color: red }\n",
				"app/page/page.css":  ".page { color: red }\n",
				"app/page/view.tsx":  "import './plain.css'\nimport css from './page.css?inline'\nexport default function View() { return <style>{css}</style> }\n",
			},
			"app/page/plain.css", ".plain { color: blue }\n", "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := devApp(t)
			tc.files[".tifa/server.ts"] = "import View from '../app/page/view'\n(globalThis as any).result = String(View)\n"
			writeTree(t, root, tc.files)
			d, err := NewDev(root, freePort(t), io.Discard, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			public := filepath.Join(root, "public")
			if _, err := d.Build(context.Background(), public, nil, true, nil); err != nil {
				t.Fatalf("Build: %v", err)
			}
			before, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
			if err != nil {
				t.Fatal(err)
			}
			if d.PlainStyles()(tc.edited) {
				t.Fatalf("PlainStyles(%s) is true: an edit would leave the bundle as it is", tc.edited)
			}
			if tc.marker == "" {
				return
			}
			writeTree(t, root, map[string]string{tc.edited: tc.next})
			if _, err := d.Build(context.Background(), public, nil, true, nil); err != nil {
				t.Fatalf("Build after the edit: %v", err)
			}
			after, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(before, after) || !bytes.Contains(after, []byte(tc.marker)) {
				t.Fatalf("the new bundle does not hold the edit of %s", tc.edited)
			}
		})
	}
}
