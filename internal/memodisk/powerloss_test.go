package memodisk

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"maps"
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
// that were stored, and give them back whole. The store syncs no segment before it closes, so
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

// diskAt is the disk after the first n changes of the log, as the program made them, on top of
// base, the files that were there before it ran (nil for none). The store never syncs a directory,
// but a file system writes its names when it likes: durable says the names were on disk after the
// first durable changes. A file made before that and deleted after it can be there again after a
// crash, and one made after it can be gone.
func diskAt(base *powerloss.Disk, log []recorded, n, durable int) *powerloss.Disk {
	d := base
	if d == nil {
		d = powerloss.Empty()
	}
	d.SyncDir()
	for i, x := range log[:n] {
		if i == durable {
			d.SyncDir()
		}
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
		wrong := ""
		// The bytes are checked as the store hands them over, whatever Get returns after.
		ok := s.Get(key, func(v []byte) error {
			if !bytes.Equal(v, want) {
				wrong = fmt.Sprintf("%s: got %d bytes that are not the %d stored", key, len(v), len(want))
			}
			return nil
		})
		if wrong != "" {
			return hits, wrong
		}
		if ok {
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

// crashCase is one power loss to play. puts is the size of the workload, which the log depends
// on. point is the moment in the log, durable the change after which the names were on disk,
// kind how the unsynced writes arrived, garbage whether the file kept garbage, and seed the seed of
// the choices. A case with next set goes on: the store starts on the files, runs a second workload
// and loses power again, as next says.
type crashCase struct {
	puts, point, durable, kind int
	garbage                    bool
	seed                       uint64
	next                       *crashCase
}

func (c crashCase) fields() []uint64 {
	f := []uint64{uint64(c.puts), uint64(c.point), uint64(c.durable), uint64(c.kind), uint64(btoi(c.garbage)), c.seed}
	if c.next != nil {
		f = append(f, c.next.fields()...)
	}
	return f
}

func (c crashCase) env() string {
	var f []string
	for _, n := range c.fields() {
		f = append(f, strconv.FormatUint(n, 10))
	}
	return strings.Join(f, ",")
}

func (c crashCase) String() string {
	return fmt.Sprintf("TIFA_POWERLOSS_CASE=%s (kind %s)", c.env(), powerloss.KindNames[c.kind])
}

// parseCase reads what String prints: six numbers for each power loss.
func parseCase(s string) (*crashCase, bool) {
	fs := strings.Split(s, ",")
	if len(fs) == 0 || len(fs)%6 != 0 {
		return nil, false
	}
	var first, last *crashCase
	for i := 0; i < len(fs); i += 6 {
		var n [6]uint64
		for j := range n {
			v, err := strconv.ParseUint(fs[i+j], 10, 64)
			if err != nil {
				return nil, false
			}
			n[j] = v
		}
		if n[3] >= powerloss.Kinds || n[0] == 0 || n[0] > 5000 {
			return nil, false
		}
		c := &crashCase{puts: int(n[0]), point: int(n[1]), durable: int(n[2]), kind: int(n[3]), garbage: n[4] == 1, seed: n[5]}
		if first == nil {
			first = c
		} else {
			last.next = c
		}
		last = c
	}
	return first, true
}

// crash gives the files the power loss c leaves of the disk d.
func (c crashCase) crash(d *powerloss.Disk) map[string][]byte {
	return d.Crash(c.kind, c.garbage, rand.New(rand.NewPCG(c.seed, uint64(c.point))))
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
			// The readers stop, and are waited for, before the result is given: a wrong page they
			// read is in readWrong by then.
			stop := make(chan struct{})
			var readers sync.WaitGroup
			readers.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					if _, bad := w.check(s); bad != "" {
						readWrong.Store(&bad)
						return
					}
				}
			})
			for deadline := time.Now().Add(30 * time.Second); !s.Stats().Ready && !s.Stats().Off && time.Now().Before(deadline); {
				time.Sleep(200 * time.Microsecond)
			}
			close(stop)
			readers.Wait()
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

// workloadLog runs the workload of seed with puts pages on a store and returns what it stored and
// what it did to the files. base is the folder the store starts on, nil for a new one.
func workloadLog(t *testing.T, o Options, seed uint64, puts int) (pages, []recorded) {
	t.Helper()
	rec := &recorder{}
	restore := rec.install(t)
	defer restore()
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, s)
	w := runWorkload(t, s, seed, puts)
	s.Close()
	return w, rec.log
}

// startRemoves counts the segments the store removed as it started, in the second runs.
var startRemoves int

// runCase plays the power losses of c, and returns what is wrong, empty when nothing is. The first
// is the workload of seed. The store starts on what it leaves, and the next runs on that.
func runCase(t *testing.T, c crashCase, seed uint64) (bad, files string) {
	t.Helper()
	w, log := workloadLog(t, workloadOptions(memoDir(t)), seed, c.puts)
	return runCaseOn(t, c, seed, w, log)
}

// runCaseOn is runCase with the workload already run.
func runCaseOn(t *testing.T, c crashCase, seed uint64, w pages, log []recorded) (bad, files string) {
	t.Helper()
	if c.point > len(log) || c.durable > c.point {
		t.Fatalf("%s: the workload made %d changes", c, len(log))
	}
	crashed := c.crash(diskAt(nil, log, c.point, c.durable))
	all := pages{}
	maps.Copy(all, w)
	for c.next != nil {
		next := c.next
		o := writeFiles(t, t.TempDir(), crashed)
		o.Idle = time.Hour
		// The second run starts on the files, and its changes are on top of them.
		snap := t.TempDir()
		for name, b := range crashed {
			if err := os.WriteFile(filepath.Join(snap, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		base, err := powerloss.Start(snap)
		if err != nil {
			t.Fatal(err)
		}
		w2, log2 := workloadLog(t, o, seed+500, next.puts)
		maps.Copy(all, w2)
		// Deletes that come before the first create are the start's: it removed the segments
		// that were too many.
		for _, x := range log2 {
			if x.op == "create" {
				break
			}
			if x.op == "remove" {
				startRemoves++
			}
		}
		// The log of the second run depends on the files it starts on: a moment past its end is its end.
		next.point = min(next.point, len(log2))
		next.durable = min(next.durable, next.point)
		crashed = next.crash(diskAt(base, log2, next.point, next.durable))
		c = *next
	}
	o := writeFiles(t, t.TempDir(), crashed)
	if bad := recovers(t, o, all); bad != "" {
		return bad, keep(crashed)
	}
	return "", ""
}

func TestPowerLoss(t *testing.T) {
	long := os.Getenv("TIFA_POWERLOSS") == "long"
	puts, points, seeds, workloads, second := 260, 12, 3, 2, 3
	if long {
		puts, points, seeds, workloads, second = 600, 150, 12, 6, 40
	}
	if v := os.Getenv("TIFA_POWERLOSS_CASE"); v != "" {
		c, ok := parseCase(v)
		if !ok {
			t.Fatalf("TIFA_POWERLOSS_CASE=%q: want six numbers for each power loss: pages, moment, durable, kind, garbage, seed", v)
		}
		if bad, files := runCase(t, *c, c.seed/1000+1); bad != "" {
			t.Fatalf("%s: %s\nfiles: %s", c, bad, files)
		}
		return
	}
	startRemoves = 0
	for wl := range workloads {
		seed := uint64(wl + 1)
		w, log := workloadLog(t, workloadOptions(memoDir(t)), seed, puts)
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
		t.Logf("workload %d: %d changes: %d creates, %d writes, %d removes", wl, len(log), creates, writes, removes)
		if creates < 4 || removes < 2 {
			t.Fatalf("the workload did not cross segments: %d creates, %d removes", creates, removes)
		}
		rng := rand.New(rand.NewPCG(uint64(wl), 5))
		play := func(c crashCase) {
			if bad, files := runCaseOn(t, c, seed, w, log); bad != "" {
				t.Fatalf("workload %d, %s: %s\nreplay: TIFA_POWERLOSS_CASE=%s go test ./internal/memodisk -run TestPowerLoss\nfiles: %s",
					wl, c, bad, c.env(), files)
			}
		}
		// The seed of a case says its workload, for the replay: seed/1000+1.
		for i := range points {
			p := (i + 1) * len(log) / points
			if i%3 == 2 {
				p = rng.IntN(len(log) + 1)
			}
			for kind := range powerloss.Kinds {
				for _, garbage := range []bool{false, true} {
					for sd := range seeds {
						play(crashCase{puts: puts, point: p, durable: rng.IntN(p + 1), kind: kind, garbage: garbage, seed: uint64(wl*1000 + sd + 1)})
					}
				}
			}
		}
		// Power is lost, the store starts and removes the segments that are too many, writes on,
		// and power is lost again. A delete that was not on disk the first time is undone, so there
		// are more segments than the store keeps.
		for i := range second {
			p := (i + 1) * len(log) / second
			first := crashCase{puts: puts, point: p, durable: rng.IntN(p/2 + 1), kind: powerloss.Some, garbage: i%2 == 0, seed: uint64(wl*1000 + i + 1)}
			// The log of the second run is of about the same size: 100 pages of the second workload
			// make about 40 changes, which the moment of the second loss is picked from.
			first.next = &crashCase{puts: 100, point: rng.IntN(35), durable: rng.IntN(8), kind: rng.IntN(powerloss.Kinds), garbage: i%2 == 1, seed: uint64(wl*1000 + 100 + i)}
			play(first)
		}
	}
	t.Logf("the store removed %d segments as it started, in the second runs", startRemoves)
	if startRemoves == 0 {
		t.Error("no second run removed a segment as it started: the delete that was not on disk is never undone")
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
