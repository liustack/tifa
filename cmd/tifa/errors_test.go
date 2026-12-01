package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/codegen"
	"github.com/liustack/tifa/internal/deverrors"
)

// fakeDev holds the lock of a new app as tifa dev does, with the address of a server that answers
// report at deverrors.Path, and returns the app root.
func fakeDev(t *testing.T, report string) string {
	t.Helper()
	root, _ := fakeDevAsked(t, report)
	return root
}

// fakeDevAsked is fakeDev that also returns the queries the server got, one per request.
func fakeDevAsked(t *testing.T, report string) (string, *[]url.Values) {
	t.Helper()
	var asked []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query())
		if r.Method != "GET" || r.URL.Path != deverrors.Path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set(deverrors.PIDHeader, strconv.Itoa(os.Getpid()))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(report))
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	l, err := lockApp(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if err := l.SetURL(srv.URL); err != nil {
		t.Fatal(err)
	}
	return root, &asked
}

func exitCodeOf(err error) int {
	var e *exitError
	if errors.As(err, &e) {
		return e.code
	}
	if err != nil {
		return 1
	}
	return 0
}

const fullReport = `{
  "failure": {"title": "Build failed", "error": "go build: app/store.go:3:2: undefined: x\n\u001b[31mexit status 1\u001b[39m", "doc": "docs/build-and-deploy/dev-errors.md#when-a-build-fails"},
  "requests": [{"method": "GET", "url": "/orders?page=2", "status": 503, "message": "Come back later", "error": "the orders table is gone\n    at Orders (app/orders/page.tsx:12:7)", "count": 2, "doc": "docs/pages-and-data/errors.md#what-an-error-you-return-becomes"},
    {"method": "POST", "url": "/api/ship", "status": 500, "message": "Internal Server Error", "error": "the disk is full", "count": 1}],
  "browser": [{"kind": "recoverable", "title": "Hydration mismatch", "url": "http://127.0.0.1:9527/orders", "text": "Hydration failed\n    at Clock", "count": 3, "doc": "docs/build-and-deploy/dev-errors.md#errors-in-the-browser"}],
  "renders": [{"method": "GET", "url": "/stats", "text": "This page read the time or a random number while rendering", "count": 1, "doc": "docs/build-and-deploy/dev-errors.md#log"}]
}`

// tifa errors prints every error with a heading and its text below, and exits with status 1.
func TestErrorsPrintsTheReport(t *testing.T) {
	root := fakeDev(t, fullReport)
	out, stderr, err := run(t, "errors", "--dir", root)
	if code := exitCodeOf(err); code != 1 || stderr != "" {
		t.Fatalf("exit %d (%v), stderr %q", code, err, stderr)
	}
	want := `Build failed
  go build: app/store.go:3:2: undefined: x
  exit status 1
  See docs/build-and-deploy/dev-errors.md#when-a-build-fails

Request failed: GET /orders?page=2, 503 Service Unavailable (×2)
  Users see: Come back later
  the orders table is gone
      at Orders (app/orders/page.tsx:12:7)
  See docs/pages-and-data/errors.md#what-an-error-you-return-becomes

Request failed: POST /api/ship, 500 Internal Server Error
  the disk is full

Hydration mismatch in the browser: http://127.0.0.1:9527/orders (×3)
  Hydration failed
      at Clock
  See docs/build-and-deploy/dev-errors.md#errors-in-the-browser

Renders differently each time: GET /stats
  This page read the time or a random number while rendering
  See docs/build-and-deploy/dev-errors.md#log
`
	if out != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out, want)
	}
}

// With --json the report is printed as tifa dev gives it, with every field, and the status is 1.
func TestErrorsJSON(t *testing.T) {
	root := fakeDev(t, fullReport)
	out, _, err := run(t, "errors", "--json", "--dir", root)
	if code := exitCodeOf(err); code != 1 {
		t.Fatalf("exit %d (%v)", code, err)
	}
	var r deverrors.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if r.Failure == nil || len(r.Requests) != 2 || r.Requests[0].Count != 2 || len(r.Browser) != 1 || len(r.Renders) != 1 {
		t.Fatalf("report = %+v", r)
	}
	if !strings.Contains(out, `"message": "Come back later"`) {
		t.Fatalf("not indented JSON:\n%s", out)
	}
}

// Without errors one line says so, and the status is 0, also with --json.
func TestErrorsWithoutErrors(t *testing.T) {
	root := fakeDev(t, `{"failure":null,"requests":[],"browser":[],"renders":[]}`)
	out, _, err := run(t, "errors", "--dir", root)
	if err != nil || out != "No errors since the last build.\n" {
		t.Fatalf("%q, %v", out, err)
	}
	out, _, err = run(t, "errors", "--json", "--dir", root)
	if err != nil || strings.Join(strings.Fields(out), "") != `{"failure":null,"requests":[],"browser":[],"renders":[],"visits":[],"hasPages":false,"browserPages":[],"warnings":[]}` {
		t.Fatalf("--json: %q, %v", out, err)
	}
}

// Without a tifa dev that listens in the app, tifa errors says so and exits with status 2: no
// lock file, a record without an address (tifa build, or a tifa dev that does not listen yet), a
// holder that is gone, an address where nothing answers, and an answer that does not come from
// the tifa dev of the record, such as another program that took the port.
func TestErrorsWithoutTifaDev(t *testing.T) {
	const notRunning = "tifa dev is not running in this app"
	// record writes .tifa/dev.lock as a holder leaves it, without holding the lock.
	record := func(holder lockHolder) string {
		root := t.TempDir()
		data, err := json.Marshal(holder)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, codegen.Dir, codegen.LockFile), string(data))
		return root
	}
	exited := exec.Command(os.Args[0], "-test.run=^$")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"failure":null,"requests":[],"browser":[],"renders":[]}`))
	}))
	t.Cleanup(other.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	noFile := t.TempDir()

	for _, tc := range []struct{ name, root string }{
		{"no lock file", noFile},
		{"no address", record(lockHolder{PID: os.Getpid()})},
		{"a record that does not parse", record(lockHolder{})},
		{"a holder that exited", record(lockHolder{PID: exited.Process.Pid, URL: other.URL})},
		{"nothing answers", record(lockHolder{PID: os.Getpid(), URL: closed.URL})},
		{"another program answers", record(lockHolder{PID: os.Getpid(), URL: other.URL})},
	} {
		out, _, err := run(t, "errors", "--dir", tc.root)
		if code := exitCodeOf(err); code != 2 || !strings.Contains(err.Error(), notRunning) || out != "" {
			t.Errorf("%s: exit %d, %v, stdout %q", tc.name, code, err, out)
		}
	}
	// Asking does not create .tifa.
	if _, err := os.Stat(filepath.Join(noFile, codegen.Dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".tifa after tifa errors: %v", err)
	}
}

// tifa errors only reads .tifa/dev.lock: a tifa dev or tifa build that starts while it looks can
// take the lock.
func TestErrorsLeavesTheLockAlone(t *testing.T) {
	root := t.TempDir()
	l, err := lockApp(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.SetURL("http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	l.Close() // the record stays, no one holds the lock
	var lockErr error
	testHookDevRecord = func() {
		var again *appLock
		if again, lockErr = lockApp(root); lockErr == nil {
			again.Close()
		}
	}
	t.Cleanup(func() { testHookDevRecord = nil })
	run(t, "errors", "--dir", root)
	if lockErr != nil {
		t.Fatalf("a tifa dev starting while tifa errors looked: %v", lockErr)
	}
}

// Warnings are listed after the errors, in text and in JSON, and they never change the status.
func TestErrorsListsWarnings(t *testing.T) {
	const warnings = `"warnings":["app/a/route.go:3:5: a number a browser reads as another (warning)","app/b/page.tsx:1: next/link is a module of Next.js (warning)"]`
	root := fakeDev(t, `{"failure":null,"requests":[],"browser":[],"renders":[],`+warnings+`}`)
	out, _, err := run(t, "errors", "--dir", root)
	want := "No errors since the last build.\n\nWarnings (they do not fail anything):\n  app/a/route.go:3:5: a number a browser reads as another (warning)\n  app/b/page.tsx:1: next/link is a module of Next.js (warning)\n"
	if err != nil || out != want {
		t.Fatalf("%q, %v", out, err)
	}
	out, _, err = run(t, "errors", "--json", "--dir", root)
	var r deverrors.Report
	if err != nil || json.Unmarshal([]byte(out), &r) != nil || len(r.Warnings) != 2 {
		t.Fatalf("--json: %q, %v", out, err)
	}
	// With an error too, the warnings come last and the status is 1.
	root = fakeDev(t, `{"failure":{"title":"Build failed","error":"x"},"requests":[],"browser":[],"renders":[],`+warnings+`}`)
	out, _, err = run(t, "errors", "--dir", root)
	if exitCodeOf(err) != 1 || !strings.HasPrefix(out, "Build failed\n  x\n\nWarnings (they do not fail anything):\n") {
		t.Fatalf("%q, %v", out, err)
	}
}

// In an app with pages, a line says which pages a browser loaded since the last build, or that
// none did and the errors of the browser were not checked, with what to do. It is no error.
func TestErrorsSaysWhetherABrowserRan(t *testing.T) {
	const notChecked = "Browser not checked: no page loaded in a browser since the last build. Open the pages you changed, or check their server render with --visit <path>.\n"
	for _, tc := range []struct{ name, report, want string }{
		{"no page loaded", `{"failure":null,"requests":[],"browser":[],"renders":[],"hasPages":true,"browserPages":[]}`,
			"No errors since the last build.\n" + notChecked},
		{"pages loaded", `{"failure":null,"requests":[],"browser":[],"renders":[],"hasPages":true,"browserPages":["http://127.0.0.1:9527/orders","http://127.0.0.1:9527/store?tab=2"]}`,
			"No errors since the last build.\nLoaded in a browser since the last build: /orders, /store?tab=2.\n"},
		{"an app without pages", `{"failure":null,"requests":[],"browser":[],"renders":[],"hasPages":false,"browserPages":[]}`,
			"No errors since the last build.\n"},
		{"with warnings", `{"failure":null,"requests":[],"browser":[],"renders":[],"hasPages":true,"browserPages":[],"warnings":["w (warning)"]}`,
			"No errors since the last build.\n" + notChecked + "\nWarnings (they do not fail anything):\n  w (warning)\n"},
	} {
		out, _, err := run(t, "errors", "--dir", fakeDev(t, tc.report))
		if err != nil || out != tc.want {
			t.Errorf("%s: %v\n%s\nwant:\n%s", tc.name, err, out, tc.want)
		}
	}
	// After the errors, a blank line apart, and the status stays 1.
	root := fakeDev(t, `{"failure":{"title":"Build failed","error":"x"},"requests":[],"browser":[],"renders":[],"hasPages":true,"browserPages":[]}`)
	out, _, err := run(t, "errors", "--dir", root)
	if exitCodeOf(err) != 1 || out != "Build failed\n  x\n\n"+notChecked {
		t.Fatalf("%q, %v", out, err)
	}
	out, _, err = run(t, "errors", "--json", "--dir", root)
	if exitCodeOf(err) != 1 || !strings.Contains(out, `"hasPages": true,`) || !strings.Contains(out, `"browserPages": []`) {
		t.Fatalf("--json: %s, %v", out, err)
	}
}

// --visit asks tifa dev for each path before it reads the errors. The paths and their status are
// listed, and a line says the browser was not checked for those no browser loaded.
func TestErrorsVisit(t *testing.T) {
	const base = `"failure":null,"requests":[],"browser":[],"renders":[],"hasPages":true`
	root, asked := fakeDevAsked(t, `{`+base+`,"browserPages":["http://127.0.0.1:9527/store?tab=2"],
		"visits":[{"path":"/orders","status":200,"error":""},{"path":"/store?tab=2","status":200,"error":""},{"path":"/admin","status":302,"error":""}]}`)
	out, _, err := run(t, "errors", "--dir", root, "--visit", "/orders", "--visit", "/store?tab=2", "--visit", "/admin")
	want := "No errors since the last build.\n" +
		"Visited: /orders (200), /store?tab=2 (200), /admin (302).\n" +
		"Loaded in a browser since the last build: /store?tab=2.\n" +
		"Browser not checked for /orders, /admin: no browser loaded them since the last build, so hydration mismatches and other browser errors are unknown.\n"
	if err != nil || out != want {
		t.Fatalf("%v\n%s\nwant:\n%s", err, out, want)
	}
	if got := (*asked)[0]["visit"]; strings.Join(got, " ") != "/orders /store?tab=2 /admin" {
		t.Fatalf("visit parameters = %q", got)
	}

	// A path that answers 500 or more, or does not answer, is an error of its own, unless a
	// request error of the same path already tells why.
	root = fakeDev(t, `{"failure":null,"browser":[],"renders":[],"hasPages":false,"browserPages":[],
		"requests":[{"method":"GET","url":"/fail","status":500,"message":"Internal Server Error","error":"the disk is full","count":1}],
		"visits":[{"path":"/fail","status":500,"error":""},{"path":"/busy","status":503,"error":""},{"path":"/gone","status":0,"error":"EOF"}]}`)
	out, _, err = run(t, "errors", "--dir", root, "--visit", "/fail", "--visit", "/busy", "--visit", "/gone")
	want = "Request failed: GET /fail, 500 Internal Server Error\n  the disk is full\n\n" +
		"Visit failed: GET /busy, 503 Service Unavailable\n\n" +
		"Visit failed: GET /gone, no answer\n  EOF\n\n" +
		"Visited: /fail (500), /busy (503), /gone (no answer).\n"
	if exitCodeOf(err) != 1 || out != want {
		t.Fatalf("exit %d\n%s\nwant:\n%s", exitCodeOf(err), out, want)
	}

	// Only paths of the app: nothing is asked.
	root, asked = fakeDevAsked(t, `{`+base+`}`)
	_, _, err = run(t, "errors", "--dir", root, "--visit", "orders")
	if err == nil || !strings.Contains(err.Error(), "--visit takes a path that starts with /") || len(*asked) != 0 {
		t.Fatalf("--visit orders: %v, %d requests", err, len(*asked))
	}
}
