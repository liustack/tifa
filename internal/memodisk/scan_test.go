package memodisk

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// A power loss leaves holes, zeros and bytes of anything in a segment. What the scan finds must be
// whole entries, it must end, and it must not take memory for a length that no entry has.

// segmentOf is a segment of the pages of w in order, and where each entry ends.
func segmentOf(keys []string, sizes []int) (seg []byte, ends []int) {
	for i, key := range keys {
		seg = appendEntry(seg, key, bytesValue(pageOf(key, sizes[i])))
		ends = append(ends, len(seg))
	}
	return seg, ends
}

// scanKeys scans seg as a segment file of size limit and returns the keys it found.
func scanKeys(t *testing.T, seg []byte, limit int64) []string {
	t.Helper()
	var keys []string
	if err := scan(bytes.NewReader(seg), int64(len(seg)), limit, func(e scanned) { keys = append(keys, e.key) }); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestScanStopsAtAHoleAndAtZeros(t *testing.T) {
	keys := []string{"a", "b", "c", "d"}
	seg, ends := segmentOf(keys, []int{700, 900, 1100, 300})
	// Zeros where the second entry was, as when its sectors did not arrive, and the entries after
	// it present: the scan stops at the hole and finds only the first.
	hole := bytes.Clone(seg)
	clear(hole[ends[0]:ends[1]])
	if got := scanKeys(t, hole, 1<<20); len(got) != 1 || got[0] != "a" {
		t.Fatalf("a hole: found %q", got)
	}
	// Zeros to the end of a file that is longer than its data.
	long := append(bytes.Clone(seg[:ends[1]]), make([]byte, 1<<16)...)
	if got := scanKeys(t, long, 1<<20); len(got) != 2 {
		t.Fatalf("zeros at the end: found %q", got)
	}
	// A zero header is no entry: not a loop on a length of 0.
	if got := scanKeys(t, make([]byte, 4096), 1<<20); len(got) != 0 {
		t.Fatalf("zeros: found %q", got)
	}
	// One sector (512 bytes) of the middle of an entry is another entry's bytes, or zeros.
	for _, fill := range []byte{0, 0xff} {
		torn := bytes.Clone(seg)
		for i := ends[1] - 600; i < ends[1]-100; i++ {
			torn[i] = fill
		}
		if got := scanKeys(t, torn, 1<<20); len(got) != 1 {
			t.Fatalf("a torn entry filled with %#x: found %q", fill, got)
		}
	}
}

// A header that checks out but names more bytes than the file has asks for no memory.
func TestScanTakesNoMemoryForALengthPastTheFile(t *testing.T) {
	e := appendEntry(nil, "key", bytesValue(make([]byte, 100)))
	binary.LittleEndian.PutUint32(e[8:], 60<<20)
	binary.LittleEndian.PutUint32(e[12:], entryCRC(e))
	o := testOptions(memoDir(t))
	o.SegmentSize, o.Size = 64<<20, 256<<20
	folder := filepath.Join(o.Dir, folderName(o.Build))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, segmentName(1)), e, 0o600); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s := open(t, o)
	waitReady(t, s)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
		t.Fatalf("start allocated %d MiB for a file of %d bytes", got>>20, len(e))
	}
	if st := s.Stats(); st.Entries != 0 || st.Off {
		t.Fatalf("stats %+v", st)
	}
}

// Whatever a segment holds, a scan ends and finds only entries that were there.
func TestScanOfRandomBytes(t *testing.T) {
	keys := make([]string, 30)
	sizes := make([]int, 30)
	for i := range keys {
		keys[i], sizes[i] = fmt.Sprintf("k%d", i), 50+i*37
	}
	seg, _ := segmentOf(keys, sizes)
	for i := range 300 {
		b := bytes.Clone(seg)
		at := (i * 977) % len(b)
		for j := range min(len(b)-at, 1+i%700) {
			b[at+j] = byte(i * (j + 3))
		}
		for _, key := range scanKeys(t, b, 1<<20) {
			if !slicesContains(keys, key) {
				t.Fatalf("found %q, which was never stored", key)
			}
		}
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// zeroThenError reads a zero header together with an error, as a read that gets some bytes and then
// fails does.
type zeroThenError struct{ done bool }

func (z *zeroThenError) Read(p []byte) (int, error) {
	if z.done {
		return 0, syscall.EIO
	}
	z.done = true
	n := min(len(p), 64)
	clear(p[:n])
	return n, syscall.EIO
}

// A read error is an error of the scan, also when the bytes that came with it end the scan.
func TestScanReportsAReadErrorThatCameWithBytes(t *testing.T) {
	err := scan(&zeroThenError{}, 1<<20, 1<<20, func(scanned) { t.Error("the scan found an entry") })
	if !errors.Is(err, syscall.EIO) {
		t.Fatalf("the scan returned %v, want the read error", err)
	}
}

// A corrupt header in a large file names an entry no writer makes: no memory goes to it.
func TestScanTakesNoMemoryForALengthNoWriterMakes(t *testing.T) {
	e := appendEntry(nil, "key", bytesValue(make([]byte, 100)))
	binary.LittleEndian.PutUint32(e[8:], 60<<20)
	binary.LittleEndian.PutUint32(e[12:], entryCRC(e))
	o := testOptions(memoDir(t))
	o.SegmentSize, o.Size, o.BufferSize = 64<<20, 256<<20, 1<<20
	folder := filepath.Join(o.Dir, folderName(o.Build))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, segmentName(1))
	if err := os.WriteFile(path, e, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 64<<20); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s := open(t, o)
	waitReady(t, s)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
		t.Fatalf("start allocated %d MiB for a header that names an entry of 60 MiB", got>>20)
	}
}
