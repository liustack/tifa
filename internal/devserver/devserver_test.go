package devserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liustack/tifa/js"
)

// buildPipeline is a Pipeline for Run: GoBuild writes "build N" to the file the fake app serves,
// Bundle writes "bundle N" to the file the fake app loads as its SSR bundle, or "broken".
type buildPipeline struct {
	versionFile string
	bundleFile  string
	bundles     int
	broken      bool
	mu          sync.Mutex
	calls       []string
	builds      int
	fail        string
	// bundling, when set, gets a channel each Bundle waits on until the test closes it.
	bundling chan chan struct{}
	manifest string // what Analyze returns, "routes" when empty
	// embedded tells which files the program embeds, nothing when nil.
	embedded func(string) bool
	// reads tells which files the SSR bundle read, nothing when nil.
	reads func(string) bool
	// plain tells which stylesheets the SSR bundle takes for their side effect alone, none when nil.
	plain func(string) bool
	// public is what Public returns, guarded by mu.
	public string
	// warnings is what Warnings returns, guarded by mu.
	warnings []string
	// contentFile is the file the fake app reads its content from, which Content writes
	// "content N" into, or "invalid" with invalid set. hasContent is what HasContent returns.
	contentFile string
	contents    int
	invalid     bool
	hasContent  bool
	// loaded records the number of Contents at each ContentLoaded.
	loaded []int
	// stop, when set, is what Analyze returns, wrapped as a step does.
	stop *Stop
}

func (p *buildPipeline) step(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, name)
	if p.fail == name {
		return fmt.Errorf("%s: app/store.go:3:2: undefined: x", strings.ToLower(name))
	}
	switch name {
	case "GoBuild":
		p.builds++
		return os.WriteFile(p.versionFile, []byte(fmt.Sprintf("build %d", p.builds)), 0o644)
	case "Content":
		p.contents++
		content := fmt.Sprintf("content %d", p.contents)
		if p.invalid {
			content = "invalid"
		}
		return os.WriteFile(p.contentFile, []byte(content), 0o644)
	case "Bundle":
		p.bundles++
		bundle := fmt.Sprintf("bundle %d", p.bundles)
		if p.broken {
			bundle = "broken"
		}
		return os.WriteFile(p.bundleFile, []byte(bundle), 0o644)
	}
	return nil
}

// took returns the steps run since the last call.
func (p *buildPipeline) took() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	calls := p.calls
	p.calls = nil
	return calls
}

func (p *buildPipeline) setFail(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = name
}

func (p *buildPipeline) Analyze(context.Context) (string, error) {
	p.mu.Lock()
	manifest := cmp.Or(p.manifest, "routes")
	stop := p.stop
	p.mu.Unlock()
	if stop != nil {
		p.step("Analyze")
		return "", fmt.Errorf("the check before the analysis: %w", stop)
	}
	return manifest, p.step("Analyze")
}
func (p *buildPipeline) Generate(context.Context) error { return p.step("Generate") }
func (p *buildPipeline) Embedded() func(string) bool {
	if p.embedded == nil {
		return func(string) bool { return false }
	}
	return p.embedded
}
func (p *buildPipeline) Bundle(context.Context, []string) (string, error) {
	p.mu.Lock()
	bundling := p.bundling
	p.mu.Unlock()
	if bundling != nil {
		release := make(chan struct{})
		bundling <- release
		<-release
	}
	return "", p.step("Bundle")
}
func (p *buildPipeline) GoBuild(context.Context) error { return p.step("GoBuild") }
func (p *buildPipeline) Content(context.Context, bool, []string) (string, error) {
	return "", p.step("Content")
}
func (p *buildPipeline) HasContent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hasContent
}
func (p *buildPipeline) HasPages() bool { return true }
func (p *buildPipeline) Warnings() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.warnings)
}
func (p *buildPipeline) ContentLoaded() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loaded = append(p.loaded, p.contents)
	return nil
}
func (p *buildPipeline) PollFiles(context.Context) (bool, error) {
	return true, p.step("PollFiles")
}

type devRun struct {
	dir     string
	url     string
	p       *buildPipeline
	out     *syncBuffer
	events  *eventStream
	outside *Outside // Options.Outside
	// stop cancels Run and returns what it returned, or an error when it did not return within
	// 10s. Later calls return the same.
	stop func() error
	// ended is closed once Run returned.
	ended chan struct{}
	// allowed is an error Run may return without failing the test.
	allowed error
}

// startDev runs Run on a small app with the fake pipeline and the fake app until the test ends.
func startDev(t *testing.T, failFirst string, setup ...func(*buildPipeline)) *devRun {
	t.Helper()
	return startDevWith(t, failFirst, nil, setup...)
}

// startDevWith is startDev with options, when not nil, changing the Options of Run.
func startDevWith(t *testing.T, failFirst string, options func(*Options), setup ...func(*buildPipeline)) *devRun {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "app/store.go", "package app")
	writeFile(t, dir, "app/list/route.tsx", "export {}")
	versionFile := filepath.Join(t.TempDir(), "version")
	t.Setenv("TIFA_FAKE_APP_VERSION", versionFile)
	bundleFile := filepath.Join(t.TempDir(), "bundle")
	t.Setenv("TIFA_FAKE_APP_BUNDLE", bundleFile)
	contentFile := filepath.Join(t.TempDir(), "content")
	t.Setenv("TIFA_FAKE_APP_CONTENT", contentFile)
	p := &buildPipeline{versionFile: versionFile, bundleFile: bundleFile, contentFile: contentFile, fail: failFirst}
	for _, f := range setup {
		f(p)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	outside := &Outside{}
	o := Options{
		Outside:     outside,
		Dir:         dir,
		App:         fakeAppCommand(t),
		Pipeline:    p,
		Debounce:    20 * time.Millisecond,
		StopTimeout: 5 * time.Second,
		ProxyWait:   10 * time.Second,
		Stdout:      out,
		Stderr:      out,
	}
	if options != nil {
		options(&o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	var result error
	go func() {
		result = Run(ctx, ln, o)
		close(ended)
	}()
	var once sync.Once
	var runErr error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case <-ended:
				runErr = result
			case <-time.After(10 * time.Second):
				runErr = errors.New("Run did not return within 10s after cancel")
			}
		})
		return runErr
	}
	d := &devRun{dir: dir, url: "http://" + ln.Addr().String(), p: p, out: out, outside: outside, stop: stop, ended: ended}
	t.Cleanup(func() {
		if err := stop(); err != nil && (d.allowed == nil || !errors.Is(err, d.allowed)) {
			t.Errorf("Run: %v", err)
		}
	})
	d.events = connectEvents(t, d.url+eventsPath)
	return d
}

// waitStatus reads events until one matches.
func (d *devRun) waitStatus(t *testing.T, match func(status) bool) status {
	t.Helper()
	for {
		if st := d.events.next(t); match(st) {
			return st
		}
	}
}

func (d *devRun) waitVersionAfter(t *testing.T, prev string) string {
	t.Helper()
	return d.waitStatus(t, func(st status) bool { return st.Version != prev && st.Error == "" }).Version
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func expectSteps(t *testing.T, p *buildPipeline, want ...string) {
	t.Helper()
	if got := p.took(); !slices.Equal(got, want) {
		t.Fatalf("pipeline ran %v, want %v", got, want)
	}
}

func expectPage(t *testing.T, url, want string) {
	t.Helper()
	if status, body := get(t, url); status != 200 || body != want {
		t.Fatalf("got %d %q, want 200 %q", status, body, want)
	}
}

// expectVersion checks that the page names the build that served it.
func expectVersion(t *testing.T, url, version string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, want := resp.Header.Get("Server-Timing"), `tifa-dev;desc="`+version+`", tifa-dev-render;desc="`; !strings.HasPrefix(got, want) {
		t.Fatalf("Server-Timing %q, want it to start with %q", got, want)
	}
}

// expectTiming checks that the page names the build and the count of builds that served it.
func expectTiming(t *testing.T, url string, st status) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, want := resp.Header.Get("Server-Timing"), fmt.Sprintf(`tifa-dev;desc="%s", tifa-dev-render;desc="%d"`, st.Version, st.Render); got != want {
		t.Fatalf("Server-Timing %q, want %q", got, want)
	}
}

func TestRunRebuildsAndKeepsTheOldAppOnFailure(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	expectSteps(t, d.p, "Analyze", "Generate", "Bundle", "GoBuild")
	expectPage(t, d.url+"/", "build 1")
	expectVersion(t, d.url+"/", v1)

	writeFile(t, d.dir, "app/store.go", "package app // body edited")
	v2 := d.waitVersionAfter(t, v1)
	expectSteps(t, d.p, "Analyze", "GoBuild")
	expectPage(t, d.url+"/", "build 2")
	expectVersion(t, d.url+"/", v2)

	// Vite updates the open pages after a front end change, so the version stays and they do not
	// reload. Only the server render changes.
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 1")
	d.waitStatus(t, func(st status) bool { return st.Version == v2 && st.Error == "" })
	expectSteps(t, d.p, "Bundle")
	expectPage(t, d.url+"/", "build 2")
	v3 := v2

	d.p.setFail("GoBuild")
	writeFile(t, d.dir, "app/store.go", "package app // broken")
	failed := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	want := status{Version: v3, Render: 3, Title: "Build failed", Error: "go build: gobuild: app/store.go:3:2: undefined: x"}
	if failed != want {
		t.Fatalf("got %+v, want %+v", failed, want)
	}
	expectPage(t, d.url+"/", "build 2") // the old app still answers
	if st := connectEvents(t, d.url+eventsPath).next(t); st != want {
		t.Fatalf("a new connection got %+v, want the current error %+v", st, want)
	}

	d.p.setFail("")
	writeFile(t, d.dir, "app/store.go", "package app // fixed")
	d.waitVersionAfter(t, v3)
	expectPage(t, d.url+"/", "build 3")
}

// The app runs in the app directory, wherever tifa dev was started, so files it opens by a
// relative path, such as app.db, land there as they do for the built program run from it.
func TestRunStartsTheAppInTheAppDirectory(t *testing.T) {
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	want, err := filepath.EvalSymlinks(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	status, wd := get(t, d.url+"/cwd")
	if got, err := filepath.EvalSymlinks(wd); status != 200 || err != nil || got != want {
		t.Fatalf("the app runs in %q (%d, %v), want %q", wd, status, err, want)
	}
}

// A page requested while the SSR bundle is rebuilt waits for the app that serves the new one, so
// it never shows the old server render.
func TestRunHoldsPagesWhileBundling(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	bundling := make(chan chan struct{})
	d.p.mu.Lock()
	d.p.bundling = bundling
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	var release chan struct{}
	select {
	case release = <-bundling:
	case <-time.After(5 * time.Second):
		t.Fatal("no bundle within 5s")
	}
	answered := make(chan string, 1)
	go func() {
		resp, err := http.Get(d.url + "/bundle")
		if err != nil {
			answered <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			answered <- err.Error()
			return
		}
		answered <- string(body)
	}()
	select {
	case got := <-answered:
		t.Fatalf("a request during the bundle step got %q before the bundle finished", got)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case got := <-answered:
		if got != "bundle 2" {
			t.Fatalf("the held request got %q, want the new bundle", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request still waits 5s after the bundle")
	}
	d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
	expectSteps(t, d.p, "Bundle")
}

// A page requested right after a save, before the files went quiet and the rebuild started, waits
// for the rebuild too. The browser reloads as soon as Vite sees the save, which can be before
// tifa dev batches it, and an old server render then fails to hydrate with the new modules.
func TestRunHoldsPagesRightAfterASave(t *testing.T) {
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	expectPage(t, d.url+"/bundle", "bundle 1")
	for i := 2; i <= 4; i++ {
		writeFile(t, d.dir, "app/list/route.tsx", fmt.Sprintf("export const x = %d", i))
		expectPage(t, d.url+"/bundle", fmt.Sprintf("bundle %d", i))
	}
}

// A page request that waits for a save to go into a rebuild ends when tifa dev stops, as no
// rebuild comes, so the stop does not wait for it.
func TestRunEndsWaitingRequestsWhenItStops(t *testing.T) {
	d := startDevWith(t, "", func(o *Options) { o.Debounce = time.Hour })
	d.waitVersionAfter(t, "")
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	answered := make(chan int, 1)
	go func() {
		resp, err := http.Get(d.url + "/bundle")
		if err != nil {
			answered <- 0
			return
		}
		resp.Body.Close()
		answered <- resp.StatusCode
	}()
	select {
	case status := <-answered:
		t.Fatalf("answered %d before the save went into a rebuild", status)
	case <-time.After(200 * time.Millisecond):
	}
	start := time.Now()
	if err := d.stop(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("stopping took %v", took)
	}
	select {
	case status := <-answered:
		if status != http.StatusServiceUnavailable {
			t.Fatalf("the waiting request got %d, want 503", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting request was not answered after the stop")
	}
}

// A request that waits for the app to listen, such as one that came while the app restarts,
// ends when tifa dev stops, as no app comes, so the stop does not wait for it. A request let go
// by a rebuild that ended as tifa dev stopped gets here too.
func TestRunEndsRequestsWaitingForTheAppWhenItStops(t *testing.T) {
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	// The app the Go change starts listens only once it is stopped or after a minute.
	t.Setenv("TIFA_FAKE_APP_LISTEN_DELAY", "1m")
	writeFile(t, d.dir, "app/store.go", "package app // edited")
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(d.out.String(), "shutdown done") {
		if time.Now().After(deadline) {
			t.Fatalf("the old app did not stop:\n%s", d.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopped := make(chan error, 1)
	var once sync.Once
	testHookRetry = func() { once.Do(func() { go func() { stopped <- d.stop() }() }) }
	defer func() { testHookRetry = nil }()
	answered := make(chan int, 1)
	go func() {
		resp, err := http.Get(d.url + "/")
		if err != nil {
			answered <- 0
			return
		}
		resp.Body.Close()
		answered <- resp.StatusCode
	}()
	select {
	case status := <-answered:
		if status != http.StatusServiceUnavailable {
			t.Fatalf("the request got %d, want 503", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request still waits for the app 5s after tifa dev began to stop")
	}
	if err := <-stopped; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A Go change whose analysis finds a new route manifest rebuilds the SSR bundle too. Page
// requests wait for it as soon as the bundle step is known, as they do for a front end change.
func TestRunHoldsPagesWhileTheAnalysisAddsABundle(t *testing.T) {
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	d.p.took()
	bundling := make(chan chan struct{})
	d.p.mu.Lock()
	d.p.bundling = bundling
	d.p.manifest = "routes 2"
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/store.go", "package app // a new route")
	var release chan struct{}
	select {
	case release = <-bundling:
	case <-time.After(5 * time.Second):
		t.Fatal("no bundle within 5s")
	}
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	answered := make(chan string, 1)
	go func() {
		resp, err := http.Get(d.url + "/")
		if err != nil {
			answered <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		answered <- string(body)
	}()
	select {
	case got := <-answered:
		t.Fatalf("a request during the bundle step got %q before the rebuild finished", got)
	case <-time.After(200 * time.Millisecond):
	}
	free()
	select {
	case got := <-answered:
		if got != "build 2" {
			t.Fatalf("the held request got %q, want the new build", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request still waits 5s after the bundle")
	}
	expectSteps(t, d.p, "Analyze", "Generate", "Bundle", "GoBuild")
}

// A file outside the app that Vite's dev server watches, such as a package of the workspace,
// arrives through Options.Outside and rebuilds the SSR bundle. Vite watches it because a module
// loaded it, so it does whatever its name: also a text file imported with ?raw.
func TestRunRebuildsForFilesOutsideTheApp(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	parent, err := filepath.EvalSymlinks(filepath.Dir(d.dir)) // Vite names files by their real path
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"card.tsx", "value.txt"} {
		d.outside.Changed(filepath.Join(parent, "shared", name))
		d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
		expectSteps(t, d.p, "Bundle")
		if !strings.Contains(d.out.String(), "../shared/"+name+" modified") {
			t.Fatalf("the log does not name the file:\n%s", d.out.String())
		}
	}
}

// A restart of Vite's dev server arrives through Options.Outside and rebuilds the SSR bundle: a
// file outside the app may have changed while the dev server restarted, with no event.
func TestRunRebuildsAfterViteRestarts(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	d.outside.Restarted()
	d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
	expectSteps(t, d.p, "Bundle")
	if !strings.Contains(d.out.String(), "Vite's dev server restarted") {
		t.Fatalf("the log does not say why:\n%s", d.out.String())
	}
}

// When the system runs out of watches, tifa dev polls and tells Vite's dev server to poll too.
func TestRunTellsViteToPollWhenOutOfWatches(t *testing.T) {
	outErr := outOfWatchesErrors(t)[0]
	newFSWatcher = func() (*systemWatcher, error) { return nil, outErr }
	defer func() { newFSWatcher = newSystemWatcher }()
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(d.out.String(), "Vite's dev server polls the files too") {
		if time.Now().After(deadline) {
			t.Fatalf("Vite's dev server was not told to poll:\n%s", d.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls := d.p.took(); !slices.Contains(calls, "PollFiles") {
		t.Fatalf("pipeline ran %v, want PollFiles among them", calls)
	}
}

// After a rebuild of the SSR bundle alone, the running app loads the new bundle: no restart, so
// OnStart does not run again and its state stays. A bundle the app cannot load shows the error,
// and the app keeps serving the bundle it has.
func TestRunReloadsTheBundleWithoutARestart(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	_, pid := get(t, d.url+"/pid")
	expectPage(t, d.url+"/bundle", "bundle 1")

	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
	expectSteps(t, d.p, "Bundle")
	expectPage(t, d.url+"/bundle", "bundle 2")
	expectPage(t, d.url+"/pid", pid)

	d.p.mu.Lock()
	d.p.broken = true
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 3")
	failed := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if failed.Version != v1 || failed.Title != "The app did not load the new server render" || !strings.Contains(failed.Error, "SyntaxError: the bundle is broken") {
		t.Fatalf("got %+v", failed)
	}
	expectPage(t, d.url+"/bundle", "bundle 2")
	expectPage(t, d.url+"/pid", pid)

	d.p.mu.Lock()
	d.p.broken = false
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 4")
	d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
	expectPage(t, d.url+"/bundle", "bundle 4")
	expectPage(t, d.url+"/pid", pid)
	if strings.Contains(d.out.String(), "shutdown done") {
		t.Fatalf("the app was restarted:\n%s", d.out.String())
	}
}

// A change under content/ runs the content step alone, and the running app loads the new content
// in place: no go build and no restart. Open pages reload, as Vite knows nothing of the content.
// Content the app does not load shows the error, the app keeps the content it has, and a fix
// clears the error.
func TestRunReloadsTheContentWithoutARestart(t *testing.T) {
	d := startDev(t, "", func(p *buildPipeline) { p.hasContent = true })
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	_, pid := get(t, d.url+"/pid")
	expectPage(t, d.url+"/content", "content 1")

	writeFile(t, d.dir, "content/blog/en/a.md", "---\ntitle: A\n---\n")
	v2 := d.waitVersionAfter(t, v1)
	expectSteps(t, d.p, "Content")
	expectPage(t, d.url+"/content", "content 2")
	expectPage(t, d.url+"/pid", pid)

	d.p.mu.Lock()
	d.p.invalid = true
	d.p.mu.Unlock()
	writeFile(t, d.dir, "content/blog/en/a.md", "---\ntitle: \n---\n")
	failed := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if failed.Version != v2 || failed.Title != "The app did not load the content" || !strings.Contains(failed.Error, "Validate: title must not be empty") {
		t.Fatalf("got %+v", failed)
	}
	expectPage(t, d.url+"/content", "content 2")

	d.p.mu.Lock()
	d.p.invalid = false
	d.p.mu.Unlock()
	writeFile(t, d.dir, "content/blog/en/a.md", "---\ntitle: B\n---\n")
	d.waitVersionAfter(t, v2)
	expectPage(t, d.url+"/content", "content 4")
	expectPage(t, d.url+"/pid", pid)
	if strings.Contains(d.out.String(), "shutdown done") {
		t.Fatalf("the app was restarted:\n%s", d.out.String())
	}

	// A Go change analyzes, converts and builds, and the new app reads the content at start.
	d.p.took()
	writeFile(t, d.dir, "content.go", "package app")
	d.waitStatus(t, func(st status) bool { return st.Render == 4 })
	expectSteps(t, d.p, "Analyze", "Content", "GoBuild")
	expectPage(t, d.url+"/content", "content 5")

	// The pipeline hears of each content the app loaded, at a start or in place, and not of the
	// one it refused.
	d.p.mu.Lock()
	loaded := slices.Clone(d.p.loaded)
	d.p.mu.Unlock()
	if want := []int{1, 2, 4, 5}; !slices.Equal(loaded, want) {
		t.Errorf("ContentLoaded after Content %v, want %v", loaded, want)
	}
}

// Each answer and the dev client name the version and how many builds have been served. The
// error page of a failed render watches the count, so it reloads after a fix that keeps the
// version, such as one in TSX.
func TestRunCountsTheBuildsServed(t *testing.T) {
	d := startDev(t, "")
	first := d.waitStatus(t, func(st status) bool { return st.Version != "" && st.Error == "" })
	if first.Render != 1 {
		t.Fatalf("first build: %+v", first)
	}
	expectTiming(t, d.url+"/", first)
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	bundled := d.waitStatus(t, func(st status) bool { return st.Render == 2 })
	if bundled.Version != first.Version || bundled.Error != "" {
		t.Fatalf("after a TSX change: %+v", bundled)
	}
	expectTiming(t, d.url+"/", bundled)
	writeFile(t, d.dir, "app/store.go", "package app // restart me")
	restarted := d.waitStatus(t, func(st status) bool { return st.Render == 3 })
	if restarted.Version == first.Version || restarted.Error != "" {
		t.Fatalf("after a Go change: %+v", restarted)
	}
	expectTiming(t, d.url+"/", restarted)
	if _, body := get(t, d.url+clientPath); !strings.HasPrefix(body, fmt.Sprintf("window.__tifaDevServed = %q;\nwindow.__tifaDevRendered = 3;\n", restarted.Version)) {
		t.Errorf("client.js starts %.80q", body)
	}
	// A failed build keeps both.
	d.p.setFail("GoBuild")
	writeFile(t, d.dir, "app/store.go", "package app // broken")
	if failed := d.waitStatus(t, func(st status) bool { return st.Error != "" }); failed.Version != restarted.Version || failed.Render != 3 {
		t.Fatalf("after a failed build: %+v", failed)
	}
}

func TestRunReportsTheAppStopping(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	if resp, err := http.Get(d.url + "/exit"); err == nil {
		resp.Body.Close() // the proxy answers 502 for the dropped connection
	}
	st := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if st.Version != v1 || st.Title != "The app stopped" || !strings.Contains(st.Error, "exit status 3") || !strings.Contains(st.Error, "fatal: the disk is full") {
		t.Fatalf("got %+v", st)
	}
	// With no app to wait for, the proxy answers at once with the error.
	if status, body := get(t, d.url+"/"); status != http.StatusBadGateway || !strings.Contains(body, "exit status 3") || !strings.Contains(body, "fatal: the disk is full") {
		t.Fatalf("got %d %q", status, body)
	}
	if strings.Count(d.out.String(), "fatal: the disk is full") != 1 {
		t.Errorf("the terminal shows the output of the app other than once:\n%s", d.out.String())
	}
	writeFile(t, d.dir, "app/store.go", "package app // restart me")
	d.waitVersionAfter(t, v1)
	expectPage(t, d.url+"/", "build 2")
}

func TestRunRecoversFromAFailedFirstBuild(t *testing.T) {
	d := startDev(t, "Analyze")
	st := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if st.Version != "" || !strings.HasPrefix(st.Error, "static analysis: ") {
		t.Fatalf("got %+v", st)
	}
	if status, body := get(t, d.url+"/"); status != http.StatusBadGateway || !strings.Contains(body, "undefined: x") {
		t.Fatalf("got %d %q, want the build error at once", status, body)
	}
	d.p.setFail("")
	writeFile(t, d.dir, "app/store.go", "package app // fixed")
	d.waitVersionAfter(t, "")
	expectPage(t, d.url+"/", "build 1")
}

// A step that returns a *Stop ends Run instead of showing the error in the page: the app shuts
// down and Run returns the *Stop, for tifa dev to act on.
func TestRunEndsOnAStop(t *testing.T) {
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	stop := &Stop{Err: errors.New("Tifa changed from v0.1.0 to v0.2.0 while tifa dev ran")}
	d.allowed = stop
	d.p.mu.Lock()
	d.p.stop = stop
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/store.go", "package app // edited")
	select {
	case <-d.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not end after a step returned a *Stop")
	}
	if err := d.stop(); !errors.Is(err, stop) {
		t.Fatalf("Run returned %v, want the *Stop", err)
	}
	if !strings.Contains(d.out.String(), "shutdown done") {
		t.Fatalf("the app did not shut down cleanly, output %q", d.out.String())
	}
	if strings.Contains(d.out.String(), "build failed") {
		t.Fatalf("the *Stop was shown as a failed build:\n%s", d.out.String())
	}
}

// The overlay and the page say why the app did not start, as the app wrote it to stderr.
func TestRunShowsWhyTheAppDidNotStart(t *testing.T) {
	t.Setenv("TIFA_FAKE_APP_EXIT", "OnStart: database is down")
	d := startDev(t, "")
	st := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if st.Title != "The app did not start" || !strings.Contains(st.Error, "exit status 1") || !strings.Contains(st.Error, "fake app: OnStart: database is down") {
		t.Fatalf("got %+v", st)
	}
	if status, body := get(t, d.url+"/"); status != http.StatusBadGateway || !strings.Contains(body, "fake app: OnStart: database is down") {
		t.Fatalf("got %d %q", status, body)
	}
}

// While the first build runs there is no app to show. After a short wait, so a fast build
// shows the page itself, the browser gets a page that says so and reloads once the app runs.
// The first ready line names the address to open, the later ones do not.
func TestRunShowsAPageWhileTheFirstBuildRuns(t *testing.T) {
	defer func(wait time.Duration) { firstBuildWait = wait }(firstBuildWait)
	firstBuildWait = 50 * time.Millisecond
	bundling := make(chan chan struct{})
	d := startDev(t, "", func(p *buildPipeline) { p.bundling = bundling })
	var release chan struct{}
	select {
	case release = <-bundling:
	case <-time.After(5 * time.Second):
		t.Fatal("no bundle within 5s")
	}
	// Other requests, such as a script calling an API, wait for the app as they always did.
	type answer struct {
		status int
		body   string
	}
	others := make(chan answer, 2)
	for _, req := range []*http.Request{
		newRequest(t, "POST", d.url+"/", `{"n":1}`, "Content-Type", "application/json"),
		newRequest(t, "GET", d.url+"/", "", "Accept", "application/json"),
	} {
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				others <- answer{0, err.Error()}
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			others <- answer{resp.StatusCode, string(body)}
		}()
	}
	// A page the browser loads gets a page that reloads once the app runs.
	for _, method := range []string{"GET", "HEAD"} {
		start := time.Now()
		resp, err := http.DefaultClient.Do(newRequest(t, method, d.url+"/", "", "Accept", "text/html,application/xhtml+xml,*/*;q=0.8"))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || time.Since(start) > 3*time.Second ||
			method == "GET" && (!strings.Contains(string(body), "building the app for the first time") || !strings.Contains(string(body), clientPath)) {
			t.Fatalf("%s after %s: %d %v %q", method, time.Since(start), resp.StatusCode, resp.Header, body)
		}
	}
	select {
	case a := <-others:
		t.Fatalf("a request that is not a page was answered during the first build: %+v", a)
	case <-time.After(4 * firstBuildWait):
	}
	close(release)
	v1 := d.waitVersionAfter(t, "")
	for range 2 {
		if a := <-others; a.status != http.StatusOK || a.body != `{"n":1}` && a.body != "build 1" {
			t.Errorf("after the first build: %+v", a)
		}
	}
	expectPage(t, d.url+"/", "build 1")

	d.p.mu.Lock()
	d.p.bundling = nil
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	d.waitStatus(t, func(st status) bool { return st.Version == v1 && st.Error == "" })
	for deadline := time.Now().Add(5 * time.Second); strings.Count(d.out.String(), "ready in ") < 2; {
		if time.Now().After(deadline) {
			t.Fatalf("one ready line within 5s:\n%s", d.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(d.out.String(), ", open "+d.url+"\n"); n != 1 {
		t.Errorf("%d ready lines name the address:\n%s", n, d.out.String())
	}
}

func TestRunStopsTheAppWithAnInterrupt(t *testing.T) {
	var d *devRun
	t.Run("run", func(t *testing.T) {
		d = startDev(t, "")
		d.waitVersionAfter(t, "")
	}) // the subtest's cleanup stops Run
	if !strings.Contains(d.out.String(), "shutdown done") {
		t.Fatalf("the app did not shut down cleanly, output %q", d.out.String())
	}
}

func TestRunServesTheDevScripts(t *testing.T) {
	d := startDev(t, "")
	for path, want := range map[string]string{clientPath: js.DevClient, workerPath: js.DevWorker} {
		resp, err := http.Get(d.url + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if path == clientPath && !regexp.MustCompile(`^window.__tifaDevServed = "[^"]*";\nwindow.__tifaDevRendered = \d+;\n`).Match(body) {
			t.Errorf("client.js does not start with the served version: %.60q", body)
		}
		if !strings.HasSuffix(string(body), want) || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
			t.Errorf("%s: got %s with %d bytes", path, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestRunRefusesIncompleteOptions(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	err = Run(context.Background(), ln, Options{Dir: t.TempDir()})
	if err == nil || !errors.Is(err, errOptions) {
		t.Fatalf("got %v, want an options error", err)
	}
}

// Browsers open spare connections that may never carry a request. They do not hold up the
// stop: http.Server.Shutdown waits up to 5s for such a connection.
func TestRunStopsWithAnUnusedConnection(t *testing.T) {
	var stopping time.Time
	var conn net.Conn
	t.Cleanup(func() { // runs after the cleanup of startDev, which waits for Run
		if took := time.Since(stopping); took > 2*time.Second {
			t.Errorf("Run returned %s after the cancel", took.Round(time.Millisecond))
		}
		conn.Close()
	})
	d := startDev(t, "")
	d.waitVersionAfter(t, "")
	conn, err := net.Dial("tcp", strings.TrimPrefix(d.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopping = time.Now() })
}

func TestRunStopsWhenServingFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close() // Serve fails at once
	done := make(chan error, 1)
	go func() {
		done <- Run(t.Context(), ln, Options{Dir: t.TempDir(), App: []string{"unused"},
			Pipeline: &fakePipeline{fail: "Analyze"}, Stdout: io.Discard, Stderr: io.Discard})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "serving") {
			t.Fatalf("got %v, want the serve error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept running after the proxy stopped serving")
	}
}

// blockingPipeline is a buildPipeline whose step named block waits until the test releases it,
// then fails, which ends the rebuild.
type blockingPipeline struct {
	buildPipeline
	block   string
	entered chan struct{}
	release chan struct{}
}

func (p *blockingPipeline) wait(name string) error {
	if name != p.block {
		return nil
	}
	close(p.entered)
	<-p.release
	return errors.New("released")
}

func (p *blockingPipeline) Analyze(ctx context.Context) (string, error) {
	if err := p.wait("Analyze"); err != nil {
		return "", err
	}
	return p.buildPipeline.Analyze(ctx)
}

func (p *blockingPipeline) Generate(ctx context.Context) error {
	if err := p.wait("Generate"); err != nil {
		return err
	}
	return p.buildPipeline.Generate(ctx)
}

// Page requests wait from the moment a rebuild is known to make a new SSR bundle: once the
// analysis finds a new route manifest, before code generation, and from the start for a bundle
// that a failed rebuild left undone.
func TestRebuildHoldsPagesOnceABundleIsNeeded(t *testing.T) {
	for _, c := range []struct {
		name  string
		block string
		setup func(d *dev, p *blockingPipeline)
	}{
		{"new manifest", "Generate", func(d *dev, p *blockingPipeline) { p.manifest = "routes 2" }},
		{"bundle left undone", "Analyze", func(d *dev, p *blockingPipeline) {
			p.fail = "Bundle"
			d.rebuild(context.Background(), steps{bundle: true}, func() {})
			p.fail = ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &blockingPipeline{block: c.block, entered: make(chan struct{}), release: make(chan struct{})}
			p.versionFile = filepath.Join(t.TempDir(), "version")
			p.bundleFile = filepath.Join(t.TempDir(), "bundle")
			d := &dev{b: builder{p: p, manifest: "routes", log: func(string, ...any) {}}, hub: newHub(), log: log.New(io.Discard, "", 0)}
			c.setup(d, p)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				d.rebuild(ctx, steps{analyze: true, goBuild: true}, func() {})
				close(done)
			}()
			<-p.entered
			busy := d.busy()
			cancel()
			close(p.release)
			<-done
			if busy == nil {
				t.Fatalf("pages do not wait during %s, though the rebuild makes a new SSR bundle", c.block)
			}
		})
	}
}

// newRequest makes a request with a body (none when empty) and the header pairs.
func newRequest(t *testing.T, method, url, body string, header ...string) *http.Request {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return req
}

// Files the Go code embeds are part of the program. A markdown file that go:embed takes in
// builds and restarts the app when it changes, though no Go source changed.
func TestRunRebuildsWhenAnEmbeddedFileChanges(t *testing.T) {
	d := startDev(t, "", func(p *buildPipeline) {
		p.embedded = func(rel string) bool { return strings.HasPrefix(rel, "app/posts/") }
	})
	v1 := d.waitVersionAfter(t, "")
	expectSteps(t, d.p, "Analyze", "Generate", "Bundle", "GoBuild")

	// A new file the patterns take: the set of embedded files changes, so the analysis runs.
	writeFile(t, d.dir, "app/posts/a.md", "# A")
	v2 := d.waitVersionAfter(t, v1)
	expectSteps(t, d.p, "Analyze", "GoBuild")
	expectPage(t, d.url+"/", "build 2")

	// Edited, it only needs the build. The program reads the file when it is compiled.
	writeFile(t, d.dir, "app/posts/a.md", "# A edited")
	v3 := d.waitVersionAfter(t, v2)
	expectSteps(t, d.p, "GoBuild")
	expectPage(t, d.url+"/", "build 3")

	// A markdown file nothing embeds still triggers nothing.
	writeFile(t, d.dir, "README.md", "# readme")
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 1")
	d.waitStatus(t, func(st status) bool { return st.Version == v3 && st.Error == "" })
	expectSteps(t, d.p, "Bundle")
}

// The app reads .env when it starts, so a change of .env starts the app again and builds nothing.
func TestRunRestartsTheAppWhenDotenvChanges(t *testing.T) {
	d := startDev(t, "")
	v1 := d.waitVersionAfter(t, "")
	d.p.took()
	_, pid := get(t, d.url+"/pid")
	writeFile(t, d.dir, ".env", "SHOP_OPEN=1\n")
	d.waitVersionAfter(t, v1)
	expectSteps(t, d.p)
	if _, again := get(t, d.url+"/pid"); again == pid {
		t.Fatalf("the app still runs as %s", pid)
	}
}

func (p *buildPipeline) Public() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.public
}

func (p *buildPipeline) setPublic(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.public = dir
}

func (p *buildPipeline) Reads() func(string) bool {
	if p.reads == nil {
		return func(string) bool { return false }
	}
	return p.reads
}

func (p *buildPipeline) Styles(context.Context) error { return p.step("Styles") }

func (p *buildPipeline) PlainStyles() func(string) bool {
	if p.plain == nil {
		return func(string) bool { return false }
	}
	return p.plain
}

// An edit of a stylesheet the SSR bundle takes for its side effect alone runs the styles step and
// nothing else: the app keeps its bundle, does not restart, and open pages keep their version. A
// stylesheet that appears still bundles.
func TestRunChecksOnlyTheStylesForAStylesheetEdit(t *testing.T) {
	d := startDev(t, "", func(p *buildPipeline) {
		p.plain = func(rel string) bool { return rel == "app/site.css" }
	})
	first := d.waitStatus(t, func(st status) bool { return st.Version != "" && st.Error == "" })
	d.p.took()
	_, pid := get(t, d.url+"/pid")
	writeFile(t, d.dir, "app/site.css", "body { color: red }")
	d.waitStatus(t, func(st status) bool { return st.Render == first.Render+1 })
	expectSteps(t, d.p, "Bundle")
	expectPage(t, d.url+"/bundle", "bundle 2")

	writeFile(t, d.dir, "app/site.css", "body { color: blue }")
	styled := d.waitStatus(t, func(st status) bool { return st.Render == first.Render+2 })
	if styled.Version != first.Version || styled.Error != "" {
		t.Fatalf("after a stylesheet edit: %+v", styled)
	}
	expectSteps(t, d.p, "Styles")
	expectPage(t, d.url+"/bundle", "bundle 2")
	expectPage(t, d.url+"/pid", pid)
	if out := d.out.String(); !strings.Contains(out, "styles done in") || strings.Count(out, "ready in") != 3 {
		t.Fatalf("log:\n%s", out)
	}

	// A styles step that fails shows the error. While it shows, the next edit takes the bundle,
	// which clears it.
	d.p.setFail("Styles")
	writeFile(t, d.dir, "app/site.css", "body { color: }")
	failed := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if failed.Title != "Build failed" || !strings.Contains(failed.Error, "styles: ") {
		t.Fatalf("got %+v", failed)
	}
	d.p.setFail("")
	writeFile(t, d.dir, "app/site.css", "body { color: green }")
	d.waitStatus(t, func(st status) bool { return st.Error == "" && st.Version == first.Version })
	expectSteps(t, d.p, "Styles", "Bundle")
	expectPage(t, d.url+"/pid", pid)
}

// A stylesheet edit never hides an error a bundle would show again: while the app cannot load
// the SSR bundle, such an edit bundles and reloads, and the error stays.
func TestRunBundlesAStylesheetEditWhileAnErrorShows(t *testing.T) {
	d := startDev(t, "", func(p *buildPipeline) {
		p.plain = func(rel string) bool { return rel == "app/site.css" }
	})
	first := d.waitStatus(t, func(st status) bool { return st.Version != "" && st.Error == "" })
	v1 := first.Version
	writeFile(t, d.dir, "app/site.css", "body { color: red }")
	d.waitStatus(t, func(st status) bool { return st.Render == first.Render+1 })
	d.p.took()
	d.p.mu.Lock()
	d.p.broken = true
	d.p.mu.Unlock()
	writeFile(t, d.dir, "app/list/route.tsx", "export const x = 2")
	failed := d.waitStatus(t, func(st status) bool { return st.Error != "" })
	if failed.Title != "The app did not load the new server render" {
		t.Fatalf("got %+v", failed)
	}
	expectSteps(t, d.p, "Bundle")
	before := strings.Count(d.out.String(), "the app did not load the new server render")
	writeFile(t, d.dir, "app/site.css", "body { color: blue }")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		out := d.out.String()
		if strings.Count(out, "the app did not load the new server render") > before || strings.Count(out, "ready in") > 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stylesheet edit did not rebuild:\n%s", out)
		}
	}
	expectSteps(t, d.p, "Bundle")
	if again := d.waitStatus(t, func(status) bool { return true }); again.Version != v1 || again.Title != "The app did not load the new server render" {
		t.Fatalf("got %+v", again)
	}
}

// The server may take a connection from the listener after Run closed the unused ones, and
// before Shutdown closed the listener. That connection must not hold up the stop either.
func TestUnusedConnsClosesOnesThatArriveAfterTheClose(t *testing.T) {
	u := &unusedConns{m: map[net.Conn]struct{}{}}
	u.close()
	server, client := net.Pipe()
	defer client.Close()
	u.track(server, http.StateNew)
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("got %v, want the connection closed (EOF)", err)
	}
}
