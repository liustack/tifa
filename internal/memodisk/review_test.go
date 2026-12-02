package memodisk

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"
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
