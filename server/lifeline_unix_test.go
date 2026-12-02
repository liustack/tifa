//go:build unix

package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pipeEnds returns the number of a file descriptor that reads the pipe, as the app inherits it
// from tifa dev, and the write end tifa dev holds.
func pipeEnds(t *testing.T) (int, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// A copy of the descriptor, so that the app takes over a number no File of the test owns.
	fd, err := syscall.Dup(int(r.Fd()))
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return fd, w
}

// A lifeline that is not an open file descriptor is a mistake of whoever started the app: it fails
// at once rather than running without one.
func TestDevMainRefusesALifelineThatIsNotOpen(t *testing.T) {
	fd, _ := pipeEnds(t)
	if err := syscall.Close(fd); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(context.Background(), App{}, []string{"--server-addr", freeAddr(t), "--lifeline-fd", strconv.Itoa(fd)}, nil, &out, &out, reloader)
	if err == nil || !strings.Contains(err.Error(), "--lifeline-fd") || !strings.Contains(err.Error(), "bad file descriptor") {
		t.Fatalf("run with a closed lifeline returned %v", err)
	}
}

// tifa dev reads what the app prints through pipes, which break when tifa dev is killed. A line the
// app prints while it stops must not end it before OnShutdown is done: Go ends a program that
// writes to a broken pipe on its standard output or error, unless SIGPIPE is ignored.
func TestDevMainShutsDownWhenItsOutputIsGone(t *testing.T) {
	if marker := os.Getenv("TIFA_TEST_LIFELINE_MARKER"); marker != "" {
		app := App{Hooks: Hooks{
			OnStart: func(context.Context) error {
				fmt.Println("started")
				return nil
			},
			OnShutdown: func(context.Context) error {
				fmt.Println("shutting down")
				fmt.Fprintln(os.Stderr, "shutting down")
				return os.WriteFile(marker, []byte("done"), 0o600)
			},
		}}
		err := run(context.Background(), app, []string{"--server-addr", "127.0.0.1:0", "--lifeline-fd", "3"}, nil, os.Stdout, os.Stderr, reloader)
		if err != nil {
			os.WriteFile(marker, []byte(err.Error()), 0o600)
		}
		os.Exit(0) // before the test framework prints to the broken pipe
	}
	marker := filepath.Join(t.TempDir(), "shutdown")
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestDevMainShutsDownWhenItsOutputIsGone$", "-test.count=1", "-test.timeout=30s")
	cmd.ExtraFiles = []*os.File{lifeR}
	cmd.Stdout, cmd.Stderr = outW, outW
	cmd.Env = append(os.Environ(), "TIFA_TEST_LIFELINE_MARKER="+marker)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lifeR.Close()
	outW.Close()
	started := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			if sc.Text() == "started" {
				started <- true
				return
			}
		}
		started <- false
	}()
	select {
	case ok := <-started:
		if !ok {
			t.Fatal("the app ended before it started")
		}
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the app did not start")
	}
	// tifa dev is gone: its end of the output and of the lifeline close at once.
	outR.Close()
	lifeW.Close()
	err = cmd.Wait()
	data, _ := os.ReadFile(marker)
	if err != nil || string(data) != "done" {
		t.Fatalf("the app ended with %v, and OnShutdown wrote %q, want it done", err, data)
	}
}
