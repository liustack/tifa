package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/content"
	"github.com/liustack/tifa/js"
)

// fakeApp is an application root with the files tifa build generates written by hand, its Vite
// config and the npm packages of testdata.
func fakeApp(t *testing.T) string {
	t.Helper()
	modules := testModules(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"vite.config.ts":              "import tifa from './.tifa/vite.js'\nexport default { plugins: [tifa()] }\n",
		"app/page/page.tsx":           "import { page } from './route.gen'\nimport './page.css'\nexport default page\n",
		"app/page/page.css":           ".page { color: red }\n",
		".tifa/app/page/route.gen.ts": "export const page = 'page-route'\n",
		".tifa/runtime/client.ts":     "export const clientOnly = 1\n",
		".tifa/client.ts":             "import('../app/page/page').then((m) => console.log(m.default))\n",
		".tifa/server.ts": "declare const __TIFA_ASSETS__: string\n" +
			"import route from '../app/page/page'\n(globalThis as any).result = route + ' ' + __TIFA_ASSETS__\n",
		".tifa/vite/plugin.js": js.VitePlugin,
		".tifa/vite.js":        "import { tifa } from './vite/plugin.js'\nexport default () => tifa({})\n",
		"public/robots.txt":    "User-agent: *\n",
		".tifa/dist/stale.js":  "old\n",
	})
	if err := os.Symlink(modules, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return root
}

func readBuild(t *testing.T, root string) Build {
	t.Helper()
	var b Build
	readJSON(t, filepath.Join(root, ".tifa", "dist", "build.json"), &b)
	return b
}

func readJSON(t *testing.T, file string, v any) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

func buildApp(t *testing.T, root string) string {
	t.Helper()
	n := NewNode(root, io.Discard)
	defer n.Close()
	id, err := App(n, root, filepath.Join(root, "public"), nil, true, nil)
	if err != nil {
		t.Fatalf("App: %v", err)
	}
	return id
}

var headURL = regexp.MustCompile(`(?:href|src)="(/assets/[^"]+)"`)

func TestAppWritesDist(t *testing.T) {
	root := fakeApp(t)
	id := buildApp(t, root)
	dist := filepath.Join(root, ".tifa", "dist")
	b := readBuild(t, root)
	if b.ID != id || len(id) != 16 {
		t.Errorf("build.json %v, id %s", b, id)
	}
	urls := headURL.FindAllStringSubmatch(b.Head, -1)
	if !strings.Contains(b.Head, `<link rel="stylesheet" href="/assets/`) ||
		!strings.Contains(b.Head, `<script type="module" src="/assets/app-`) || len(urls) < 2 {
		t.Errorf("head %s", b.Head)
	}
	for _, m := range urls {
		if _, err := os.Stat(filepath.Join(dist, filepath.FromSlash(m[1]))); err != nil {
			t.Errorf("%s: %v", m[1], err)
		}
	}
	for _, gone := range []string{"stale.js", ".vite"} {
		if _, err := os.Stat(filepath.Join(dist, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is left in dist: %v", gone, err)
		}
	}
	// The server reads the source map of the SSR bundle to give the places of render errors in
	// the sources, relative to the application root. It needs no copy of the sources.
	var sourceMap struct {
		Sources        []string
		SourcesContent []string
	}
	readJSON(t, filepath.Join(dist, "ssr.js.map"), &sourceMap)
	if !slices.Contains(sourceMap.Sources, "app/page/page.tsx") || sourceMap.SourcesContent != nil {
		t.Errorf("ssr.js.map has the sources %q and their content %v", sourceMap.Sources, sourceMap.SourcesContent != nil)
	}
	if _, err := os.Stat(filepath.Join(dist, "public", "robots.txt")); err != nil {
		t.Error(err)
	}
	ssr, err := os.ReadFile(filepath.Join(dist, "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(ssr)); got != "page-route "+b.Head {
		t.Errorf("SSR bundle gives %q, want the route and the head %q", got, b.Head)
	}
	if again := buildApp(t, root); again != id {
		t.Errorf("the same input gives build %s, then %s", id, again)
	}
}

func TestAppWithoutPagesOrPublic(t *testing.T) {
	root := t.TempDir()
	// An application without pages starts no Node: a missing node_modules is no error.
	n := NewNode(root, io.Discard)
	defer n.Close()
	id, err := App(n, root, filepath.Join(root, "public"), nil, false, nil)
	if err != nil {
		t.Fatalf("App: %v", err)
	}
	if b := readBuild(t, root); b.ID != id || b.Head != "" {
		t.Errorf("build.json %v", b)
	}
	if _, err := os.Stat(filepath.Join(root, ".tifa", "dist", "ssr.js")); !os.IsNotExist(err) {
		t.Errorf("ssr.js without pages: %v", err)
	}
}

// The entries of the content collections go into dist/content.json, and they are part of the
// build: other entries give another build ID. An app without pages runs no Vite, so it cannot
// convert entries.
func TestAppWritesTheContentFile(t *testing.T) {
	root := t.TempDir()
	n := NewNode(root, io.Discard)
	defer n.Close()
	build := func(c *Content) string {
		id, err := App(n, root, filepath.Join(root, "public"), nil, false, c)
		if err != nil {
			t.Fatalf("App: %v", err)
		}
		return id
	}
	without := build(nil)
	if _, err := os.Stat(filepath.Join(root, ".tifa", "dist", "content.json")); !os.IsNotExist(err) {
		t.Errorf("an app without collections has content.json: %v", err)
	}
	with := build(&Content{File: content.File{"blog": nil}})
	if got, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "content.json")); err != nil || string(got) != `{"blog":[]}` {
		t.Errorf("content.json = %q, %v", got, err)
	}
	if with == without {
		t.Error("content.json leaves the build ID as it was")
	}
	// Entries need Vite even without pages, and the message says what to add.
	entries := &Content{
		File:     content.File{"blog": {{ID: "a", File: "content/blog/a.html"}}},
		Markdown: []content.Markdown{{Collection: "blog", ID: "a", Out: "content/blog/a.html"}},
	}
	_, err := App(n, root, filepath.Join(root, "public"), nil, false, entries)
	want := "the app has content collections, and tifa turns their Markdown into HTML with Vite: add package.json and vite.config.ts, which uses the tifa plugin:\n\n" +
		"\timport tifa from './.tifa/vite.js'\n\texport default { plugins: [tifa()] }\n\n" +
		"and install the packages:\n\n\tpnpm add -D vite unified@11 remark-parse@11 remark-gfm@4 remark-rehype@11 rehype-raw@7 rehype-stringify@10"
	if err == nil || err.Error() != want {
		t.Errorf("entries without package.json:\n%v\nwant\n%s", err, want)
	}
	writeTree(t, root, map[string]string{"package.json": "{}"})
	if _, err := App(n, root, filepath.Join(root, "public"), nil, false, entries); err == nil || !strings.Contains(err.Error(), "add vite.config.ts, which uses") {
		t.Errorf("entries without vite.config.ts: %v", err)
	}
}

// The packages the Go message names are those the plugin loads.
func TestContentPackagesAreThoseOfThePlugin(t *testing.T) {
	testModules(t)
	plugin := filepath.Join(t.TempDir(), "plugin.mjs")
	if err := os.WriteFile(plugin, []byte(js.VitePlugin), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "const { markdownPackages } = await import(process.argv[1])\n" +
		"process.stdout.write(['vite', ...markdownPackages.map(([name, major]) => name + '@' + major)].join(' '))\n"
	out, err := exec.Command("node", "--input-type=module", "-e", script, plugin).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := string(out); want != markdownPackages {
		t.Errorf("markdownPackages = %q, the plugin has %q", markdownPackages, want)
	}
}

// Two different file trees never share an ID, even when one file holds what the separators of
// the other would look like.
func TestDistIDTellsFileTreesApart(t *testing.T) {
	write := func(files map[string]string) string {
		dir := t.TempDir()
		writeTree(t, dir, files)
		id, err := distID(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one := write(map[string]string{"public/a": "first\x00public/b\x00second"})
	two := write(map[string]string{"public/a": "first", "public/b": "second"})
	if one == two {
		t.Errorf("both trees get ID %s", one)
	}
	if skipped := write(map[string]string{"public/a": "first", "ssr.js": "x"}); skipped == write(map[string]string{"public/a": "first"}) {
		t.Error("ssr.js counts")
	}
}

// build.target of vite.config.ts lowers the browser bundle, and without one it has Vite's default
// target, which keeps ||=. The SSR bundle keeps the syntax QuickJS runs either way.
func TestAppTakesTheTargetOfTheViteConfig(t *testing.T) {
	assignment := regexp.MustCompile(`\|\|=`)
	build := func(target string) (string, string) {
		root := fakeApp(t)
		files := map[string]string{
			"app/page/page.tsx": "import { page } from './route.gen'\nlet n = (globalThis as any).n\nn ||= page\nexport default n\n",
		}
		if target != "" {
			files["vite.config.ts"] = "import tifa from './.tifa/vite.js'\nexport default { plugins: [tifa()], build: { target: " + target + " } }\n"
		}
		writeTree(t, root, files)
		buildApp(t, root)
		var browser strings.Builder
		matches, err := filepath.Glob(filepath.Join(root, ".tifa", "dist", "assets", "*.js"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("no browser files: %v", err)
		}
		for _, m := range matches {
			data, err := os.ReadFile(m)
			if err != nil {
				t.Fatal(err)
			}
			browser.Write(data)
		}
		ssr, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
		if err != nil {
			t.Fatal(err)
		}
		return browser.String(), string(ssr)
	}
	if browser, ssr := build(""); !assignment.MatchString(browser) || !assignment.MatchString(ssr) {
		t.Errorf("Vite's default: browser keeps ||= %t, SSR keeps ||= %t", assignment.MatchString(browser), assignment.MatchString(ssr))
	}
	old, ssr := build(`"es2020"`)
	if assignment.MatchString(old) || !assignment.MatchString(ssr) {
		t.Errorf("es2020: browser keeps ||= %t, SSR keeps ||= %t", assignment.MatchString(old), assignment.MatchString(ssr))
	}
	if engines, _ := build(`["es2019", "chrome90", "safari14"]`); assignment.MatchString(engines) {
		t.Error("es2019 with browsers: browser keeps ||=")
	}
}

// Fonts and images a stylesheet references with url() go into the browser assets with a content
// hash, or into the stylesheet when they are small, whatever the case of their extension, and a
// URL may encode the file name.
func TestAppCopiesFilesThatStylesheetsReference(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"app/page/page.css": ".page { background: url(\"./img/bg.png\") }\n" +
			".icon { background: url(\"./img/icon.SVG\") }\n" +
			".space { background: url(\"./img/with%20space.svg\") }\n" +
			"@font-face { font-family: Brand; src: url(\"./brand.woff2?v=2\") format(\"woff2\") }\n" +
			".logo { background: url(\"/logo.svg\") }\n",
		"public/logo.svg":              "<svg xmlns=\"http://www.w3.org/2000/svg\"/>",
		"app/page/img/bg.png":          strings.Repeat("png bytes ", 500),
		"app/page/img/icon.SVG":        "<svg xmlns=\"http://www.w3.org/2000/svg\"><rect width=\"1\" height=\"1\"/></svg>",
		"app/page/img/with space.svg":  "<svg xmlns=\"http://www.w3.org/2000/svg\"><circle r=\"1\"/></svg>",
		"app/page/brand.woff2":         strings.Repeat("font bytes ", 500),
		"app/page/img/unused-file.png": "never referenced",
	})
	buildApp(t, root)
	style := regexp.MustCompile(`href="(/assets/[^"]+\.css)"`).FindStringSubmatch(readBuild(t, root).Head)
	if style == nil {
		t.Fatal("no stylesheet in the head")
	}
	css, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", filepath.FromSlash(style[1])))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bg", "brand"} {
		m := regexp.MustCompile(`url\("?/assets/(` + name + `-[\w-]+\.\w+)(\?v=2)?"?\)`).FindStringSubmatch(string(css))
		if m == nil {
			t.Errorf("style has no hashed URL for %s:\n%s", name, css)
			continue
		}
		if _, err := os.Stat(filepath.Join(root, ".tifa", "dist", "assets", m[1])); err != nil {
			t.Error(err)
		}
	}
	// A URL from the site root stays, for a file of the public folder.
	if !regexp.MustCompile(`url\("?/logo\.svg"?\)`).Match(css) {
		t.Errorf("style lost the URL of the public file:\n%s", css)
	}
	// Small SVG files are inlined as data URLs, which also proves Vite read them.
	if n := strings.Count(string(css), "data:image/svg+xml"); n != 2 {
		t.Errorf("want the two SVG files inlined, found %d:\n%s", n, css)
	}
}

// The SSR build needs no CSS, and Vite makes a plain stylesheet an empty module there, so neither
// Vite's CSS step nor a plugin gets its text: a plugin of the config that fails on it sees none in
// the SSR build, while the browser build compiles it. A stylesheet imported with ?inline still
// reaches the SSR bundle with its text, and a CSS module with its class names.
func TestSSRBuildLeavesPlainStylesheetsUnread(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"vite.config.ts": "import tifa from './.tifa/vite.js'\n" +
			"const seen = { name: 'seen', transform(code, id) { if (this.environment.name === 'ssr' && /page\\.css$/.test(id) && code !== '') throw new Error('the SSR build read ' + id) } }\n" +
			"export default { plugins: [tifa(), seen] }\n",
		"app/page/page.tsx": "import { page } from './route.gen'\nimport './page.css'\nimport inline from './inline.css?inline'\nimport card from './card.module.css'\n" +
			"export default page + ' ' + inline.replace(/\\s/g, '') + ' ' + Object.keys(card).join()\n",
		"app/page/inline.css":      ".inline { color: blue }\n",
		"app/page/card.module.css": ".card { color: green }\n",
	})
	buildApp(t, root)
	code, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(code)); !strings.HasPrefix(got, "page-route .inline{color:#00f} card ") && !strings.HasPrefix(got, "page-route .inline{color:blue} card ") {
		t.Errorf("the SSR bundle renders %q", got)
	}
	style := regexp.MustCompile(`href="(/assets/[^"]+\.css)"`).FindStringSubmatch(readBuild(t, root).Head)
	if style == nil {
		t.Fatal("no stylesheet in the head")
	}
	if css, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", filepath.FromSlash(style[1]))); err != nil || !strings.Contains(string(css), ".page") {
		t.Errorf("the stylesheet of the browser lacks .page: %s %v", css, err)
	}
}

func TestAppReportsAConfigWithoutTheTifaPlugin(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{"vite.config.ts": "export default {}\n"})
	n := NewNode(root, io.Discard)
	defer n.Close()
	_, err := App(n, root, filepath.Join(root, "public"), nil, true, nil)
	if err == nil || !strings.Contains(err.Error(), "does not use the tifa plugin") {
		t.Fatalf("err = %v, want the missing plugin", err)
	}
}

func TestAppReportsAMissingConfig(t *testing.T) {
	root := fakeApp(t)
	if err := os.Remove(filepath.Join(root, "vite.config.ts")); err != nil {
		t.Fatal(err)
	}
	n := NewNode(root, io.Discard)
	defer n.Close()
	_, err := App(n, root, filepath.Join(root, "public"), nil, true, nil)
	if err == nil || !strings.Contains(err.Error(), "no vite.config.ts, create it") {
		t.Fatalf("err = %v, want the missing config", err)
	}
}

func TestHeadTagsFollowStaticImports(t *testing.T) {
	head, err := headTags(map[string]manifestEntry{
		".tifa/client.ts": {File: "assets/app-1.js", IsEntry: true, Imports: []string{"_a.js", "_b.js"}, CSS: []string{"assets/entry.css"}},
		"_a.js":           {File: "assets/chunk-a.js", Imports: []string{"_b.js"}},
		"_b.js":           {File: "assets/chunk-b.js", Imports: []string{"_a.js"}},
		"app/x/page.tsx":  {File: "assets/chunk-x.js", Imports: []string{"_a.js"}},
		"style.css":       {File: "assets/style-1.css"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `<link rel="stylesheet" href="/assets/entry.css"><link rel="stylesheet" href="/assets/style-1.css">` +
		`<link rel="modulepreload" href="/assets/chunk-a.js"><link rel="modulepreload" href="/assets/chunk-b.js">` +
		`<script type="module" src="/assets/app-1.js"></script>`
	if head != want {
		t.Errorf("head\n%s\nwant\n%s", head, want)
	}
	if _, err := headTags(map[string]manifestEntry{"other.ts": {File: "x.js", IsEntry: true}}); err == nil {
		t.Error("a manifest without the tifa entry gives no error")
	}
}

// Each Layout and route module that is a chunk of its own preloads that chunk and the chunks it
// imports statically, in the order headTags writes them, without what the head loads already.
// The root Layout is part of the entry, and modules that are no Layout or route get nothing. A
// layout_.tsx is a Layout like layout.tsx.
func TestRoutePreloadsLeaveOutTheHead(t *testing.T) {
	preload := routePreloads(map[string]manifestEntry{
		".tifa/client.ts":         {File: "assets/app-1.js", IsEntry: true, Imports: []string{"_a.js", "app/layout.tsx"}},
		"app/layout.tsx":          {File: "assets/chunk-root.js", Imports: []string{"_a.js"}},
		"_a.js":                   {File: "assets/chunk-a.js"},
		"_b.js":                   {File: "assets/chunk-b.js", Imports: []string{"_a.js", "_c.js"}},
		"_c.js":                   {File: "assets/chunk-c.js", Imports: []string{".tifa/client.ts"}},
		"_d.js":                   {File: "assets/chunk-d.js"},
		"app/x/page.tsx":          {File: "assets/chunk-x.js", Imports: []string{"_a.js", ".tifa/client.ts", "_b.js", "_d.js"}, DynamicImports: []string{"app/x/chart.client.tsx"}},
		"app/x/chart.client.tsx":  {File: "assets/chunk-chart.js", Imports: []string{"_d.js"}},
		"app/x/y+/layout.tsx":     {File: "assets/chunk-y.js", Imports: []string{"_c.js"}},
		"app/x/y+/z/page.tsx":     {File: "assets/chunk-z.js"},
		"app/w/layout_.tsx":       {File: "assets/chunk-w.js"},
		"app/x/route.css":         {File: "assets/route.css"},
		"node_modules/a/page.tsx": {File: "assets/chunk-n.js"},
		"style.css":               {File: "assets/style-1.css"},
	})
	want := map[string][]string{
		"app/x/route":      {"/assets/chunk-x.js", "/assets/chunk-b.js", "/assets/chunk-c.js", "/assets/chunk-d.js"},
		"app/x/y+/layout":  {"/assets/chunk-y.js", "/assets/chunk-c.js"},
		"app/x/y+/z/route": {"/assets/chunk-z.js"},
		"app/w/layout":     {"/assets/chunk-w.js"},
	}
	if !reflect.DeepEqual(preload, want) {
		t.Errorf("preloads\n%v\nwant\n%v", preload, want)
	}
}

// An application that turns off the source map of the SSR bundle in its Vite config gets none.
// Its program is smaller, and render errors give places in ssr.js.
func TestAppKeepsTheSourceMapSettingOfTheConfig(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{"vite.config.ts": "import tifa from './.tifa/vite.js'\n" +
		"export default { plugins: [tifa()], environments: { ssr: { build: { sourcemap: false } } } }\n"})
	buildApp(t, root)
	dist := filepath.Join(root, ".tifa", "dist")
	if _, err := os.Stat(filepath.Join(dist, "ssr.js.map")); !os.IsNotExist(err) {
		t.Errorf("ssr.js.map: %v, want none", err)
	}
	if _, err := os.Stat(filepath.Join(dist, "ssr.js")); err != nil {
		t.Error(err)
	}
}

// build.json is embedded in the program, so the same build writes the same bytes: the keys of
// Preload and Public come sorted, not in the order of a map.
func TestBuildJSONIsTheSameEachTime(t *testing.T) {
	b := Build{ID: "b1", Head: "<script>", Preload: map[string][]string{}, Public: map[string]string{}}
	var keys []string
	for i := range 20 {
		key := "k" + strconv.Itoa(100+i)
		keys = append(keys, key)
		b.Preload["app/"+key] = []string{"/assets/" + key + ".js"}
		b.Public[key+".txt"] = key
	}
	dist := t.TempDir()
	var first []byte
	for i := range 10 {
		if err := writeBuild(dist, b); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dist, "build.json"))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = data
		} else if string(data) != string(first) {
			t.Fatalf("write %d differs:\n%s\n%s", i, data, first)
		}
	}
	for _, prefix := range []string{`"app/`, `"`} {
		at := -1
		for _, key := range keys {
			next := strings.Index(string(first), prefix+key)
			if next < at {
				t.Fatalf("%s%s comes before the key above it: %s", prefix, key, first)
			}
			at = next
		}
	}
}

// build.json names the content hash of each file of the public folder, which the server turns
// into the ETag of the file: the embedded copy has no modification time, so without it a browser
// could not revalidate the file with a 304.
func TestAppHashesPublicFiles(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"public/robots.txt":      "User-agent: *",
		"public/assets/logo.svg": "<svg/>",
		"public/copy.txt":        "User-agent: *",
	})
	n := NewNode(root, io.Discard)
	defer n.Close()
	if _, err := App(n, root, filepath.Join(root, "public"), nil, false, nil); err != nil {
		t.Fatalf("App: %v", err)
	}
	hash := func(content string) string {
		sum := sha256.Sum256([]byte(content))
		return hex.EncodeToString(sum[:16])
	}
	want := map[string]string{
		"robots.txt":      hash("User-agent: *"),
		"assets/logo.svg": hash("<svg/>"),
		"copy.txt":        hash("User-agent: *"),
	}
	if b := readBuild(t, root); !reflect.DeepEqual(b.Public, want) {
		t.Errorf("public hashes %v, want %v", b.Public, want)
	}
	// Changing a file changes its hash and the ID of the build, and leaves the others.
	writeTree(t, root, map[string]string{"public/robots.txt": "User-agent: bot"})
	if _, err := App(n, root, filepath.Join(root, "public"), nil, false, nil); err != nil {
		t.Fatal(err)
	}
	want["robots.txt"] = hash("User-agent: bot")
	if b := readBuild(t, root); !reflect.DeepEqual(b.Public, want) {
		t.Errorf("public hashes after a change %v, want %v", b.Public, want)
	}
}

func TestAppWithoutPublicFilesHasNoHashes(t *testing.T) {
	root := t.TempDir()
	n := NewNode(root, io.Discard)
	defer n.Close()
	if _, err := App(n, root, filepath.Join(root, "public"), nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if b := readBuild(t, root); len(b.Public) != 0 {
		t.Errorf("public hashes %v", b.Public)
	}
}

// Vite reads no .env: the values of .env are for the program when it starts, and a page gets
// what it needs from its Load.
func TestAppReadsNoDotenv(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		".env":              "VITE_SECRET=from-dotenv\n",
		".env.production":   "VITE_SECRET=from-dotenv\n",
		"app/page/page.tsx": "import { page } from './route.gen'\nimport './page.css'\nexport default page + ' ' + import.meta.env.VITE_SECRET\n",
	})
	buildApp(t, root)
	ssr, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ssr), "from-dotenv") {
		t.Fatal("the SSR bundle holds a value of .env")
	}
}

// An app whose package.json says "sideEffects": false still runs its app/setup.ts: the entries import
// it for its top level, and the bundler would drop such an import of a module marked pure.
func TestSetupSurvivesSideEffectsFalse(t *testing.T) {
	root := fakeApp(t)
	writeTree(t, root, map[string]string{
		"package.json": `{"name":"app","sideEffects":false}` + "\n",
		"app/setup.ts": "(globalThis as any).setupRan = 'yes-ran'\n",
		".tifa/client.ts": "import '../app/setup.ts'\n" +
			"import('../app/page/page').then((m) => console.log(m.default))\n",
		".tifa/server.ts": "declare const __TIFA_ASSETS__: string\n" +
			"import '../app/setup.ts'\n" +
			"import route from '../app/page/page'\n(globalThis as any).result = route + ' ' + __TIFA_ASSETS__\n",
	})
	buildApp(t, root)
	ssr, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ssr), "yes-ran") {
		t.Errorf("the SSR bundle lacks setup.ts: %s", ssr)
	}
	found := false
	files, _ := filepath.Glob(filepath.Join(root, ".tifa", "dist", "assets", "*.js"))
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil && strings.Contains(string(data), "yes-ran") {
			found = true
		}
	}
	if !found {
		t.Errorf("the browser bundle lacks setup.ts")
	}
}
