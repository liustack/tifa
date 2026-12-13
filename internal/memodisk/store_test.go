package memodisk

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bytesValue is a value of the tests.
type bytesValue []byte

func (v bytesValue) Len() int                 { return len(v) }
func (v bytesValue) AppendTo(b []byte) []byte { return append(b, v...) }

// valueOf is the value the tests store under key: n bytes that hold the key, so a value read under
// another key shows.
func valueOf(key string, n int) []byte {
	b := make([]byte, 0, n)
	for len(b) < n {
		b = append(b, key...)
		b = append(b, '|')
	}
	return b[:n]
}

// testOptions are small sizes, so that a test fills segments fast.
func testOptions(dir string) Options {
	return Options{Dir: dir, Build: "build-1", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10, Rate: 1 << 40, Idle: 10 * time.Millisecond}
}

func open(t *testing.T, o Options) *Store {
	t.Helper()
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// waitReady waits until s holds its folder and finished its scan.
func waitReady(t *testing.T, s *Store) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !s.Stats().Ready {
		if time.Now().After(deadline) {
			t.Fatal("the store did not get ready")
		}
		time.Sleep(time.Millisecond)
	}
}

// get returns the value of key in s, nil when s has none.
func get(s *Store, key string) []byte {
	var out []byte
	s.Get(key, func(v []byte) error {
		out = bytes.Clone(v)
		return nil
	})
	return out
}

// put stores key with its value and waits until the writer took it in.
func put(t *testing.T, s *Store, key string, n int) {
	t.Helper()
	if !s.Put(key, bytesValue(valueOf(key, n))) {
		t.Fatalf("put %s: dropped", key)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !s.Has(key) {
		if time.Now().After(deadline) {
			t.Fatalf("put %s: never indexed", key)
		}
		time.Sleep(100 * time.Microsecond)
	}
}

func TestPutGetAndRestart(t *testing.T) {
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	for i := range 20 {
		put(t, s, fmt.Sprintf("key-%d", i), 1000+i)
	}
	// Some are still in the buffer, some in the file: both read the same.
	for i := range 20 {
		key := fmt.Sprintf("key-%d", i)
		if got := get(s, key); !bytes.Equal(got, valueOf(key, 1000+i)) {
			t.Fatalf("%s: got %d bytes", key, len(got))
		}
	}
	if get(s, "none") != nil {
		t.Fatal("a key never stored was found")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The next process of the same build starts warm.
	s2 := open(t, testOptions(dir))
	waitReady(t, s2)
	for i := range 20 {
		key := fmt.Sprintf("key-%d", i)
		if got := get(s2, key); !bytes.Equal(got, valueOf(key, 1000+i)) {
			t.Fatalf("after a restart %s: got %d bytes", key, len(got))
		}
	}
	if st := s2.Stats(); st.Entries != 20 || st.Hits != 20 {
		t.Fatalf("stats %+v", st)
	}
}

// writeSegment writes entries into a store of one build and returns the bytes of its one segment
// and the values by key.
func writeSegment(t *testing.T, entries int) ([]byte, map[string][]byte) {
	t.Helper()
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	want := map[string][]byte{}
	for i := range entries {
		key := fmt.Sprintf("k%02d", i)
		want[key] = valueOf(key, 20+7*i)
		put(t, s, key, 20+7*i)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	segs, _ := filepath.Glob(filepath.Join(s.dir, "*.seg"))
	if len(segs) != 1 {
		t.Fatalf("segments %v, want one", segs)
	}
	data, err := os.ReadFile(segs[0])
	if err != nil {
		t.Fatal(err)
	}
	return data, want
}

// checkOpen opens a store whose one segment holds data and checks that every key reads its own
// value or nothing. It returns the keys found.
func checkOpen(t *testing.T, data []byte, want map[string][]byte) int {
	t.Helper()
	dir := memoDir(t)
	o := testOptions(dir)
	build := filepath.Join(dir, folderName(o.Build))
	if err := os.MkdirAll(build, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(build, segmentName(1)), data, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitReady(t, s)
	found := 0
	for key, value := range want {
		got := get(s, key)
		if got == nil {
			continue
		}
		if !bytes.Equal(got, value) {
			t.Fatalf("%s read %q", key, got)
		}
		found++
	}
	return found
}

// A segment cut at any byte, as a crash leaves it, reads every whole entry before the cut and
// nothing else.
func TestCrashCutAtEveryOffset(t *testing.T) {
	data, want := writeSegment(t, 12)
	// The offset where each entry ends, in the order they were written.
	var ends []int
	for i := range 12 {
		key := fmt.Sprintf("k%02d", i)
		end := headerSize + len(key) + len(want[key])
		if len(ends) > 0 {
			end += ends[len(ends)-1]
		}
		ends = append(ends, end)
	}
	if ends[len(ends)-1] != len(data) {
		t.Fatalf("the segment has %d bytes, the entries %d", len(data), ends[len(ends)-1])
	}
	for cut := 0; cut <= len(data); cut++ {
		whole := 0
		for _, end := range ends {
			if end <= cut {
				whole++
			}
		}
		if found := checkOpen(t, data[:cut], want); found != whole {
			t.Fatalf("cut at %d: found %d entries, want %d", cut, found, whole)
		}
	}
}

// A byte changed anywhere in a segment never reads as another value, at the scan as on a read.
func TestCrashFlippedBytes(t *testing.T) {
	data, want := writeSegment(t, 6)
	for i := range data {
		for _, mask := range []byte{0x01, 0x80, 0xff} {
			bad := bytes.Clone(data)
			bad[i] ^= mask
			if found := checkOpen(t, bad, want); found == len(want) {
				t.Fatalf("byte %d ^ %#x: every entry still reads", i, mask)
			}
		}
	}
	// A byte changed after the scan: the read checks the entry again.
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	put(t, s, "flip", 3000)
	put(t, s, "kept", 3000)
	s.flushNow()
	path := filepath.Join(s.dir, segmentName(1))
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{'!'}, headerSize+10); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := get(s, "flip"); got != nil {
		t.Fatalf("a changed entry read %d bytes", len(got))
	}
	if s.Has("flip") {
		t.Fatal("a changed entry stays in the index")
	}
	if got := get(s, "kept"); !bytes.Equal(got, valueOf("kept", 3000)) {
		t.Fatal("the entry after the changed one does not read")
	}
}

// Readers run while segments are written, entries put again at the head and segments dropped.
func TestConcurrentReadersAndEviction(t *testing.T) {
	dir := memoDir(t)
	o := testOptions(dir)
	var inRAM sync.Map
	o.InRAM = func(key string) bool { _, ok := inRAM.Load(key); return ok }
	s := open(t, o)
	waitReady(t, s)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var reads, found atomic.Int64
	keys := 600
	for w := range 2 {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(w), 1))
			for {
				select {
				case <-stop:
					return
				default:
				}
				key := fmt.Sprintf("key-%d", r.IntN(keys))
				s.Put(key, bytesValue(valueOf(key, 500+len(key)*37)))
				if r.IntN(4) == 0 {
					inRAM.Store(key, true)
				} else {
					inRAM.Delete(key)
				}
				runtime.Gosched()
			}
		})
	}
	var bad atomic.Value
	for r := range 4 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(r), 2))
			for {
				select {
				case <-stop:
					return
				default:
				}
				key := fmt.Sprintf("key-%d", rng.IntN(keys))
				reads.Add(1)
				s.Get(key, func(v []byte) error {
					found.Add(1)
					if !bytes.Equal(v, valueOf(key, 500+len(key)*37)) {
						bad.Store(key)
					}
					return nil
				})
			}
		})
	}
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if k := bad.Load(); k != nil {
		t.Fatalf("%v read another value", k)
	}
	st := s.Stats()
	t.Logf("reads %d, found %d, stats %+v", reads.Load(), found.Load(), st)
	if st.Errors != 0 || found.Load() == 0 || st.Reinserted == 0 || st.Removed == 0 {
		t.Fatalf("stats %+v, found %d", st, found.Load())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	segs, _ := filepath.Glob(filepath.Join(s.dir, "*.seg"))
	if len(segs) > 4 {
		t.Fatalf("%d segments left, the most is 4", len(segs))
	}
}

// An entry hit while on disk is put again at the head before its segment goes, unless it is in
// RAM, and the others go with their segment.
func TestReinsertHitEntries(t *testing.T) {
	dir := memoDir(t)
	o := testOptions(dir)
	o.InRAM = func(key string) bool { return key == "ram" }
	s := open(t, o)
	waitReady(t, s)
	for _, key := range []string{"hit", "cold", "ram"} {
		put(t, s, key, 4000)
	}
	for _, key := range []string{"hit", "ram"} {
		if get(s, key) == nil {
			t.Fatalf("%s not found", key)
		}
	}
	// Fill four more segments, so the first goes.
	for i := 0; s.Stats().Removed == 0; i++ {
		put(t, s, fmt.Sprintf("fill-%d", i), 4000)
	}
	if got := get(s, "hit"); !bytes.Equal(got, valueOf("hit", 4000)) {
		t.Fatal("an entry hit on disk went with its segment")
	}
	for _, key := range []string{"cold", "ram"} {
		if s.Has(key) {
			t.Fatalf("%s was put again at the head", key)
		}
	}
}

// A segment that a reader holds is deleted when the reader lets it go, and the reader reads it
// whole. Windows cannot delete a file that Go's os.Open opened.
func TestRemoveSegmentAReaderHolds(t *testing.T) {
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	put(t, s, "held", 4000)
	s.flushNow()
	seg, l, ok := s.acquire("held")
	if !ok {
		t.Fatal("held: not on disk")
	}
	path := filepath.Join(s.dir, segmentName(1))
	for i := 0; s.Stats().Removed == 0; i++ {
		put(t, s, fmt.Sprintf("fill-%d", i), 4000)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the segment a reader holds was deleted: %v", err)
	}
	raw := make([]byte, l.n)
	if _, err := seg.r.ReadAt(raw, int64(l.off)); err != nil {
		t.Fatal(err)
	}
	if _, value, ok := checkEntry(raw, "held"); !ok || !bytes.Equal(value, valueOf("held", 4000)) {
		t.Fatal("the held segment reads another value")
	}
	s.release(seg)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the segment is still there once let go: %v", err)
	}
}

// Past the rate cap, and with a writer that falls behind, writes are dropped and counted.
func TestDroppedWrites(t *testing.T) {
	o := testOptions(memoDir(t))
	o.Rate = 10 << 10
	s := open(t, o)
	waitReady(t, s)
	for i := range 100 {
		key := fmt.Sprintf("key-%d", i)
		s.Put(key, bytesValue(valueOf(key, 2000)))
	}
	// The writer may still hold some in its queue.
	deadline := time.Now().Add(5 * time.Second)
	for st := s.Stats(); st.Writes+st.Dropped < 100 && time.Now().Before(deadline); st = s.Stats() {
		time.Sleep(time.Millisecond)
	}
	if st := s.Stats(); st.Dropped == 0 || st.Writes == 0 || st.Writes+st.Dropped != 100 {
		t.Fatalf("stats %+v", st)
	}
	// A value larger than a buffer is not written.
	if s.Put("big", bytesValue(make([]byte, o.BufferSize))) {
		t.Fatal("a value larger than a buffer went in")
	}
}

// An error of the disk turns the store off: it finds nothing and takes nothing.
func TestIOErrorTurnsTheStoreOff(t *testing.T) {
	var logged []string
	o := testOptions(memoDir(t))
	o.Log = func(msg string, args ...any) { logged = append(logged, msg) }
	s := open(t, o)
	waitReady(t, s)
	put(t, s, "a", 100)
	s.flushNow()
	s.breakWrites()
	// The writer takes b in before the flush, which fails on the closed file, or the flush of its
	// idle timer fails first. A put still queued may be taken in after flushNow returns.
	tryPut(s, "b", valueOf("b", 100))
	s.flushNow()
	st := s.Stats()
	if st.Errors != 1 || !st.Off || s.Has("a") || get(s, "a") != nil || s.Put("c", bytesValue(valueOf("c", 100))) {
		t.Fatalf("after an error: %+v", st)
	}
	if len(logged) != 1 {
		t.Fatalf("logged %q, want one line", logged)
	}
}

// The folder of another build that no process holds is deleted at start.
func TestOtherBuildsFolderDeleted(t *testing.T) {
	dir := memoDir(t)
	old := open(t, Options{Dir: dir, Build: "old", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10})
	waitReady(t, old)
	put(t, old, "a", 100)
	old.Close()
	live := open(t, Options{Dir: dir, Build: "live", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10})
	waitReady(t, live)
	// A file of the user's own in the folder is no folder of a build, and stays.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := open(t, testOptions(dir))
	waitReady(t, s)
	names := func() []string {
		entries, _ := os.ReadDir(dir)
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		slices.Sort(out)
		return out
	}
	want := []string{folderName("build-1"), folderName("live"), "notes.txt"}
	slices.Sort(want)
	if got := names(); !slices.Equal(got, want) {
		t.Fatalf("folders %v, want %v", got, want)
	}
}

func TestFolderModeRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits for others")
	}
	dir := filepath.Join(t.TempDir(), "memo")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Open(testOptions(dir))
	if err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("a folder others can read: %v", err)
	}
	// A folder that is not there is made with 0700.
	fresh := filepath.Join(t.TempDir(), "a", "memo")
	s := open(t, testOptions(fresh))
	waitReady(t, s)
	fi, err := os.Stat(fresh)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("made %v, %v", fi.Mode(), err)
	}
}

// memoDir is a folder for a store that does not exist yet, in one only the user may read.
func memoDir(t *testing.T) string { return filepath.Join(t.TempDir(), "memo") }

// BenchmarkGet reads a value of 32 KiB from a segment the page cache holds.
func BenchmarkGet(b *testing.B) {
	o := testOptions(filepath.Join(b.TempDir(), "memo"))
	o.Size, o.SegmentSize, o.BufferSize = 1<<30, 64<<20, 1<<20
	s, err := Open(o)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for !s.Stats().Ready {
		time.Sleep(time.Millisecond)
	}
	keys := make([]string, 256)
	for i := range keys {
		keys[i] = fmt.Sprintf("%034d", i)
		for !s.Put(keys[i], bytesValue(valueOf(keys[i], 32<<10))) {
			time.Sleep(time.Millisecond)
		}
	}
	s.flushNow()
	b.SetBytes(32 << 10)
	b.ResetTimer()
	for i := range b.N {
		if !s.Get(keys[i%len(keys)], func([]byte) error { return nil }) {
			b.Fatal("miss")
		}
	}
}
