package server

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/liustack/tifa/internal/memodisk"
	"github.com/liustack/tifa/internal/ssr"
)

// diskMemo is a memo of size bytes with a disk tier in a folder of the test.
func diskMemo(t *testing.T, size int64) *renderMemo {
	t.Helper()
	c := newRenderMemo(size)
	if err := c.openDisk(diskOptions(filepath.Join(t.TempDir(), "memo"), "build", 1<<30)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.closeDisk() })
	deadline := time.Now().Add(5 * time.Second)
	for !c.diskStats().Ready {
		if time.Now().After(deadline) {
			t.Fatal("the disk tier did not get ready")
		}
		time.Sleep(time.Millisecond)
	}
	return c
}

// waitOnDisk waits until the disk tier has key.
func waitOnDisk(t *testing.T, c *renderMemo, key string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !c.disk.Has(key) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never went to disk", key)
		}
		time.Sleep(100 * time.Microsecond)
	}
}

// fetchPage fetches key from c, and fails the test when it renders.
func fetchPage(t *testing.T, c *renderMemo, key string) fetched {
	t.Helper()
	got, err := c.fetch(context.Background(), key, "/"+key, c.route("/"), func(error) {}, func(context.Context) (cachedPage, keep, error) {
		return cachedPage{html: "rendered " + key, n: len("rendered " + key)}, keepPage, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A page the memory drops goes to disk while the folder has room, and a request for it reads it
// from there without a render.
func TestTheMemoKeepsPagesItDropsOnDisk(t *testing.T) {
	c := diskMemo(t, 30)
	c.put("hot", cachedPage{html: "0123456789", n: 10})
	c.put("cold", cachedPage{html: "abcdefghij", n: 10})
	if _, ok := c.get("hot"); !ok {
		t.Fatal("hot missing")
	}
	// A memo of 30 bytes protects nothing: cold goes first, then hot.
	for i := range 4 {
		c.put(fmt.Sprintf("new-%d", i), cachedPage{html: "xxxxxxxxxx", n: 10})
	}
	if _, ok := c.pages["hot"]; ok {
		t.Fatal("hot is still in memory")
	}
	waitOnDisk(t, c, "hot")
	waitOnDisk(t, c, "cold")
	got := fetchPage(t, c, "hot")
	if got.how != "disk" || got.page.html != "0123456789" || got.page.n != 10 {
		t.Fatalf("hot came back %s as %+v", got.how, got.page)
	}
	if got := fetchPage(t, c, "hot"); got.how != "memo" {
		t.Fatalf("hot read from disk is not in memory: %s", got.how)
	}
	if got := fetchPage(t, c, "cold"); got.how != "disk" {
		t.Fatalf("cold came from %s", got.how)
	}
	render, _ := c.stats()
	if d := render.Disk; d.Hits != 2 || d.Writes == 0 || !d.Ready {
		t.Fatalf("disk stats %+v", d)
	}
	if render.Hits != 3 || render.Misses != 0 {
		t.Fatalf("hits %d misses %d, want the disk hit counted as a hit", render.Hits, render.Misses)
	}
}

// Every field of a page comes back from disk as it went, but the hash of what it shows, which only
// this process can compare.
func TestADiskPageReadsAsItWasWritten(t *testing.T) {
	for _, page := range []cachedPage{
		{html: "<p>hi</p>", n: 9, policy: "script-src 'sha256-x'", shown: 7},
		{gzip: []byte{0x1f, 0x8b, 1, 2, 3}, n: 300, policy: "p"},
		{redirect: &ssr.RedirectError{Location: "/login?next=%2F", Status: 307}},
		{html: "User-agent: *", n: 13, mime: "text/plain; charset=utf-8", link: `</llms.txt>; rel="alternate"`},
	} {
		b := diskPage{page}.AppendTo(nil)
		if len(b) != (diskPage{page}).Len() {
			t.Fatalf("%+v: Len %d, wrote %d", page, diskPage{page}.Len(), len(b))
		}
		got, err := decodePage(b)
		want := page
		want.shown = 0
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("read %+v, %v, want %+v", got, err, want)
		}
		for cut := range len(b) {
			if _, err := decodePage(b[:cut]); err == nil {
				t.Fatalf("%+v cut at %d decodes", page, cut)
			}
		}
	}
}

// A disk read whose requests all left does not replace a page that came into memory meanwhile.
func TestADiskReadNoRequestWaitsForDoesNotReplaceANewerPage(t *testing.T) {
	c := diskMemo(t, 30)
	c.put("hot", cachedPage{html: "0123456789", n: 10})
	c.get("hot")
	for i := range 4 {
		c.put(fmt.Sprintf("new-%d", i), cachedPage{html: "xxxxxxxxxx", n: 10})
	}
	waitOnDisk(t, c, "hot")
	reading, release := make(chan struct{}), make(chan struct{})
	c.diskReading = func() {
		close(reading)
		<-release
	}
	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan error)
	go func() {
		_, err := c.fetch(ctx, "hot", "/hot", c.route("/"), func(error) {}, func(context.Context) (cachedPage, keep, error) {
			return cachedPage{}, keepNot, nil
		})
		left <- err
	}()
	<-reading
	cancel()
	<-left
	c.put("hot", cachedPage{html: "newer page", n: 10})
	landed := make(chan struct{})
	c.landing = func() { close(landed) }
	close(release)
	<-landed
	if p, _ := c.get("hot"); p.html != "newer page" {
		t.Fatalf("hot holds %q", p.html)
	}
}

// Until the folder first fills, every page memory drops goes to disk. From the first segment
// dropped for room on, only pages hit in memory go.
func TestTheMemoFillsTheDiskBeforeItWritesOnlyHitPages(t *testing.T) {
	// A memo of 3000 bytes holds one page of 2000: each new page drops the one before.
	c := newRenderMemo(3000)
	o := memodisk.Options{Dir: filepath.Join(t.TempDir(), "memo"), Build: "build", Size: 2 << 16, SegmentSize: 1 << 16, BufferSize: 8 << 10, Rate: 1 << 40}
	if err := c.openDisk(o); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.closeDisk() })
	for !c.diskStats().Ready {
		time.Sleep(time.Millisecond)
	}
	page := func() cachedPage { return cachedPage{gzip: make([]byte, 2000), n: 9000} }
	c.put("cold", page())
	c.put("next", page())
	waitOnDisk(t, c, "cold")
	// Each page dropped goes to disk, until a segment is dropped to make room.
	prev := "next"
	for i := 0; !c.disk.Filled(); i++ {
		if i > 1000 {
			t.Fatal("the folder never filled")
		}
		c.put(fmt.Sprintf("fill-%d", i), page())
		waitOnDisk(t, c, prev)
		prev = fmt.Sprintf("fill-%d", i)
	}
	c.put("cold-after", page())
	c.put("hot-after", page())
	c.get("hot-after")
	c.put("last", page())
	// The writer takes the pages in order: cold-after would be on disk before hot-after.
	waitOnDisk(t, c, "hot-after")
	if c.disk.Has("cold-after") {
		t.Fatal("a page never hit went to disk after the folder filled")
	}
}

// A page the disk has but cannot read back is rendered, and the request counts as the miss it is.
func TestADiskReadThatFailsCountsAsAMiss(t *testing.T) {
	c := diskMemo(t, 30)
	c.put("hot", cachedPage{html: "0123456789", n: 10})
	for i := range 4 {
		c.put(fmt.Sprintf("new-%d", i), cachedPage{html: "xxxxxxxxxx", n: 10})
	}
	waitOnDisk(t, c, "hot")
	// A store that turns off between the lookup and the read reads nothing.
	c.diskReading = func() { c.disk.Close() }
	got, err := c.fetch(context.Background(), "hot", "/hot", c.route("/"), func(error) {}, func(context.Context) (cachedPage, keep, error) {
		return cachedPage{html: "rendered", n: 8}, keepPage, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.how != "vm" || got.page.html != "rendered" {
		t.Fatalf("came %s as %+v, want a render", got.how, got.page)
	}
	render, _ := c.stats()
	if render.Hits != 0 || render.Misses != 1 {
		t.Fatalf("hits %d misses %d, want the render counted as a miss", render.Hits, render.Misses)
	}
}
