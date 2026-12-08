package codegen

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/realpath"
	"github.com/liustack/tifa/internal/symwalk"
	"github.com/liustack/tifa/js"
)

// rootID is the TanStack ID of the root route.
const rootID = "__root__"

// tsNode is a page, a Layout with pages in scope, or the framework's root. Each becomes one to
// three TanStack routes (see tanstackRoutes).
type tsNode struct {
	id      string // manifest ID, empty for the framework's root
	dir     string // the directory under the application root
	file    string // "route" for a page, "layout" for a Layout
	tsx     bool
	replace bool // a Layout in layout_.tsx
	exports []string
	// languages are the languages of the area the node is in, nil outside every area, and area is
	// the folder of that area, such as app/store.
	languages []string
	area      string
	load      *analyze.Load
	handlers  []analyze.Handler // the method handlers of a route, which get handler functions
	segs      []pathSeg         // ServeMux segments of the full path
	parent    *tsNode
	children  []*tsNode
	route     *tsRoute // the route with the component and loader, which getRouteApi names
}

// tsRoute is one route of the generated TanStack route tree.
type tsRoute struct {
	variable string
	id       string // the id option of a pathless route
	path     string // the path option, relative to the parent route
	routeID  string // the TanStack route ID
	opts     []string
	// unmatched is the Layout of the index route added below a Layout without a page at its own
	// URL, or the root Layout (the framework's root without one) of the route added for the rest
	// of a URL that no route below it starts. Go matches no route at these URLs.
	unmatched *tsNode
	// rest marks the route for the rest of the URL below the root Layout.
	rest     bool
	parent   *tsRoute
	children []*tsRoute
}

// tsxFile is the name of the component file of the node: page.tsx for a page, layout.tsx or
// layout_.tsx for a Layout.
func (n *tsNode) tsxFile() string {
	switch {
	case n.file == "layout" && n.replace:
		return "layout_.tsx"
	case n.file == "layout":
		return "layout.tsx"
	}
	return "page.tsx"
}

func (n *tsNode) exported(name string) bool { return slices.Contains(n.exports, name) }

// viteSettings is what .tifa/vite.js passes to the tifa plugin: build.i18next_cache, and query, the query parameters the server renders each page and
// Layout with (see queryTable).
type viteSettings struct {
	i18nextCache bool
	query        map[string]map[string][]string
}

// queryTable gives, by folder, the query parameters the server renders the page of page.tsx with,
// those its Load and the Loads of its Layouts read, under "page", and those a Layout of layout.tsx
// is rendered with, its own and those of the Layouts above, under "layout". The server keeps these
// only (renderURL in server/page.go). The plugin checks the query reads of the app against it.
func queryTable(m *analyze.Manifest) map[string]map[string][]string {
	byID := map[string]analyze.Layout{}
	for _, l := range m.Layouts {
		byID[l.ID] = l
	}
	read := func(names []string, load *analyze.Load) []string {
		if load != nil {
			names = append(names, load.Query...)
		}
		return names
	}
	table := map[string]map[string][]string{}
	add := func(dir, kind string, names []string) {
		if table[dir] == nil {
			table[dir] = map[string][]string{}
		}
		slices.Sort(names)
		table[dir][kind] = append([]string{}, slices.Compact(names)...)
	}
	for _, l := range m.Layouts {
		if !l.TSX {
			continue
		}
		var names []string
		for at, ok := l, true; ok; at, ok = byID[at.Parent] {
			names = read(names, at.Load)
		}
		add(l.Dir, "layout", names)
	}
	for _, r := range m.Routes {
		if !r.Page {
			continue
		}
		names := read(nil, r.Load)
		for _, id := range r.Layouts {
			names = read(names, byID[id].Load)
		}
		add(r.Dir, "page", names)
	}
	return table
}

// publicPaths lists the URL paths of the regular files under the public folder of the build,
// sorted, links followed. tifa build copies the folder to dist/public as it is, and the server answers these
// paths before it routes, so the router must not take them for pages.
func publicPaths(root, public string) ([]string, error) {
	dir := filepath.Join(root, public)
	var paths []string
	err := symwalk.Walk(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == dir {
			return filepath.SkipAll
		}
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		paths = append(paths, "/"+filepath.ToSlash(rel))
		return nil
	})
	slices.Sort(paths)
	return paths, err
}

// js returns the settings as the object literal vite.js passes. It names i18nextCache only when
// it is on, which it is by default. Without it the plugin leaves i18next without the cache.
func (s viteSettings) js() (string, error) {
	if s.i18nextCache {
		return "{ i18nextCache: true }", nil
	}
	return "{}", nil
}

// generateTS writes the route tree, a route.gen module for every directory with a page, a Layout
// or a method handler, the two entries, the tsconfig and the runtime.
// An application without pages has no TypeScript and gets none, apart from the Vite plugin when it
// has content collections, whose Markdown the plugin turns into HTML.
func generateTS(root string, m *analyze.Manifest, dev bool, exportsOf Exports, vite viteSettings, public []string) (map[string][]byte, error) {
	vite.query = queryTable(m)
	setup, err := setupOf(root)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(m.Routes, func(r analyze.Route) bool { return r.Page }) {
		if setup {
			return nil, errors.New("app/setup.ts: the app has no pages, so no JavaScript runs it")
		}
		if m.Content == nil {
			return nil, nil
		}
		files := map[string][]byte{}
		return files, viteFiles(files, vite)
	}
	_, nodes, err := buildTree(root, m, exportsOf)
	if err != nil {
		return nil, err
	}
	routes, tree, err := routesModule(nodes, public)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"routes.tsx": routes, "i18n.gen.ts": i18nModule(m.I18n, m.Routes, m.SiteURL, nodes, tree)}
	// A directory has one module for its page, its Layout and its method handlers. An API route
	// is no route of the tree: its part of the module holds only the handler functions.
	modules := map[string]*routeGen{}
	where := goPlace(root, m.Fset)
	moduleOf := func(dir string, segs []pathSeg) *routeGen {
		if modules[dir] == nil {
			modules[dir] = &routeGen{dir: dir, pkg: m.Module + "/" + dir, segs: segs, where: where, dated: datedTypes(m)}
		}
		return modules[dir]
	}
	for _, n := range nodes {
		switch {
		case n.id == "":
		case n.file == "layout":
			moduleOf(n.dir, n.segs).layout = n
		default:
			g := moduleOf(n.dir, n.segs)
			g.page, g.handlers, g.languages = n, n.handlers, n.languages
		}
	}
	for _, r := range m.Routes {
		if !r.Page && len(r.Handlers) > 0 {
			g := moduleOf(r.Dir, segments(r.Path))
			g.handlers, g.languages = r.Handlers, r.Languages
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(modules)) {
		module, err := routeModule(modules[dir])
		if err != nil {
			return nil, err
		}
		files[dir+"/route.gen.ts"] = module
	}
	session, err := sessionModule(m.Session, where)
	if err != nil {
		return nil, err
	}
	files["session.gen.ts"] = session
	// Both entries import app/setup.ts before the routes, so its top level runs once per JavaScript
	// runtime before any route module evaluates. The server entry imports the host first, which
	// sets up the globals every module may use.
	imports := ""
	if setup {
		imports = `import "../app/setup.ts"` + "\n"
	}
	files["server.ts"] = []byte(tsHeader + `import "./runtime/host"
` + imports + `import { serve } from "./runtime/server"
import { htmlAttributes, routeTree } from "./routes"

serve(routeTree, htmlAttributes)
`)
	client := tsHeader + imports + `import { hydrate } from "./runtime/browser"
import { htmlAttributes, routeTree } from "./routes"
`
	if dev {
		client += `import "./runtime/dev-client.js"` + "\n"
		files["runtime/dev-client.js"] = []byte(js.DevClient)
	}
	files["client.ts"] = []byte(client + "\nhydrate(routeTree, htmlAttributes)\n")
	files["tsconfig.json"] = []byte(tsconfig)
	if err := viteFiles(files, vite); err != nil {
		return nil, err
	}
	locales := false
	if m.I18n != nil {
		var err error
		if locales, err = namesReactI18next(root); err != nil {
			return nil, err
		}
	}
	err = fs.WalkDir(js.Runtime, "runtime", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !locales && slices.Contains(i18nRuntime, name) {
			return nil
		}
		data, err := fs.ReadFile(js.Runtime, name)
		files[name] = data
		return err
	})
	// The public entries of the app's tsconfig paths, "tifa/*": ["./.tifa/tifa/*"]. Nothing but
	// the modules an app may import goes into .tifa/tifa, so a module of the runtime added later
	// is not public until it has an entry here.
	files["tifa/client.ts"] = []byte(tsHeader + `export * from "../runtime/client"` + "\n")
	if locales {
		files["tifa/i18n.ts"] = []byte(tsHeader + `export * from "../runtime/i18n"` + "\n")
	}
	return files, err
}

// viteFiles adds the Vite plugin of tifa to files, which vite.config.ts imports from .tifa/vite.js.
func viteFiles(files map[string][]byte, vite viteSettings) error {
	files["vite/plugin.js"] = []byte(js.VitePlugin)
	settingsJS, err := vite.js()
	if err != nil {
		return err
	}
	query, err := json.Marshal(vite.query, json.Deterministic(true))
	if err != nil {
		return err
	}
	files["vite.js"] = []byte(tsHeader + `import { tifa } from "./vite/plugin.js"

// The settings of tifa.yaml the plugins use.
const settings = ` + settingsJS + `

// The query parameters the server renders the page and the Layout of each folder with.
const query = ` + string(query) + `

// The Vite plugins of tifa, for the plugins of vite.config.ts.
export default function (options = {}) {
  return tifa({ ...settings, query, markdown: options.markdown })
}
`)
	files["vite.d.ts"] = []byte(tsHeader + `import type { PluginOption } from "vite"

export interface Options {
  // How tifa turns the Markdown of content collections into HTML. Each list is written as unified
  // takes it: a plugin, or [plugin, options].
  markdown?: {
    // Run on the Markdown, after remark-gfm.
    remarkPlugins?: readonly unknown[]
    // Run on the HTML, after tifa gave the headings their ids.
    rehypePlugins?: readonly unknown[]
  }
}

// The Vite plugins of tifa, for the plugins of vite.config.ts.
export default function tifa(options?: Options): PluginOption
`)
	return nil
}

const tsHeader = "// Code generated by tifa. DO NOT EDIT.\n"

// setupOf reports whether the app has app/setup.ts. Its exports are ignored: only its top level
// runs.
func setupOf(root string) (bool, error) {
	if _, err := os.Stat(filepath.Join(root, "app", "setup.ts")); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// tsconfig makes TypeScript see each generated .tifa/app/<dir>/route.gen.ts as if it were next
// to the TSX of that directory (rootDirs). It sets no paths and no include: the
// application's own tsconfig.json, which extends this one, declares tifa/* and @/, so that
// tools that read it alone, such as the shadcn CLI, find @/ even before the first build, and no
// generated file can stand in for an application file. Its include adds .tifa, which TypeScript's
// patterns skip as a directory whose name starts with a dot. Vite resolves @/ and tifa/* by
// these paths too, for the files the include of the application's tsconfig.json matches. An
// include here would be inherited, and Vite reads it relative to the application root.
const tsconfig = `{
  "compilerOptions": {
    "target": "ES2022",
    "module": "ESNext",
    "moduleResolution": "bundler",
    "jsx": "react-jsx",
    "strict": true,
    "noEmit": true,
    "allowImportingTsExtensions": true,
    "esModuleInterop": true,
    "skipLibCheck": true,
    "lib": ["ES2022", "DOM", "DOM.Iterable"],
    "types": ["vite/client"],
    "rootDirs": ["..", "."]
  }
}
`

// ComponentFiles lists the component files the route tree of the app uses, as buildTree reads
// them: page.tsx of each page and layout.tsx or layout_.tsx of each Layout that has a page in
// scope, under root. It is empty for an app without pages.
func ComponentFiles(root string, m *analyze.Manifest) []string {
	_, nodes, err := buildTree(root, m, func(files []string) (map[string][]string, error) {
		out := make(map[string][]string, len(files))
		for _, f := range files {
			out[f] = []string{"default"}
		}
		return out, nil
	})
	if err != nil {
		return nil
	}
	var files []string
	for _, n := range nodes {
		if n.tsx {
			files = append(files, filepath.Join(root, filepath.FromSlash(n.dir), n.tsxFile()))
		}
	}
	return files
}

// buildTree places pages and the Layouts that have pages in scope under the framework's root, a
// Layout under its nearest ancestor Layout in the tree and a page under its nearest Layout. A
// Layout in layout_.tsx has no parent Layout, so it goes right under the framework's root.
func buildTree(root string, m *analyze.Manifest, exportsOf Exports) (*tsNode, []*tsNode, error) {
	pages := map[string]bool{}
	for _, r := range m.Routes {
		pages[r.ID] = r.Page
	}
	top := &tsNode{}
	nodes := []*tsNode{top}
	byID := map[string]*tsNode{}
	nearest := func(ids []string) *tsNode {
		for _, id := range slices.Backward(ids) {
			if n, ok := byID[id]; ok {
				return n
			}
		}
		return top
	}
	// m.Layouts lists a parent before its children.
	for _, l := range m.Layouts {
		if !slices.ContainsFunc(l.Routes, func(id string) bool { return pages[id] }) {
			continue
		}
		var chain []string
		for p := l.Parent; p != ""; p = parentOf(m, p) {
			chain = append([]string{p}, chain...)
		}
		n := &tsNode{id: l.ID, dir: l.Dir, file: "layout", tsx: l.TSX, replace: l.Replace, languages: l.Languages, area: l.Area, load: l.Load, parent: nearest(chain), segs: segments(l.Path)}
		byID[l.ID] = n
		nodes = append(nodes, n)
	}
	for _, r := range m.Routes {
		if r.Page {
			nodes = append(nodes, &tsNode{id: r.ID, dir: r.Dir, file: "route", tsx: true, languages: r.Languages, area: r.Area, load: r.Load, handlers: r.Handlers, parent: nearest(r.Layouts), segs: segments(r.Path)})
		}
	}
	var files []string
	for _, n := range nodes {
		if n.tsx {
			files = append(files, filepath.Join(root, filepath.FromSlash(n.dir), n.tsxFile()))
		}
	}
	names, err := exportsOf(files)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range nodes {
		if n.tsx {
			n.exports = names[filepath.Join(root, filepath.FromSlash(n.dir), n.tsxFile())]
			if !slices.Contains(n.exports, "default") {
				return nil, nil, fmt.Errorf("%s/%s: export the component as default", n.dir, n.tsxFile())
			}
		}
		if n.parent == nil {
			continue
		}
		n.parent.children = append(n.parent.children, n)
		if len(n.segs) < len(n.parent.segs) || !slices.Equal(n.segs[:len(n.parent.segs)], n.parent.segs) {
			return nil, nil, fmt.Errorf("%s: path %s does not start with its parent's %s", n.id, formatSegs(n.segs), formatSegs(n.parent.segs))
		}
	}
	return top, nodes, nil
}

// tanstackRoutes turns the nodes into TanStack routes, parents first:
//   - the framework's root is the root route. It renders the document as its shell, so a failure
//     at any level keeps the document.
//   - the root Layout, whose path is empty, is a pathless route named after its directory.
//   - any other Layout is a path route, its directory below its parent's, so the path
//     parameters are part of its match. Two siblings never share a path: each directory holds
//     one Layout, and a page in a Layout's directory is that Layout's child.
//   - a page is a route with its path relative to its Layout's, "/" when they are equal.
//
// Route IDs follow router-core: the parent's ID, a slash, and the id or path option.
func tanstackRoutes(nodes []*tsNode) ([]*tsRoute, error) {
	var routes []*tsRoute
	add := func(parent *tsRoute, id, path string) *tsRoute {
		r := &tsRoute{variable: fmt.Sprintf("r%d", len(routes)), id: id, path: path, parent: parent}
		if parent == nil {
			r.variable, r.routeID = "root", rootID
		} else {
			parentID := parent.routeID
			if parentID == rootID {
				parentID = ""
			}
			r.routeID = cleanPath(parentID + "/" + cmp.Or(id, path))
			parent.children = append(parent.children, r)
		}
		routes = append(routes, r)
		return r
	}
	paths := map[*tsNode]string{}
	for _, n := range nodes {
		if n.parent == nil {
			continue
		}
		rel := make([]string, 0, len(n.segs))
		for _, seg := range n.segs[len(n.parent.segs):] {
			s, err := routerSegment(seg)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n.id, err)
			}
			rel = append(rel, s)
		}
		paths[n] = strings.Join(rel, "/")
		if n.file == "route" {
			paths[n] = cmp.Or(paths[n], "/")
		}
	}
	for _, n := range nodes {
		if n.parent == nil {
			n.route = add(nil, "", "")
			continue
		}
		path := paths[n]
		parent := n.parent.route
		switch {
		case n.file == "route":
			n.route = add(parent, "", path)
		case path == "":
			n.route = add(parent, layoutRouteID(n.dir), "")
		default:
			n.route = add(parent, "", path)
		}
	}
	// Go answers a URL no route matches with a 404 inside the deepest Layout whose path starts
	// it, and the router shows the notFoundComponent of that Layout in its Outlet, as it shows
	// that of the deepest Layout it matches in part. Two kinds of URL need a route of their own:
	//   - a path route matches its own URL even when no child does, and would show the Layout
	//     with nothing in its Outlet. An index route below such a Layout fails with a 404 there.
	//     A page in the Layout's directory takes the URL, and so does a page for the rest of the
	//     path right below it, with an empty rest, also through a Layout of the rest of the path,
	//     which always has that page.
	//   - a URL that no route below the root Layout starts matches the root route alone, without
	//     the root Layout. A route for the rest of the URL below the root Layout fails with a 404
	//     for such a URL, and only for such a URL: its params.parse turns down any other, which
	//     the router then matches in part. Without a root Layout the framework's root holds it.
	//     A page for the rest of the path in app/ takes every URL instead.
	ownsURL := func(c *tsNode) bool { return paths[c] == "$" || c.file == "route" && paths[c] == "/" }
	host := nodes[0]
	for _, n := range nodes {
		if n.id == rootLayout {
			host = n
		}
	}
	for _, n := range nodes {
		switch {
		case n == host:
			if !slices.ContainsFunc(n.children, func(c *tsNode) bool { return paths[c] == "$" }) {
				r := add(n.route, "", "$")
				r.unmatched, r.rest = n, true
			}
		case n.file == "layout" && !slices.ContainsFunc(n.children, ownsURL):
			add(n.route, "", "/").unmatched = n
		}
	}
	seen := map[string]bool{}
	for _, r := range routes {
		if seen[r.routeID] {
			return nil, fmt.Errorf("codegen: two routes of the route tree get the TanStack ID %s, rename the page path or Layout directory that ends in it", r.routeID)
		}
		seen[r.routeID] = true
	}
	return routes, nil
}

// layoutRouteID is the id option of a Layout's pathless route: an underscore and its directory
// under app, dots for slashes, "_app" for the root Layout.
func layoutRouteID(dir string) string {
	if dir == "app" {
		return "_app"
	}
	return "_" + strings.ReplaceAll(strings.TrimPrefix(dir, "app/"), "/", ".")
}

// rootLayout is the manifest ID of the Layout in app/.
const rootLayout = "app/layout"

func parentOf(m *analyze.Manifest, id string) string {
	for _, l := range m.Layouts {
		if l.ID == id {
			return l.Parent
		}
	}
	panic("codegen: unknown Layout " + id)
}

// pathSeg is one segment of a ServeMux path: a literal, unescaped the way ServeMux does so that
// /%61 and /a are the same path, or a parameter, {name} or {name...}. A literal stays a literal
// whatever it unescapes to, /%7Bx%7D is not the parameter {x}.
type pathSeg struct {
	text  string // the unescaped literal, or the parameter as written
	param bool
}

// segments splits a ServeMux path into its segments, none for "/".
func segments(p string) []pathSeg {
	if p == "/" {
		return nil
	}
	var segs []pathSeg
	for _, s := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if strings.HasPrefix(s, "{") {
			segs = append(segs, pathSeg{text: s, param: true})
			continue
		}
		// ServeMux leaves a literal with an invalid escape as it is.
		if u, err := url.PathUnescape(s); err == nil {
			s = u
		}
		segs = append(segs, pathSeg{text: s})
	}
	return segs
}

func formatSegs(segs []pathSeg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString("/" + s.text)
	}
	return cmp.Or(b.String(), "/")
}

// routerSegment turns a ServeMux segment into TanStack syntax: {name} is $name and {name...} is
// $. A literal is written the way router-core spells the matching segment of a decoded URL: it
// leaves %25 and %5C escaped and escapes control characters and "<>` again, so these are
// written escaped and everything else as it is. The reserved characters of a URL stay escaped in
// the router's path when the request escapes them, while ServeMux unescapes them, and { } $ are
// the router's own path syntax, so a literal holding one of them is refused. The analysis
// refuses such a Path with its position first.
func routerSegment(s pathSeg) (string, error) {
	if s.param {
		if strings.HasSuffix(s.text, "...}") {
			return "$", nil
		}
		return "$" + s.text[1:len(s.text)-1], nil
	}
	var b strings.Builder
	for _, r := range s.text {
		switch {
		case strings.ContainsRune("{}$;/?:@&=+,#", r):
			return "", fmt.Errorf("path segment %q holds %q, which the browser router cannot match the way ServeMux does", s.text, r)
		case r == '%' || r == '\\' || r < 0x20 || r == 0x7f || strings.ContainsRune("\"<>`", r):
			fmt.Fprintf(&b, "%%%02X", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// paramKey is the TanStack name of a ServeMux parameter segment, empty for a literal.
func paramKey(s pathSeg) string {
	switch {
	case !s.param:
		return ""
	case strings.HasSuffix(s.text, "...}"):
		return "_splat"
	}
	return s.text[1 : len(s.text)-1]
}

func params(segs []pathSeg) []string {
	var keys []string
	for _, s := range segs {
		if k := paramKey(s); k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

// cleanPath is cleanPath of TanStack's router-core: runs of slashes become one.
func cleanPath(p string) string {
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return p
}

func jsString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // a string always marshals
	}
	return string(b)
}

func jsStrings(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = jsString(v)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// routesModule writes routes.tsx: the routes of tanstackRoutes, the tree, and the router type
// registration that gives getRouteApi its types. A TSX module is loaded lazily, in its own
// browser chunk, unless it is the root Layout's, whose documentHead the root
// route and the entries need, or exports head, which the server render then calls from the
// module itself. The browser build loads these head modules lazily too: lazyRoutes in
// js/vite/plugin.js hands routes.tsx a stand-in for each, so only the root Layout is in the
// entry script.
func routesModule(nodes []*tsNode, public []string) ([]byte, []*tsRoute, error) {
	routes, err := tanstackRoutes(nodes)
	if err != nil {
		return nil, nil, err
	}
	var imports strings.Builder
	runtime := map[string]bool{"createAppRouter": true}
	codec := false
	textMiddleware := false // a route has the searchText middleware
	lazy := false
	eager := func(n *tsNode) bool { return n.id == rootLayout || n.exported("head") }
	// export returns the expression of one export of node i's module.
	export := func(i int, n *tsNode, name string) string {
		if eager(n) {
			return fmt.Sprintf("m%d.%s", i, name)
		}
		lazy = true
		if name == "default" {
			return fmt.Sprintf("lazyRouteComponent(m%d)", i)
		}
		return fmt.Sprintf("lazyRouteComponent(m%d, %s)", i, jsString(name))
	}
	var app *tsNode
	appIndex := 0
	for i, n := range nodes {
		if n.id == rootLayout {
			app, appIndex = n, i
		}
		if n.tsx {
			module := jsString(path.Join("..", n.dir, strings.TrimSuffix(n.tsxFile(), ".tsx")))
			if eager(n) {
				fmt.Fprintf(&imports, "import * as m%d from %s\n", i, module)
			} else {
				fmt.Fprintf(&imports, "const m%d = () => import(%s)\n", i, module)
			}
		}
		if n.load != nil {
			data := "PageData"
			if n.file == "layout" {
				data = "LayoutData"
			}
			names := fmt.Sprintf("%s as D%d", data, i)
			if hasSearch(n) {
				names += fmt.Sprintf(", %s as S%d", strings.Replace(data, "Data", "Search", 1), i)
			}
			fmt.Fprintf(&imports, "import type { %s } from %s\n", names, jsString("./"+n.dir+"/route.gen"))
		}
	}

	byID := map[string]*tsNode{}
	for _, n := range nodes {
		byID[n.id] = n
	}
	index := make(map[*tsNode]int, len(nodes))
	for i, n := range nodes {
		index[n] = i
	}
	runtime["DefaultError"] = true
	heads := false
	// errorOf names the Error export of a node once, so a Layout and the routes that borrow
	// its Error share one component.
	var shared strings.Builder
	errorVars := map[*tsNode]string{}
	errorNodes := map[string]*tsNode{}
	errorOf := func(n *tsNode) string {
		v, ok := errorVars[n]
		if !ok {
			v = fmt.Sprintf("e%d", index[n])
			errorVars[n], errorNodes[v] = v, n
			fmt.Fprintf(&shared, "const %s = %s\n", v, export(index[n], n, "ErrorBoundary"))
		}
		return v
	}
	// errorComponent is the options of a route that shows the Error e. The browser build hands
	// routes.tsx a lazy stand-in for each module it imports statically, but the root Layout's
	// (lazyRoutes in js/vite/plugin.js), and TanStack wraps a route whose errorComponent can preload
	// in Suspense. The SSR bundle has the component itself, without Suspense, so such a route turns
	// Suspense off, or the browser would hydrate another tree than the server rendered. The router
	// loads the chunk of the Error before it renders the route, as it loads the route's component.
	errorComponent := func(e string) []string {
		if n := errorNodes[e]; n != nil && n.id != rootLayout && eager(n) {
			return []string{"errorComponent: " + e, "wrapInSuspense: false"}
		}
		return []string{"errorComponent: " + e}
	}
	// errorFrom names the first Error going up from n, n included, or the framework's.
	errorFrom := func(n *tsNode) string {
		for a := n; a.parent != nil; a = a.parent {
			if a.exported("ErrorBoundary") {
				return errorOf(a)
			}
		}
		return "DefaultError"
	}
	// notFoundOf names the component that shows the 404 of a URL that matches nothing below n:
	// errorFrom(n) with a TifaError of status 404, made once for each Error, n0 for the
	// framework's.
	notFoundVars := map[string]string{}
	notFoundOf := func(n *tsNode) string {
		e := errorFrom(n)
		v, ok := notFoundVars[e]
		if !ok {
			runtime["missing"] = true
			v = "n" + strings.TrimPrefix(e, "e")
			if e == "DefaultError" {
				v = "n0"
			}
			notFoundVars[e] = v
			fmt.Fprintf(&shared, "const %s = missing(%s)\n", v, e)
		}
		return v
	}
	for i, n := range nodes {
		if n.parent == nil {
			n.route.opts = append(n.route.opts,
				"errorComponent: DefaultError",
				"notFoundComponent: "+notFoundOf(n))
			// The public files, which Go answers before it routes. A navigation to one, or to a path
			// under /assets/ or /__tifa/, loads the document, see leave in router.tsx.
			runtime["leave"] = true
			n.route.opts = append(n.route.opts,
				"beforeLoad: leave(publicPaths)",
				"staticData: { publicPaths }")
			// The root Layout's documentHead is the head of every page, a URL no route matches
			// and a failed root Load included.
			if app != nil && app.exported("documentHead") {
				heads = true
				n.route.opts = append(n.route.opts, "head: routeHead(() => rootHead.head)")
			}
			continue
		}
		var opts []string
		if n.tsx {
			opts = append(opts, "component: "+export(i, n, "default"))
		}
		// routeHead passes the htmlAttributes a head returns on to the matches, see head.ts.
		if n.exported("head") {
			heads = true
			opts = append(opts, fmt.Sprintf("head: routeHead(m%d.head)", i))
		}
		// Every route names the Error component it shows in its place when it fails: a page the
		// first Error from its own up, a Layout the first from the level above, since a Layout's
		// Error shows in its Outlet, inside the Layout. The server renders the component of the
		// failed route itself while the browser catches with the boundary of that route, so both
		// find the same one. A Layout's notFoundComponent shows a URL that matches nothing below
		// it in its Outlet, with the first Error from the Layout up: the router shows the
		// notFoundComponent of the deepest Layout it matched.
		if n.file == "layout" {
			opts = append(opts, errorComponent(errorFrom(n.parent))...)
			opts = append(opts, "notFoundComponent: "+notFoundOf(n))
		} else {
			opts = append(opts, errorComponent(errorFrom(n))...)
		}
		// The router finds the Loads of a URL from the staticData of the routes it matches, and
		// whether a URL is a page from the page marker: a route with a page.tsx. A Layout, the
		// routes tifa adds for a URL below a Layout that nothing matches, and an API route are no page.
		var static []string
		if n.file == "route" && n.tsx {
			static = append(static, "page: true")
		}
		if n.load != nil {
			static = append(static, "load: "+jsString(n.id))
			// The query parameters the Load reads, which the canonical link of the page keeps.
			if len(n.load.Query) > 0 {
				static = append(static, "query: "+jsStrings(n.load.Query))
				whole, floats, bools := queryKinds(n.load)
				for _, kind := range []struct {
					key   string
					names []string
				}{{"whole", whole}, {"floats", floats}, {"bools", bools}} {
					if len(kind.names) > 0 {
						static = append(static, kind.key+": "+jsStrings(kind.names))
					}
				}
			}
		}
		staticData := "staticData: { " + strings.Join(static, ", ") + " }"
		var query []string
		// The types of the query parameters the route reads, for Link, navigate and useSearch.
		if hasSearch(n) {
			codec = true
			runtime["searchFailed"] = true
			opts = append(opts, fmt.Sprintf("validateSearch: searchCodec<S%d>(%s)", i, searchSpec(n)))
			// A route whose parameters are all single texts gets no middleware: it would change
			// nothing, and a route without one spares every Link to it the chain of middlewares.
			if needsSearchText(n) {
				textMiddleware = true
				opts = append(opts, fmt.Sprintf("search: { middlewares: [searchText<S%d>(%s)] }", i, searchSpec(n)))
			}
			opts = append(opts, "onError: searchFailed")
		}
		if n.load != nil {
			query = n.load.Query
			runtime["load"] = true
			opts = append(opts,
				fmt.Sprintf("loader: ({ context, location, preload }) => load<D%d>(context, %s, location, preload)", i, jsString(n.id)),
				staticData)
			if len(query) > 0 {
				runtime["pick"] = true
				opts = append(opts, fmt.Sprintf("loaderDeps: ({ search }) => pick(search, %s)", jsStrings(query)))
			}
		} else if len(static) > 0 {
			opts = append(opts, staticData)
		}
		// A route remounts when a path parameter of its folder changes, or of a folder above it:
		// the path names the thing the page shows, so state such as a draft or the values of a
		// form never carries over to another order, as in Next.js, which keys each segment by its
		// parameters. What reads the parameter does not matter, so a page without a Load that
		// fetches in the browser remounts too. Another value of a query parameter loads the data
		// again and keeps the component and its state, as TanStack Router does by default, so a
		// page keeps what its visitor set while a filter changes.
		var deps []string
		for _, k := range params(n.segs) {
			deps = append(deps, "params."+k)
		}
		if len(deps) > 0 {
			opts = append(opts, fmt.Sprintf("remountDeps: ({ params }) => [%s]", strings.Join(deps, ", ")))
		}
		n.route.opts = append(n.route.opts, opts...)
	}

	for _, r := range routes {
		if r.unmatched == nil {
			continue
		}
		runtime["unmatched"] = true
		if r.rest {
			runtime["outside"] = true
			r.opts = append(r.opts, fmt.Sprintf("params: { parse: outside(%s) }", routePrefixes(nodes)))
		}
		r.opts = append(r.opts, errorComponent(errorFrom(r.unmatched))...)
		r.opts = append(r.opts, "loader: unmatched")
	}

	var body strings.Builder
	fmt.Fprintf(&body, "const publicPaths: string[] = %s\n\n", jsStrings(public))
	if shared.Len() > 0 {
		body.WriteString(shared.String() + "\n")
	}
	for _, r := range routes {
		var opts []string
		if r.parent == nil {
			fmt.Fprintf(&body, "const root = createRootRouteWithContext<RouterContext>()({\n")
		} else {
			fmt.Fprintf(&body, "const %s = createRoute({\n", r.variable)
			opts = append(opts, "getParentRoute: () => "+r.parent.variable)
			if r.id != "" {
				opts = append(opts, "id: "+jsString(r.id))
			} else {
				opts = append(opts, "path: "+jsString(r.path))
			}
		}
		for _, o := range append(opts, r.opts...) {
			body.WriteString("  " + o + ",\n")
		}
		body.WriteString("})\n\n")
	}
	fmt.Fprintf(&body, "export const routeTree = %s\n", subtree(routes[0]))
	// The attributes of <html> every page starts from, below those the head functions of its
	// routes return. The server writes the document around the React root, the browser sets
	// them on a page rendered without SSR and after each navigation.
	if app != nil && app.exported("documentHead") {
		body.WriteString("export const htmlAttributes = rootHead.htmlAttributes\n")
	} else {
		body.WriteString("export const htmlAttributes = undefined\n")
	}
	body.WriteString(`
declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter<typeof routeTree>>
  }
}
`)

	var out strings.Builder
	out.WriteString(tsHeader)
	router := "createRootRouteWithContext, createRoute"
	if lazy {
		router += ", lazyRouteComponent"
	}
	fmt.Fprintf(&out, `import { %s } from "@tanstack/react-router"`+"\n", router)
	var names []string
	for _, name := range []string{"createAppRouter", "DefaultError", "leave", "load", "missing", "outside", "pick", "searchFailed", "unmatched"} {
		if runtime[name] {
			names = append(names, name)
		}
	}
	names = append(names, "type RouterContext")
	fmt.Fprintf(&out, `import { %s } from "./runtime/router"`+"\n", strings.Join(names, ", "))
	if codec {
		if textMiddleware {
			out.WriteString(`import { searchCodec, searchText } from "./runtime/searchcodec"` + "\n")
		} else {
			out.WriteString(`import { searchCodec } from "./runtime/searchcodec"` + "\n")
		}
	}
	rootHead := app != nil && app.exported("documentHead")
	if heads && rootHead {
		out.WriteString(`import { routeHead, splitDocumentHead } from "./runtime/head"` + "\n")
	} else if heads {
		out.WriteString(`import { routeHead } from "./runtime/head"` + "\n")
	}
	out.WriteString(imports.String())
	out.WriteString("\n")
	// The htmlAttributes of the root Layout's documentHead are those every page starts from, the
	// rest is the head of the root route.
	if rootHead {
		fmt.Fprintf(&out, "const rootHead = splitDocumentHead(m%d.documentHead)\n\n", appIndex)
	}
	out.WriteString(body.String())
	return []byte(out.String()), routes, nil
}

// routePrefixes writes the paths a URL may start with to be matched, in full or in part, by a route
// below the root Layout, or below a layout_.tsx outside it: the path of every Layout and page but
// the root Layout and the pages in
// the directory of their Layout, which the router matches only at the Layout's URL. A path for
// the rest of the URL counts up to that rest. A literal is its text, a parameter null.
func routePrefixes(nodes []*tsNode) string {
	seen := map[string]bool{}
	var out []string
	for _, n := range nodes {
		if n.parent == nil || n.id == rootLayout || n.file == "route" && n.route.path == "/" {
			continue
		}
		var segs []string
		for _, seg := range n.segs {
			if strings.HasSuffix(seg.text, "...}") {
				break
			}
			if seg.param {
				segs = append(segs, "null")
			} else {
				segs = append(segs, jsString(seg.text))
			}
		}
		if p := "[" + strings.Join(segs, ", ") + "]"; !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return "[" + strings.Join(out, ", ") + "]"
}

func subtree(r *tsRoute) string {
	if len(r.children) == 0 {
		return r.variable
	}
	children := make([]string, len(r.children))
	for i, c := range r.children {
		children[i] = subtree(c)
	}
	return r.variable + ".addChildren([" + strings.Join(children, ", ") + "])"
}

// goPlace returns the function that names the place of a Go type as "file:line", the file relative
// to the application root with forward slashes. It names none for a type of another module, since
// its path is the path on this machine, and none when the positions are not known.
func goPlace(root string, fset *token.FileSet) func(*types.TypeName) string {
	if fset == nil {
		return func(*types.TypeName) string { return "" }
	}
	if r, err := realpath.Resolve(root); err == nil {
		root = r
	}
	real := map[string]string{} // the real name of each file met
	return func(obj *types.TypeName) string {
		pos := fset.Position(obj.Pos())
		if !pos.IsValid() {
			return ""
		}
		file, ok := real[pos.Filename]
		if !ok {
			file = pos.Filename
			if r, err := realpath.Resolve(file); err == nil {
				file = r
			}
			real[pos.Filename] = file
		}
		rel, err := filepath.Rel(root, file)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return ""
		}
		return filepath.ToSlash(rel) + ":" + strconv.Itoa(pos.Line)
	}
}

// routeGen is what the route.gen module of one directory holds: the page and the Layout of the
// directory, as nodes of the route tree, and its method handlers.
type routeGen struct {
	dir      string
	pkg      string // the import path of the Go package of dir
	segs     []pathSeg
	page     *tsNode // nil without page.tsx
	layout   *tsNode // nil without a Layout
	handlers []analyze.Handler
	// where names the place of a Go type in the sources for its comment in the module, see
	// goPlace. It may be nil.
	where func(*types.TypeName) string
	// dated holds the schema types of the collections with Dated, see analyze.TSScope.Dated.
	dated map[string]bool
	// languages are those of the area the route is in, nil outside every area. A handler function
	// of such a route calls the URL with the prefix of the page's language.
	languages []string
}

// sourcesComment is the comment under the header of a route.gen module: the files it comes from,
// and what to run when they no longer match it.
func sourcesComment(g *routeGen) string {
	var files []string
	hasGo := len(g.handlers) > 0
	for _, n := range []*tsNode{g.layout, g.page} {
		hasGo = hasGo || n != nil && n.load != nil
	}
	if hasGo {
		files = append(files, g.dir+"/route.go")
	}
	if g.layout != nil && g.layout.tsx {
		name := "layout.tsx"
		if g.layout.replace {
			name = "layout_.tsx"
		}
		files = append(files, g.dir+"/"+name)
	}
	if g.page != nil {
		files = append(files, g.dir+"/page.tsx")
	}
	// What else changes the module (other Go files of the package, types of other packages, a
	// layout.tsx above, the locales) is not listed: the comment only says to run gen after a change.
	from := strings.Join(files, " and ")
	if hasGo {
		uses := "they use"
		if len(files) == 1 {
			uses = "it uses"
		}
		from += " and the Go types " + uses
	}
	return "// Generated from " + from + ". After a change, run `go tool tifa gen`.\n"
}

// routeModule writes the route.gen module of a directory: page and layout for the hooks of its
// page and Layout, PageData and LayoutData for the result of its Load and Layout functions,
// Params for its path parameters, and a function per method handler, named after its method,
// that sends a request to it.
func routeModule(g *routeGen) ([]byte, error) {
	// HEAD, OPTIONS and TRACE get no function: a page has no use for an answer without a body or
	// for the preflight, which the browser sends itself, and fetch refuses TRACE.
	calls := slices.DeleteFunc(slices.Clone(g.handlers), func(h analyze.Handler) bool {
		return h.Method == "HEAD" || h.Method == "OPTIONS" || h.Method == "TRACE"
	})
	// The data and the inputs and results of the handlers share the declarations of the structs.
	// exports names what the module exports for each type.
	var goTypes []types.Type
	var exports []string
	for _, n := range []*tsNode{g.layout, g.page} {
		if n != nil && n.load != nil {
			if n.load.Result == nil {
				return nil, fmt.Errorf("codegen: %s: the manifest carries no Load result type, analyze the application in this process", n.id)
			}
			goTypes = append(goTypes, n.load.Result)
			exports = append(exports, map[string]string{"layout": "LayoutData", "route": "PageData"}[n.file])
		}
	}
	for _, h := range calls {
		if (h.Input != "") != (h.InputType != nil) || (h.Output != "") != (h.OutputType != nil) {
			return nil, fmt.Errorf("codegen: %s: the manifest carries no types of %s, analyze the application in this process", g.dir, h.Method)
		}
		for i, t := range []types.Type{h.InputType, h.OutputType} {
			if t != nil {
				goTypes = append(goTypes, t)
				exports = append(exports, h.Method+[]string{"Input", "Output"}[i])
			}
		}
	}
	shapes, decls, html, err := analyze.TSShapes(goTypes, analyze.TSScope{Own: g.pkg, Exports: exports, Where: g.where, Dated: g.dated})
	if err != nil {
		return nil, fmt.Errorf("codegen: %s: %w", g.dir, err)
	}
	next := func() string {
		s := shapes[0]
		shapes = shapes[1:]
		return s
	}

	var b strings.Builder
	b.WriteString(tsHeader + sourcesComment(g))
	if g.page != nil || g.layout != nil {
		b.WriteString(`import { getRouteApi } from "@tanstack/react-router"` + "\n")
	}
	if len(calls) > 0 {
		names := []string{"call"}
		if len(g.languages) > 0 {
			names = append(names, "publicPath")
		}
		for _, s := range g.segs {
			if key := paramKey(s); key == "_splat" {
				names = append(names, "rest")
			} else if key != "" && !slices.Contains(names, "segment") {
				names = append(names, "segment")
			}
		}
		runtime := strings.Repeat("../", strings.Count(g.dir, "/")+1) + "runtime/call"
		fmt.Fprintf(&b, "import { %s, type CallOptions } from %s\n", strings.Join(names, ", "), jsString(runtime))
	}
	if html {
		// The type of tifa.HTML, the one tifa/client exports.
		runtime := strings.Repeat("../", strings.Count(g.dir, "/")+1) + "runtime/html"
		fmt.Fprintf(&b, "import type { HTML } from %s\n", jsString(runtime))
	}
	b.WriteString("\n")
	for _, d := range decls {
		b.WriteString(d + "\n")
	}
	if len(decls) > 0 {
		b.WriteString("\n")
	}
	// data writes the type of the data of a Layout or page.
	data := func(n *tsNode, name, fn string) {
		shape := "undefined"
		if n.load != nil {
			shape = next()
			fmt.Fprintf(&b, "// %s is what the Go %s function of %s returns, as JSON.\n", name, fn, g.dir)
		} else {
			fmt.Fprintf(&b, "// %s has no Go %s function.\n", g.dir, fn)
		}
		if shape != name { // the struct of that very name is declared above
			fmt.Fprintf(&b, "export type %s = %s\n\n", name, shape)
		}
	}
	if g.layout != nil {
		data(g.layout, "LayoutData", "Layout")
	}
	if g.page != nil {
		data(g.page, "PageData", "Load")
	}
	if g.layout != nil {
		searchType(&b, g.layout, "LayoutSearch", "Layout", g.dir)
	}
	if g.page != nil {
		searchType(&b, g.page, "PageSearch", "Load", g.dir)
	}
	keys := params(g.segs)
	paramsType := "Record<string, never>"
	if len(keys) > 0 {
		props := make([]string, len(keys))
		for i, k := range keys {
			props[i] = k + ": string"
		}
		paramsType = "{ " + strings.Join(props, "; ") + " }"
	}
	fmt.Fprintf(&b, "export type Params = %s\n", paramsType)
	if g.layout != nil {
		fmt.Fprintf(&b, "\nexport const layout = getRouteApi(%s)\n", jsString(g.layout.route.routeID))
	}
	if g.page != nil {
		fmt.Fprintf(&b, "\nexport const page = getRouteApi(%s)\n", jsString(g.page.route.routeID))
	}
	for _, h := range calls {
		b.WriteString("\n")
		options := []string{"CallOptions"}
		if len(keys) > 0 {
			options = append(options, "{ params: Params }")
		}
		result, answer := "Response", "raw"
		if h.Input != "" {
			if shape := next(); shape != h.Method+"Input" {
				fmt.Fprintf(&b, "export type %sInput = %s\n", h.Method, shape)
			}
			options = append(options, fmt.Sprintf("{ input: %sInput }", h.Method))
			result, answer = "void", "none"
		}
		if h.Output != "" {
			if shape := next(); shape != h.Method+"Output" {
				fmt.Fprintf(&b, "export type %sOutput = %s\n", h.Method, shape)
			}
			// The promise of a redirected call resolves to undefined, see call in
			// js/runtime/call.ts. Whether a handler redirects is not known statically: OnRequest
			// may redirect any request, and a redirect is an error value that can come from
			// anywhere the handler's error does.
			result, answer = h.Method+"Output | undefined", "json"
		}
		if h.Input != "" || h.Output != "" {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "// %s sends a request to the Go %s handler of %s.\n", h.Method, h.Method, g.dir)
		if answer == "json" {
			b.WriteString("// It resolves to undefined when the handler or OnRequest redirects.\n")
		}
		body := ""
		if h.Form {
			b.WriteString("// Its input holds files, so it is sent as a multipart form.\n")
			body = `, "form"`
		}
		param := "options: " + strings.Join(options, " & ")
		if len(options) == 1 {
			param = "options: CallOptions = {}"
		}
		// async, so that a refused path parameter rejects the promise like any other failure.
		fmt.Fprintf(&b, "export async function %s(%s): Promise<%s> {\n", h.Method, param, result)
		url := urlTemplate(g.segs)
		if len(g.languages) > 0 {
			url = "publicPath(" + url + ", " + jsStrings(g.languages) + ")"
		}
		fmt.Fprintf(&b, "  return call(%s, %s, options, %s%s) as Promise<%s>\n}\n", jsString(h.Method), url, jsString(answer), body, result)
	}
	return []byte(b.String()), nil
}

// urlTemplate writes the path of segs as a template literal that puts the path parameters of a
// handler function's options into the URL.
func urlTemplate(segs []pathSeg) string {
	if len(segs) == 0 {
		return "`/`"
	}
	var b strings.Builder
	b.WriteString("`")
	for _, s := range segs {
		b.WriteString("/")
		switch key := paramKey(s); {
		case key == "_splat":
			b.WriteString("${rest(options.params._splat)}")
		case key != "":
			b.WriteString("${segment(options.params." + key + ")}")
		default:
			b.WriteString(strings.NewReplacer("\\", "\\\\", "`", "\\`", "$", "\\$").Replace(s.text))
		}
	}
	b.WriteString("`")
	return b.String()
}

// sessionModule writes session.gen.ts: SessionData is the JSON of what the Exposed method of the
// session type returns, and never when the app has no session or the type has no such method.
func sessionModule(s *analyze.Session, where func(*types.TypeName) string) ([]byte, error) {
	var b strings.Builder
	from := "the calls of tifa.SetSession, of which the app has none"
	if s != nil {
		from = "the session type " + s.Type
	}
	b.WriteString(tsHeader + "// Generated from " + from + ". After a change, run `go tool tifa gen`.\n\n")
	b.WriteString("// SessionEnabled is true when the app calls tifa.SetSession.\n")
	fmt.Fprintf(&b, "export type SessionEnabled = %t\n\n", s != nil)
	if s == nil || !s.Exposed {
		b.WriteString("// The app has no session type with an Exposed method.\nexport type SessionData = never\n")
		return []byte(b.String()), nil
	}
	if s.ExposedResult == nil {
		return nil, fmt.Errorf("codegen: the manifest carries no Exposed result type, analyze the application in this process")
	}
	shape, decls, html, err := analyze.TSShape(s.ExposedResult, analyze.TSScope{Own: s.Package, Exports: []string{"SessionData"}, Where: where})
	if err != nil {
		return nil, fmt.Errorf("codegen: session Exposed result: %w", err)
	}
	if html {
		b.WriteString("import type { HTML } from \"./runtime/html\"\n\n")
	}
	for _, d := range decls {
		b.WriteString(d + "\n")
	}
	if len(decls) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("// SessionData is what the Exposed method of the session type returns, as JSON.\n")
	if shape != "SessionData" {
		fmt.Fprintf(&b, "export type SessionData = %s\n", shape)
	}
	return []byte(b.String()), nil
}

// searchType writes the type of the query parameters the Load or Layout function of n reads, which
// routes.tsx gives its route for Link, navigate and useSearch. A value has the type its field has in
// Go: a number for an integer or a float, a boolean for a bool, a string, and an array of them for
// a slice. The route converts the address by the same kinds (searchSpec). Every key may be left out,
// and other keys are open: the app may use parameters of its own in the browser, which Go does not
// read. A function that reads none gets no type.
func searchType(b *strings.Builder, n *tsNode, name, fn, dir string) {
	if !hasSearch(n) {
		return
	}
	fmt.Fprintf(b, "// %s is the query parameters the Go %s function of %s reads, as the router gives them:\n", name, fn, dir)
	b.WriteString("// with the type of the Go field, and left out when the address does not pass them (an empty\n")
	b.WriteString("// value counts as not passed). Other parameters may come too, as a string or an array of strings.\n")
	fmt.Fprintf(b, "export type %s = {\n", name)
	for _, f := range n.load.Fields {
		t := "string"
		switch f.Kind {
		case "string":
		case "bool":
			t = "boolean"
		default:
			t = "number"
		}
		if f.List {
			t += "[]"
		}
		fmt.Fprintf(b, "  %s?: %s\n", jsString(f.Name), t)
	}
	b.WriteString("  [key: string]: unknown\n}\n\n")
}

// searchSpec writes the kinds of the query parameters of n for the codec of the route, in the names
// of the manifest, with [] after the kind of a list.
func searchSpec(n *tsNode) string {
	parts := make([]string, len(n.load.Fields))
	for i, f := range n.load.Fields {
		kind := f.Kind
		if f.List {
			kind += "[]"
		}
		parts[i] = "[" + jsString(f.Name) + ", " + jsString(kind) + "]"
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// hasSearch reports whether the Load or Layout function of n reads query parameters, so that
// route.gen exports their type and routes.tsx gives it to the route.
func hasSearch(n *tsNode) bool { return n.load != nil && len(n.load.Query) > 0 }

// needsSearchText reports whether a query parameter of n is a number, a bool or a list, which the
// searchText middleware writes back as the router reads the address. Text it leaves as it is.
func needsSearchText(n *tsNode) bool {
	for _, f := range n.load.Fields {
		if f.List || f.Kind != "string" {
			return true
		}
	}
	return false
}

// i18nModule writes i18n.gen.ts, the languages of the app for the browser runtime: the default
// language, whether every URL of an area has a prefix, the languages of the site, and the languages
// of each route of the route tree that is in an area, by its TanStack route ID. The route of a
// page or Layout has those of its node, and the route that shows the 404 of a Layout those of that
// Layout. A route outside every area is left out: it has no language and is never prefixed. The
// routes of Go that have no page, such as an RSS feed, are no routes of the route tree: go lists
// their paths in ServeMux syntax, grouped by the languages of their area (a group with no language
// holds those outside every area), so that the router prefixes their URLs like those of pages and
// sends the browser to the server for them. Only the routes a link can reach are there: those with a
// GET handler, and those with other methods only that answer the URL of a page, as ServeMux gives
// them a GET (a 405) over the page. The files of a site with site.url, which Tifa answers without a
// language prefix, are listed outside every area. An app
// without languages gets the module with undefined.
func i18nModule(i *analyze.I18n, goRoutes []analyze.Route, siteURL string, nodes []*tsNode, routes []*tsRoute) []byte {
	var b strings.Builder
	b.WriteString(tsHeader + "\n")
	b.WriteString(`// The languages of the app, from its _locales folders and tifa.yaml. routes lists the languages
// of the routes of the route tree that are in an area, by their TanStack route IDs: a Layout, a
// page, and the route that shows the 404 of a Layout. A route outside every area has none, is
// never prefixed, and is not here. areas holds, for the same routes, the number of segments of the
// path of the folder of their area, so the first that many segments of a path are the home of its
// area. go holds the paths of the routes of Go that have no page, in ServeMux syntax, each group
// after the languages of its area, none outside every area.
`)
	if i == nil {
		b.WriteString("export const i18n: I18n | undefined = undefined\n")
	} else {
		byRoute := map[*tsRoute]*tsNode{}
		for _, n := range nodes {
			if n.route != nil && len(n.languages) > 0 {
				byRoute[n.route] = n
			}
		}
		table := map[string]*tsNode{}
		for _, r := range routes {
			n := byRoute[r]
			if r.unmatched != nil {
				n = r.unmatched
			}
			if n != nil && len(n.languages) > 0 {
				table[r.routeID] = n
			}
		}
		fmt.Fprintf(&b, "export const i18n: I18n | undefined = {\n  default: %s,\n  always: %t,\n  languages: %s,\n  routes: {\n", jsString(i.Default), i.Always, jsStrings(i.Languages))
		for _, id := range slices.Sorted(maps.Keys(table)) {
			fmt.Fprintf(&b, "    %s: %s,\n", jsString(id), jsStrings(table[id].languages))
		}
		b.WriteString("  },\n  areas: {\n")
		for _, id := range slices.Sorted(maps.Keys(table)) {
			// A folder is a segment of the path: app/store is /store, one segment, and app is /.
			fmt.Fprintf(&b, "    %s: %d,\n", jsString(id), strings.Count(table[id].area, "/"))
		}
		b.WriteString("  },\n")
		groups := goGroups(goRoutes, siteURL)
		if len(groups) == 0 {
			b.WriteString("  go: [],\n}\n")
		} else {
			b.WriteString("  go: [\n")
			for _, key := range slices.Sorted(maps.Keys(groups)) {
				quoted := jsStrings(slices.Sorted(slices.Values(groups[key])))
				fmt.Fprintf(&b, "    [%s, %s],\n", key, quoted[1:len(quoted)-1])
			}
			b.WriteString("  ],\n}\n")
		}
	}
	b.WriteString(`
export interface I18n {
  readonly default: string
  readonly always: boolean
  readonly languages: readonly string[]
  readonly routes: { readonly [routeId: string]: readonly string[] }
  readonly areas: { readonly [routeId: string]: number }
  // The routes of Go without a page: the languages of their area (none outside every area), then their paths in ServeMux syntax.
  readonly go: ReadonlyArray<readonly [readonly string[], ...string[]]>
}
`)
	return []byte(b.String())
}

// builtInFiles are the files a site with site.url answers at these paths only, before the languages
// of a URL are read (serveSite in server/sitemap.go), unless a route of the app has the path.
var builtInFiles = []string{"/sitemap.xml", "/robots.txt", "/llms.txt", "/llms-full.txt"}

// goGroups lists the paths of the Go routes of i18nModule by the languages of their area, as the
// JS text of those languages.
func goGroups(routes []analyze.Route, siteURL string) map[string][]string {
	groups := map[string][]string{}
	add := func(languages []string, path string) {
		key := jsStrings(languages)
		groups[key] = append(groups[key], path)
	}
	own := map[string]bool{}
	for _, r := range routes {
		own[r.Path] = true
	}
	for _, r := range routes {
		if r.Page {
			continue
		}
		get := slices.ContainsFunc(r.Handlers, func(h analyze.Handler) bool { return h.Method == "GET" })
		if get || slices.ContainsFunc(routes, func(page analyze.Route) bool { return page.Page && overlap(r.Path, page.Path) }) {
			add(r.Languages, r.Path)
		}
	}
	if siteURL != "" {
		for _, p := range builtInFiles {
			if !own[p] {
				add(nil, p)
			}
		}
	}
	return groups
}

// overlap says whether two paths in ServeMux syntax match a URL in common.
func overlap(a, b string) bool {
	as, bs := strings.Split(strings.TrimPrefix(a, "/"), "/"), strings.Split(strings.TrimPrefix(b, "/"), "/")
	rest := func(segs []string, i int) bool {
		return i < len(segs) && strings.HasPrefix(segs[i], "{") && strings.HasSuffix(segs[i], "...}")
	}
	for i := 0; ; i++ {
		if rest(as, i) || rest(bs, i) {
			return true
		}
		if i >= len(as) || i >= len(bs) {
			return i >= len(as) && i >= len(bs)
		}
		if !strings.HasPrefix(as[i], "{") && !strings.HasPrefix(bs[i], "{") && as[i] != bs[i] {
			return false
		}
	}
}

// i18nRuntime are the files of the runtime that belong to tifa/i18n. They import i18next and
// react-i18next, and TypeScript checks all of .tifa, so only an app that has languages and uses
// the adapter gets them: the core takes no translation library.
var i18nRuntime = []string{"runtime/i18n.tsx", "runtime/locales.d.ts"}

// namesReactI18next reports whether the package.json at root lists react-i18next in its
// dependencies or devDependencies, the sign that the app translates with the adapter. An app
// without a package.json has no npm packages.
func namesReactI18next(root string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return false, fmt.Errorf("package.json: %w", err)
	}
	_, dep := pkg.Dependencies["react-i18next"]
	_, dev := pkg.DevDependencies["react-i18next"]
	return dep || dev, nil
}

// datedTypes returns the schema types of the collections whose content.Source says Dated.
func datedTypes(m *analyze.Manifest) map[string]bool {
	if m.Content == nil {
		return nil
	}
	dated := map[string]bool{}
	for _, c := range m.Content.Collections {
		if c.Dated {
			dated[c.Type] = true
		}
	}
	return dated
}
