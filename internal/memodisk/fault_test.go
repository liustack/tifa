package memodisk

import (
	"fmt"
	"maps"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The disk may fail any call: a read gives an error, a write stops half way or finds the disk
// full, a file cannot be made, opened or deleted. The store turns off then, and from that moment
// finds nothing and takes nothing, and no page it gave before or gives after is another page.
// What the failed call left in the folder is read by the next start, which has to get along with it.

// faulty fails the calls of the store, counting them by kind.
type faulty struct {
	mu    sync.Mutex
	calls map[string]int
	// at is the number of the call of each kind that fails, and from says whether the later ones
	// fail too, as a full disk does.
	at    map[string]int
	from  bool
	fired map[string]int
}

// hit counts a call of kind and reports whether it fails.
func (f *faulty) hit(kind string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[kind]++
	at, ok := f.at[kind]
	if !ok || f.calls[kind] < at || f.calls[kind] > at && !f.from {
		return false
	}
	f.fired[kind]++
	return true
}

func (f *faulty) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.fired {
		n += c
	}
	return n
}

type faultyFile struct {
	segFile
	f *faulty
}

func (ff *faultyFile) ReadAt(b []byte, off int64) (int, error) {
	if ff.f.hit("read") {
		// Some of the bytes came before the error.
		n, _ := ff.segFile.ReadAt(b[:len(b)/2], off)
		return n, syscall.EIO
	}
	return ff.segFile.ReadAt(b, off)
}

func (ff *faultyFile) Write(b []byte) (int, error) {
	if ff.f.hit("write") {
		return 0, syscall.ENOSPC
	}
	if ff.f.hit("shortwrite") {
		n, _ := ff.segFile.Write(b[:len(b)/2])
		return n, syscall.ENOSPC
	}
	return ff.segFile.Write(b)
}

func (ff *faultyFile) Stat() (os.FileInfo, error) {
	if ff.f.hit("stat") {
		return nil, syscall.EIO
	}
	return ff.segFile.Stat()
}

func (f *faulty) install(t *testing.T) (restore func()) {
	create, open, remove := createSegment, openSegment, removeFile
	createSegment = func(path string) (segFile, error) {
		if f.hit("create") {
			return nil, syscall.ENOSPC
		}
		sf, err := create(path)
		if err != nil {
			return nil, err
		}
		return &faultyFile{sf, f}, nil
	}
	openSegment = func(path string) (segFile, error) {
		if f.hit("open") {
			return nil, syscall.EIO
		}
		sf, err := open(path)
		if err != nil {
			return nil, err
		}
		return &faultyFile{sf, f}, nil
	}
	removeFile = func(path string) error {
		if f.hit("remove") {
			return syscall.EIO
		}
		return remove(path)
	}
	restore = func() { createSegment, openSegment, removeFile = create, open, remove }
	t.Cleanup(restore)
	return restore
}

func TestFaultInjection(t *testing.T) {
	// Each kind of call fails at its first calls, once, and from there on for the writes.
	kinds := []string{"create", "open", "stat", "read", "write", "shortwrite", "remove"}
	maxAt := 4
	if os.Getenv("TIFA_POWERLOSS") == "long" {
		maxAt = 25
	}
	reached := map[string]int{}
	for _, kind := range kinds {
		for at := 1; at <= maxAt; at++ {
			for _, from := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/from=%v", kind, at, from), func(t *testing.T) {
					// A first run leaves segments to scan, and some of them to remove.
					dir := memoDir(t)
					o := workloadOptions(dir)
					first := open(t, o)
					waitReady(t, first)
					w := runWorkload(t, first, 1, 120)
					first.Close()

					f := &faulty{calls: map[string]int{}, at: map[string]int{kind: at}, from: from, fired: map[string]int{}}
					restore := f.install(t)
					s, err := Open(o)
					if err != nil {
						t.Fatal(err)
					}
					defer s.Close()
					// A scan ends ready or off.
					for deadline := time.Now().Add(10 * time.Second); !s.Stats().Ready && !s.Stats().Off; time.Sleep(100 * time.Microsecond) {
						if time.Now().After(deadline) {
							t.Fatal("the scan did not end")
						}
					}
					w2 := runWorkload(t, s, 2, 120)
					if !s.Stats().Off {
						s.flushNow()
					}
					all := pages{}
					maps.Copy(all, w)
					maps.Copy(all, w2)
					hits, bad := all.check(s)
					if bad != "" {
						t.Fatal(bad)
					}
					st := s.Stats()
					if f.total() > 0 {
						reached[kind]++
						if !st.Off {
							t.Fatalf("a %s failed (%d times) and the store is on: %+v", kind, f.total(), st)
						}
						if hits != 0 || st.Entries != 0 || s.Has("page/1/0") || s.Put("late", bytesValue("x")) {
							t.Fatalf("an off store serves: %d hits, %+v", hits, st)
						}
					} else if st.Off {
						t.Fatalf("no call failed and the store is off: %+v", st)
					}
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
					// What the failed call left behind is read by the next start.
					restore()
					if bad := recovers(t, o, all); bad != "" {
						t.Fatalf("after the fault, the next start: %s", bad)
					}
				})
			}
		}
	}
	for _, kind := range kinds {
		if reached[kind] == 0 {
			t.Errorf("no run reached a failing %s call: the sweep tests nothing", kind)
		}
	}
}
