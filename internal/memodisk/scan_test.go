package memodisk

import (
	"bytes"
	"fmt"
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
	if err := scan(bytes.NewReader(seg), limit, func(e scanned) { keys = append(keys, e.key) }); err != nil {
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
