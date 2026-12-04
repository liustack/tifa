//go:build windows

package devserver

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// holdPage starts a watcher of dir that, while hold is set, finds app/page.tsx held by another
// program when it hashes it, and sends to hits each time. A file opened by another program with
// no sharing does not do it: Go opens files with FILE_FLAG_BACKUP_SEMANTICS, and on the Windows
// runners of GitHub, whose account may back up files, that open goes through.
func holdPage(t *testing.T, dir string) (w *watcher, hold *atomic.Bool, hits <-chan struct{}) {
	t.Helper()
	page := filepath.Join(dir, "app", "page.tsx")
	hold = new(atomic.Bool)
	hit := make(chan struct{}, 100)
	open := openToHash
	openToHash = func(name string) (*os.File, error) {
		if name == page && hold.Load() {
			hit <- struct{}{}
			return nil, &fs.PathError{Op: "open", Path: name, Err: errSharingViolation}
		}
		return open(name)
	}
	t.Cleanup(func() { openToHash = open })
	return startWatcher(t, dir), hold, hit
}

// waitHit waits for the next hash that found the file held.
func waitHit(t *testing.T, hits <-chan struct{}) {
	t.Helper()
	select {
	case <-hits:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher did not find the file held")
	}
}

// changedTo returns the checksum the watcher recorded as the content of app/page.tsx since the
// changes were last taken, "" for a file it took as removed, and whether it recorded a change.
func changedTo(w *watcher) (string, bool) {
	w.changes.mu.Lock()
	defer w.changes.mu.Unlock()
	sum, ok := w.changes.after["app/page.tsx"]
	return sum, ok
}

// Another program may hold a file without letting others open it, as an antivirus may when it
// scans a saved file, or Windows with a file that a rename replaces. Letting it go makes no event.
// The watcher looks at it again and sees the save, and a sync waits for that.
func TestWatcherLooksAgainAtAFileAnotherProgramHeld(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "app/page.tsx", "v0")
	w, hold, hits := holdPage(t, dir)
	hold.Store(true)
	writeFile(t, dir, "app/page.tsx", "v1")
	waitHit(t, hits)
	if sum, ok := changedTo(w); ok {
		t.Fatalf("a file another program held changed to %q in the watcher's eyes", sum)
	}
	synced := make(chan struct{})
	go func() {
		w.sync(context.Background())
		close(synced)
	}()
	waitHit(t, hits) // the watcher looked again, while the sync waits
	select {
	case <-synced:
		t.Fatal("the sync ended before the watcher could hash the held file")
	default:
	}
	hold.Store(false)
	select {
	case <-synced:
	case <-time.After(5 * time.Second):
		t.Fatal("the sync did not end once the file was free")
	}
	want, err := checksum(filepath.Join(dir, "app", "page.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	if sum, ok := changedTo(w); !ok || sum != want {
		t.Fatalf("the save was not seen once the file was free: recorded %q, %v", sum, ok)
	}
}

// A file held for longer than the watcher tries keeps what the watcher knew of it, and its next
// save is seen.
func TestWatcherKeepsAFileHeldForLong(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "app/page.tsx", "v0")
	w, hold, hits := holdPage(t, dir)
	hold.Store(true)
	writeFile(t, dir, "app/page.tsx", "v1")
	for range 1 + heldTries {
		waitHit(t, hits)
	}
	time.Sleep(3 * heldWait) // the watcher gave up
	if sum, ok := changedTo(w); ok {
		t.Fatalf("a file another program held changed to %q in the watcher's eyes", sum)
	}
	hold.Store(false)
	writeFile(t, dir, "app/page.tsx", "v2")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.sync(ctx)
	want, err := checksum(filepath.Join(dir, "app", "page.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	if sum, ok := changedTo(w); !ok || sum != want {
		t.Fatalf("the next save was not seen: recorded %q, %v", sum, ok)
	}
}

// holdForDelete opens name as a delete or a rename of it does while it runs: with DELETE access,
// letting others read, write and delete. The handle closes when the test ends.
func holdForDelete(t *testing.T, name string) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}

// A program that deletes or renames a directory or a file holds it with DELETE access for a
// moment, as a generator does that writes its output again. os.Open does not let others delete
// what it opens, so it fails on what such a program holds. The watcher lists and hashes what is
// held this way, and lets others delete what it has open.
func TestWatcherReadsWhatIsBeingDeleted(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "app/gen/a.ts", "v0")
	w, err := newWatcher(dir, nil, func(msg string) { t.Log(msg) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	gen := filepath.Join(dir, "app", "gen")
	a := filepath.Join(gen, "a.ts")
	writeFile(t, dir, "app/gen/a.ts", "v1")
	holdForDelete(t, gen)
	holdForDelete(t, a)
	if _, err := os.ReadDir(gen); !errors.Is(err, errSharingViolation) {
		t.Fatalf("os.ReadDir of a directory being deleted: %v, want a sharing violation", err)
	}
	if err := w.list("app/gen", rescan); err != nil {
		t.Fatalf("listing a directory being deleted ended the watcher: %v", err)
	}
	if err := w.look("app/gen/a.ts", hinted); err != nil {
		t.Fatal(err)
	}
	if len(w.held) != 0 {
		t.Fatalf("the watcher could not hash a file being deleted: %v", w.held)
	}
	want, err := checksum(a)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.changes.after["app/gen/a.ts"]; got != want {
		t.Fatalf("recorded %q for the file being deleted, want %q", got, want)
	}

	f, err := openShared(a)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Remove(a); err != nil {
		t.Fatalf("a file the watcher has open cannot be deleted: %v", err)
	}
}
