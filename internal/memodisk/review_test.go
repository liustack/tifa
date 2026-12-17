package memodisk

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// Two Close calls at once close the store once.
func TestCloseTwiceAtOnce(t *testing.T) {
	for range 200 {
		s, err := Open(testOptions(memoDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 2 {
			wg.Go(func() {
				<-start
				s.Close()
			})
		}
		close(start)
		wg.Wait()
	}
}

// A header whose value length does not fit an int on 32-bit systems is no entry, at the scan and
// on a read, and nothing is allocated for it.
func TestHugeLengthIsNoEntry(t *testing.T) {
	// 16 bytes of header and 4 of key: with a key length of 10, a value length of -6 adds up to
	// the 20 bytes there are on a 32-bit system, and the CRC matches them.
	e := appendEntry(nil, "keyx", bytesValue(""))
	binary.LittleEndian.PutUint16(e[6:], 10)
	binary.LittleEndian.PutUint32(e[8:], 0xffff_fffa)
	binary.LittleEndian.PutUint32(e[12:], entryCRC(e))
	if err := scan(bytes.NewReader(e), int64(len(e)), 64<<20, func(scanned) { t.Error("the scan found an entry") }); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := checkEntry(e, "keyx"); ok {
		t.Fatal("the entry checks")
	}
}

// A segment cut short after the scan reads as a miss, also when the buffer of the read held that
// entry before.
func TestAFileCutAfterTheScanIsAMiss(t *testing.T) {
	s := open(t, testOptions(memoDir(t)))
	waitReady(t, s)
	put(t, s, "a", 3000)
	s.flushNow()
	if get(s, "a") == nil {
		t.Fatal("a not found")
	}
	if err := os.Truncate(filepath.Join(s.dir, segmentName(1)), 0); err != nil {
		t.Fatal(err)
	}
	if got := get(s, "a"); got != nil {
		t.Fatalf("a cut from its file read %d bytes", len(got))
	}
	if s.Has("a") {
		t.Fatal("a cut from its file stays in the index")
	}
}

// A write that fails turns the store off before a reader can miss the entries of the buffer that
// did not go out.
func TestAFailedWriteLeavesNoEntryToRead(t *testing.T) {
	// Only flushNow writes: an idle flush of a before the hook is set would leave flushNow nothing
	// to write, and the hook would never run.
	o := testOptions(memoDir(t))
	o.Idle = time.Hour
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, s)
	put(t, s, "x", 100)
	s.flushNow()
	put(t, s, "a", 100)
	s.breakWrites()
	hooked := make(chan any, 1)
	s.afterFlush = func() {
		s.afterFlush = nil
		defer func() { hooked <- recover() }()
		if got := get(s, "a"); got != nil {
			t.Errorf("a read %d bytes after its write failed", len(got))
		}
	}
	go s.flushNow()
	select {
	case p := <-hooked:
		if p != nil {
			// The panic left the lock of the store held: the store cannot close.
			t.Fatalf("a read after a failed write: %v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the flusher never wrote")
	}
	s.Close()
}

// Only files named as the store names segments are segments: 1.seg is not 00000001.seg.
func TestOnlyExactSegmentNamesAreRead(t *testing.T) {
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	put(t, s, "a", 3000)
	s.Close()
	if err := os.WriteFile(filepath.Join(s.dir, "1.seg"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := open(t, testOptions(dir))
	waitReady(t, s2)
	if got := get(s2, "a"); !bytes.Equal(got, valueOf("a", 3000)) {
		t.Fatalf("a read %d bytes", len(got))
	}
}

// A folder with more segments than the size holds keeps the newest at start and opens no more.
func TestStartKeepsTheNewestSegmentsThatFit(t *testing.T) {
	dir := memoDir(t)
	o := testOptions(dir)
	o.Size = 8 * o.SegmentSize
	s := open(t, o)
	waitReady(t, s)
	for i := 0; s.Stats().Bytes < 6*o.SegmentSize; i++ {
		put(t, s, fmt.Sprintf("k%d", i), 4000)
		s.flushNow()
	}
	s.Close()
	o.Size = 2 * o.SegmentSize
	s2 := open(t, o)
	waitReady(t, s2)
	segs, _ := filepath.Glob(filepath.Join(s2.dir, "*.seg"))
	if len(segs) != 2 {
		t.Fatalf("%d segments at start, the most is 2", len(segs))
	}
}

// onTake sets testHook for the test to run at once at step of take.
func onTake(t *testing.T, step string, run func()) {
	done := false
	testHook = func(at string) {
		if at == step && !done {
			done = true
			run()
		}
	}
	t.Cleanup(func() { testHook = nil })
}

func waitTaken(s *Store) bool {
	deadline := time.Now().Add(time.Second)
	for !s.Stats().Ready && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return s.Stats().Ready
}

// A process of another build that deletes the folder of a build between a process of that build
// opening its lock file and taking the lock does not leave two processes in one folder.
func TestCleaningAFolderAsItsProcessTakesTheLock(t *testing.T) {
	dir := memoDir(t)
	o := testOptions(dir)
	o.Retry = 10 * time.Millisecond
	first := open(t, o)
	waitReady(t, first)
	first.Close()
	onTake(t, "lock", func() {
		open(t, Options{Dir: dir, Build: "new", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10})
	})
	p := open(t, o)
	testHook = nil
	q := open(t, o)
	if !waitTaken(p) || waitTaken(q) {
		t.Fatalf("the first process holds the folder: %v, the second: %v", p.Stats().Ready, q.Stats().Ready)
	}
}

// A folder deleted by another build between its process making it and opening its lock file is
// made again.
func TestCleaningAFolderAsItsProcessStarts(t *testing.T) {
	dir := memoDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	onTake(t, "open", func() {
		open(t, Options{Dir: dir, Build: "new", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10})
	})
	p := open(t, testOptions(dir))
	if !waitTaken(p) {
		t.Fatalf("the process did not take its folder: %+v", p.Stats())
	}
}

// A lock file that cannot be made turns the disk tier off, and the program starts.
func TestALockFileThatCannotBeMadeTurnsTheStoreOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows makes files in a read-only folder")
	}
	dir := memoDir(t)
	o := testOptions(dir)
	build := filepath.Join(dir, folderName(o.Build))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(build, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(build, 0o700) })
	s, err := Open(o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if st := s.Stats(); !st.Off || st.Errors != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// A segment that is slow to delete does not hold up lookups: the store deletes no file under its
// lock.
func TestASlowDeleteDoesNotHoldLookups(t *testing.T) {
	removing, release := make(chan struct{}, 1), make(chan struct{})
	removeFile = func(path string) error {
		select {
		case removing <- struct{}{}:
		default:
		}
		<-release
		return os.Remove(path)
	}
	t.Cleanup(func() { removeFile = os.Remove })
	s := open(t, testOptions(memoDir(t)))
	waitReady(t, s)
	defer close(release)
	go func() {
		for i := 0; ; i++ {
			key := fmt.Sprintf("k%d", i)
			if !s.Put(key, bytesValue(valueOf(key, 4000))) && s.Stats().Removed > 0 {
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		t.Fatal("no segment was deleted")
	}
	looked := make(chan struct{})
	go func() {
		s.Has("k0")
		close(looked)
	}()
	select {
	case <-looked:
	case <-time.After(time.Second):
		t.Fatal("a lookup waited for a segment to be deleted")
	}
}

// A folder that cannot be made turns the disk tier off, and the program starts.
func TestAFolderThatCannotBeMadeTurnsTheStoreOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows makes folders in a read-only folder")
	}
	parent := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	s, err := Open(testOptions(filepath.Join(parent, "memo")))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if st := s.Stats(); !st.Off || st.Errors != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// A cleaner that opened the lock file of a folder another cleaner deleted, and that a process of
// its build made again, leaves the new folder alone.
func TestACleanerLocksOnlyTheLockFileThePathNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows deletes no open lock file, so the folder cannot go while a cleaner has it open")
	}
	dir := memoDir(t)
	o := testOptions(dir)
	first := open(t, o)
	waitReady(t, first)
	first.Close()
	var p *Store
	onTake(t, "clean", func() {
		// Another cleaner deletes the folder, and a process of the build makes it again.
		if err := os.RemoveAll(first.dir); err != nil {
			t.Fatal(err)
		}
		p = open(t, o)
		waitReady(t, p)
		put(t, p, "a", 100)
		p.flushNow()
	})
	open(t, Options{Dir: dir, Build: "new", Size: 4 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10})
	for _, name := range []string{segmentName(1), "lock"} {
		if _, err := os.Stat(filepath.Join(p.dir, name)); err != nil {
			t.Fatalf("the cleaner deleted %s of a folder a process holds: %v", name, err)
		}
	}
}

// A store that turns off while it reads its segments keeps none of their entries.
func TestAStoreThatTurnsOffAsItScansKeepsNoEntries(t *testing.T) {
	dir := memoDir(t)
	s := open(t, testOptions(dir))
	waitReady(t, s)
	for i := range 20 {
		put(t, s, fmt.Sprintf("key-%d", i), 1000)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	scanned, goOn := make(chan struct{}), make(chan struct{})
	onTake(t, "scan", func() {
		close(scanned)
		<-goOn
	})
	s = open(t, testOptions(dir))
	<-scanned
	s.fail(errors.New("the disk is gone"))
	close(goOn)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		done := s.ready
		s.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the scan did not end")
		}
		time.Sleep(time.Millisecond)
	}
	if st := s.Stats(); st.Entries != 0 || !st.Off {
		t.Fatalf("stats %+v, want an off store with no entries", st)
	}
}

// A value larger than a buffer is never stored, and Dropped, which tells that the disk is behind,
// does not count it.
func TestAValueLargerThanABufferIsNoDroppedWrite(t *testing.T) {
	s := open(t, testOptions(memoDir(t)))
	waitReady(t, s)
	for range 3 {
		if s.Put("big", bytesValue(make([]byte, s.o.BufferSize))) {
			t.Fatal("a value larger than a buffer was taken")
		}
	}
	if st := s.Stats(); st.Dropped != 0 {
		t.Fatalf("stats %+v, want no dropped writes", st)
	}
}
