// Package memodisk keeps the pages the render memo drops from memory on disk, so that a site with
// more pages than its memo holds, and the next process of the same build, find them without a
// render.
//
// Entries are appended to segment files of a fixed size and never changed. Writes are gathered in
// a buffer and each full buffer goes out in one write while the next fills. When the folder is
// full the oldest segment is deleted whole, after the entries read from it are written again at
// the head. The index is in memory and is rebuilt at start by reading the segments. Every entry
// carries its key and a CRC, checked on every read: a torn or changed entry is a miss, never
// another page. Nothing is synced while the store runs, only the newest segment when it closes: a crash loses entries, which a cache may.
//
// One process of a build uses its folder at a time, under a lock. Another process of the same
// build works without the disk and takes the folder over when the first lets it go.
package memodisk

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options say where a store keeps its files and how much.
type Options struct {
	// Dir is the folder of every build. Each build gets a folder in it, named after a hash of Build.
	Dir   string
	Build string
	// Size is the most bytes of segments.
	Size int64
	// SegmentSize is the size of a segment, 64 MiB when 0. Size holds at least 2 of them.
	SegmentSize int64
	// BufferSize is the size of each of the two write buffers, 1 MiB when 0. A value that does not
	// fit one is not written.
	BufferSize int
	// Rate is the most bytes written a second, 16 MB when 0. Writes past it are dropped.
	Rate int64
	// Idle is how long a buffer that is not full waits for more before it is written, 1 s when 0.
	Idle time.Duration
	// Retry is how often a store whose folder another process holds tries again, 30 s when 0.
	Retry time.Duration
	// InRAM reports whether the memo in memory holds key, whose entry then is not written again
	// when its segment goes. Nil for none. It is called without a lock of the store.
	InRAM func(key string) bool
	// Log logs the one line of the error that turns the store off, slog.Error when nil.
	Log func(msg string, args ...any)
}

// Stats is what a store holds and did.
type Stats struct {
	// Ready is true once the store holds its folder and has read the segments in it. Off is true
	// after an error of the disk turned it off.
	Ready, Off bool
	Entries    int   // entries in the index
	Bytes      int64 // bytes of the segments
	// Hits counts the values read. Writes counts the entries written, Dropped the writes left out
	// because the writer was behind or past Rate. A value that does not fit a buffer is never
	// stored, and counts in none of them.
	Hits, Writes, Dropped uint64
	// Reinserted counts the entries written again at the head before their segment went, and
	// Removed the segments that went.
	Reinserted, Removed uint64
	// Errors counts the errors of the disk: the first turns the store off.
	Errors uint64
}

// Store is the disk tier of one build. Its methods are safe to call at once.
type Store struct {
	o         Options
	dir       string // the folder of the build
	max       int    // the most segments
	quit      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	queue chan item
	// flushed takes the buffers the flusher wrote back to the writer.
	flushed chan *buffer
	// flushReq asks the writer to write its buffer now, for the tests and Close.
	flushReq chan chan struct{}

	mu     sync.Mutex
	held   bool // holds the lock of the folder
	ready  bool // and read the segments in it
	off    bool
	closed bool
	// closeErr is what syncing and closing the segments written returned.
	closeErr error
	lock     *os.File
	index    map[string]loc
	segs     []*segment // oldest first
	byID     map[uint32]*segment
	// fill is the buffer the writer appends to, and flushing the one the flusher writes, nil
	// when it writes none. Readers copy an entry that is in one of them.
	fill, flushing *buffer

	hits, writes, dropped, reinserted, removed, errs atomic.Uint64
	// filled is set when the first segment is dropped to make room.
	filled atomic.Bool

	// afterFlush runs after the flusher dealt with a buffer, in the tests.
	afterFlush func()
}

type item struct {
	key string
	v   Value
}

// loc is where an entry lies: its segment, its offset and its length. hit says a read found it
// since it was written there.
type loc struct {
	seg uint32
	off uint32
	n   uint32
	hit bool
}

type segment struct {
	id   uint32
	path string
	// w is the file the flusher writes, r the file readers read, nil before the first write.
	w, r segFile
	// written is the bytes in the file, under mu.
	written int64
	// end is the bytes in the file and in the buffers, which only the writer uses.
	end int64
	// refs counts the readers and flushes that use the files. A removed segment is deleted when it
	// reaches 0.
	refs    int
	removed bool
	// gone is set once its files were taken to be closed.
	gone bool
	// keys lists the keys written into it, for the reinsertion before it goes.
	keys []string
}

type buffer struct {
	seg  *segment
	base int64 // where data goes in the segment
	data []byte
}

func (b *buffer) holds(l loc) bool {
	return b != nil && b.seg.id == l.seg && int64(l.off) >= b.base && int64(l.off)+int64(l.n) <= b.base+int64(len(b.data))
}

// folderName is the name of the folder of a build.
func folderName(build string) string {
	sum := sha256.Sum256([]byte(build))
	return hex.EncodeToString(sum[:8])
}

func segmentName(id uint32) string { return fmt.Sprintf("%08d.seg", id) }

// isFolderName reports whether name is the folder of some build.
func isFolderName(name string) bool {
	_, err := hex.DecodeString(name)
	return len(name) == 16 && err == nil && strings.ToLower(name) == name
}

// Open opens the store of o.Build in o.Dir, making the folders it lacks. A folder others may read
// or write is refused. When another process of the build holds its folder, the store works without
// it and tries again every o.Retry. The segments are read in the background.
func Open(o Options) (*Store, error) {
	if o.SegmentSize == 0 {
		o.SegmentSize = 64 << 20
	}
	if o.BufferSize == 0 {
		o.BufferSize = 1 << 20
	}
	if o.Rate == 0 {
		o.Rate = 16_000_000
	}
	if o.Idle == 0 {
		o.Idle = time.Second
	}
	if o.Retry == 0 {
		o.Retry = 30 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.Error
	}
	if o.SegmentSize > 1<<32-1 || int64(o.BufferSize) > o.SegmentSize/4 {
		return nil, fmt.Errorf("memodisk: segment size %d with buffers of %d", o.SegmentSize, o.BufferSize)
	}
	s := &Store{o: o, dir: filepath.Join(o.Dir, folderName(o.Build)), max: max(int(o.Size/o.SegmentSize), 2),
		quit: make(chan struct{}), queue: make(chan item, 64), flushed: make(chan *buffer, 1), flushReq: make(chan chan struct{}),
		index: map[string]loc{}, byID: map[uint32]*segment{}}
	// An error of the disk turns the store off, and the program runs without it. A folder that
	// others may read is refused.
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		s.fail(err)
		return s, nil
	}
	if err := checkMode(o.Dir); err != nil {
		return nil, err
	}
	taken, err := s.take()
	switch {
	case err != nil:
		s.fail(err)
	case !taken:
		s.wg.Go(s.retry)
	}
	s.removeOthers()
	return s, nil
}

// take takes the lock of the folder and starts the store, and reports false when another process
// holds it.
func (s *Store) take() (bool, error) {
	f, err := s.lockFolder()
	if f == nil || err != nil {
		return false, err
	}
	segs, err := s.openSegments()
	if err != nil {
		f.Close()
		return false, err
	}
	s.mu.Lock()
	s.lock, s.held, s.segs = f, true, segs
	for _, seg := range segs {
		s.byID[seg.id] = seg
	}
	s.mu.Unlock()
	next := uint32(1)
	if len(segs) > 0 {
		next = segs[len(segs)-1].id + 1
	}
	s.wg.Go(func() { s.write(next) })
	s.wg.Go(func() { s.scanAll(segs) })
	return true, nil
}

// lockFolder opens the lock file of the folder and locks it, and returns nil when another process
// holds it. Another build may delete the folder meanwhile (removeOthers): the folder is made again
// when it is gone, and a lock counts only on the file the path names once it is taken, since the
// lock of a file deleted after it was opened guards nothing.
func (s *Store) lockFolder() (*os.File, error) {
	path := filepath.Join(s.dir, "lock")
	for range 3 {
		hook("open")
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(s.dir, 0o700); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		hook("lock")
		if ok, err := tryLock(f); !ok || err != nil {
			f.Close()
			return nil, err
		}
		if names(path, f) {
			return f, nil
		}
		f.Close()
		if err := os.MkdirAll(s.dir, 0o700); err != nil {
			return nil, err
		}
	}
	// Another build deleted the folder three times in a row: try again later.
	return nil, nil
}

// names reports whether path names the open file f.
func names(path string, f *os.File) bool {
	locked, err := f.Stat()
	if err != nil {
		return false
	}
	named, err := os.Stat(path)
	return err == nil && os.SameFile(locked, named)
}

// openSegments opens the segments of the folder, oldest first. Only names that segmentName makes
// count. Past the most segments the oldest are deleted, not opened.
func (s *Store) openSegments() ([]*segment, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var segs []*segment
	for _, e := range entries {
		id, err := strconv.ParseUint(strings.TrimSuffix(e.Name(), ".seg"), 10, 32)
		if err != nil || e.Name() != segmentName(uint32(id)) {
			continue
		}
		segs = append(segs, &segment{id: uint32(id), path: filepath.Join(s.dir, e.Name())})
	}
	slices.SortFunc(segs, func(a, b *segment) int { return cmp.Compare(a.id, b.id) })
	if extra := len(segs) - s.max; extra > 0 {
		for _, seg := range segs[:extra] {
			if err := removeFile(seg.path); err != nil {
				return nil, err
			}
		}
		segs = segs[extra:]
	}
	for i, seg := range segs {
		r, err := openSegment(seg.path)
		var fi os.FileInfo
		if err == nil {
			fi, err = r.Stat()
		}
		if err != nil {
			if r != nil {
				r.Close()
			}
			for _, opened := range segs[:i] {
				opened.r.Close()
			}
			return nil, err
		}
		seg.r, seg.written, seg.end = r, fi.Size(), fi.Size()
	}
	return segs, nil
}

// removeFile deletes a segment, os.Remove outside the tests.
var removeFile = os.Remove

// segFile is what the store does to a segment file. Outside the tests it is an *os.File: the
// tests swap createSegment and openSegment to record the changes or to fail them.
type segFile interface {
	io.ReaderAt
	io.Writer
	io.Closer
	Sync() error
	Stat() (os.FileInfo, error)
}

// createSegment makes the file of a new segment, openSegment opens one to read.
var (
	createSegment = func(path string) (segFile, error) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	openSegment = func(path string) (segFile, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		return f, nil
	}
)

// testHook runs at the steps of take, in the tests.
var testHook func(step string)

func hook(step string) {
	if testHook != nil {
		testHook(step)
	}
}

// retry tries to take the folder every o.Retry until it does or the store closes.
func (s *Store) retry() {
	t := time.NewTicker(s.o.Retry)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			taken, err := s.take()
			if err != nil {
				s.fail(err)
				return
			}
			if taken {
				return
			}
		}
	}
}

// removeOthers deletes the folders of other builds that no process holds.
func (s *Store) removeOthers() {
	entries, err := os.ReadDir(s.o.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !isFolderName(e.Name()) || filepath.Join(s.o.Dir, e.Name()) == s.dir {
			continue
		}
		dir := filepath.Join(s.o.Dir, e.Name())
		f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			continue
		}
		hook("clean")
		// Another cleaner may have deleted the folder since the open, and a process of that build
		// made it again: the lock counts only on the file the path names.
		if ok, _ := tryLock(f); !ok || !names(filepath.Join(dir, "lock"), f) {
			f.Close()
			continue
		}
		// The segments and the lock file go while the lock is held, so that a process of that
		// build that opened the lock file before finds, once it has the lock, that the path names
		// another file (lockFolder). Windows deletes no open file: there the lock file goes after
		// it is let go, unless a process of that build has it open by then.
		segs, _ := filepath.Glob(filepath.Join(dir, "*.seg"))
		for _, p := range segs {
			os.Remove(p)
		}
		lock := filepath.Join(dir, "lock")
		removed := os.Remove(lock) == nil
		f.Close()
		if !removed {
			os.Remove(lock)
		}
		os.Remove(dir)
	}
}

// scanAll reads the segments a store found at start, newest first, into the index, and stops when
// the store turns off. An entry already there, written later, stays.
func (s *Store) scanAll(segs []*segment) {
	for _, seg := range slices.Backward(segs) {
		select {
		case <-s.quit:
			return
		default:
		}
		// The writer may remove the segment while it is read: the scan holds it.
		s.mu.Lock()
		if seg.removed {
			s.mu.Unlock()
			continue
		}
		seg.refs++
		s.mu.Unlock()
		found := map[string]loc{}
		var order []string
		// An entry is no longer than the file, which a crash may have left shorter than the length a
		// header names, nor than a buffer, the most the writer writes at once.
		err := scan(io.NewSectionReader(seg.r, 0, seg.written), seg.written, int64(s.o.BufferSize), func(e scanned) {
			if _, ok := found[e.key]; !ok {
				order = append(order, e.key)
			}
			found[e.key] = loc{seg: seg.id, off: uint32(e.off), n: uint32(e.n)}
		})
		s.release(seg)
		if err != nil {
			s.fail(err)
			return
		}
		hook("scan")
		s.mu.Lock()
		if s.off {
			// The index of a store that is off stays empty.
			s.ready = true
			s.mu.Unlock()
			return
		}
		if !seg.removed {
			for _, key := range order {
				if _, ok := s.index[key]; !ok {
					s.index[key] = found[key]
					seg.keys = append(seg.keys, key)
				}
			}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
}

// Filled reports whether the folder reached its size since the store opened: a segment was
// dropped to make room.
func (s *Store) Filled() bool { return s.filled.Load() }

// Has reports whether the index holds key.
func (s *Store) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.index[key]
	return ok && !s.off
}

// readPool holds the buffers Get reads entries into.
var readPool = sync.Pool{New: func() any { return new([]byte) }}

// Get reads the value of key and calls use with it, and reports whether it did. The value is only
// valid during use. An entry that does not check, or whose value use returns an error for, is a
// miss and leaves the index.
func (s *Store) Get(key string, use func(value []byte) error) bool {
	bp := readPool.Get().(*[]byte)
	defer readPool.Put(bp)
	raw, l, ok := s.read(key, bp)
	if !ok {
		return false
	}
	_, value, ok := checkEntry(raw, key)
	if !ok || use(value) != nil {
		s.forget(key, l)
		return false
	}
	s.hits.Add(1)
	s.mu.Lock()
	if cur, ok := s.index[key]; ok && cur.seg == l.seg && cur.off == l.off {
		cur.hit = true
		s.index[key] = cur
	}
	s.mu.Unlock()
	return true
}

// read reads the entry of key into *bp, from a buffer or from its segment.
func (s *Store) read(key string, bp *[]byte) ([]byte, loc, bool) {
	s.mu.Lock()
	l, ok := s.index[key]
	if !ok || s.off || s.closed {
		s.mu.Unlock()
		return nil, l, false
	}
	if cap(*bp) < int(l.n) {
		*bp = make([]byte, l.n)
	}
	raw := (*bp)[:l.n]
	for _, b := range []*buffer{s.fill, s.flushing} {
		if b.holds(l) {
			copy(raw, b.data[int64(l.off)-b.base:])
			s.mu.Unlock()
			return raw, l, true
		}
	}
	seg := s.byID[l.seg]
	if int64(l.off)+int64(l.n) > seg.written {
		s.mu.Unlock()
		panic("memodisk: an entry past the end of its segment is neither written nor in a buffer")
	}
	seg.refs++
	s.mu.Unlock()
	n, err := seg.r.ReadAt(raw, int64(l.off))
	s.release(seg)
	if errors.Is(err, io.EOF) {
		// The file is shorter than it was written: only the bytes read count, and they are not
		// the whole entry, which does not check.
		return raw[:n], l, true
	}
	if err != nil {
		s.fail(err)
		return nil, l, false
	}
	return raw, l, true
}

// acquire holds the segment of key for a reader, for the tests.
func (s *Store) acquire(key string) (*segment, loc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.index[key]
	if !ok {
		return nil, l, false
	}
	seg := s.byID[l.seg]
	seg.refs++
	return seg, l, true
}

// release lets a segment go, and deletes it when it is removed and nothing else holds it.
func (s *Store) release(seg *segment) {
	s.mu.Lock()
	seg.refs--
	files, del := s.letGoLocked(seg)
	s.mu.Unlock()
	s.dispose(seg, files, del)
}

// letGoLocked takes the files of seg once nothing holds it and it was removed or the store
// closed, and says whether to delete it. The files are closed and deleted after the lock is let
// go (dispose): a slow disk must not hold up the lookups of the memo, which wait for the lock.
func (s *Store) letGoLocked(seg *segment) (files []segFile, del bool) {
	if seg.refs > 0 || seg.gone || !seg.removed && !s.closed {
		return nil, false
	}
	seg.gone = true
	files = []segFile{seg.r, seg.w}
	seg.r, seg.w = nil, nil
	return files, seg.removed
}

// dispose closes files and deletes seg when del is set, without the lock.
func (s *Store) dispose(seg *segment, files []segFile, del bool) {
	for _, f := range files {
		if f != nil {
			f.Close()
		}
	}
	if del {
		if err := removeFile(seg.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.fail(err)
		}
	}
}

// forget drops key from the index when it still lies at l.
func (s *Store) forget(key string, l loc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.index[key]; ok && cur.seg == l.seg && cur.off == l.off {
		delete(s.index, key)
	}
}

// Put hands key and v to the writer, and reports false when it dropped them: the store is off or
// does not hold its folder, the writer is behind, or v does not fit a buffer, which the writer is
// never offered. An entry already in the index is not written again. v must not change after Put.
func (s *Store) Put(key string, v Value) bool {
	s.mu.Lock()
	usable := s.held && !s.off && !s.closed
	s.mu.Unlock()
	if !usable {
		return false
	}
	if len(key) > maxKey || entrySize(key, v.Len()) > s.o.BufferSize {
		return false
	}
	select {
	case s.queue <- item{key, v}:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// write is the writer: it appends what Put hands it to the newest segment, starting at segment
// next. A buffer goes to the flusher when it is full or idle, and the writer goes on with the
// other one. Only the writer changes fill, and the end of segments.
func (s *Store) write(next uint32) {
	w := writer{s: s, next: next, spare: make([]byte, 0, s.o.BufferSize), tokens: float64(s.o.Rate), last: time.Now()}
	toFlush := make(chan *buffer)
	s.wg.Go(func() { s.flush(toFlush) })
	w.toFlush = toFlush
	defer close(toFlush)
	idle := time.NewTimer(s.o.Idle)
	defer idle.Stop()
	for {
		select {
		case <-s.quit:
			w.handOff()
			w.waitFlush()
			return
		case it := <-s.queue:
			w.put(it)
			idle.Reset(s.o.Idle)
		case done := <-s.flushReq:
			w.handOff()
			w.waitFlush()
			close(done)
		case <-idle.C:
			w.handOff()
		}
	}
}

type writer struct {
	s       *Store
	cur     *segment
	next    uint32
	spare   []byte // the buffer not in use, nil while the flusher has it
	toFlush chan *buffer
	busy    bool // the flusher has a buffer
	// tokens are the bytes that may be written now, up to Rate, refilled at Rate since last.
	tokens float64
	last   time.Time
}

func (w *writer) put(it item) {
	s := w.s
	if s.Has(it.key) || s.isOff() {
		return
	}
	n := entrySize(it.key, it.v.Len())
	now := time.Now()
	w.tokens = min(w.tokens+now.Sub(w.last).Seconds()*float64(w.s.o.Rate), float64(w.s.o.Rate))
	w.last = now
	if w.tokens < float64(n) {
		s.dropped.Add(1)
		return
	}
	w.tokens -= float64(n)
	w.add(it.key, n, func(b []byte) []byte { return appendEntry(b, it.key, it.v) }, true)
	s.writes.Add(1)
}

// add appends an entry of n bytes that appendTo writes, starting a segment when it does not fit
// the current one and handing the buffer off when it does not fit that. rotate false means the
// entry must fit the current segment.
func (w *writer) add(key string, n int, appendTo func([]byte) []byte, rotate bool) {
	s := w.s
	if w.cur == nil || w.cur.end+int64(n) > s.o.SegmentSize {
		if !rotate {
			return
		}
		w.rotate()
	}
	s.mu.Lock()
	fill := s.fill
	s.mu.Unlock()
	if len(fill.data)+n > cap(fill.data) {
		w.handOff()
		s.mu.Lock()
		fill = s.fill
		s.mu.Unlock()
	}
	// The entry goes past the length readers see, which grows under the lock.
	data := appendTo(fill.data)
	s.mu.Lock()
	fill.data = data
	if !s.off {
		s.index[key] = loc{seg: w.cur.id, off: uint32(w.cur.end), n: uint32(n)}
		w.cur.keys = append(w.cur.keys, key)
	}
	s.mu.Unlock()
	w.cur.end += int64(n)
}

// handOff gives the filled buffer to the flusher, once it wrote the one before, and starts the
// other one at the end of the current segment.
func (w *writer) handOff() {
	s := w.s
	s.mu.Lock()
	b := s.fill
	s.mu.Unlock()
	if b == nil || len(b.data) == 0 {
		return
	}
	w.waitFlush()
	s.mu.Lock()
	b.seg.refs++
	s.flushing = b
	s.fill = &buffer{seg: w.cur, base: w.cur.end, data: w.spare[:0]}
	w.spare = nil
	s.mu.Unlock()
	w.busy = true
	w.toFlush <- b
}

// waitFlush waits until the flusher wrote its buffer, and takes the buffer back.
func (w *writer) waitFlush() {
	if !w.busy {
		return
	}
	b := <-w.s.flushed
	w.spare = b.data[:0]
	w.busy = false
}

// rotate starts the next segment, and removes the oldest ones past the most.
func (w *writer) rotate() {
	s := w.s
	w.handOff()
	seg := &segment{id: w.next, path: filepath.Join(s.dir, segmentName(w.next))}
	w.next++
	s.mu.Lock()
	s.segs = append(s.segs, seg)
	s.byID[seg.id] = seg
	// The first segment makes the first buffer, the second is spare.
	data := make([]byte, 0, s.o.BufferSize)
	if s.fill != nil {
		data = s.fill.data
	}
	s.fill = &buffer{seg: seg, data: data[:0]}
	s.mu.Unlock()
	w.cur = seg
	for {
		s.mu.Lock()
		over := len(s.segs) > s.max
		s.mu.Unlock()
		if !over {
			return
		}
		w.removeOldest()
	}
}

// removeOldest writes the entries of the oldest segment that a read found and that the memo in
// memory does not hold again at the head, up to a quarter of a segment, most recently written
// first, and then removes the segment.
func (w *writer) removeOldest() {
	s := w.s
	s.filled.Store(true)
	s.mu.Lock()
	old := s.segs[0]
	var hit []string
	for _, key := range slices.Backward(old.keys) {
		if l, ok := s.index[key]; ok && l.seg == old.id && l.hit {
			hit = append(hit, key)
		}
	}
	s.mu.Unlock()
	budget := s.o.SegmentSize / 4
	for _, key := range hit {
		if s.o.InRAM != nil && s.o.InRAM(key) {
			continue
		}
		bp := readPool.Get().(*[]byte)
		raw, l, ok := s.read(key, bp)
		if ok && l.seg == old.id && int64(l.n) <= budget {
			if _, _, ok := checkEntry(raw, key); ok {
				budget -= int64(l.n)
				w.add(key, len(raw), func(b []byte) []byte { return append(b, raw...) }, false)
				s.reinserted.Add(1)
			}
		}
		readPool.Put(bp)
	}
	s.mu.Lock()
	s.segs = s.segs[1:]
	delete(s.byID, old.id)
	for _, key := range old.keys {
		if l, ok := s.index[key]; ok && l.seg == old.id {
			delete(s.index, key)
		}
	}
	old.keys = nil
	old.removed = true
	s.removed.Add(1)
	files, del := s.letGoLocked(old)
	s.mu.Unlock()
	s.dispose(old, files, del)
}

// flush is the flusher: it writes each buffer it gets with one write at the end of its segment,
// making the file at the first.
func (s *Store) flush(buffers <-chan *buffer) {
	var last *segment
	for b := range buffers {
		seg := b.seg
		if seg != last && last != nil {
			s.closeWriter(last, false)
		}
		last = seg
		err := s.writeBuffer(b)
		s.mu.Lock()
		first := false
		if err == nil {
			seg.written = b.base + int64(len(b.data))
		} else {
			// Off before the buffer goes, so no reader looks for its entries in the file.
			first = s.failLocked()
		}
		s.flushing = nil
		s.mu.Unlock()
		if first {
			s.logFail(err)
		}
		if s.afterFlush != nil {
			s.afterFlush()
		}
		s.release(seg)
		s.flushed <- b
	}
	if last != nil {
		s.closeWriter(last, true)
	}
}

// closeWriter closes the file the flusher wrote seg with, after a sync when the store closes. An
// error of either turns the store off, like any error of the disk: what the file holds may not be
// what was written. At close it is also what Close returns.
func (s *Store) closeWriter(seg *segment, sync bool) {
	s.mu.Lock()
	w := seg.w
	seg.w = nil
	s.mu.Unlock()
	if w == nil {
		return
	}
	var err error
	if sync {
		err = w.Sync()
	}
	err = errors.Join(err, w.Close())
	if err == nil {
		return
	}
	s.mu.Lock()
	s.closeErr = errors.Join(s.closeErr, err)
	s.mu.Unlock()
	s.fail(err)
}

// writeBuffer writes b at the end of its segment.
func (s *Store) writeBuffer(b *buffer) error {
	if s.isOff() {
		return nil
	}
	seg := b.seg
	if seg.w == nil {
		if b.base != 0 {
			return fmt.Errorf("memodisk: segment %d has no file at offset %d", seg.id, b.base)
		}
		f, err := createSegment(seg.path)
		if err != nil {
			return err
		}
		r, err := openSegment(seg.path)
		if err != nil {
			f.Close()
			return err
		}
		s.mu.Lock()
		seg.w, seg.r = f, r
		s.mu.Unlock()
	}
	_, err := seg.w.Write(b.data)
	return err
}

func (s *Store) isOff() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.off
}

// fail turns the store off after an error of the disk, and logs the first.
func (s *Store) fail(err error) {
	s.mu.Lock()
	first := s.failLocked()
	s.mu.Unlock()
	if first {
		s.logFail(err)
	}
}

// failLocked counts an error and turns the store off, and reports whether it was on: the caller
// then logs the error, once the lock is let go.
func (s *Store) failLocked() bool {
	s.errs.Add(1)
	if s.off {
		return false
	}
	s.off = true
	s.index = map[string]loc{}
	return true
}

func (s *Store) logFail(err error) {
	s.o.Log("tifa: the disk tier of the render memo is off until the program restarts", "dir", s.dir, "err", err)
}

// flushNow writes the buffer of the writer and waits for it, for the tests. A Put still in the
// queue may be taken in after the flush: wait until Has reports its key first.
func (s *Store) flushNow() {
	done := make(chan struct{})
	select {
	case s.flushReq <- done:
		<-done
	case <-s.quit:
	}
}

// breakWrites closes the file the flusher writes, so the next write fails, for the tests.
func (s *Store) breakWrites() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, seg := range s.segs {
		if seg.w != nil {
			seg.w.Close()
		}
	}
}

// Stats returns what the store holds and did.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	st := Stats{Ready: s.ready && !s.off, Off: s.off, Entries: len(s.index)}
	for _, seg := range s.segs {
		st.Bytes += seg.written
	}
	s.mu.Unlock()
	st.Hits, st.Writes, st.Dropped = s.hits.Load(), s.writes.Load(), s.dropped.Load()
	st.Reinserted, st.Removed, st.Errors = s.reinserted.Load(), s.removed.Load(), s.errs.Load()
	return st
}

// Close writes the buffer, syncs the newest segment and lets the folder go, and returns the error of
// a sync or close of a segment, if any. Only the first call does anything.
func (s *Store) Close() error {
	var err error
	s.closeOnce.Do(func() { err = s.close() })
	return err
}

func (s *Store) close() error {
	close(s.quit)
	s.wg.Wait()
	s.mu.Lock()
	// A reader that still reads closes the files of its segment as it lets it go.
	s.closed, s.held, s.ready = true, false, false
	s.index = map[string]loc{}
	var files []segFile
	for _, seg := range s.segs {
		f, _ := s.letGoLocked(seg)
		files = append(files, f...)
	}
	lock, closeErr := s.lock, s.closeErr
	s.mu.Unlock()
	for _, f := range files {
		if f != nil {
			f.Close()
		}
	}
	if lock != nil {
		closeErr = errors.Join(closeErr, lock.Close())
	}
	return closeErr
}
