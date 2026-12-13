package memodisk

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestHelperProcess is the first process of a build in TestSecondProcessTakesOver: it opens the
// folder, stores one entry, says ready and holds the folder until its input ends.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv("MEMODISK_HELPER_DIR")
	if dir == "" {
		t.Skip("only as the helper of TestSecondProcessTakesOver")
	}
	s, err := Open(testOptions(dir))
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	// It waits with a limit: it reads its input only after these, so a parent that is gone could
	// not end it while it waits.
	helperWait("the store is not ready", func() bool { return s.Stats().Ready })
	if !s.Put("first", bytesValue(valueOf("first", 2000))) {
		fmt.Println("error: put dropped")
		os.Exit(1)
	}
	helperWait("the entry is not stored", func() bool { return s.Has("first") })
	s.flushNow()
	fmt.Println("ready")
	io.Copy(io.Discard, os.Stdin)
	// The process ends without Close, as one that crashes or is killed.
	os.Exit(0)
}

// helperWait returns once done says so, and ends the helper with an error after 30 seconds.
func helperWait(what string, done func() bool) {
	for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			fmt.Println("error:", what, "after 30s")
			os.Exit(1)
		}
	}
}

// A second process of the same build runs without the disk while the first holds the folder, and
// takes it over, with what the first wrote, once the first exits.
func TestSecondProcessTakesOver(t *testing.T) {
	dir := memoDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "MEMODISK_HELPER_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if line != "ready\n" {
		t.Fatalf("helper: %q %v %s", line, err, stderr.String())
	}
	o := testOptions(dir)
	o.Retry = 20 * time.Millisecond
	s := open(t, o)
	time.Sleep(100 * time.Millisecond)
	if st := s.Stats(); st.Ready || s.Has("first") || s.Put("second", bytesValue(valueOf("second", 10))) {
		t.Fatalf("the second process used the folder the first holds: %+v", st)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v %s", err, stderr.String())
	}
	waitReady(t, s)
	if got := get(s, "first"); !bytes.Equal(got, valueOf("first", 2000)) {
		t.Fatalf("after the takeover the entry of the first process reads %d bytes", len(got))
	}
	put(t, s, "second", 10)
}
