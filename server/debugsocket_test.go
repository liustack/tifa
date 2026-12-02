package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// socketPath is a path for a Unix socket short enough for every system: macOS allows 104 bytes,
// and the folder of t.TempDir is long there.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tifa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "debug.sock")
}

// getStats asks the debug socket at path for GET /stats.
func getStats(path string) (status int, body string, err error) {
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	res, err := c.Get("http://tifa/stats")
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, string(data), err
}

// With server.debug_socket the program answers GET /stats on that Unix socket, mode 0600, with the
// JSON of tifa.Stats, from before OnStart until it stops, and removes the file then.
func TestDebugSocketAnswersTheStats(t *testing.T) {
	path := socketPath(t)
	var status, other int
	var body string
	var mode os.FileMode
	app := App{Hooks: Hooks{OnStart: func(context.Context) error {
		var err error
		if status, body, err = getStats(path); err != nil {
			return err
		}
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode()
		}
		res, err := (&http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}}}).Post("http://tifa/stats", "text/plain", strings.NewReader("x"))
		if err != nil {
			return err
		}
		res.Body.Close()
		other = res.StatusCode
		return errStop
	}}}
	if _, _, err := runApp(t, context.Background(), app, []string{"SERVER_DEBUG_SOCKET=" + path}, "--server-addr", "127.0.0.1:0"); !errors.Is(err, errStop) {
		t.Fatalf("serve: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &got); status != 200 || err != nil || got["ssr"] == nil || got["runtime"] == nil {
		t.Errorf("GET /stats: %d %v\n%s", status, err, body)
	}
	if other != http.StatusMethodNotAllowed {
		t.Errorf("POST /stats: %d", other)
	}
	if runtime.GOOS != "windows" && (mode&os.ModeSocket == 0 || mode.Perm() != 0o600) {
		t.Errorf("mode %v", mode)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is still there after the stop: %v", err)
	}
}

// A socket file that a program left when it died is removed and listened on again.
func TestDebugSocketTakesOverAStaleFile(t *testing.T) {
	path := socketPath(t)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	var status int
	app := App{Hooks: Hooks{OnStart: func(context.Context) error {
		status, _, _ = getStats(path)
		return errStop
	}}}
	if _, _, err := runApp(t, context.Background(), app, nil, "--server-addr", "127.0.0.1:0", "--server-debug-socket", path); !errors.Is(err, errStop) || status != 200 {
		t.Fatalf("serve: %v, GET /stats %d", err, status)
	}
}

// The program does not start when another program answers on the path, or the path is a file that
// is no socket, and leaves both as they were.
func TestDebugSocketRefusesAPathInUse(t *testing.T) {
	ran := false
	app := App{Hooks: Hooks{OnStart: func(context.Context) error { ran = true; return nil }}}
	live := socketPath(t)
	ln, err := net.Listen("unix", live)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, _, err := runApp(t, context.Background(), app, nil, "--server-addr", "127.0.0.1:0", "--server-debug-socket", live); err == nil || !strings.Contains(err.Error(), "another program answers") {
		t.Errorf("live: %v", err)
	}
	file := socketPath(t)
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runApp(t, context.Background(), app, nil, "--server-addr", "127.0.0.1:0", "--server-debug-socket", file); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Errorf("file: %v", err)
	}
	if data, _ := os.ReadFile(file); string(data) != "mine" || ran {
		t.Errorf("the file became %q, OnStart ran: %v", data, ran)
	}
}

// stats prints what the debug socket answers, and says what to do when the setting is empty or
// nothing answers. tifa deploy stats tells those two apart by these words (statsBody in
// cmd/tifa/deploystats.go), from releases of v0.10.3 on: keep them.
func TestStatsCommandPrintsTheSocket(t *testing.T) {
	path := socketPath(t)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "{\"ssr\": {}}\n")
	})}
	go srv.Serve(ln)
	defer srv.Close()
	out, _, err := runApp(t, context.Background(), App{}, []string{"SERVER_DEBUG_SOCKET=" + path}, "stats")
	if err != nil || out != "{\"ssr\": {}}\n" {
		t.Errorf("stats: %v %q", err, out)
	}
	if _, _, err := runApp(t, context.Background(), App{}, nil, "stats"); err == nil || !strings.Contains(err.Error(), "server.debug_socket is empty") {
		t.Errorf("no setting: %v", err)
	}
	none := socketPath(t)
	if _, _, err := runApp(t, context.Background(), App{}, nil, "stats", "--server-debug-socket", none); err == nil || !strings.Contains(err.Error(), "nothing answers on "+none) {
		t.Errorf("nothing there: %v", err)
	}
}
