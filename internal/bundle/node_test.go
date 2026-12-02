package bundle

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/foreign"
	"github.com/liustack/tifa/js"
)

func TestNodeReadsExports(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"route.tsx": `import x from './y'
export default function Page() { return <p>Don't {x}</p> }
export const head = () => ({})
export function ErrorBoundary() {}
export type T = number
export interface I {}
export declare const declared: number
const NotFound = 1, z = 2
export { NotFound, z as Zed }
export * from './other'
export * as ns from './ns'
export const { a, b: [c] } = { a: 1, b: [2] }
`,
		"layout.ts": "export const htmlAttributes = { lang: 'en' }\n",
	}
	writeTree(t, root, files)
	n := NewNode(root, io.Discard)
	defer n.Close()
	route, layout := filepath.Join(root, "route.tsx"), filepath.Join(root, "layout.ts")
	got, err := n.Exports([]string{route, layout})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ErrorBoundary", "NotFound", "Zed", "a", "c", "default", "head", "ns"}; !slices.Equal(got[route], want) {
		t.Errorf("route.tsx exports %q, want %q", got[route], want)
	}
	if want := []string{"htmlAttributes"}; !slices.Equal(got[layout], want) {
		t.Errorf("layout.ts exports %q, want %q", got[layout], want)
	}
}

func TestNodeReportsSyntaxErrors(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{"route.tsx": "export default function () { return <div> }\n"})
	n := NewNode(root, io.Discard)
	defer n.Close()
	_, err := n.Exports([]string{filepath.Join(root, "route.tsx")})
	if err == nil || !strings.Contains(err.Error(), "route.tsx:1:") {
		t.Fatalf("err = %v, want the place of the syntax error", err)
	}
	// The driver keeps running after a failed request.
	writeTree(t, root, map[string]string{"ok.ts": "export const ok = 1\n"})
	if got, err := n.Exports([]string{filepath.Join(root, "ok.ts")}); err != nil || len(got) != 1 {
		t.Fatalf("after an error: %v, %v", got, err)
	}
}

func TestNodeTellsHowToInstallVite(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	n := NewNode(t.TempDir(), io.Discard)
	defer n.Close()
	_, err := n.Exports(nil)
	if err == nil || !strings.Contains(err.Error(), "pnpm add -D vite @vitejs/plugin-react") {
		t.Fatalf("err = %v, want the install command", err)
	}
	// The error stays, without starting Node again.
	if _, again := n.Exports(nil); again == nil || again.Error() != err.Error() {
		t.Fatalf("second call: %v", again)
	}
}

func TestNodeNeedsNode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	n := NewNode(t.TempDir(), io.Discard)
	defer n.Close()
	_, err := n.Exports(nil)
	if err == nil || !strings.Contains(err.Error(), "node is not on PATH") {
		t.Fatalf("err = %v, want node missing", err)
	}
}

func symlinkModules(t *testing.T, root string) error {
	t.Helper()
	return os.Symlink(testModules(t), filepath.Join(root, "node_modules"))
}

func TestNodeFindsTheLangKeysOfHTMLAttributes(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{
		// The exported object, with a type assertion around it and a quoted key.
		"layout.tsx": "export const documentHead = {\n  meta: [],\n  htmlAttributes: {\n    dir: 'ltr',\n    'lang': 'en',\n  },\n} as const\nexport default function L() { return null }\n",
		// A head that returns htmlAttributes, in an arrow function and in a function.
		"page.tsx": "export const head = ({ loaderData }) => ({\n  meta: [],\n  htmlAttributes: { Lang: loaderData.lang },\n})\n" +
			"export function other() { return { htmlAttributes: { dir: 'rtl' } } }\nexport default function P() { return null }\n",
		// The old place of the attributes is no longer read: the build refuses it elsewhere.
		"old.tsx": "export const htmlAttributes = { lang: 'en' }\nexport default function O() { return null }\n",
		// Nothing a static read can see: a name, a spread, a computed key, a local of the same name.
		"clean.tsx": "const shared = { lang: 'en' }\nexport const documentHead = { htmlAttributes: shared, meta: [{ htmlAttributes: { lang: 'deep' } }] }\nexport const head = () => ({ htmlAttributes: { ...shared, ['lang']: 'x' } })\n" +
			"function f() { const htmlAttributes = { lang: 'x' }; return htmlAttributes }\nexport default function C() { return null }\n" +
			// An object that only has a property of that name, outside the export and outside head.
			"const example = { htmlAttributes: { lang: 'fr' } }\nexport function other() { return { htmlAttributes: { lang: 'x' } } }\n",
	})
	n := NewNode(root, io.Discard)
	defer n.Close()
	layout, page, clean, old := filepath.Join(root, "layout.tsx"), filepath.Join(root, "page.tsx"), filepath.Join(root, "clean.tsx"), filepath.Join(root, "old.tsx")
	got, err := n.LangKeys([]string{layout, page, clean, old})
	if err != nil {
		t.Fatal(err)
	}
	if want := []LangKey{{Line: 5, Column: 5}}; !slices.Equal(got[layout], want) {
		t.Errorf("layout.tsx: %v, want %v", got[layout], want)
	}
	if want := []LangKey{{Line: 3, Column: 21}}; !slices.Equal(got[page], want) {
		t.Errorf("page.tsx: %v, want %v", got[page], want)
	}
	if len(got[clean]) != 0 || len(got[old]) != 0 {
		t.Errorf("clean.tsx: %v, old.tsx: %v, want none", got[clean], got[old])
	}
}

// The driver reaches node as a file. As an argument of node -e it is refused once it is longer
// than the system takes: 32,767 characters on Windows, 128 KiB for one argument on Linux.
func TestNodeTakesTheDriverAsAFile(t *testing.T) {
	root := t.TempDir()
	n := NewNode(root, io.Discard)
	cmd, remove, err := n.driverCommand("node")
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	var script string
	for _, a := range cmd.Args[1:] {
		if len(a) > 1000 {
			t.Fatalf("an argument of node is %d bytes long, the driver must not go there", len(a))
		}
		if strings.HasSuffix(a, ".mjs") {
			script = a
		}
	}
	got, err := os.ReadFile(script)
	if err != nil || string(got) != js.ViteDriver {
		t.Fatalf("the script %q does not hold the driver: %v", script, err)
	}
	remove()
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Errorf("the script is still there after remove: %v", err)
	}
}

// Node runs in the root, so the path of the driver it gets must lead there from the root too, also
// for a root given relative to the working directory, as go generate ./js gives js/host.
func TestNodeFindsTheDriverFromARelativeRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("app", 0o755); err != nil {
		t.Fatal(err)
	}
	n := NewNode("app", io.Discard)
	cmd, remove, err := n.driverCommand("node")
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	script := cmd.Args[1]
	if !filepath.IsAbs(script) {
		script = filepath.Join("app", script)
	}
	if _, err := os.Stat(script); err != nil {
		t.Errorf("node, run in the root, does not find the driver %q: %v", cmd.Args[1], err)
	}
}

// The file of the driver is gone once the driver runs, so .tifa/ holds nothing of it.
func TestNodeLeavesNoDriverFile(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{"route.tsx": "export default function Page() { return <p/> }\n"})
	n := NewNode(root, io.Discard)
	defer n.Close()
	if _, err := n.Exports([]string{filepath.Join(root, "route.tsx")}); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".tifa", "driver-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Vite 8 needs Node 20.19, 22.12 or later. On an older Node the driver says so, with the version
// it found, instead of leaving the user with an error from inside Vite.
func TestNodeTooOldForVite(t *testing.T) {
	root := t.TempDir()
	for _, version := range []string{"18.20.4", "20.18.3", "21.7.3", "22.11.0"} {
		// A module that Node loads first lets the driver see another version of itself.
		fake := filepath.Join(t.TempDir(), "version.cjs")
		writeTree(t, filepath.Dir(fake), map[string]string{
			"version.cjs": "Object.defineProperty(process.versions, 'node', { value: '" + version + "' })\n",
		})
		t.Setenv("NODE_OPTIONS", "--require "+fake)
		n := NewNode(root, io.Discard)
		_, err := n.Exports([]string{filepath.Join(root, "route.tsx")})
		n.Close()
		want := "tifa needs Node 20.19, 22.12 or later to run Vite, found Node " + version
		if err == nil || err.Error() != want {
			t.Errorf("Node %s: %v, want %q", version, err, want)
		}
	}
}

func TestNodeReadsWhatCodeOfOtherFrameworksLeavesBehind(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{
		"page.tsx": "'use client'\nimport Link from 'next/link'\nimport type { Metadata } from 'next'\nimport { createFileRoute } from '@tanstack/react-router'\n" +
			"export const metadata = { title: 'x' }\nexport async function getServerSideProps() { return {} }\nexport const revalidate = 60\nexport const action = 'save'\n" +
			"export { Link as dynamic }\nexport type T = number\n" +
			"export const Route = createFileRoute('/a')({})\nexport default function P() { 'use server'; return import('remix-x') }\n",
	})
	n := NewNode(root, io.Discard)
	defer n.Close()
	page := filepath.Join(root, "page.tsx")
	got, err := n.Foreign([]string{page, filepath.Join(root, "missing-is-an-error.tsx")})
	if err == nil {
		t.Fatalf("got %v, want an error for the file that does not exist", got)
	}
	got, err = n.Foreign([]string{page})
	if err != nil {
		t.Fatal(err)
	}
	f := got[page]
	var specs []string
	for _, i := range f.Imports {
		specs = append(specs, fmt.Sprintf("%s@%d", i.Spec, i.Line))
	}
	if want := []string{"next/link@2", "next@3", "@tanstack/react-router@4", "remix-x@12"}; !slices.Equal(specs, want) {
		t.Errorf("imports %q, want %q", specs, want)
	}
	if len(f.Directives) != 2 || f.Directives[0].Value != "use client" || f.Directives[0].Line != 1 || f.Directives[1].Value != "use server" || f.Directives[1].Line != 12 {
		t.Errorf("directives %+v", f.Directives)
	}
	var exports []string
	for _, e := range f.Exports {
		exports = append(exports, fmt.Sprintf("%s:%s:%s@%d", e.Name, e.Kind, e.Value, e.Line))
	}
	want := []string{"metadata:object:@5", "getServerSideProps:function:@6", "revalidate:number:60@7", "action:string:save@8", "dynamic:other:@9", "Route:other:@11"}
	if !slices.Equal(exports, want) {
		t.Errorf("exports %q, want %q", exports, want)
	}
	if len(f.Calls) != 1 || f.Calls[0].Name != "createFileRoute" || f.Calls[0].From != "@tanstack/react-router" || f.Calls[0].Line != 11 {
		t.Errorf("calls %+v", f.Calls)
	}
}

// A title or a meta written as JSX in a component is a fact of the file. A title inside an svg is
// the tooltip of a graphic, a meta with itemProp is microdata, and a component that is called
// Title is neither.
func TestNodeReadsTheTitleAndMetaTagsOfComponents(t *testing.T) {
	root := t.TempDir()
	if err := symlinkModules(t, root); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{
		"seo.tsx": "export function Seo() {\n" +
			"  return (\n" +
			"    <>\n" +
			"      <title>Foo</title>\n" +
			"      <meta name=\"description\" content=\"x\" />\n" +
			"      <svg><title>Chart</title><g><title>Bar</title></g></svg>\n" +
			"      <meta itemProp=\"price\" content=\"1\" />\n" +
			"      <Title />\n" +
			"      <svg><foreignObject><div><title>Inner</title></div></foreignObject></svg>\n" +
			"    </>\n" +
			"  )\n" +
			"}\n",
	})
	n := NewNode(root, io.Discard)
	defer n.Close()
	page := filepath.Join(root, "seo.tsx")
	got, err := n.Foreign([]string{page})
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, tag := range got[page].Tags {
		tags = append(tags, fmt.Sprintf("%s@%d:%d", tag.Name, tag.Line, tag.Column))
	}
	if want := []string{"title@4:7", "meta@5:7", "title@9:32"}; !slices.Equal(tags, want) {
		t.Errorf("tags %q, want %q", tags, want)
	}
}

// The idioms of other frameworks in TypeScript, read by the driver and judged by the table of
// internal/foreign: each is found where it stands, and an app that only looks like them reports nothing.
func TestForeignIdiomsInTypeScriptAreFoundAndLookAlikesAreNot(t *testing.T) {
	copyApp := func(name string) string {
		root := t.TempDir()
		if err := symlinkModules(t, root); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join("..", "foreign", "testdata", name)
		err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(src, p)
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			writeTree(t, root, map[string]string{rel: string(data)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return root
	}
	check := func(name string) []string {
		root := copyApp(name)
		files, err := foreign.SourceFiles(root)
		if err != nil {
			t.Fatal(err)
		}
		n := NewNode(root, io.Discard)
		defer n.Close()
		facts, err := n.Foreign(files)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range files {
			rel, _ := filepath.Rel(root, f)
			for _, found := range foreign.CheckFacts(filepath.ToSlash(rel), facts[f]) {
				kind := "error"
				if found.Warning {
					kind = "warning"
				}
				got = append(got, fmt.Sprintf("%s:%d %s %s", found.File, found.Line, kind, strings.SplitN(found.Msg, ".", 2)[0]))
			}
		}
		return got
	}
	want := []string{
		"app/layout.tsx:1 warning 'use client' is a directive of React Server Components (Next",
		"app/layout.tsx:2 error next/link is a module of Next",
		"app/layout.tsx:3 warning an exported metadata object is how Next",
		"app/orders/page.tsx:1 error @remix-run/react is a module of Remix or React Router",
		"app/orders/page.tsx:2 error react-router-dom is a module of Remix or React Router",
		"app/orders/page.tsx:4 error @tanstack/react-start is a module of TanStack Start (@tanstack/react-router is fine)",
		"app/orders/page.tsx:5 warning an exported loader is how Remix and React Router load data",
		"app/orders/page.tsx:6 warning an exported action is how Remix and React Router change data",
		"app/orders/page.tsx:7 warning an exported revalidate sets how long Next",
		"app/orders/page.tsx:8 warning an exported dynamic sets how Next",
		"app/orders/page.tsx:9 warning getServerSideProps is the data function of Next",
		"app/orders/page.tsx:10 warning createFileRoute makes a route by hand in TanStack Router (and Start)",
		"app/orders/page.tsx:11 error 'use server' marks a server action in React Server Components (Next",
		"app/setup.ts:1 error @remix-run/node is a module of Remix or React Router",
		"app/util.ts:1 error next/headers is a module of Next",
	}
	if got := check("tsidioms"); !slices.Equal(got, want) {
		t.Errorf("tsidioms:\n got %q\nwant %q", got, want)
	}
	if got := check("tsclean"); len(got) != 0 {
		t.Errorf("tsclean has findings: %q", got)
	}
}

// Rolldown gives back freed memory only on its next allocation and 4 seconds late, so Node holds
// about 1 GB after an SSR build. The Node process runs with MIMALLOC_PURGE_DELAY=0, unless the
// shell sets it.
func TestNodeEnvPurgesAllocatorMemoryAtOnce(t *testing.T) {
	get := func(env []string, key string) []string {
		var found []string
		for _, kv := range env {
			if strings.HasPrefix(kv, key+"=") {
				found = append(found, kv)
			}
		}
		return found
	}
	env := nodeEnv([]string{"PATH=/bin", "NODE_ENV=development"}, "production")
	if got := get(env, "MIMALLOC_PURGE_DELAY"); !slices.Equal(got, []string{"MIMALLOC_PURGE_DELAY=0"}) {
		t.Errorf("MIMALLOC_PURGE_DELAY = %q, want 0", got)
	}
	if got := get(env, "NODE_ENV"); !slices.Equal(got, []string{"NODE_ENV=production"}) {
		t.Errorf("NODE_ENV = %q, want production", got)
	}
	env = nodeEnv([]string{"PATH=/bin", "GOOS=linux", "GOARCH=amd64"}, "production")
	if got := get(env, "GOOS"); len(got) != 0 {
		t.Errorf("the build target reaches Node: %q", got)
	}
	if got := get(env, "GOARCH"); len(got) != 0 {
		t.Errorf("the build target reaches Node: %q", got)
	}
	env = nodeEnv([]string{"MIMALLOC_PURGE_DELAY=500"}, "development")
	if got := get(env, "MIMALLOC_PURGE_DELAY"); !slices.Equal(got, []string{"MIMALLOC_PURGE_DELAY=500"}) {
		t.Errorf("a value of the shell is kept: MIMALLOC_PURGE_DELAY = %q", got)
	}
}
