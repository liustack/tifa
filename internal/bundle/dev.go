package bundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/liustack/tifa/internal/content"
	"github.com/liustack/tifa/internal/foreign"
)

// DevBase is where Vite's dev server serves modules under tifa dev, base in js/vite/plugin.js.
// tifa dev sends the requests under it to Vite and the others to the application.
const DevBase = "/__tifa/vite/"

// Dev builds the front end of an application for tifa dev: Vite's dev server serves the browser
// modules and updates them in open pages, and only the SSR bundle is built into .tifa/dist.
// A Dev is used by one goroutine at a time, except for PollFiles.
//
// The dev server, the SSR builds and the export reader share one Node process. The browser
// modules use the development build of React and QuickJS runs the production one, and Vite reads
// NODE_ENV once per thread, so the driver builds the SSR bundle on a worker thread of its own.
//
// With the module runner (NewDev with runner set, dev.ssr: runner) no SSR bundle is built: the
// dev VMs of the app import the server modules from the ssr environment of the dev server through
// Vite's module runner (internal/ssr/devvm.go), and build.json tells the app where to reach it, see
// DevServer.
type Dev struct {
	node   *Node
	root   string
	dist   string
	addr   string // where Vite's dev server listens, set once it runs
	head   string // the tags pages load the browser modules with, set once the dev server runs
	styles string // the tags that link the stylesheets of the last SSR bundle or server render
	// useRunner is set for the module runner. runner is where the dev VMs reach the dev server,
	// set once it runs, and generation counts the Builds, see DevServer.
	useRunner  bool
	runner     DevRunner
	generation int

	// converted holds the entries of the last conversion that worked, by the file of their body
	// in a build, and headings what the plugin found in each. Content compares with them.
	converted map[string]content.Markdown
	// links are the route languages the last conversion used. A change converts every entry.
	links    *content.Links
	headings map[string][]content.Heading
	// bodies counts the conversions, each of which writes its bodies into a folder of its own,
	// see Content. It starts from a number of its own for each run (NewDev), so that the file of a
	// body is never one an earlier run wrote: the build ID of tifa dev leaves the content out, so
	// that file name is what tells a client that kept an ETag (a site file, a page) that the text
	// changed. last is the one of the last conversion that worked, loaded the one the app loaded
	// last, 0 for none.
	bodies, last, loaded int

	// What the last Build that worked used, for Styles: the public folder, the files the SSR bundle
	// read with why they may not be all (see writeInputs), and the stylesheets the pages link.
	public, incomplete   string
	modules, stylesheets []string

	// What the parses of the driver gave for each file, see parsed. A bundle of tifa dev reads every
	// page and Layout, and the checks every file of the app, of which a save changes one.
	exports  parsed[[]string]
	langKeys parsed[[]LangKey]
	foreign  parsed[*foreign.Facts]

	mu   sync.Mutex
	poll bool // PollFiles came before the dev server ran
	// reads are the files in the root that the last SSR bundle read, see Reads.
	reads map[string]bool
	// plain is set when the last SSR bundle takes every stylesheet for its side effect alone, see
	// PlainStyles, and styleFiles holds those stylesheets that lie in the root, relative to it.
	plain      bool
	styleFiles map[string]bool
	// warnings are the warnings of the tifa plugin in the last SSR bundle, see Warnings.
	warnings []string
}

// DevRunner is where the dev VMs of the app reach Vite's dev server under tifa dev with the module
// runner: the address of the runner endpoint of the driver on 127.0.0.1, and the token it asks for.
type DevRunner struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

// DevServer is what build.json tells the app under tifa dev with the module runner, in place of an
// SSR bundle. tifa build, and tifa dev with an SSR bundle, write none.
type DevServer struct {
	Runner DevRunner `json:"runner"`
	// Epoch names the module instances a VM may keep, see epoch in js/vite/driver.mjs. A VM that
	// imported under another epoch is replaced.
	Epoch string `json:"epoch"`
	// Generation counts the Builds of this tifa dev, and Changed lists the modules whose code changed
	// since the Build before it. A VM that took every generation drops those and their importers and
	// imports the entry again, any other is replaced.
	Generation int      `json:"generation"`
	Changed    []string `json:"changed"`
}

// Reads returns whether the last SSR bundle that Build made read the file rel, given relative to
// the root with forward slashes. Whatever its name or type: a text file imported with ?raw is one,
// so a change to it needs a new bundle. Before the first Build, and for an app without pages, it
// is false for every file. The function may be called from any goroutine.
func (d *Dev) Reads() func(rel string) bool {
	d.mu.Lock()
	reads := d.reads
	d.mu.Unlock()
	return func(rel string) bool { return reads[rel] }
}

// PlainStyles returns whether an edit of the file rel, given relative to the root with forward
// slashes, leaves the last SSR bundle that Build made as it is. That holds for a plain stylesheet
// that is a module of the bundle, a .css file that is no CSS module, when the bundle takes every
// stylesheet for its side effect alone: each is a file imported with no query, not a CSS module,
// that exports nothing. The SSR build then keeps no text of any stylesheet, and the pages link the
// same stylesheets, as those are the ones the modules import. A stylesheet that is no module of the
// bundle, such as one that a plugin reads, is not plain. Before the first Build, and for an app
// without pages, it is false for every file. The function may be called from any goroutine.
func (d *Dev) PlainStyles() func(rel string) bool {
	d.mu.Lock()
	plain, files := d.plain, d.styleFiles
	d.mu.Unlock()
	return func(rel string) bool {
		return plain && files[rel] && path.Ext(rel) == ".css" && !strings.HasSuffix(rel, ".module.css")
	}
}

// Styles is what tifa dev runs in place of Build after an edit that PlainStyles names. It has Vite's
// dev server transform the stylesheets the pages link, as the browser gets them, and returns the
// error of the first that fails, as the SSR build would have, since the SSR build leaves the text of
// plain stylesheets out and only this check reads it. Then it writes inputs.json again for the files
// as they are now. It needs a Build that worked before.
func (d *Dev) Styles(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { d.Close() })
	defer stop()
	if d.modules == nil {
		return errors.New("the stylesheets are checked after the SSR bundle is built")
	}
	if err := d.node.call("styles", map[string]any{"files": d.stylesheets}, nil); err != nil {
		return err
	}
	return writeInputs(d.root, d.dist, d.public, d.modules, d.incomplete)
}

// devRuns tells the runs of one process apart, where the clock gives two of them the same time.
var devRuns atomic.Int64

// NewDev prepares the dev build of the application at root, with Vite's dev server on 127.0.0.1
// once the application has pages, see ViteAddr. output receives what Node and Vite print.
// Nothing runs before the first call that needs Node.
//
// Vite's dev server watches the application root and the files outside it that it loads, such
// as a package of the workspace. notices, when not nil, hears of each of those outside files that
// changes, and of each restart of the dev server, from another goroutine: tifa dev watches only
// the root.
//
// With runner the dev VMs of the app import the server modules through Vite's module runner, and
// Build builds no SSR bundle.
func NewDev(root string, output io.Writer, notices Notices, runner bool) (*Dev, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	n := NewNode(root, output)
	n.mode = "development"
	n.notices = notices
	return &Dev{
		node: n,
		root: root, dist: filepath.Join(root, ".tifa", "dist"), useRunner: runner,
		bodies: int(time.Now().UnixNano()) + int(devRuns.Add(1)),
	}, nil
}

// LangKeys reads lang keys like Node.LangKeys, and parses only the files that changed since.
// The result is shared: do not change it.
func (d *Dev) LangKeys(files []string) (map[string][]LangKey, error) {
	return d.langKeys.read(files, d.node.LangKeys)
}

// Foreign reads files like Node.Foreign, and parses only the files that changed since. The result
// is shared: do not change it.
func (d *Dev) Foreign(files []string) (map[string]*foreign.Facts, error) {
	return d.foreign.read(files, d.node.Foreign)
}

// Exports reads exports like Node.Exports, and parses only the files that changed since. The
// result is shared: do not change it.
func (d *Dev) Exports(files []string) (map[string][]string, error) {
	return d.exports.read(files, d.node.Exports)
}

// PollFiles makes Vite's dev server poll the files instead of watching them with system events,
// for when the system runs short of watches or file descriptors. A dev server that runs
// restarts, open pages reload. Called before the dev server runs, it starts that way. A watcher
// that uses FSEvents (macOS) keeps doing so: it takes no watch or descriptor per file. polling
// reports whether the dev server polls now. PollFiles may run while another call of Dev does.
func (d *Dev) PollFiles() (polling bool, err error) {
	d.mu.Lock()
	running := d.head != ""
	if !running {
		d.poll = true
	}
	d.mu.Unlock()
	if !running {
		return false, nil
	}
	var result struct {
		Polling bool `json:"polling"`
	}
	err = d.node.call("pollFiles", nil, &result)
	return result.Polling, err
}

// ViteAddr returns the address Vite's dev server listens on, which its restarts keep, or "" before
// the first Build of an application with pages starts it. The system gave it the port as it
// started listening. ViteAddr may run while another call of Dev does.
func (d *Dev) ViteAddr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}

// Close stops Vite's dev server and its Node process.
func (d *Dev) Close() error { return d.node.Close() }

// Build brings .tifa/dist up to date and returns the build ID. The first Build of an application
// with pages starts Vite's dev server. pages is false for an application without page.tsx,
// which gets no SSR bundle.
// dotfiles is build.public_dotfiles, the dot names of the public folder that are copied.
//
// The head links the stylesheets the SSR bundle imports, before the tags of the dev server, like
// the head of tifa build. Which stylesheets those are is known once the bundle is built, so a
// build that imports other stylesheets than the last one is built again with the new links.
//
// The build ID covers the public files and the script tags of the dev server, not the SSR bundle
// or the stylesheets: a change to page code reaches open pages through Vite and leaves them on
// the same build, so their navigation data requests are not refused.
//
// Build leaves the content alone: Content converts it.
//
// With the module runner Build builds no SSR bundle: it brings the ssr environment of the dev server
// up to date (op ssrGraph of the driver), which transforms every module the server render reaches,
// so an error in one fails Build as the SSR build does, and writes into build.json what the dev VMs
// of the app import with (see DevServer). changed lists the files that changed since the last Build,
// relative to the root with forward slashes, which the dev server's watcher may not have seen yet.
// The bundle builds ignore it.
//
// When ctx ends, Build closes the Dev, which ends a build that never would, so that tifa dev can
// stop.
func (d *Dev) Build(ctx context.Context, public string, dotfiles []string, pages bool, changed []string) (string, error) {
	stop := context.AfterFunc(ctx, func() { d.Close() })
	defer stop()
	if err := os.MkdirAll(d.dist, 0o755); err != nil {
		return "", err
	}
	var b Build
	var modules, stylesheets []string
	incomplete := ""
	var warnings []string
	plain := false
	if pages {
		d.mu.Lock()
		if d.head == "" {
			var result struct {
				Port   int       `json:"port"`
				Head   string    `json:"head"`
				Runner DevRunner `json:"runner"`
			}
			if err := d.node.call("serve", map[string]any{"pollFiles": d.poll, "runner": d.useRunner}, &result); err != nil {
				d.mu.Unlock()
				return "", fmt.Errorf("starting Vite's dev server: %w", err)
			}
			entry := DevBase + clientEntry
			d.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(result.Port))
			d.head = result.Head + `<script type="module" src="` + html.EscapeString(entry) + `"></script>`
			d.runner = result.Runner
		}
		d.mu.Unlock()
		var result struct {
			IDs         []string `json:"ids"`
			Epoch       string   `json:"epoch"`
			Styles      string   `json:"styles"`
			Stylesheets []string `json:"stylesheets"`
			PlainStyles bool     `json:"plainStyles"`
			Modules     []string `json:"modules"`
			Incomplete  string   `json:"incomplete"`
			Warnings    []string `json:"warnings"`
		}
		if d.useRunner {
			if changed == nil {
				changed = []string{}
			}
			if err := d.node.call("ssrGraph", map[string]any{"changed": changed}, &result); err != nil {
				return "", err
			}
			d.styles = result.Styles
			d.generation++
			b.Dev = &DevServer{Runner: d.runner, Epoch: result.Epoch, Generation: d.generation, Changed: result.IDs}
		} else {
			for {
				// Unminified, so that errors in the server render point at readable code.
				if err := d.node.call("ssr", map[string]any{"assets": d.styles + d.head, "minify": false}, &result); err != nil {
					return "", err
				}
				if result.Styles == d.styles {
					break
				}
				d.styles = result.Styles
			}
		}
		modules, incomplete = result.Modules, result.Incomplete
		stylesheets, plain = result.Stylesheets, result.PlainStyles
		warnings = result.Warnings
		b.Head = d.styles + d.head
	}
	if !pages || d.useRunner {
		// No SSR bundle: the app has no pages, or its dev VMs import the server modules.
		for _, name := range []string{"ssr.js", "ssr.js.map"} {
			if err := os.Remove(filepath.Join(d.dist, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
		}
	}
	// public/ is brought up to date in place: a rebuild that finds it unchanged writes nothing, and a
	// request for a public file never meets a gap.
	if err := os.Remove(filepath.Join(d.dist, "build.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := syncDir(public, filepath.Join(d.dist, "public"), dotfiles); err != nil {
		return "", err
	}
	// Only the public files count: the SSR bundle, the content and its files change under open pages.
	files, err := distID(d.dist, func(name string) bool { return !strings.HasPrefix(name, "public/") })
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strconv.Quote(files) + d.head))
	b.ID = hex.EncodeToString(sum[:])[:16]
	// The browser gets its modules from Vite's dev server and not from dist, so the inputs of what
	// dist holds are the modules of the SSR bundle.
	why := incompleteInputs(d.node.output, incomplete)
	if err := writeInputs(d.root, d.dist, public, modules, why); err != nil {
		return "", err
	}
	read, err := moduleFiles(d.root, d.dist, modules)
	if err != nil {
		return "", err
	}
	styleFiles, err := moduleFiles(d.root, d.dist, stylesheets)
	if err != nil {
		return "", err
	}
	if err := writeBuild(d.dist, b); err != nil {
		return "", err
	}
	d.public, d.modules, d.incomplete, d.stylesheets = public, append([]string{}, modules...), why, stylesheets
	d.mu.Lock()
	d.warnings = warnings
	d.plain = pages && plain
	d.styleFiles = map[string]bool{}
	for _, f := range styleFiles {
		d.styleFiles[f] = true
	}
	d.reads = map[string]bool{}
	for _, f := range read {
		d.reads[f] = true
	}
	d.mu.Unlock()
	return b.ID, nil
}

// Content brings the content in .tifa/dist up to date with c, the entries of a scan of content/,
// nil for an app without collections: it converts the entries that need it and writes
// .tifa/dist/content.json. It returns how many entries it converted.
//
// An entry needs converting when it is new, or its Markdown, its front matter or its place changed
// since the last conversion that worked, or a file changed in its folder or in the folder of the
// version in the default language it falls back to. changed lists the files under content/ that
// changed, relative to the root with forward slashes. With all every entry is converted, as after
// a change of the Vite config or of the plugins it imports.
//
// Each conversion writes its bodies into a folder of its own, .tifa/dist/content/<n>/, which the
// records of content.json name, and links there the bodies of the last conversion that worked
// that it did not convert again. The bodies the app reads never change under it, and stay until
// ContentLoaded says that it loaded newer ones: when an entry fails Validate, the app keeps the
// old content with its old bodies. Content removes the other folders, so the bodies of the app
// and those of the last conversion stay.
//
// With pages the plugin of Vite's dev server converts, so Build must have started it, and the
// bodies load their files from the dev server. Without pages the plugin of the Vite config
// converts, and the files go into .tifa/dist/assets.
//
// A failure, such as an error a plugin throws, leaves content.json and the bodies as they were.
// When ctx ends, Content closes the Dev, as Build does.
func (d *Dev) Content(ctx context.Context, pages bool, c *Content, all bool, changed []string) (int, error) {
	stop := context.AfterFunc(ctx, func() { d.Close() })
	defer stop()
	if c == nil {
		d.converted, d.headings, d.last, d.loaded, d.links = nil, nil, 0, 0, nil
		if err := os.RemoveAll(filepath.Join(d.root, ".tifa", "content")); err != nil {
			return 0, err
		}
		return 0, finishContent(d.root, d.dist, nil)
	}
	if d.converted == nil || !reflect.DeepEqual(d.links, c.Links) {
		all = true
	}
	// The folders of earlier tifa dev runs, of conversions that failed and of those the app never
	// loaded and that a later one replaced.
	if err := d.removeBodies(d.loaded, d.last); err != nil {
		return 0, err
	}
	// A changed file that is no entry is a file of the entries near it, such as an image.
	sources := map[string]bool{}
	for _, m := range d.converted {
		sources[m.Source] = true
	}
	for _, m := range c.Markdown {
		sources[m.Source] = true
	}
	var files []string
	for _, f := range changed {
		if !sources[f] {
			files = append(files, f)
		}
	}
	d.bodies++
	n := d.bodies
	var todo []content.Markdown
	keep := map[string]bool{}
	for _, m := range c.Markdown {
		old, ok := d.converted[m.Out]
		if all || !ok || !sameMarkdown(old, m) || holdsAny(path.Dir(m.Source), files) || (m.Fallback != "" && holdsAny(m.Fallback, files)) {
			m.Out = bodyIn(n, m.Out)
			todo = append(todo, m)
		} else {
			keep[m.Out] = true
		}
	}
	if err := writeEntries(d.root, todo, c.Links, c.Site); err != nil {
		return 0, err
	}
	headings := map[string][]content.Heading{}
	if len(todo) > 0 {
		// The plugin removes nothing: the bodies of the other conversions stay for the app.
		req := map[string]any{"partial": true}
		if !pages {
			if err := checkViteFiles(d.root); err != nil {
				return 0, err
			}
			req["alone"], req["command"] = true, "tifa dev"
		}
		err := d.node.call("content", req, nil)
		if err == nil {
			headings, err = readHeadings(d.root)
		}
		if err != nil {
			return 0, errors.Join(err, d.removeBodies(d.loaded, d.last))
		}
	}
	converted := make(map[string]content.Markdown, len(c.Markdown))
	known := make(map[string][]content.Heading, len(c.Markdown))
	byFile := make(map[string][]content.Heading, len(c.Markdown))
	for _, m := range c.Markdown {
		converted[m.Out] = m
		if keep[m.Out] {
			// The HTML of the body and its Markdown next to it.
			for _, out := range []string{m.Out, content.MarkdownFile(m.Out)} {
				if err := linkFile(filepath.Join(d.dist, filepath.FromSlash(bodyIn(d.last, out))), filepath.Join(d.dist, filepath.FromSlash(bodyIn(n, out)))); err != nil {
					return 0, errors.Join(err, d.removeBodies(d.loaded, d.last))
				}
			}
			known[m.Out] = d.headings[m.Out]
		} else {
			known[m.Out] = headings[bodyIn(n, m.Out)]
		}
		byFile[bodyIn(n, m.Out)] = known[m.Out]
	}
	f := make(content.File, len(c.File))
	for name, recs := range c.File {
		recs = slices.Clone(recs)
		for i := range recs {
			recs[i].File = bodyIn(n, recs[i].File)
		}
		f[name] = recs
	}
	if err := writeContentFile(d.dist, f, byFile); err != nil {
		return 0, errors.Join(err, d.removeBodies(d.loaded, d.last))
	}
	d.converted, d.headings, d.last, d.links = converted, known, n, c.Links
	return len(todo), d.removeBodies(d.loaded, d.last)
}

// ContentLoaded says that the app loaded the content.json the last Content wrote, at its start or
// in place. The bodies of earlier conversions go.
func (d *Dev) ContentLoaded() error {
	d.loaded = d.last
	return d.removeBodies(d.loaded)
}

// bodyIn is the file of the body out, such as content/blog/en/a.html, in the folder of the
// conversion n: content/<n>/blog/en/a.html.
func bodyIn(n int, out string) string {
	return path.Join("content", strconv.Itoa(n), strings.TrimPrefix(out, "content/"))
}

// removeBodies removes the folders of .tifa/dist/content but those of the conversions keep.
func (d *Dev) removeBodies(keep ...int) error {
	dir := filepath.Join(d.dist, "content")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 0 && slices.Contains(keep, n) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// linkFile makes to a hard link to the file from, or a copy where the system has no hard links.
func linkFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if os.Link(from, to) == nil {
		return nil
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o644)
}

// sameMarkdown reports whether a and b turn into the same body.
func sameMarkdown(a, b content.Markdown) bool {
	return a.Collection == b.Collection && a.Language == b.Language && a.ID == b.ID && a.Source == b.Source &&
		a.Fallback == b.Fallback && a.Out == b.Out && a.Text == b.Text && bytes.Equal(a.Frontmatter, b.Frontmatter)
}

// holdsAny reports whether one of files is in the folder dir or below it.
func holdsAny(dir string, files []string) bool {
	for _, f := range files {
		if strings.HasPrefix(f, dir+"/") {
			return true
		}
	}
	return false
}

// Warnings lists the warnings the tifa plugin printed in the last SSR bundle, one line each, in
// the form of the other warnings: the place when the warning has one, and (warning) at the end.
// Each build replaces them. A warning of Vite or Rolldown is not among them.
func (d *Dev) Warnings() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	lines := make([]string, len(d.warnings))
	for i, w := range d.warnings {
		lines[i] = w + " (warning)"
	}
	return lines
}
