package memodisk

import (
	"fmt"
	"maps"
	"os"
	"sync"
	"sync/atomic"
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
	// armed is set once the scan ended: from then on the reads fail as "getread", the reads of a
	// lookup, and no more as "read", the reads of the scan.
	armed atomic.Bool
}

func (f *faulty) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fired[kind]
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
	w bool // the file the store writes
}

func (ff *faultyFile) ReadAt(b []byte, off int64) (int, error) {
	kind := "read"
	if ff.f.armed.Load() {
		kind = "getread"
	}
	if ff.f.hit(kind) {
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

func (ff *faultyFile) Sync() error {
	if ff.f.hit("sync") {
		return syscall.EIO
	}
	return ff.segFile.Sync()
}

func (ff *faultyFile) Close() error {
	err := ff.segFile.Close()
	if ff.w && ff.f.hit("close") {
		return syscall.EIO
	}
	return err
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
		return &faultyFile{sf, f, true}, nil
	}
	openSegment = func(path string) (segFile, error) {
		if f.hit("open") {
			return nil, syscall.EIO
		}
		sf, err := open(path)
		if err != nil {
			return nil, err
		}
		return &faultyFile{sf, f, false}, nil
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
	// Each kind of call fails at its first calls, once, and from there on.
	kinds := []string{"create", "open", "stat", "read", "getread", "write", "shortwrite", "remove", "close", "sync"}
	maxAt := 4
	if os.Getenv("TIFA_POWERLOSS") == "long" {
		maxAt = 25
	}
	for _, kind := range kinds {
		// A store syncs once, at its close.
		last := maxAt
		if kind == "sync" {
			last = 1
		}
		for at := 1; at <= last; at++ {
			for _, from := range []bool{false, true} {
				if kind == "sync" && from {
					continue
				}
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
					f.armed.Store(true)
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
					closed := kind == "close" || kind == "sync"
					if kind != "sync" {
						// The sync is the last call of the store, at its close.
						if f.count(kind) == 0 {
							t.Fatalf("no %s call failed: the test tests nothing (calls %v)", kind, f.calls)
						}
						if !st.Off {
							t.Fatalf("a %s failed (%d times) and the store is on: %+v", kind, f.count(kind), st)
						}
						if hits != 0 || st.Entries != 0 || s.Has("page/1/0") || s.Put("late", bytesValue("x")) {
							t.Fatalf("an off store serves: %d hits, %+v", hits, st)
						}
					} else if st.Off {
						t.Fatalf("no call failed yet and the store is off: %+v", st)
					}
					err = s.Close()
					if closed && f.count(kind) == 0 {
						t.Fatalf("no %s call failed: the test tests nothing (calls %v)", kind, f.calls)
					}
					if kind == "sync" && (err == nil || s.Stats().Errors == 0) {
						t.Fatalf("a sync failed, Close returned %v and the store counts %d errors", err, s.Stats().Errors)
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
}
