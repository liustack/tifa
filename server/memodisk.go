package server

import (
	"encoding/binary"
	"errors"
	"slices"

	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/core"
	"github.com/liustack/tifa/internal/memodisk"
	"github.com/liustack/tifa/internal/ssr"
)

// diskBuffers is the memory the disk tier takes for its two write buffers, which ssr.memo_size
// counts.
const diskBuffers = 2 << 20

// memoSize is the bytes of pages the memo keeps in memory: ssr.memo_size, less the buffers of
// the disk tier when there is one.
func memoSize(cfg config.SSR) int64 {
	if cfg.MemoDisk == "" || cfg.MemoSize < 1 {
		return cfg.MemoSize
	}
	return max(cfg.MemoSize-diskBuffers, 1)
}

// openMemoDisk opens the disk tier of the memo for the build the server serves. Its folder is
// named after the build ID and the SSR bundle, which every key of the memo holds.
func (s *server) openMemoDisk(cfg config.SSR) error {
	f := s.front.Load()
	if f == nil || !f.pages || s.memo.off() {
		return nil
	}
	return s.memo.openDisk(diskOptions(cfg.MemoDisk, f.build.ID+"\x00"+f.build.bundle, cfg.MemoDiskSize))
}

// diskOptions are the options of the disk tier in dir for build, of size bytes.
func diskOptions(dir, build string, size int64) memodisk.Options {
	return memodisk.Options{Dir: dir, Build: build, Size: size, BufferSize: diskBuffers / 2, Log: func(msg string, args ...any) {
		core.Logger().Error(msg, args...)
	}}
}

// openDisk gives the memo a disk tier, which keeps the pages it drops after a hit.
func (c *renderMemo) openDisk(o memodisk.Options) error {
	o.InRAM = func(key string) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.pages[key]
		return ok
	}
	d, err := memodisk.Open(o)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.disk = d
	c.mu.Unlock()
	return nil
}

// closeDisk writes what the disk tier holds in its buffers and lets its folder go.
func (c *renderMemo) closeDisk() error {
	c.mu.Lock()
	d := c.disk
	c.mu.Unlock()
	if d == nil {
		return nil
	}
	return d.Close()
}

func (c *renderMemo) diskStats() core.MemoDiskStats {
	c.mu.Lock()
	d := c.disk
	c.mu.Unlock()
	if d == nil {
		return core.MemoDiskStats{}
	}
	st := d.Stats()
	return core.MemoDiskStats{Ready: st.Ready, Entries: st.Entries, Bytes: st.Bytes, Hits: st.Hits, Writes: st.Writes, Dropped: st.Dropped, Errors: st.Errors}
}

// readDisk reads the page of key from the disk tier.
func (c *renderMemo) readDisk(d *memodisk.Store, key string) (cachedPage, bool) {
	var page cachedPage
	ok := d.Get(key, func(b []byte) error {
		var err error
		page, err = decodePage(b)
		return err
	})
	return page, ok
}

// diskPage is a page as the disk tier writes it: a version, flags, n, the policy, mime and link,
// the redirect, and the body, the gzip form or the HTML, each text with its length first. shown is
// left out: its hash is of this process alone.
type diskPage struct{ p cachedPage }

const (
	diskFormat   = 1
	diskGzip     = 1
	diskRedirect = 2
)

func (d diskPage) Len() int {
	n := 2 + uvarintLen(uint64(d.p.n)) + textLen(d.p.policy) + textLen(d.p.mime) + textLen(d.p.link)
	if r := d.p.redirect; r != nil {
		n += textLen(r.Location) + uvarintLen(uint64(r.Status))
	}
	if d.p.gzip != nil {
		return n + uvarintLen(uint64(len(d.p.gzip))) + len(d.p.gzip)
	}
	return n + textLen(d.p.html)
}

func (d diskPage) AppendTo(b []byte) []byte {
	var flags byte
	if d.p.gzip != nil {
		flags |= diskGzip
	}
	if d.p.redirect != nil {
		flags |= diskRedirect
	}
	b = append(b, diskFormat, flags)
	b = binary.AppendUvarint(b, uint64(d.p.n))
	for _, text := range []string{d.p.policy, d.p.mime, d.p.link} {
		b = appendText(b, text)
	}
	if r := d.p.redirect; r != nil {
		b = appendText(b, r.Location)
		b = binary.AppendUvarint(b, uint64(r.Status))
	}
	if d.p.gzip != nil {
		b = binary.AppendUvarint(b, uint64(len(d.p.gzip)))
		return append(b, d.p.gzip...)
	}
	return appendText(b, d.p.html)
}

func appendText(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func textLen(s string) int { return uvarintLen(uint64(len(s))) + len(s) }

func uvarintLen(n uint64) int {
	var b [binary.MaxVarintLen64]byte
	return binary.PutUvarint(b[:], n)
}

var errDiskPage = errors.New("tifa: a page of the disk tier does not decode")

// decodePage reads a page that diskPage wrote, copying what it keeps out of b. The entry passed
// its CRC, so an error here is a page of another format.
func decodePage(b []byte) (cachedPage, error) {
	if len(b) < 2 || b[0] != diskFormat {
		return cachedPage{}, errDiskPage
	}
	flags := b[1]
	r := pageReader{b: b[2:]}
	var p cachedPage
	p.n = r.number()
	p.policy, p.mime, p.link = r.text(), r.text(), r.text()
	if flags&diskRedirect != 0 {
		p.redirect = &ssr.RedirectError{Location: r.text(), Status: r.number()}
	}
	if flags&diskGzip != 0 {
		p.gzip = slices.Clone(r.bytes())
	} else {
		p.html = r.text()
	}
	if r.bad || len(r.b) != 0 {
		return cachedPage{}, errDiskPage
	}
	return p, nil
}

// pageReader reads the parts of a page in the format of diskPage. bad is set at the first part
// that runs past the end.
type pageReader struct {
	b   []byte
	bad bool
}

func (r *pageReader) number() int {
	n, size := binary.Uvarint(r.b)
	if size <= 0 || n > 1<<40 {
		r.bad, r.b = true, nil
		return 0
	}
	r.b = r.b[size:]
	return int(n)
}

func (r *pageReader) bytes() []byte {
	n := r.number()
	if n > len(r.b) {
		r.bad, r.b = true, nil
	}
	if r.bad {
		return []byte{}
	}
	out := r.b[:n:n]
	r.b = r.b[n:]
	return out
}

func (r *pageReader) text() string { return string(r.bytes()) }
