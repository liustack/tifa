package server

// The debug socket: a Unix socket, which server.debug_socket names, that answers GET /stats with
// the JSON of tifa.Stats to the stats command of the program on the same machine. It only reads:
// visitors never reach it, and whoever may open it may log in as the user of the program.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

// openDebugSocket listens on the Unix socket path, mode 0600. A socket file there that nothing
// answers on, which a program left when it died, is removed first. A program that answers on it,
// or a file that is not a socket, stops this one: the path is someone else's.
func openDebugSocket(path string) (net.Listener, error) {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("server.debug_socket: %s is a file that is not a socket: remove it, or set another path", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("server.debug_socket: another program answers on %s: stop it, or give this one another path", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("server.debug_socket: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("server.debug_socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("server.debug_socket: %w", err)
	}
	// The mode of the file decides who may connect. Windows keeps who may in the ACL of the
	// folder, and its chmod only sets the read-only flag.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			ln.Close()
			return nil, fmt.Errorf("server.debug_socket: %w", err)
		}
	}
	return ln, nil
}

// serveDebug answers GET /stats on ln until stop is called, which closes ln and removes the file.
func serveDebug(ln net.Listener) (stop func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) {
		data, err := json.MarshalIndent(tifa.Stats(), "", "  ")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(append(data, '\n'))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			core.Logger().Error("tifa: the debug socket stopped: " + err.Error())
		}
	}()
	return func() { srv.Close() }
}

// printStats writes what the debug socket at path answers to GET /stats.
func printStats(ctx context.Context, path string, w io.Writer) error {
	if path == "" {
		return errors.New("server.debug_socket is empty, so the program opens no debug socket: set it, with --server-debug-socket or SERVER_DEBUG_SOCKET, for the program that serves and for this command")
	}
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://tifa/stats", nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		// No file, or a file nothing listens on: the errors differ between systems, a failed dial
		// is what they share.
		if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
			return fmt.Errorf("nothing answers on %s: the program does not run, or runs with another server.debug_socket (%v)", path, op.Err)
		}
		return fmt.Errorf("server.debug_socket %s: %w", path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("the debug socket %s answered %s: %s", path, res.Status, body)
	}
	_, err = io.Copy(w, res.Body)
	return err
}
