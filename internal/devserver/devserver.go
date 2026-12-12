// Package devserver is the core of tifa dev. It watches the application directory, rebuilds
// what a change needs through a Pipeline, restarts the application or has it load a rebuilt SSR
// bundle, and proxies the browser to it. Browsers learn about rebuilds and build errors over SSE from the paths under /__tifa/dev/.
package devserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/liustack/tifa/internal/deverrors"
	"github.com/liustack/tifa/js"
)

// Defaults for the Options durations left at zero.
const (
	DefaultDebounce    = 100 * time.Millisecond
	DefaultStopTimeout = 10 * time.Second
	DefaultProxyWait   = 30 * time.Second
)

// Options configures Run.
type Options struct {
	// Dir is the application directory. Every directory under it is watched except .git, .tifa,
	// node_modules and the ones in Ignore, given relative to Dir, such as the build output.
	Dir    string
	Ignore []string
	// App runs the application that Pipeline.GoBuild builds: the executable, then its arguments.
	// The application runs in Dir, so give the executable as an absolute path. It gets the address
	// to listen on in SERVER_ADDR. After a rebuild of the SSR bundle alone it gets POST
	// /__tifa/dev/reload instead of a restart, which server.DevMain answers with 204 once it
	// loaded the new bundle.
	App      []string
	Pipeline Pipeline
	// Vite returns the address of Vite's dev server, which Pipeline.Bundle starts, or "" while it
	// does not listen. Requests under VitePath, its module and HMR websocket requests, go there.
	// Nil sends them to the app too.
	Vite func() string
	// Outside, when not nil, brings Run the files outside Dir that changed, such as a package of
	// the workspace that Vite's dev server watches. Each counts as a modified front end file.
	Outside *Outside

	// Debounce is how long the files must stay unchanged before a rebuild starts.
	Debounce time.Duration
	// StopTimeout is how long the application gets after an interrupt to run OnShutdown and exit
	// before it is killed.
	StopTimeout time.Duration
	// ProxyWait is how long a browser request waits for a restarting application.
	ProxyWait time.Duration
	// Stdout and Stderr receive the application's output. Stderr also gets the dev server's log.
	// Nil means os.Stdout and os.Stderr.
	Stdout, Stderr io.Writer
}

var errOptions = errors.New("tifa dev: incomplete options")

var errFirstBuild = errors.New("tifa dev is building the app for the first time, this page reloads when it is ready")

var errStopping = errors.New("tifa dev is stopping")

// firstBuildWait is how long a browser request waits for the first build before it gets a page
// that says the build runs. A tifa dev with Go's build cache warm is ready by then.
var firstBuildWait = 2 * time.Second

// Run builds and starts the application, then serves browsers on ln until ctx is done: requests
// go to the application, a file change rebuilds it and restarts it or reloads its SSR bundle. A failed build leaves the
// running application alone and shows the error in the browser. When ctx is done Run stops the
// application and returns. Errors from builds are reported to the browser, Run only returns
// errors that stop tifa dev itself, such as the file watcher failing, or the *Stop of a step.
func Run(ctx context.Context, ln net.Listener, o Options) error {
	defer ln.Close()
	if !supported {
		return fmt.Errorf("tifa dev does not run on %s", runtime.GOOS)
	}
	switch {
	case o.Dir == "":
		return fmt.Errorf("%w: Dir is empty", errOptions)
	case len(o.App) == 0:
		return fmt.Errorf("%w: App is empty", errOptions)
	case o.Pipeline == nil:
		return fmt.Errorf("%w: Pipeline is nil", errOptions)
	}
	if o.Debounce == 0 {
		o.Debounce = DefaultDebounce
	}
	if o.StopTimeout == 0 {
		o.StopTimeout = DefaultStopTimeout
	}
	if o.ProxyWait == 0 {
		o.ProxyWait = DefaultProxyWait
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	// The app's port stays held until the app first starts: Vite's dev server, which gets a port
	// from the system during the first build, cannot get this one.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer reserved.Close() // when the app never started
	appAddr := reserved.Addr().String()
	logger := log.New(o.Stderr, "tifa dev: ", log.Ltime)
	w, err := newWatcher(o.Dir, o.Ignore, func(msg string) { logger.Print(msg) })
	if err != nil {
		return err
	}
	d := &dev{
		o:        o,
		addr:     ln.Addr().String(),
		first:    make(chan struct{}),
		appAddr:  appAddr,
		reserved: reserved,
		b:        builder{p: o.Pipeline, log: logger.Printf},
		hub:      newHub(),
		log:      logger,
		nonce:    strconv.FormatInt(time.Now().UnixNano(), 36),
	}
	d.held.Store(true)
	// Done once Run stops, for whatever reason: page requests stop waiting for rebuilds then.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.done = ctx.Done()
	d.sync, d.changes = w.sync, w.changes
	d.end = func(s *Stop) {
		d.stopped = s
		cancel()
	}

	mux := http.NewServeMux()
	mux.Handle("GET "+eventsPath, d.hub)
	mux.Handle("GET "+clientPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Tells the page its build where it cannot read Server-Timing.
		version, render := d.build()
		served := "window.__tifaDevServed = " + strconv.Quote(version) + ";\n" +
			"window.__tifaDevRendered = " + strconv.Itoa(render) + ";\n"
		script(served+js.DevClient).ServeHTTP(w, r)
	}))
	mux.Handle("GET "+workerPath, script(js.DevWorker))
	mux.HandleFunc("GET "+deverrors.Path, d.serveErrors)
	mux.HandleFunc("GET "+deverrors.StatusPath, d.serveStatus)
	mux.HandleFunc("POST "+deverrors.Path, d.takeBrowserError)
	mux.HandleFunc("POST "+deverrors.PagesPath, d.takePageLoad)
	mux.Handle(devPrefix, http.NotFoundHandler())
	if o.Vite != nil {
		mux.Handle(VitePath, viteProxy(o.Vite))
	}
	// A request that waits for the app to listen stops waiting once Run stops: no app comes.
	down := func() error {
		if ctx.Err() != nil {
			return errStopping
		}
		return d.down()
	}
	app := proxy(appAddr, o.ProxyWait, d.held.Load, down, d.timing)
	catchUp, changes := w.sync, w.changes
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Before the first build there is no app. A page the browser loads waits for a build that
		// Go's build cache makes fast, and gets a page that loads the dev client during a slow
		// one, which reloads it once the first app runs. Other requests, such as a script calling
		// an API, wait for the app below.
		if pageLoad(r) {
			select {
			case <-d.first:
			case <-r.Context().Done():
				return
			case <-time.After(firstBuildWait):
				w.Header().Set("Retry-After", "2")
				w.Header().Set("Server-Timing", d.timing())
				unavailable(w, http.StatusServiceUnavailable, errFirstBuild)
				return
			}
		}
		// A page loaded while the SSR bundle is rebuilt would show the old server render. Wait
		// until the app with the new one runs. A file saved just before is not in a rebuild yet,
		// as the files must go quiet first: once the watcher saw it, wait until every change
		// recorded before the request is in a rebuild that began, which holds the page when it
		// bundles. A file that changes again later does not hold the request any longer than the
		// next batch that takes it.
		catchUp(r.Context())
		mark := changes.mark()
		limit := time.NewTimer(o.ProxyWait)
		defer limit.Stop()
	wait:
		for {
			ch := changes.outstanding(mark)
			bundling := ch == nil
			if bundling {
				ch = d.busy()
			}
			if ch == nil {
				break
			}
			select {
			case <-ch:
				if bundling {
					break wait
				}
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				// tifa dev stops: no rebuild comes, and the server waits for this request.
				w.Header().Set("Server-Timing", d.timing())
				unavailable(w, http.StatusServiceUnavailable, errStopping)
				return
			case <-limit.C:
				break wait
			}
		}
		app.ServeHTTP(w, r)
	}))
	unused := &unusedConns{m: map[net.Conn]struct{}{}}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ConnState: unused.track}
	served := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if !errors.Is(err, http.ErrServerClosed) {
			err = fmt.Errorf("tifa dev: serving: %w", err)
			cancel() // without the proxy there is nothing left to do
		}
		served <- err
	}()
	watched := make(chan error, 1)
	go func() {
		err := w.run(ctx)
		cancel()
		watched <- err
	}()
	if o.Outside != nil {
		o.Outside.attach(w.rootReal, w.changes)
		defer o.Outside.detach()
	}
	go func() {
		// The system is short of watches: Vite's watcher would run out as well.
		select {
		case <-ctx.Done():
		case <-w.short:
			polling, err := o.Pipeline.PollFiles(ctx)
			switch {
			case err != nil && ctx.Err() == nil:
				logger.Printf("telling Vite's dev server to poll: %v", err)
			case polling:
				logger.Print("Vite's dev server polls the files too")
			}
		}
	}()

	d.b.learn = func(embedded func(string) bool) {
		d.embedded.Store(&embedded)
		// The watcher also keeps the public files in its snapshot, to see one appear or go.
		public := o.Pipeline.Public()
		d.public.Store(&public)
		w.setEmbedded(d.watchRules())
	}
	d.b.learnReads = func(reads func(string) bool) {
		d.reads.Store(&reads)
		plain := o.Pipeline.PlainStyles()
		d.plain.Store(&plain)
		w.setEmbedded(d.watchRules())
	}
	w.changes.setBuilding(true)
	d.rebuild(ctx, everything, func() {})
	close(d.first)
	w.changes.setBuilding(false)
	loop(ctx, w.changes, o.Debounce, w.catchUp, func(batch []change, began func()) {
		for _, c := range batch {
			d.log.Printf("%s %s", c.path, c.op)
		}
		d.b.note(batch)
		styles, other := splitStyles(batch, d.plainStyle, d.isEmbedded, d.publicDir())
		if d.hub.current().Error != "" {
			// A failed build or reload shows its error until a rebuild clears it. The styles step
			// alone would clear it without the bundle that may show it again.
			styles, other = nil, batch
		}
		s := planApp(other, d.isEmbedded, d.publicDir(), o.Pipeline.HasPages()).or(planReads(other, d.readsFile))
		s.styles = len(styles) > 0
		d.rebuild(ctx, s, began)
	})

	d.mu.Lock()
	a := d.app
	d.app, d.live = nil, nil
	d.mu.Unlock()
	if a != nil {
		if err := a.stop(o.StopTimeout); err != nil {
			d.log.Print(err)
		}
	}
	d.hub.close()
	unused.close()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	err = srv.Shutdown(shutdown)
	if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}
	err = errors.Join(<-watched, err)
	if d.stopped != nil && err == nil {
		return d.stopped // as is, not wrapped by errors.Join
	}
	if d.stopped != nil {
		return errors.Join(d.stopped, err)
	}
	return err
}

// Outside brings Run the files outside its Dir that changed. Vite's dev server watches them, as
// it loaded them, and the driver reports their changes and the restarts of the dev server from
// the goroutine that reads its answers. Changed and Restarted never block, so they never hold up
// that goroutine: they record what they heard for the next batch, or drop it while no Run runs,
// before Run starts and once it returned.
type Outside struct {
	mu   sync.Mutex
	root string   // real path of Dir while Run runs
	c    *changes // where Run collects changes, nil while no Run runs
}

// Changed records that the file at the absolute path file changed.
func (o *Outside) Changed(file string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.c == nil {
		return
	}
	if rel, err := filepath.Rel(o.root, file); err == nil {
		o.c.touch(filepath.ToSlash(rel))
	}
}

// Restarted records that Vite's dev server restarted, or tried to. A file outside Dir may have
// changed meanwhile with no event, so the next batch builds the SSR bundle again.
func (o *Outside) Restarted() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.c != nil {
		o.c.add(viteServer, "", "restarted")
	}
}

func (o *Outside) attach(root string, c *changes) {
	o.mu.Lock()
	o.root, o.c = root, c
	o.mu.Unlock()
}

func (o *Outside) detach() { o.attach("", nil) }

func script(source string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = io.WriteString(w, source)
	})
}

// dev is the state of one Run. Rebuilds and restarts happen on the loop goroutine, mu guards
// what the proxy and the exit watchers read.
type dev struct {
	o     Options
	addr  string        // where browsers connect
	first chan struct{} // closed once the first build ended, whether it worked or not
	// announced is set once a ready line named addr, on the loop goroutine.
	announced bool
	appAddr   string
	// reserved holds the port of appAddr until the app first starts, see Run, and held says so
	// to the proxy, on other goroutines.
	reserved net.Listener
	held     atomic.Bool
	b        builder
	hub      *hub
	log      *log.Logger
	nonce    string // makes versions unique across runs of tifa dev
	// embedded says which files the Go code embeds, as the last analysis that worked saw it. Nil
	// before the first one.
	embedded atomic.Pointer[func(string) bool]
	// public is the folder of static files as the last analysis that worked saw it. Nil before the
	// first one.
	public atomic.Pointer[string]
	// reads says which files the last SSR bundle read, see Pipeline.Reads. Nil before the first.
	reads atomic.Pointer[func(string) bool]
	// plain says which stylesheets the last SSR bundle leaves alone, see Pipeline.PlainStyles. Nil
	// before the first.
	plain atomic.Pointer[func(string) bool]
	// browser keeps the errors pages reported since the last build started.
	browser deverrors.BrowserErrors
	// pages keeps the pages that loaded in a browser since the last build started.
	pages deverrors.Pages

	mu       sync.Mutex
	gen      int    // generation of the newest app started
	serving  string // version of the newest app started, the one that answers requests
	app      *app   // the application process, nil when none runs
	live     *app   // app once it listens, its exit from then on is a crash
	downErr  error  // why no application runs and none will until the next build
	rendered int    // the count of builds served, see status
	// reloads counts the times the app loaded new content in place, which gives open pages a new
	// version, so that they reload.
	reloads int
	// bundling is closed once the rebuild of the SSR bundle that runs now has an app serving it,
	// nil when none runs.
	bundling chan struct{}
	// building is closed once the rebuild that runs now ended, nil when none runs.
	building chan struct{}
	// started counts the rebuilds started, the first build included.
	started int
	// end ends Run with a *Stop that a step returned, and stopped keeps it for Run to return. Both
	// are used on the goroutine of the rebuilds only.
	end     func(*Stop)
	stopped *Stop
	// done is closed once Run stops: no rebuild comes after that.
	done <-chan struct{}
	// sync returns once the watcher handled the changes made before it was called, and changes
	// holds those not yet in a rebuild, see watcher.sync and changes.outstanding.
	sync    func(context.Context)
	changes *changes
}

// publicDir returns the public folder, empty before the first analysis or when there is none.
func (d *dev) publicDir() string {
	if p := d.public.Load(); p != nil {
		return *p
	}
	return ""
}

// isEmbedded reports whether the Go code embeds the file rel, as the last analysis that worked saw it.
func (d *dev) isEmbedded(rel string) bool {
	embedded := d.embedded.Load()
	return embedded != nil && (*embedded)(rel)
}

// readsFile reports whether the last SSR bundle read the file rel.
func (d *dev) readsFile(rel string) bool {
	reads := d.reads.Load()
	return reads != nil && (*reads)(rel)
}

// plainStyle reports whether an edit of the stylesheet rel leaves the last SSR bundle as it is.
func (d *dev) plainStyle(rel string) bool {
	plain := d.plain.Load()
	return plain != nil && (*plain)(rel)
}

// watchRules returns the rule of the files the watcher keeps in its snapshot besides those of a
// type plan knows, as the last analysis and the last bundle left them: the files the Go code
// embeds, the public files, and the files the SSR bundle read. The watcher keeps those, and no
// other file of the root.
func (d *dev) watchRules() func(rel string) bool {
	embedded, reads, public := d.embedded.Load(), d.reads.Load(), d.publicDir()
	return func(rel string) bool {
		return embedded != nil && (*embedded)(rel) || inPublic(public, rel) || reads != nil && (*reads)(rel)
	}
}

// buildState returns the count of rebuilds started and a channel that is closed once the one that
// runs now ended, nil when none runs.
func (d *dev) buildState() (int, chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.started, d.building
}

// appPID is the process ID of the app that runs now, 0 when none does.
func (d *dev) appPID() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.app == nil {
		return 0
	}
	return d.app.cmd.Process.Pid
}

// busy returns a channel that is closed once the SSR bundle being rebuilt is served, nil when
// no rebuild of it runs.
func (d *dev) busy() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bundling
}

// version returns the version of the app that answers requests now, empty before the first one.
func (d *dev) version() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.serving
}

// build returns the version and the count of builds served (see status).
func (d *dev) build() (string, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.serving, d.rendered
}

// timing is the Server-Timing value of the build that answers requests now.
func (d *dev) timing() string { return devTiming(d.build()) }

// down tells the proxy not to wait for an application, and why.
func (d *dev) down() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.downErr
}

// fail shows err in the browser under title. The version stays, so pages do not reload.
// Without a running application, the proxy answers with err instead of waiting.
func (d *dev) fail(title string, err error) {
	d.mu.Lock()
	if d.app == nil {
		d.downErr = err
	}
	d.hub.publishError(title, explain(err))
	d.mu.Unlock()
	d.log.Printf("%s: %v", strings.ToLower(title), err)
}

// rebuild runs the steps, restarts the application and tells the browsers to reload. When only
// the bundle was rebuilt, the running application loads it instead of restarting, so its state
// stays. Vite has updated the pages already and they stay too: the version stays the same, and
// only the server render changes. New content is loaded in place too, and open pages reload, as
// Vite knows nothing of it.
//
// Page requests wait for the end of a rebuild that makes a new SSR bundle, from the moment the
// bundle is known to be needed: at the start, also for a bundle a failed rebuild left undone, or
// once the analysis finds a new route manifest, before code generation. began is called once a
// rebuild that bundles from the start holds them, before anything else runs: until then they wait
// for the changes, see changes.pending.
func (d *dev) rebuild(ctx context.Context, s steps, began func()) {
	if s == (steps{}) {
		return
	}
	start := time.Now()
	building := make(chan struct{})
	d.mu.Lock()
	d.building = building
	d.started++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.building = nil
		d.mu.Unlock()
		close(building)
	}()
	var done chan struct{}
	holdPages := func() {
		if done == nil {
			done = make(chan struct{})
			d.mu.Lock()
			d.bundling = done
			d.mu.Unlock()
		}
	}
	defer func() {
		if done != nil {
			d.mu.Lock()
			d.bundling = nil
			d.mu.Unlock()
			close(done)
		}
	}()
	if d.b.bundlesFirst(s) {
		holdPages()
	}
	began()
	// What failed before this build may be fixed by it.
	d.forgetErrors(ctx)
	ran, err := d.b.build(ctx, s, holdPages)
	if err != nil {
		var stop *Stop
		if errors.As(err, &stop) {
			d.end(stop)
			return
		}
		if ctx.Err() == nil {
			d.fail("Build failed", err)
		}
		return
	}
	if ran == (steps{styles: true}) && d.running() {
		// The app keeps the SSR bundle it has, and Vite updates the stylesheets of open pages.
	} else if ran.inPlace() && d.running() {
		if err := d.reload(ctx, ran.bundle, ran.content); err != nil {
			if ctx.Err() == nil {
				title := "The app did not load the new server render"
				if errors.As(err, new(contentError)) {
					title = "The app did not load the content"
				}
				d.fail(title, err)
			}
			return
		}
		if ran.content {
			d.mu.Lock()
			d.reloads++
			d.serving = d.nonce + "-" + strconv.Itoa(d.gen) + "." + strconv.Itoa(d.reloads)
			d.mu.Unlock()
			d.contentLoaded()
		}
	} else if err := d.restart(ctx, d.version() == "" || ran != steps{bundle: true} && ran != steps{styles: true}); err != nil {
		if ctx.Err() == nil {
			d.fail("The app did not start", err)
		}
		return
	} else {
		// The app read the content when it started.
		d.contentLoaded()
	}
	d.mu.Lock()
	d.rendered++
	d.hub.publish(status{Version: d.serving, Render: d.rendered})
	d.mu.Unlock()
	took := time.Since(start).Round(time.Millisecond)
	if !d.announced {
		// The address is printed when tifa dev starts, before the output of a long first build.
		d.announced = true
		d.log.Printf("ready in %s, open http://%s", took, d.addr)
		return
	}
	d.log.Printf("ready in %s", took)
}

// contentLoaded tells the pipeline that the app loaded the last content. Files that stay are no
// error of the build.
func (d *dev) contentLoaded() {
	if err := d.b.p.ContentLoaded(); err != nil {
		d.log.Printf("removing the files of old content: %v", err)
	}
}

// running reports whether an application listens.
func (d *dev) running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.live != nil
}

// contentError is the error of a reload whose content the app did not load, such as an entry
// that fails Validate.
type contentError struct{ error }

// reload asks the running application to load the rebuilt SSR bundle, the new content or both,
// see server.DevMain. It keeps running with its state. An error from the content is a
// contentError.
func (d *dev) reload(ctx context.Context, bundle, content bool) error {
	ctx, cancel := context.WithTimeout(ctx, d.o.ProxyWait)
	defer cancel()
	q := url.Values{}
	if bundle {
		q.Set("bundle", "1")
	}
	if content {
		q.Set("content", "1")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+d.appAddr+reloadPath+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		err := errors.New(strings.TrimSpace(string(body)))
		if resp.Header.Get(reloadFailedHeader) == "content" {
			return contentError{err}
		}
		return fmt.Errorf("%s: %w", resp.Status, err)
	}
	return nil
}

// restart stops the running application and starts the new build, waiting until it listens.
// With reload the new app gets a new version, which reloads open pages.
func (d *dev) restart(ctx context.Context, reload bool) error {
	d.mu.Lock()
	old := d.app
	d.app, d.live, d.downErr = nil, nil, nil
	d.mu.Unlock()
	if old != nil {
		if err := old.stop(d.o.StopTimeout); err != nil {
			d.log.Print(err)
		}
	}
	if d.reserved != nil {
		// Closed first: a request that connected to the held port would get a reset, not a refusal.
		d.reserved.Close()
		d.reserved = nil
		d.held.Store(false)
	}
	a, err := startApp(d.o.App, d.o.Dir, d.appAddr, d.o.Stdout, d.o.Stderr)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.gen++
	a.gen = d.gen
	d.app = a
	if reload {
		d.serving = d.nonce + "-" + strconv.Itoa(d.gen)
	}
	d.mu.Unlock()
	go d.watchExit(a)
	if err := a.waitReady(ctx, d.appAddr, d.o.ProxyWait); err != nil {
		d.mu.Lock()
		d.app = nil
		d.mu.Unlock()
		if stopErr := a.stop(d.o.StopTimeout); stopErr != nil {
			d.log.Print(stopErr)
		}
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-a.done:
		d.app = nil
		return a.exitError()
	default:
		d.live = a
		return nil
	}
}

// watchExit reports an application that exits while it serves. Exits before it listens are
// reported by restart, exits after a stop are expected. The check and the report happen under
// d.mu, so the exit of an app that a newer generation replaced is dropped.
func (d *dev) watchExit(a *app) {
	<-a.done
	err := a.exitError()
	d.mu.Lock()
	crashed := a.gen == d.gen && d.live == a
	if crashed {
		d.app, d.live, d.downErr = nil, nil, err
		d.hub.publishError("The app stopped", explain(err))
	}
	d.mu.Unlock()
	if crashed {
		d.log.Printf("the app stopped: %v", err)
	}
}

// unusedConns keeps the connections that have not carried a request yet. Browsers open spare
// ones, and http.Server.Shutdown waits up to 5s for each before it counts it as idle.
type unusedConns struct {
	mu     sync.Mutex
	m      map[net.Conn]struct{}
	closed bool // a connection that arrives later is closed on arrival
}

func (u *unusedConns) track(c net.Conn, st http.ConnState) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if st == http.StateNew {
		if u.closed {
			// The server took it from the listener after close ran, and Shutdown would wait for it.
			c.Close()
			return
		}
		u.m[c] = struct{}{}
	} else {
		delete(u.m, c)
	}
}

// close closes them, so the shutdown waits only for the requests in flight.
func (u *unusedConns) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed = true
	for c := range u.m {
		c.Close()
	}
}

// pageLoad reports whether r is the browser loading a page: a GET or HEAD that accepts HTML.
func pageLoad(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	for _, accept := range r.Header.Values("Accept") {
		if strings.Contains(accept, "text/html") {
			return true
		}
	}
	return false
}
