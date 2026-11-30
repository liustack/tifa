package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/ssr"
)

// testLogs records what a server of StartTest reports.
type testLogs struct {
	mu           sync.Mutex
	errors, logs []string
}

func (l *testLogs) Errorf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errors = append(l.errors, fmt.Sprintf(format, args...))
}

func (l *testLogs) Logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.logs = append(l.logs, fmt.Sprintf(format, args...))
}

func (l *testLogs) taken() (errors, logs []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	errors, logs = l.errors, l.logs
	l.errors, l.logs = nil, nil
	return errors, logs
}

// warnings returns the lines of log that warn about data that changed while the page did not.
func sameDataWarnings(log staleLog) []string {
	var out []string
	for line := range strings.SplitSeq(log.buf.String(), "\n") {
		if strings.Contains(line, "gave other data") {
			out = append(out, line)
		}
	}
	return out
}

// Under tifa dev, a page rendered again whose data changed while what it shows did not gets a
// warning that names the URL, the route and the fields that differ, once for each route. A URL
// seen for the first time, a page that shows something else and a built app say nothing.
func TestDevWarnsAboutDataThatChangesWhileThePageDoesNot(t *testing.T) {
	log := captureLog(t)
	e := newSamePageEnv(t, nil)
	e.s.dev = http.NotFoundHandler()
	e.set("a", "Mug", 0)
	e.set("b", "Pot", 0)
	e.get(t, "/items/a")
	e.get(t, "/items/b")
	if got := sameDataWarnings(log); len(got) != 0 {
		t.Fatalf("warned at the first render: %q", got)
	}
	e.set("a", "Big mug", 1)
	e.get(t, "/items/a") // shows something else
	if got := sameDataWarnings(log); len(got) != 0 {
		t.Fatalf("warned about a page that changed: %q", got)
	}
	e.set("", "", 1)
	e.get(t, "/items/a")
	got := sameDataWarnings(log)
	if len(got) != 1 {
		t.Fatalf("want one warning, got %q", got)
	}
	for _, want := range []string{"Two requests for /items/a (the route /items/{item})", `the Load of /items/item+, hidden: 1 then 2`, "Memo = false", "ORDER BY", "once for each route"} {
		if !strings.Contains(log.buf.String(), want) {
			t.Errorf("the warning lacks %q:\n%s", want, log.buf.String())
		}
	}
	e.set("", "", 1)
	e.get(t, "/items/a")
	e.get(t, "/items/b")
	if got := sameDataWarnings(log); len(got) != 1 {
		t.Errorf("warned again for the same route: %q", got)
	}

	built := newSamePageEnv(t, nil)
	built.set("a", "Mug", 0)
	built.get(t, "/items/a")
	built.set("", "", 1)
	built.get(t, "/items/a")
	if got := sameDataWarnings(log); len(got) != 1 {
		t.Errorf("a built app warned: %q", got)
	}
}

// The last render of a URL compares only with a render for the same session: another visitor's
// data is another page.
func TestDevComparesARenderWithTheSameSessionOnly(t *testing.T) {
	var d dataCheck
	in := func(session, data string) ssr.Input {
		return ssr.Input{URL: "/a", Data: []byte(`{"app/route":{"status":200,"text":0}}`), Texts: []string{data}, Session: []byte(session)}
	}
	html := "<div><p>x</p></div><script>data</script>"
	if d.seen("/a", in(`{"n":1}`, `{"n":1}`), html) != "" || d.seen("/a", in(`{"n":2}`, `{"n":2}`), html) != "" {
		t.Error("warned for another session")
	}
	if got := d.seen("/a", in(`{"n":2}`, `{"n":3}`), html); !strings.Contains(got, "the Load of /, n: 2 then 3") {
		t.Errorf("no warning for the same session: %q", got)
	}
}

// dataCheck remembers at most lastURLs URLs, the oldest go first.
func TestDevRemembersALimitedNumberOfURLs(t *testing.T) {
	var d dataCheck
	for i := range lastURLs + 10 {
		d.seen("/a", ssr.Input{URL: "/" + strconv.Itoa(i), Texts: []string{"1"}}, "<p>x</p>")
	}
	if len(d.last) != lastURLs || len(d.order) != lastURLs || d.last["/0"] != nil || d.last["/"+strconv.Itoa(lastURLs+9)] == nil {
		t.Errorf("%d URLs, %d in order", len(d.last), len(d.order))
	}
}

// The differences name the Load, the path into its data and both values, with a line for a slice
// whose elements only moved, and are cut after maxDiffs.
func TestDataDiffsNameThePathsThatDiffer(t *testing.T) {
	input := func(page, layout string) ssr.Input {
		return ssr.Input{Data: []byte(`{"app/layout":{"status":200,"text":0},"app/products/product+/route":{"status":200,"text":1},"app/gone/route":{"status":404,"error":"x"}}`), Texts: []string{layout, page}}
	}
	a := input(`{"product":{"at":"2026-12-01T08:00:00.1Z","name":"Mug","tags":["a","b"],"odd key":1},"items":[1,2,3],"rows":[1,2]}`, `"site"`)
	b := input(`{"product":{"at":"2026-12-01T08:00:00.2Z","name":"Mug","tags":["a","b","c"],"new":true},"items":[3,1,2],"rows":[1,2]}`, `"site 2"`)
	got := dataDiffs(a, b)
	want := []string{
		`  the Layout of /: "site" then "site 2"`,
		`  the Load of /products/product+, items: the same 3 elements in another order`,
		`  the Load of /products/product+, product.at: "2026-12-01T08:00:00.1Z" then "2026-12-01T08:00:00.2Z"`,
		`  the Load of /products/product+, product["odd key"]: 1 then none`,
		`  the Load of /products/product+, product.tags: 2 elements then 3`,
		`  the Load of /products/product+, product.new: none then true`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	long := func(n int) ssr.Input {
		items := make([]int, 20)
		for i := range items {
			items[i] = i * n
		}
		text, _ := json.Marshal(map[string]any{"items": items, "text": strings.Repeat("é", 100) + strconv.Itoa(n)})
		return input(string(text), `"site"`)
	}
	got = dataDiffs(long(1), long(2))
	if len(got) != maxDiffs+1 || got[maxDiffs] != "  and 12 more" {
		t.Errorf("%d lines: %q", len(got), got)
	}
	if got := dataDiffs(input(`{"t":"`+strings.Repeat("é", 100)+`1"}`, `1`), input(`{"t":"`+strings.Repeat("é", 100)+`2"}`, `1`)); len(got) != 1 || !strings.Contains(got[0], "é…") || len([]rune(got[0])) > 200 {
		t.Errorf("a long value: %q", got)
	}
}

// checkEnv is a server of StartTest with fake renders that show the field shown of the data of
// each Load and carry the rest in the scripts of the router, as server.tsx does.
type checkEnv struct {
	s    *server
	log  *testLogs
	runs atomic.Int32
}

func newCheckEnv(t *testing.T) *checkEnv {
	t.Helper()
	e := &checkEnv{log: &testLogs{}}
	count := func(shown bool) func(c *tifa.Ctx) (any, error) {
		return func(c *tifa.Ctx) (any, error) {
			n := e.runs.Add(1)
			if shown {
				return map[string]any{"shown": n}, nil
			}
			return map[string]any{"shown": "x", "at": n}, nil
		}
	}
	app := App{Routes: []Route{
		{ID: "app/tick/route", Path: "/tick", Page: true, SSR: true, Load: count(false)},
		{ID: "app/shows/route", Path: "/shows", Page: true, SSR: true, Load: count(true)},
		{ID: "app/live/route", Path: "/live", Page: true, SSR: true, NoMemo: true, Load: count(false)},
		{ID: "app/steady/route", Path: "/steady", Page: true, SSR: true, Load: func(c *tifa.Ctx) (any, error) {
			e.runs.Add(1)
			c.SetCookie(&http.Cookie{Name: "seen", Value: "1"})
			return map[string]any{"shown": "x"}, nil
		}},
		{ID: "app/once/route", Path: "/once", Page: true, SSR: true, Load: func(c *tifa.Ctx) (any, error) {
			if e.runs.Add(1)%2 == 0 {
				return nil, fmt.Errorf("the token was used")
			}
			return map[string]any{"shown": "x"}, nil
		}},
	}}
	var r *renders
	e.s, r = newFrontServer(t, app)
	e.s.tests = &pageTests{log: e.log, warned: map[string]bool{}}
	r.result = func(in ssr.Input) (string, error) {
		shown := ""
		for _, text := range in.Texts {
			var data struct{ Shown any }
			if json.Unmarshal([]byte(text), &data) == nil {
				shown += fmt.Sprint(data.Shown)
			}
		}
		return `<!DOCTYPE html><html><body><div id="tifa-root"><p>` + shown + `</p></div><script>data(` + strconv.Quote(strings.Join(in.Texts, ",")) + `)</script></body></html>`, nil
	}
	return e
}

// Under tifatest.StartPages the Loads of a page the memo keeps run twice for each request, and the
// test fails when their data differs while the two pages show the same. A page that shows the
// difference, a page with Memo = false and navigation data do not fail, and the last two run their
// Loads once. The second run's cookies are dropped, and a Load that fails the second time fails the
// test.
func TestStartPagesFailsOnDataThatChangesWhileThePageDoesNot(t *testing.T) {
	e := newCheckEnv(t)
	for _, tc := range []struct {
		target string
		runs   int32
		fails  []string
	}{
		{"/steady", 2, nil},
		{"/shows", 2, nil},
		{"/live", 1, nil},
		{dataURL("/tick", "b1", "1"), 1, nil},
		{"/tick", 2, []string{"ran the Loads of /tick (the route /tick) twice for one request", "the Load of /tick, at: 1 then 2", "Memo = false"}},
		{"/once", 2, []string{"the Load of /once ran a second time for the same request of /once", "the token was used", "must only read"}},
	} {
		e.runs.Store(0)
		w := get(e.s, tc.target)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.target, w.Code, w.Body.String())
		}
		if got := e.runs.Load(); got != tc.runs {
			t.Errorf("%s: the Loads ran %d times, want %d", tc.target, got, tc.runs)
		}
		if tc.target == "/steady" && len(w.Header().Values("Set-Cookie")) != 1 {
			t.Errorf("/steady: Set-Cookie %q", w.Header().Values("Set-Cookie"))
		}
		errs, _ := e.log.taken()
		if len(tc.fails) == 0 && len(errs) != 0 {
			t.Errorf("%s failed the test: %q", tc.target, errs)
		}
		if len(tc.fails) > 0 {
			if len(errs) != 1 {
				t.Fatalf("%s: want one failure, got %q", tc.target, errs)
			}
			for _, want := range tc.fails {
				if !strings.Contains(errs[0], want) {
					t.Errorf("%s: the failure lacks %q:\n%s", tc.target, want, errs[0])
				}
			}
		}
	}
	// Once for each route.
	e.runs.Store(10)
	get(e.s, "/tick")
	if errs, _ := e.log.taken(); len(errs) != 0 {
		t.Errorf("failed again for the same route: %q", errs)
	}
}

// readsBundle renders a page that reads the time, and shows it when the variable shows says so.
func readsBundle(shows bool) fstest.MapFS {
	page := `'<p>' + (Date.now() > 0) + '</p>'`
	if shows {
		page = `'<p>' + Math.floor(Date.now() / 86400000) + '</p>'`
	}
	return fstest.MapFS{
		"dist/build.json":   {Data: []byte(`{"buildId":"b-reads","head":"<script type=\"module\" src=\"/assets/a.js\"></script>"}`)},
		"dist/content.json": {Data: []byte(`{}`)},
		"dist/assets/a.js":  {Data: []byte("console.log(1)")},
		"dist/ssr.js":       {Data: []byte("globalThis.startRender = () => { globalThis.renderResult = " + page + " }\n")},
		"dist/ssr.js.map":   {Data: []byte(`{"version":3,"sources":["app/page.tsx"],"names":[],"mappings":"AAAA"}`)},
	}
}

// A page of StartPages renders a second time with the clock 36 hours on. The test fails when the
// two differ, and only notes in its log the places of the app that read the time when they do not.
func TestStartPagesFailsOnARenderThatReadsTheTime(t *testing.T) {
	for _, shows := range []bool{false, true} {
		app := App{Dist: readsBundle(shows), Routes: []Route{{ID: "app/route", Path: "/", Page: true, SSR: true, Layouts: []string{}}}}
		srv := httptest.NewUnstartedServer(nil)
		log := &testLogs{}
		stop, err := StartTest(context.Background(), app, srv.Config, log)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		srv.Start()
		for range 2 {
			res, err := http.Get(srv.URL + "/")
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		if err := stop(srv.Close); err != nil {
			t.Fatal(err)
		}
		errs, logs := log.taken()
		if shows {
			if len(errs) != 1 || !strings.Contains(errs[0], "tifatest.StartPages renders the page a second time with the clock 36 hours on") || !strings.Contains(errs[0], "Date.now() at app/page.tsx:1:1") {
				t.Errorf("failures %q", errs)
			}
			continue
		}
		if len(errs) != 0 {
			t.Errorf("failed: %q", errs)
		}
		if len(logs) != 1 || !strings.HasPrefix(logs[0], "tifa: ssr: Date.now() at app/page.tsx:1:1 while the server renders.") {
			t.Errorf("logs %q", logs)
		}
	}
}
