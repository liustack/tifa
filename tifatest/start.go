package tifatest

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/analyze"
	"github.com/liustack/tifa/internal/bundle"
	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/server"
)

// Start runs app in the test process and returns a server that answers its requests, as the
// program does: OnRequest, the decoding of inputs, Validate, sessions, redirects and OnError all
// run. app is tifaapp.App, which tifa build, tifa check and tifa dev generate: import
// <module>/.tifa/tifaapp in a test of package <name>_test.
//
// Start runs OnStart with the context of t, and when t ends stops the server: it waits for the
// requests in flight, then runs OnShutdown. The app runs in an empty folder of the test, t.TempDir,
// which is the current directory until t ends, so a file it makes with a relative path, such as a
// database whose path the test did not set, is new for each test and never lands in the package. The settings of tifa are the defaults with those of the
// project tifa.yaml over them, as in the program, except the address and HTTPS: the server listens
// on HTTPS on this machine with a certificate of its own. The options of the app keep their
// defaults in a test binary, so set the variables before Start, such as the path of the database.
//
// srv.Client() trusts the certificate, keeps the cookies the answers set and does not follow
// redirects, so the test sees each 3xx. There is no front end: a page answers the results of its
// Load and Layout functions as JSON by route ID. StartPages renders pages.
//
// Start fails the test when .tifa/tifaapp was generated from other routes than the app has now, and
// when it runs in a parallel test: one app runs in a test binary at a time, since the session
// store, SetHTTPHandler and the content collections are those of the process.
func Start(t testing.TB, app server.App) *httptest.Server {
	t.Helper()
	if !checkTable(t, "Start", app) {
		return nil
	}
	return start(t, "Start", app, false)
}

// StartPages is Start with the front end that tifa build or tifa dev wrote to .tifa/dist: pages
// render to HTML as in the program, and the files of the bundle and of the public directory are
// served. Pages render on two VMs whatever ssr.vms says. The test binary keeps them for the next
// StartPages with the same build, and a StartPages with another build replaces them, so the binary
// never holds more than two. tifa check does not bundle, so run tifa build before the test, or keep tifa
// dev running.
//
// StartPages fails the test when .tifa/dist is missing, and when a file it was built from changed
// since: a page, a component, a stylesheet, package.json, the lock file, the Vite config,
// tifa.yaml, a public file or a file of content/. It also fails when the build could not list
// every file it read, with the reason.
//
// It checks each page the render memo keeps (no Memo = false), as tifa dev does, and fails the
// test with what it found. The Load and Layout functions of such a page run twice for each request,
// as they may in the program, which is why they must only read: the test fails when the second run
// fails, or when it gives other data while the page renders the same, since the memo would then
// render the page on every request. The page renders a second time with the clock 36 hours on, and
// the test fails when the two renders differ: the page read the time or a random number, which the
// memo would keep for later visitors. A read of the time that did not change the HTML is only noted
// in the log of the test (t.Logf). Each finding is reported once for each route.
func StartPages(t testing.TB, app server.App) *httptest.Server {
	t.Helper()
	if !checkTable(t, "StartPages", app) {
		return nil
	}
	root, err := appRoot()
	if err != nil {
		t.Fatalf("tifatest.StartPages: %v", err)
		return nil
	}
	dir := filepath.Join(root, ".tifa")
	dist := filepath.Join(dir, "dist")
	if _, err := os.Stat(filepath.Join(dist, "build.json")); err != nil {
		t.Fatalf("tifatest.StartPages: no front end in %s (%v): it renders pages with the one tifa build or tifa dev writes there, run tifa build first", dist, err)
		return nil
	}
	changed, err := bundle.ChangedInputs(root, dist)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Fatalf("tifatest.StartPages: %s has no %s, which tells what it was built from: run tifa build again", dist, bundle.InputsFile)
		return nil
	case err != nil:
		t.Fatalf("tifatest.StartPages: %v", err)
		return nil
	case len(changed) > 0:
		names := changed
		more := ""
		if len(names) > 5 {
			names, more = names[:5], fmt.Sprintf(" and %d more", len(changed)-5)
		}
		t.Fatalf("tifatest.StartPages: the front end in %s was built before these files changed: %s%s: run tifa build again, or keep tifa dev running", dist, strings.Join(names, ", "), more)
		return nil
	}
	app.Dist = os.DirFS(dir)
	return start(t, "StartPages", app, true)
}

// tables holds what checkTable found for each application root, as a tableCheck.
var tables sync.Map

type tableCheck struct {
	once        sync.Once
	fingerprint string
	err         error
}

// checkTable fails the test of fn when the fingerprint of app is not that of the routes in the
// folder of the go.mod that holds the current directory. An App without one, written by hand,
// passes. The analysis runs once per root.
func checkTable(t testing.TB, fn string, app server.App) bool {
	t.Helper()
	if app.Fingerprint == "" {
		return true
	}
	root, err := appRoot()
	if err != nil {
		t.Fatalf("tifatest.%s: %v", fn, err)
		return false
	}
	v, _ := tables.LoadOrStore(root, &tableCheck{})
	check := v.(*tableCheck)
	check.once.Do(func() {
		m, err := analyze.Analyze(root)
		if err != nil {
			check.err = fmt.Errorf("analyzing the app at %s: %w", root, err)
			return
		}
		check.fingerprint, check.err = codegen.AppFingerprint(root, m)
	})
	switch {
	case check.err != nil:
		t.Fatalf("tifatest.%s: %v", fn, check.err)
		return false
	case check.fingerprint != app.Fingerprint:
		t.Fatalf("tifatest.%s: .tifa/tifaapp was generated from other routes than the app at %s has now: run tifa check, or keep tifa dev running, and run the test again", fn, root)
		return false
	}
	return true
}

// start serves app on a test server that stops when t ends. With checks, the server checks its pages
// and reports to t, see StartPages.
func start(t testing.TB, fn string, app server.App, checks bool) *httptest.Server {
	t.Helper()
	if inParallel(t) {
		t.Fatalf("tifatest.%s: the app runs in the whole test binary, so a test that starts it cannot run in parallel: remove t.Parallel from this test and its parents", fn)
		return nil
	}
	// The app runs in an empty folder. What tifatest finds from the folder of the test, the root of
	// the app, it finds from the one the test was in.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("tifatest.%s: %v", fn, err)
		return nil
	}
	testDir.Store(&wd)
	t.Cleanup(func() { testDir.Store(nil) })
	// tifa.Languages reads the app from the current folder the first time it is called, so it
	// reads it here, from the folder of the test.
	tifa.Languages()
	t.Chdir(t.TempDir())
	var log server.TestLog
	if checks {
		l := &testLog{t: t}
		// Registered before the server stops, so it runs after: a render that goes on after its
		// request no longer reaches t.
		t.Cleanup(l.end)
		log = l
	}
	// The server listens from here on, so every way out closes it.
	srv := httptest.NewUnstartedServer(nil)
	stop, err := server.StartTest(t.Context(), app, srv.Config, log)
	if err != nil {
		srv.Close()
		t.Fatalf("tifatest.%s: %v", fn, err)
		return nil
	}
	srv.StartTLS()
	t.Cleanup(func() {
		if err := stop(srv.Close); err != nil {
			t.Errorf("tifatest.%s: stopping the app: %v", fn, err)
		}
	})
	client := srv.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatalf("tifatest.%s: %v", fn, err)
		return nil
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return srv
}

// inParallel reports whether t or a parent of it called t.Parallel, which t.Setenv refuses.
func inParallel(t testing.TB) (parallel bool) {
	defer func() {
		if recover() != nil {
			parallel = true
		}
	}()
	t.Setenv("TIFA_START_TEST", "1")
	return false
}

// testLog passes what the server finds in the pages to t until the test ends. A render can go on
// after its request, and t must not be called once the test is over.
type testLog struct {
	mu   sync.Mutex
	t    testing.TB
	done bool
}

func (l *testLog) Errorf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.done {
		l.t.Errorf(format, args...)
	}
}

func (l *testLog) Logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.done {
		l.t.Logf(format, args...)
	}
}

func (l *testLog) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.done = true
}
