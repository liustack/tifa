package memodisk

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
)

// An entry is a header, the key and the value. The header is, little endian: the magic number
// (4 bytes), the format version (1), a zero byte, the length of the key (2), the length of the
// value (4) and the CRC32C (4) of the first 12 bytes of the header, the key and the value. An
// entry does not depend on where it lies, so it can be copied to another segment as it is.
const (
	headerSize = 16
	magic      = 0x3144_4d54 // "TMD1"
	version    = 1
	// maxKey bounds the length of a key, which the memo makes 34 bytes long.
	maxKey = 1024
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Value is what Put stores: its length, and its bytes appended to a buffer, which must be that long.
type Value interface {
	Len() int
	AppendTo(b []byte) []byte
}

// entrySize is the bytes of an entry of key and a value n bytes long.
func entrySize(key string, n int) int { return headerSize + len(key) + n }

// appendEntry appends the entry of key and v to b.
func appendEntry(b []byte, key string, v Value) []byte {
	start := len(b)
	b = binary.LittleEndian.AppendUint32(b, magic)
	b = append(b, version, 0)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(key)))
	b = binary.LittleEndian.AppendUint32(b, uint32(v.Len()))
	b = append(b, 0, 0, 0, 0)
	b = append(b, key...)
	at := len(b)
	b = v.AppendTo(b)
	if len(b)-at != v.Len() {
		panic("memodisk: a value appended another length than it said")
	}
	binary.LittleEndian.PutUint32(b[start+12:], entryCRC(b[start:]))
	return b
}

// entryCRC is the CRC of the whole entry e, header included, its own CRC left out.
func entryCRC(e []byte) uint32 {
	return crc32.Update(crc32.Checksum(e[:12], castagnoli), castagnoli, e[headerSize:])
}

// readHeader returns the lengths that the header h gives, and false for bytes that are no header
// or lengths past limit, the most an entry may take. Nothing is allocated before this check.
func readHeader(h []byte, limit int64) (keyLen, valueLen int, ok bool) {
	if binary.LittleEndian.Uint32(h) != magic || h[4] != version || h[5] != 0 {
		return 0, 0, false
	}
	// The lengths are bounded as uint64 before they become ints, which have 32 bits on some systems.
	k, v := uint64(binary.LittleEndian.Uint16(h[6:])), uint64(binary.LittleEndian.Uint32(h[8:]))
	limit = min(limit, math.MaxInt)
	if k == 0 || k > maxKey || limit < 0 || headerSize+k+v > uint64(limit) {
		return 0, 0, false
	}
	return int(k), int(v), true
}

// checkEntry checks the whole entry e, which the index says holds key, and returns its key and
// value. Any mismatch is false.
func checkEntry(e []byte, key string) (string, []byte, bool) {
	if len(e) < headerSize {
		return "", nil, false
	}
	keyLen, valueLen, ok := readHeader(e, int64(len(e)))
	if !ok || headerSize+keyLen+valueLen != len(e) || binary.LittleEndian.Uint32(e[12:]) != entryCRC(e) {
		return "", nil, false
	}
	switch k := e[headerSize : headerSize+keyLen]; {
	case key == "":
		key = string(k)
	case string(k) != key:
		return "", nil, false
	}
	return key, e[headerSize+keyLen:], true
}

// scanned is an entry that a scan found: its key, where it starts and its length.
type scanned struct {
	key string
	off int64
	n   int
}

// errReader remembers the first read error of r that is not the end of the file. A bufio.Reader
// holds back an error that came with bytes, and a scan that stops at those bytes would not see it.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && e.err == nil && !errors.Is(err, io.EOF) {
		e.err = err
	}
	return n, err
}

// scan reads the entries of a segment of size bytes from the start, and stops at the first that is
// cut short or does not check, which a crash leaves at the end of the segment that was written
// last. What follows a bad entry is lost: the next entry cannot be found without its length. No
// entry is longer than maxEntry, the longest the writer makes, so a damaged length costs no memory.
// A read error is an error of the scan, whatever stopped it.
func scan(r io.Reader, size, maxEntry int64, found func(scanned)) error {
	er := &errReader{r: r}
	err := scanEntries(er, size, maxEntry, found)
	if er.err != nil {
		return er.err
	}
	return err
}

func scanEntries(r io.Reader, size, maxEntry int64, found func(scanned)) error {
	br := bufio.NewReaderSize(r, 1<<20)
	var buf []byte
	var off int64
	for {
		h, err := br.Peek(headerSize)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		keyLen, valueLen, ok := readHeader(h, min(size-off, maxEntry))
		if !ok {
			return nil
		}
		n := headerSize + keyLen + valueLen
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		if _, err := io.ReadFull(br, buf); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		key, _, ok := checkEntry(buf, "")
		if !ok {
			return nil
		}
		found(scanned{key: key, off: off, n: n})
		off += int64(n)
	}
}
