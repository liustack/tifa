package devserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/liustack/tifa/internal/deverrors"
)

// TestMain turns the test binary into a small application when TIFA_FAKE_APP is set, so the tests
// can start, proxy and stop a real process:
//
//	SERVER_ADDR               address to listen on, as tifa dev passes it
//	TIFA_FAKE_APP_VERSION     file whose content, read at start, is the answer to GET /
//	TIFA_FAKE_APP_BUNDLE      file whose content, read at start and on each POST /__tifa/dev/reload,
//	                          is the answer to GET /bundle. A reload of the content "broken" fails.
//	TIFA_FAKE_APP_CONTENT     file whose content, read at start and on each POST /__tifa/dev/reload
//	                          with content=1, is the answer to GET /content. A reload of the content
//	                          "invalid" fails, as for an entry that fails Validate.
//	TIFA_FAKE_APP_ON_INTERRUPT "ignore" to keep running after an interrupt
//	TIFA_FAKE_APP_LISTEN_DELAY wait this long, such as "3s", before listening, or until an interrupt
//	TIFA_FAKE_APP_EXIT        exit right away with this message instead of serving
//	TIFA_FAKE_APP_PANIC       print this many lines to stderr, then panic deep in the stack
//	TIFA_FAKE_APP_DETACHED_CHILD start a child outside the process group that keeps stdout open,
//	                          and print its PID first
//	TIFA_FAKE_APP_CHILD       start a child that sleeps a minute, and print its PID first
//
// GET /fail answers 500 and adds a request error to what GET /__tifa/dev/errors answers, which
// DELETE empties. POST requests get their body back, GET /exit makes the app print "fatal: the disk is full" to
// stderr and exit with status 3, GET /pid answers the process ID, GET /cwd the working directory. GET /hang
// never answers.
// The app prints "shutdown done" once it stopped after an interrupt.
func TestMain(m *testing.M) {
	if os.Getenv("TIFA_FAKE_SLEEP") != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv("TIFA_FAKE_BOUND") != "" {
		// tifa dev with a child, see TestBindChildrenEndsThemWithTheProcess.
		if err := BindChildren(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		if err := startSleepingChild(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if name := os.Getenv("TIFA_FAKE_WAIT"); name != "" {
		// A program that waits for the end of its standard input and says so, see startWaiting.
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println(name + " ended")
		os.Exit(0)
	}
	if os.Getenv("TIFA_TEST_FILE_LIMIT") != "" {
		watchWithFileLimit()
		os.Exit(0)
	}
	if os.Getenv("TIFA_FAKE_APP") != "" {
		if err := fakeApp(); err != nil {
			fmt.Fprintln(os.Stderr, "fake app:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeApp() error {
	// The app ends when the test process that started it is gone, however it died: a test killed
	// or timed out runs no cleanup, and the app would serve for ever.
	parent := os.Getppid()
	go func() {
		for os.Getppid() == parent {
			time.Sleep(200 * time.Millisecond)
		}
		os.Exit(1)
	}()
	if os.Getenv("TIFA_FAKE_APP_CHILD") != "" {
		if err := startSleepingChild(); err != nil {
			return err
		}
	}
	if os.Getenv("TIFA_FAKE_APP_DETACHED_CHILD") != "" {
		if err := startDetachedChild(); err != nil {
			return err
		}
	}
	if msg := os.Getenv("TIFA_FAKE_APP_EXIT"); msg != "" {
		return errors.New(msg)
	}
	if lines := os.Getenv("TIFA_FAKE_APP_PANIC"); lines != "" {
		n, err := strconv.Atoi(lines)
		if err != nil {
			return err
		}
		for i := range n {
			fmt.Fprintf(os.Stderr, "line %d\n", i)
		}
		panicDeep(60)
	}
	version := "none"
	if name := os.Getenv("TIFA_FAKE_APP_VERSION"); name != "" {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		version = string(data)
	}
	var bundleMu sync.Mutex
	bundle := ""
	loadBundle := func() error {
		name := os.Getenv("TIFA_FAKE_APP_BUNDLE")
		if name == "" {
			return nil
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if string(data) == "broken" {
			return errors.New("SyntaxError: the bundle is broken")
		}
		bundleMu.Lock()
		bundle = string(data)
		bundleMu.Unlock()
		return nil
	}
	if err := loadBundle(); err != nil {
		return err
	}
	content := ""
	loadContent := func() error {
		name := os.Getenv("TIFA_FAKE_APP_CONTENT")
		if name == "" {
			return nil
		}
		data, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if string(data) == "invalid" {
			return errors.New("tifa: content: content/blog/a.md: Validate: title must not be empty")
		}
		bundleMu.Lock()
		content = string(data)
		bundleMu.Unlock()
		return nil
	}
	if err := loadContent(); err != nil {
		return err
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	// The end of the lifeline counts as an interrupt, as in server.DevMain: on Windows it is how
	// tifa dev asks the app to stop.
	if err := watchFakeLifeline(interrupts); err != nil {
		return err
	}
	if delay := os.Getenv("TIFA_FAKE_APP_LISTEN_DELAY"); delay != "" {
		d, err := time.ParseDuration(delay)
		if err != nil {
			return err
		}
		select {
		case <-time.After(d):
		case <-interrupts:
			return nil
		}
	}
	ln, err := net.Listen("tcp", os.Getenv("SERVER_ADDR"))
	if err != nil {
		return err
	}
	var errsMu sync.Mutex
	errs := []deverrors.Request{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exit" {
			fmt.Fprintln(os.Stderr, "fatal: the disk is full")
			os.Exit(3)
		}
		switch {
		case r.URL.Path == "/pid":
			_, _ = io.WriteString(w, strconv.Itoa(os.Getpid()))
			return
		case r.URL.Path == "/cwd":
			wd, err := os.Getwd()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, wd)
			return
		case r.URL.Path == "/hang":
			<-r.Context().Done()
			return
		case r.URL.Path == "/fail":
			errsMu.Lock()
			defer errsMu.Unlock()
			errs = append(errs, deverrors.Request{Method: r.Method, URL: r.URL.RequestURI(), Status: 500, Message: "Internal Server Error", Error: "the disk is full", Count: 1})
			http.Error(w, "Internal Server Error", 500)
			return
		case r.URL.Path == deverrors.Path:
			errsMu.Lock()
			defer errsMu.Unlock()
			if r.Method == "DELETE" {
				errs = []deverrors.Request{}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(deverrors.App{Requests: errs, Renders: []deverrors.Render{}})
			return
		case r.URL.Path == "/bundle":
			bundleMu.Lock()
			defer bundleMu.Unlock()
			_, _ = io.WriteString(w, bundle)
			return
		case r.URL.Path == "/content":
			bundleMu.Lock()
			defer bundleMu.Unlock()
			_, _ = io.WriteString(w, content)
			return
		case r.Method == "POST" && r.URL.Path == reloadPath:
			if r.URL.Query().Get("bundle") == "1" {
				if err := loadBundle(); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
			if r.URL.Query().Get("content") == "1" {
				if err := loadContent(); err != nil {
					w.Header().Set(reloadFailedHeader, "content")
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_, _ = w.Write(body)
			return
		}
		_, _ = io.WriteString(w, version)
	})}
	go func() { _ = srv.Serve(ln) }()
	for range interrupts {
		if os.Getenv("TIFA_FAKE_APP_ON_INTERRUPT") == "ignore" {
			continue
		}
		break
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return err
	}
	fmt.Println("shutdown done")
	return nil
}

// startSleepingChild starts the test binary as a child that sleeps a minute, in the group of the app,
// and prints its process ID.
func startSleepingChild() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "TIFA_FAKE_SLEEP=1")
	if err := cmd.Start(); err != nil {
		return err
	}
	_, err = fmt.Println(cmd.Process.Pid)
	return err
}

// watchFakeLifeline sends an interrupt once the lifeline that the arguments name reaches its end.
// Without the flag it does nothing.
func watchFakeLifeline(interrupts chan<- os.Signal) error {
	i := slices.Index(os.Args, lifelineFlag)
	if i < 0 || i+1 >= len(os.Args) {
		return nil
	}
	fd, err := strconv.Atoi(os.Args[i+1])
	if err != nil {
		return err
	}
	f := os.Stdin
	if fd != 0 {
		f = os.NewFile(uintptr(fd), "lifeline")
	}
	go func() {
		var b [1]byte
		for {
			if _, err := f.Read(b[:]); err != nil {
				break
			}
		}
		select {
		case interrupts <- os.Interrupt:
		default:
		}
	}()
	return nil
}

// panicDeep panics below depth frames, so the stack trace is longer than the panic message.
func panicDeep(depth int) {
	if depth == 0 {
		panic("the order table is gone")
	}
	panicDeep(depth - 1)
}

// fakeAppCommand runs the test binary as the fake application.
func fakeAppCommand(t *testing.T) []string {
	t.Helper()
	t.Setenv("TIFA_FAKE_APP", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{exe}
}
