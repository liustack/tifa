package devserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// newTreeWatcher returns the system watcher, closed when the test ends.
func newTreeWatcher(t *testing.T) *systemWatcher {
	t.Helper()
	sys, err := newSystemWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sys.close() })
	return sys
}

func addWatch(t *testing.T, sys *systemWatcher, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := sys.add(d); err != nil {
			t.Fatal(err)
		}
	}
}

// waitEvent reads events until one named name with op comes, and returns the ones before it.
func waitEvent(t *testing.T, sys *systemWatcher, name string, op fsnotify.Op) []fsnotify.Event {
	t.Helper()
	var before []fsnotify.Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev := <-sys.events:
			if ev.Name == name && ev.Has(op) {
				return before
			}
			before = append(before, ev)
		case err := <-sys.errors:
			t.Fatalf("waiting for %s %s: %v", op, name, err)
		case <-timeout:
			t.Fatalf("no %s %s within 10s, got %v", op, name, before)
		}
	}
}

// A folder the watcher watches can be removed with what is in it, and its name taken by a file or
// a folder right away, also while nobody reads the events. A handle on each watched folder kept
// its delete pending: "The directory is not empty", then "Access is denied".
func TestTreeWatcherLetsAWatchedFolderGo(t *testing.T) {
	dir := t.TempDir()
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir)
	for round := range 20 {
		a := filepath.Join(dir, "a")
		writeFile(t, dir, "a/b/c/x.ts", "x")
		addWatch(t, sys, a, filepath.Join(a, "b"), filepath.Join(a, "b", "c"))
		if err := os.RemoveAll(a); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if round%2 == 0 {
			if err := os.WriteFile(a, []byte("x"), 0o644); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
			if err := os.Remove(a); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		for _, d := range []string{filepath.Join(a, "b", "c"), filepath.Join(a, "b"), a} {
			if err := sys.remove(d); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// add and remove never wait for the events to be read, also when they open or close a tree.
func TestTreeWatcherAddsAndRemovesWithEventsUnread(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir)
	for i := range 200 {
		writeFile(t, dir, fmt.Sprintf("f%d.ts", i), "x")
	}
	time.Sleep(200 * time.Millisecond) // for the events to come, and none is read
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			for _, d := range []string{sub, other} {
				if err := sys.add(d); err != nil {
					return err
				}
			}
			for _, d := range []string{sub, other, dir} {
				if err := sys.remove(d); err != nil {
					return err
				}
			}
			return nil
		}()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("add or remove waits for the events to be read")
	}
}

// Only the folders added and what is in them have events: an install in node_modules makes none
// past the folder itself.
func TestTreeWatcherReportsOnlyTheFoldersAdded(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "src/keep.ts", "x")
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir, filepath.Join(dir, "src"))
	for i := range 300 {
		writeFile(t, dir, fmt.Sprintf("node_modules/pkg%d/lib/index.js", i%10), "x")
	}
	writeFile(t, dir, "src/a.ts", "x")
	for _, ev := range waitEvent(t, sys, filepath.Join(dir, "src", "a.ts"), fsnotify.Create) {
		if strings.HasPrefix(ev.Name, filepath.Join(dir, "node_modules")+`\`) {
			t.Fatalf("an event of a folder not added: %v", ev)
		}
	}
}

// Events name a path in the case its folder was added in, whatever case the change was made with.
func TestTreeWatcherNamesPathsAsAdded(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Src/keep.ts", "x")
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir, filepath.Join(dir, "Src"))
	writeFile(t, dir, "SRC/a.ts", "x")
	waitEvent(t, sys, filepath.Join(dir, "Src", "a.ts"), fsnotify.Create)
}

// A rename names the old path, then the new one.
func TestTreeWatcherReportsRenames(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "src/a.ts", "x")
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir, filepath.Join(dir, "src"))
	if err := os.Rename(filepath.Join(dir, "src", "a.ts"), filepath.Join(dir, "src", "b.ts")); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, sys, filepath.Join(dir, "src", "a.ts"), fsnotify.Rename)
	waitEvent(t, sys, filepath.Join(dir, "src", "b.ts"), fsnotify.Create)
}

// waitLost reads events until events are reported lost.
func waitLost(t *testing.T, sys *systemWatcher) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case <-sys.events:
		case err := <-sys.errors:
			if !errors.Is(err, fsnotify.ErrEventOverflow) {
				t.Fatal(err)
			}
			return
		case <-timeout:
			t.Fatal("no events were reported lost within 10s")
		}
	}
}

// Events lost are reported before any event of a change made after them, as the watcher takes an
// event of its own file as the sign that every change before it was seen.
func TestTreeWatcherReportsLostEventsInOrder(t *testing.T) {
	size := notifyBufSize
	notifyBufSize = 512
	defer func() { notifyBufSize = size }()
	dir := t.TempDir()
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir)
rounds:
	for round := range 5 {
		for i := range 300 {
			writeFile(t, dir, fmt.Sprintf("r%d-file-with-a-long-name-%d.ts", round, i), "x")
		}
		time.Sleep(200 * time.Millisecond)
		after := filepath.Join(dir, fmt.Sprintf("after-%d.ts", round))
		writeFile(t, dir, filepath.Base(after), "x")
		time.Sleep(200 * time.Millisecond)
		timeout := time.After(10 * time.Second)
		for lost := false; ; {
			// Events first: an event that could be read before the report must not be there.
			select {
			case ev := <-sys.events:
				if ev.Name == after {
					if !lost {
						t.Fatalf("round %d: %s came before the report of events lost", round, after)
					}
					continue rounds
				}
				continue
			default:
			}
			select {
			case ev := <-sys.events:
				if ev.Name == after {
					if !lost {
						t.Fatalf("round %d: %s came before the report of events lost", round, after)
					}
					continue rounds
				}
			case err := <-sys.errors:
				if !errors.Is(err, fsnotify.ErrEventOverflow) {
					t.Fatal(err)
				}
				lost = true
			case <-timeout:
				t.Fatalf("round %d: no event of %s within 10s", round, after)
			}
		}
	}
}

// More changes than a read holds, made while the events are not read, are lost: that is reported,
// for the watcher to compare everything again, and the events after it come as before.
func TestTreeWatcherReportsLostEvents(t *testing.T) {
	size := notifyBufSize
	notifyBufSize = 512
	defer func() { notifyBufSize = size }()
	dir := t.TempDir()
	sys := newTreeWatcher(t)
	addWatch(t, sys, dir)
	for i := range 300 {
		writeFile(t, dir, fmt.Sprintf("file-with-a-long-name-%d.ts", i), "x")
	}
	waitLost(t, sys)
	writeFile(t, dir, "after.ts", "x")
	waitEvent(t, sys, filepath.Join(dir, "after.ts"), fsnotify.Create)
}

// A folder added after a folder inside it, such as the target of a link and then its parent, takes
// over its events, and no handle stays on the inner one. The changes the inner one had not passed
// on yet go with its handle, so the takeover reports events lost, for the watcher to compare
// everything again.
func TestTreeWatcherTakesInAnInnerTree(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "x", "y")
	writeFile(t, dir, "x/y/keep.ts", "x")
	sys := newTreeWatcher(t)
	addWatch(t, sys, inner)
	writeFile(t, dir, "x/y/before.ts", "x")
	addWatch(t, sys, dir, filepath.Join(dir, "x"))
	waitLost(t, sys)
	writeFile(t, dir, "x/y/f.ts", "x")
	f := filepath.Join(inner, "f.ts")
	waitEvent(t, sys, f, fsnotify.Create)
	for quiet := time.After(300 * time.Millisecond); ; {
		select {
		case ev := <-sys.events:
			if ev.Name == f && ev.Has(fsnotify.Create) {
				t.Fatalf("reported twice: %v", ev)
			}
			continue
		case err := <-sys.errors:
			t.Fatal(err)
		case <-quiet:
		}
		break
	}
	if err := os.RemoveAll(filepath.Join(dir, "x")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The top folder of a tree can be removed too: its removal is reported, and the handle on it goes,
// so it is gone for good.
func TestTreeWatcherReportsItsTopFolderRemoved(t *testing.T) {
	top := filepath.Join(t.TempDir(), "top")
	writeFile(t, top, "a.ts", "x")
	sys := newTreeWatcher(t)
	addWatch(t, sys, top)
	if err := os.RemoveAll(top); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, sys, top, fsnotify.Remove)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Lstat(top); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the folder is still there 5s after its removal was reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(top, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}
