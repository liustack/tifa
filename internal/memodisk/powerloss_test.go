package memodisk

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liustack/tifa/internal/powerloss"
)

// The tests here play power losses on the segments of a store. A run of the store is recorded
// file by file (recorder), and then, for many moments of it, powerloss.Disk builds the files a
// power loss at that moment could leave. A store starts on them and has to give back only pages
// that were stored, and give them back whole. The store never syncs a segment before it closes, so
// every kind of loss applies to every segment, and a segment or its name can be lost too.
//
// powerloss.Disk is adapted from liustack/sqlite internal/powerloss, and this follows its
// TestPowerLoss.
//
// The default run takes a few seconds. TIFA_POWERLOSS=long plays more moments and seeds, and
// TIFA_POWERLOSS_CASE=<moment>,<kind>,<garbage 0 or 1>,<seed> plays one case again, which a
// failure prints, together with a folder that holds the files of the case.

// recorded is one change of a file.
type recorded struct {
	op   string // "create", "write", "sync" or "remove"
	name string
	off  int64
	data []byte
}

// recorder logs what the store does to its segments, and swaps the file functions of the store for
// ones that log what they do on the real files.
type recorder struct {
	mu  sync.Mutex
	log []recorded
}

func (r *recorder) add(x recorded) {
	r.mu.Lock()
	r.log = append(r.log, x)
	r.mu.Unlock()
}

// recordedFile logs what is written to the file under the store.
type recordedFile struct {
	segFile
	r    *recorder
	name string
	off  int64
}

func (f *recordedFile) Write(b []byte) (int, error) {
	n, err := f.segFile.Write(b)
	if n > 0 {
		f.r.add(recorded{op: "write", name: f.name, off: f.off, data: bytes.Clone(b[:n])})
		f.off += int64(n)
	}
	return n, err
}

func (f *recordedFile) Sync() error {
	err := f.segFile.Sync()
	if err == nil {
		f.r.add(recorded{op: "sync", name: f.name})
	}
	return err
}

// install swaps the file functions of the store, until the returned function is called or the
// test ends.
func (r *recorder) install(t *testing.T) (restore func()) {
	create, remove := createSegment, removeFile
	createSegment = func(path string) (segFile, error) {
		f, err := create(path)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(path)
		r.add(recorded{op: "create", name: name})
		return &recordedFile{segFile: f, r: r, name: name}, nil
	}
	removeFile = func(path string) error {
		err := remove(path)
		if err == nil {
			r.add(recorded{op: "remove", name: filepath.Base(path)})
		}
		return err
	}
	restore = func() { createSegment, removeFile = create, remove }
	t.Cleanup(restore)
	return restore
}

// diskAt is the disk after the first n changes of the log, as the program made them.
func diskAt(log []recorded, n int) *powerloss.Disk {
	d := powerloss.Empty()
	for i, x := range log[:n] {
		switch x.op {
		case "create":
			d.Create(x.name)
		case "write":
			d.Write(i+1, x.name, x.off, x.data)
		case "sync":
			d.Sync(x.name)
		case "remove":
			d.Delete(x.name)
		}
	}
	return d
}

// pageOf is the page stored under key: n bytes that nothing else repeats, so a page cut or taken
// from another key differs.
func pageOf(key string, n int) []byte {
	h := fnv.New64a()
	h.Write([]byte(key))
	rng := rand.New(rand.NewPCG(h.Sum64(), uint64(n)))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

// pages is what a workload stored, by key.
type pages map[string][]byte

// check reads every key of w from s and returns what is wrong: a page that is not what was stored.
// It returns how many were found.
func (w pages) check(s *Store) (hits int, bad string) {
	for key, want := range w {
		var got []byte
		if s.Get(key, func(v []byte) error { got = bytes.Clone(v); return nil }) {
			if !bytes.Equal(got, want) {
				return hits, fmt.Sprintf("%s: got %d bytes that are not the %d stored", key, len(got), len(want))
			}
			hits++
		}
	}
	return hits, ""
}

// workloadOptions are small segments and buffers, so that few puts cross buffers and segments, and
// no idle flush: a flush happens when the buffer is full or the workload asks, so the recorded
// changes are the same on every run of a seed.
func workloadOptions(dir string) Options {
	o := testOptions(dir)
	o.Idle = time.Hour
	return o
}

// tryPut hands key to the store and waits until the writer took it in, or the store turned off
// or dropped it.
func tryPut(s *Store, key string, v []byte) bool {
	if !s.Put(key, bytesValue(v)) {
		return false
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Microsecond) {
		if s.Has(key) {
			return true
		}
		if s.Stats().Off {
			return false
		}
	}
	return false
}

// runWorkload puts pages of many sizes in s, reads some back so that evictions write some again,
// flushes at times, and goes on until it crossed several segments and removed some. It returns
// the pages it put, and reports a page it read wrong.
func runWorkload(t *testing.T, s *Store, seed uint64, puts int) pages {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 99))
	w := pages{}
	var keys []string
	for i := range puts {
		key := fmt.Sprintf("page/%d/%d", seed, i)
		n := []int{40, 300, 1500, 3000, 6000}[rng.IntN(5)] + rng.IntN(200)
		page := pageOf(key, n)
		w[key] = page
		if tryPut(s, key, page) {
			keys = append(keys, key)
		}
		// Reading a page marks it, and a marked page is written again at the head before its
		// segment goes.
		if len(keys) > 0 && rng.IntN(3) == 0 {
			k := keys[rng.IntN(len(keys))]
			if got := get(s, k); got != nil && !bytes.Equal(got, w[k]) {
				t.Fatalf("seed %d: %s read wrong while the workload ran", seed, k)
			}
		}
		// A store that is off may have no writer, and has nothing to flush.
		if rng.IntN(7) == 0 && !s.Stats().Off {
			s.flushNow()
		}
	}
	return w
}

// crashCase is one power loss to play: the moment in the log, how the unsynced writes arrived,
// whether the file kept garbage, and the seed of the choices.
type crashCase struct {
	point   int
	kind    int
	garbage bool
	seed    uint64
}

func (c crashCase) String() string {
	g := 0
	if c.garbage {
		g = 1
	}
	return fmt.Sprintf("TIFA_POWERLOSS_CASE=%d,%d,%d,%d (kind %s)", c.point, c.kind, g, c.seed, powerloss.KindNames[c.kind])
}

func parseCase(s string) (crashCase, bool) {
	f := strings.Split(s, ",")
	if len(f) != 4 {
		return crashCase{}, false
	}
	var n [4]uint64
	for i := range n {
		v, err := strconv.ParseUint(f[i], 10, 64)
		if err != nil {
			return crashCase{}, false
		}
		n[i] = v
	}
	return crashCase{int(n[0]), int(n[1]), n[2] == 1, n[3]}, n[1] < powerloss.Kinds
}

// writeFiles puts the files of a crash in the folder of a store of o, and returns the options.
func writeFiles(t *testing.T, root string, files map[string][]byte) Options {
	t.Helper()
	o := testOptions(filepath.Join(root, "memo"))
	folder := filepath.Join(o.Dir, folderName(o.Build))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(folder, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

// recovers starts a store on the files, within a deadline, and returns what is wrong with it,
// empty when nothing is. w is what the run stored: no page it holds may be read as another.
func recovers(t *testing.T, o Options, w pages) string {
	t.Helper()
	var readWrong atomic.Pointer[string]
	type result struct {
		s   *Store
		err error
	}
	started := make(chan result, 1)
	go func() {
		s, err := Open(o)
		if err == nil {
			// Pages are put and read while the scan runs: the first put may start a segment and
			// remove the oldest while the scan reads it.
			for i := range 4 {
				key := fmt.Sprintf("early/%d", i)
				s.Put(key, bytesValue(pageOf(key, 3000)))
			}
			go func() {
				for !s.Stats().Ready && !s.Stats().Off {
					if _, bad := w.check(s); bad != "" {
						readWrong.Store(&bad)
						return
					}
				}
			}()
			for deadline := time.Now().Add(30 * time.Second); !s.Stats().Ready && time.Now().Before(deadline); {
				time.Sleep(200 * time.Microsecond)
			}
		}
		started <- result{s, err}
	}()
	var s *Store
	select {
	case r := <-started:
		if r.err != nil {
			return "open: " + r.err.Error()
		}
		s = r.s
	case <-time.After(30 * time.Second):
		return "the store did not start within 30 s: a scan that does not end"
	}
	defer s.Close()
	if st := s.Stats(); !st.Ready || st.Off || st.Errors != 0 {
		return fmt.Sprintf("the store is not ready and on after a crash: %+v", st)
	}
	if bad := readWrong.Load(); bad != nil {
		return "while the scan ran, " + *bad
	}
	if _, bad := w.check(s); bad != "" {
		return bad
	}
	early := pages{}
	for i := range 4 {
		key := fmt.Sprintf("early/%d", i)
		early[key] = pageOf(key, 3000)
		// The writer takes what is queued when it gets to it, and a flush does not wait for that.
		for deadline := time.Now().Add(5 * time.Second); !s.Has(key) && time.Now().Before(deadline); {
			time.Sleep(100 * time.Microsecond)
		}
	}
	s.flushNow()
	if n, bad := early.check(s); bad != "" || n != len(early) {
		return fmt.Sprintf("of the pages put as the store started, %d of %d found %s", n, len(early), bad)
	}
	// It goes on working: pages put now are written and found, also after a restart.
	fresh := pages{}
	for i := range 6 {
		key := fmt.Sprintf("fresh/%d", i)
		fresh[key] = pageOf(key, 100+700*i)
		if !tryPut(s, key, fresh[key]) {
			return "a put after the crash did not go in: " + fmt.Sprintf("%+v", s.Stats())
		}
	}
	s.flushNow()
	if _, bad := fresh.check(s); bad != "" {
		return "after the crash " + bad
	}
	if n, _ := fresh.check(s); n != len(fresh) {
		return fmt.Sprintf("after the crash only %d of %d new pages are found", n, len(fresh))
	}
	if err := s.Close(); err != nil {
		return "close: " + err.Error()
	}
	s2, err := Open(o)
	if err != nil {
		return "second open: " + err.Error()
	}
	defer s2.Close()
	for deadline := time.Now().Add(30 * time.Second); !s2.Stats().Ready; time.Sleep(200 * time.Microsecond) {
		if time.Now().After(deadline) || s2.Stats().Off {
			return fmt.Sprintf("second start: %+v", s2.Stats())
		}
	}
	if n, bad := fresh.check(s2); bad != "" || n != len(fresh) {
		return fmt.Sprintf("after a restart %d of %d new pages found %s", n, len(fresh), bad)
	}
	if _, bad := w.check(s2); bad != "" {
		return "after a restart " + bad
	}
	return ""
}

// keep copies the files of a failed case to a folder that stays, and returns its path.
func keep(files map[string][]byte) string {
	dir, err := os.MkdirTemp("", "powerloss-case-")
	if err != nil {
		return err.Error()
	}
	for name, b := range files {
		os.WriteFile(filepath.Join(dir, name), b, 0o600)
	}
	return dir
}

func TestPowerLoss(t *testing.T) {
	long := os.Getenv("TIFA_POWERLOSS") == "long"
	puts, points, seeds, workloads := 260, 12, 3, 2
	if long {
		puts, points, seeds, workloads = 600, 150, 12, 6
	}
	var only *crashCase
	if v := os.Getenv("TIFA_POWERLOSS_CASE"); v != "" {
		c, ok := parseCase(v)
		if !ok {
			t.Fatalf("TIFA_POWERLOSS_CASE=%q: want <moment>,<kind>,<garbage>,<seed>", v)
		}
		only = &c
		workloads = 1
	}
	for wl := range workloads {
		if only != nil {
			wl = int(only.seed / 1000)
		}
		rec := &recorder{}
		restore := rec.install(t)
		dir := memoDir(t)
		s := open(t, workloadOptions(dir))
		waitReady(t, s)
		w := runWorkload(t, s, uint64(wl+1), puts)
		s.Close()
		restore()
		log := rec.log
		var creates, removes, writes int
		for _, x := range log {
			switch x.op {
			case "create":
				creates++
			case "remove":
				removes++
			case "write":
				writes++
			}
		}
		t.Logf("workload %d: %d pages, %d changes: %d creates, %d writes, %d removes", wl, len(w), len(log), creates, writes, removes)
		if creates < 4 || removes < 2 {
			t.Fatalf("the workload did not cross segments: %d creates, %d removes", creates, removes)
		}
		var cases []crashCase
		if only != nil {
			cases = []crashCase{*only}
		} else {
			rng := rand.New(rand.NewPCG(uint64(wl), 5))
			for i := range points {
				p := (i + 1) * len(log) / points
				if i%3 == 2 {
					p = rng.IntN(len(log) + 1)
				}
				for kind := range powerloss.Kinds {
					for _, garbage := range []bool{false, true} {
						for sd := range seeds {
							cases = append(cases, crashCase{p, kind, garbage, uint64(wl*1000 + sd + 1)})
						}
					}
				}
			}
		}
		for _, c := range cases {
			files := diskAt(log, c.point).Crash(c.kind, c.garbage, rand.New(rand.NewPCG(c.seed, uint64(c.point))))
			o := writeFiles(t, t.TempDir(), files)
			if bad := recovers(t, o, w); bad != "" {
				t.Fatalf("workload %d, %s: %s\nreplay: TIFA_POWERLOSS_CASE=%d,%d,%d,%d go test ./internal/memodisk -run TestPowerLoss\nfiles: %s",
					wl, c, bad, c.point, c.kind, btoi(c.garbage), c.seed, keep(files))
			}
			os.RemoveAll(o.Dir)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
