package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liustack/tifa"
)

// logRecords keeps what a slog handler gets, so a test can read the log lines.
type logRecords struct {
	mu      sync.Mutex
	records []slog.Record
}

func (l *logRecords) Enabled(context.Context, slog.Level) bool { return true }
func (l *logRecords) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *logRecords) WithGroup(string) slog.Handler            { return l }
func (l *logRecords) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	l.records = append(l.records, r)
	l.mu.Unlock()
	return nil
}

// requests returns the attributes of each "request" line, as maps.
func (l *logRecords) requests() []map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	var lines []map[string]any
	for _, r := range l.records {
		if r.Message != "request" {
			continue
		}
		line := map[string]any{}
		r.Attrs(func(a slog.Attr) bool {
			line[a.Key] = a.Value.Any()
			return true
		})
		lines = append(lines, line)
	}
	return lines
}

// The line of the built program: the template of the route (the path when none matched), the
// status, the time and the bytes. A stream is logged when it ends. Files of the bundle and of
// public/ get none.
func TestRequestLine(t *testing.T) {
	logs := &logRecords{}
	before := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(before) })

	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	app := frontApp()
	app.Routes = append(app.Routes,
		Route{ID: "app/boom", Path: "/boom", GET: func(c *tifa.Ctx) error { return errors.New("boom") }},
		Route{ID: "app/stream", Path: "/stream", GET: func(c *tifa.Ctx) error {
			c.SetHeader("Content-Type", "text/event-stream")
			io.WriteString(c.Writer(), "data: first\n\n")
			if err := http.NewResponseController(c.Writer()).Flush(); err != nil {
				return err
			}
			<-release
			return nil
		}},
	)
	base := serveApp(t, app, false, "--dist", bundleWithFiles(t))

	// The line comes after the handler returns, so wait for the request to be logged.
	logged := func(n int) []map[string]any {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if lines := logs.requests(); len(lines) >= n {
				return lines
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d request lines, want %d", len(logs.requests()), n)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	last := func(n int) map[string]any { return logged(n)[n-1] }
	check := func(line map[string]any, method, route string, status int) {
		t.Helper()
		if line["method"] != method || line["route"] != route || line["status"] != int64(status) {
			t.Errorf("logged %v, want %s %q %d", line, method, route, status)
		}
		if d, ok := line["duration"].(time.Duration); !ok || d <= 0 {
			t.Errorf("duration %v", line["duration"])
		}
	}

	fetch(t, "GET", base+"/projects/p1")
	check(last(1), "GET", "/projects/{projectId}", 200)

	if code, _ := fetch(t, "GET", base+"/nowhere"); code != 404 {
		t.Fatalf("unmatched URL %d", code)
	}
	check(last(2), "GET", "/nowhere", 404)

	if code, _ := fetch(t, "GET", base+"/boom"); code != 500 {
		t.Fatalf("handler error %d", code)
	}
	check(last(3), "GET", "/boom", 500)

	fetch(t, "GET", base+"/assets/app.js")
	fetch(t, "GET", base+"/robots.txt")
	if n := len(logs.requests()); n != 3 {
		t.Errorf("%d lines, want 3, a file of the bundle and a public file get none: %v", n, logs.requests())
	}

	// A stream flushes while its handler is still running.
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(base + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first event %q, %v", line, err)
	}
	if n := len(logs.requests()); n != 3 {
		t.Errorf("the stream was logged before it ended: %d lines", n)
	}
	once.Do(func() { close(release) })
	check(last(4), "GET", "/stream", 200)
	if b, ok := last(4)["bytes"].(int64); !ok || b != int64(len("data: first\n\n")) {
		t.Errorf("bytes %v", last(4)["bytes"])
	}
}

// requestAttrs returns the "request" lines of logs with the duration replaced.
func requestAttrs(logs string) []string {
	duration := regexp.MustCompile(`duration=\S+`)
	var lines []string
	for _, line := range strings.Split(logs, "\n") {
		if i := strings.Index(line, `msg=request `); i >= 0 {
			lines = append(lines, duration.ReplaceAllString(line[i:], "duration=<t>"))
		}
	}
	return lines
}

// A built program logs one INFO line for each request of a route, through the default logger: the
// method, the route template (the path when no route matched), the status, the time and the
// bytes of the body. Files of the bundle, the health check and the session poll get none.
func TestBuiltProgramLogsEachRequest(t *testing.T) {
	var logs syncBuffer
	defer logDefault(&logs)()
	app := frontApp()
	app.Routes = append(app.Routes, Route{ID: "app/api/echo", Path: "/api/echo", SSR: true,
		POST: func(c *tifa.Ctx) error { return c.NoContent(http.StatusNoContent) }})
	dir := t.TempDir()
	writeBundle(t, dir, "same")
	base := serveApp(t, app, false, "--dist", dir)
	for _, req := range [][2]string{
		{"GET", "/api/health"}, {"POST", "/api/echo"}, {"GET", "/nowhere"}, {"GET", "/assets/gone.js"}, {"GET", "/healthz"},
	} {
		fetch(t, req[0], base+req[1])
	}
	got := requestAttrs(logs.String())
	if len(got) != 3 {
		t.Fatalf("lines:\n%s", strings.Join(got, "\n"))
	}
	for i, want := range []string{
		`msg=request method=GET route=/api/health status=200 duration=<t> bytes=`,
		`msg=request method=POST route=/api/echo status=204 duration=<t> bytes=0`,
		`msg=request method=GET route=/nowhere status=404 duration=<t> bytes=`,
	} {
		if !strings.HasPrefix(got[i], want) {
			t.Errorf("line %d: %s\nwant it to start with %s", i, got[i], want)
		}
	}
	if !strings.Contains(logs.String(), "level=INFO msg=request") {
		t.Errorf("not INFO:\n%s", logs.String())
	}
}

// server.request_log false turns the line off.
func TestRequestLogOff(t *testing.T) {
	var logs syncBuffer
	defer logDefault(&logs)()
	dir := t.TempDir()
	writeBundle(t, dir, "same")
	base := serveApp(t, frontApp(), false, "--dist", dir, "--server-request-log=false")
	fetch(t, "GET", base+"/api/health")
	if got := requestAttrs(logs.String()); len(got) != 0 {
		t.Errorf("lines with the setting off: %v", got)
	}
}

// The handler the app sets with slog.SetDefault in OnStart gets the line, with the context of the
// request.
func TestRequestLogHasTheRequestContext(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	var seen bool
	slog.SetDefault(slog.New(contextProbe{inner: slog.NewTextHandler(&syncBuffer{}, nil), seen: &seen}))
	dir := t.TempDir()
	writeBundle(t, dir, "same")
	base := serveApp(t, frontApp(), false, "--dist", dir)
	fetch(t, "GET", base+"/api/health")
	if !seen {
		t.Error("the request line had no request context")
	}
}

// contextProbe notes a record whose context holds the request: net/http sets the server on it.
type contextProbe struct {
	inner slog.Handler
	seen  *bool
}

func (p contextProbe) Enabled(c context.Context, l slog.Level) bool { return true }
func (p contextProbe) Handle(c context.Context, r slog.Record) error {
	if r.Message == "request" && c.Value(http.ServerContextKey) != nil {
		*p.seen = true
	}
	return nil
}
func (p contextProbe) WithAttrs(a []slog.Attr) slog.Handler { return p }
func (p contextProbe) WithGroup(string) slog.Handler        { return p }
