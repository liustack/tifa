package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// goToolIn runs go tool tifa in dir, as a user runs it, and returns its output and exit status.
func goToolIn(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command("go", append([]string{"tool", "tifa"}, devArgs(t, args...)...)...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return out.String(), errOut.String(), code
}

// devState is what go tool tifa dev status --json prints, as far as these tests read it.
type devState struct {
	Running bool   `json:"running"`
	PID     int    `json:"pid"`
	URL     string `json:"url"`
	Build   struct {
		State string `json:"state"`
	} `json:"build"`
}

func devStateOf(t *testing.T, dir string) devState {
	t.Helper()
	out, errOut, _ := goToolIn(t, dir, "dev", "status", "--json")
	var st devState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("dev status --json: %v\n%s%s", err, out, errOut)
	}
	return st
}

// A tifa dev started as users start it, with go tool tifa and --background, starts again with the
// tifa that go tool tifa builds once that changes under it, as after a go get of another Tifa. It
// keeps its address and its log, and dev status and dev stop work on the new one. On Windows the
// new one is a child of the old one, which ends with it.
func TestDevRestartsWhenTifaChanges(t *testing.T) {
	skipUnlessEnabled(t)
	app := copyApp(t, "api")
	// go tool tifa runs the tool of the app, built from this checkout through the replace of go.mod.
	t.Setenv("TIFA_FORWARDED", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	url := "http://" + addr
	out, errOut, code := goToolIn(t, app, "dev", "--background", "--addr", addr)
	if code != 0 {
		t.Fatalf("dev --background: %d\n%s%s", code, out, errOut)
	}
	stopDevBeforeDeadline(t, app)
	t.Cleanup(func() { goToolIn(t, app, "dev", "stop") })
	before := devStateOf(t, app)
	if !before.Running || before.URL != url || before.Build.State != "ok" {
		t.Fatalf("status before: %+v", before)
	}

	// A godebug line changes the build of the tool as a new version of Tifa does, and go.mod is a
	// file tifa dev watches, so it checks at once.
	gomod := filepath.Join(app, "go.mod")
	f, err := os.OpenFile(gomod, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\ngodebug default=go1.26\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	// The new tool is linked first, which takes a while on a slow machine.
	logFile := filepath.Join(app, ".tifa", "dev.log")
	var after devState
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		log, _ := os.ReadFile(logFile)
		if strings.Contains(string(log), "starting it again with the new one") && strings.Count(string(log), "ready in") >= 2 {
			if after = devStateOf(t, app); after.Running && after.Build.State == "ok" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("tifa dev did not start again within 3 minutes, status %+v, log:\n%s", devStateOf(t, app), log)
		}
	}
	if after.URL != url {
		t.Fatalf("the new tifa dev serves %s, want %s", after.URL, url)
	}
	if runtime.GOOS != "windows" && after.PID != before.PID {
		t.Fatalf("the process ID went from %d to %d", before.PID, after.PID)
	}
	expectBody(t, url+"/health", `"status":"ok"`)

	out, errOut, code = goToolIn(t, app, "dev", "stop")
	if code != 0 || !strings.Contains(out, "tifa dev stopped") {
		t.Fatalf("dev stop: %d\n%s%s", code, out, errOut)
	}
	if st := devStateOf(t, app); st.Running {
		t.Fatalf("status after stop: %+v", st)
	}
	// The old process too, which on Windows waited for the new one.
	waitFor(t, "the first tifa dev to end", func() bool { return !processAlive(before.PID) })
}
