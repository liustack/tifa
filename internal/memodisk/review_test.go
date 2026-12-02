package memodisk

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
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
	if err := scan(bytes.NewReader(e), 64<<20, func(scanned) { t.Error("the scan found an entry") }); err != nil {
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
	s, err := Open(testOptions(memoDir(t)))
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
