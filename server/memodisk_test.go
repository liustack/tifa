package server

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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

// A page the memory drops after a hit goes to disk, and a request for it reads it from there
// without a render. A page never hit does not go.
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
	if c.disk.Has("cold") {
		t.Fatal("a page never hit went to disk")
	}
	got := fetchPage(t, c, "hot")
	if got.how != "disk" || got.page.html != "0123456789" || got.page.n != 10 {
		t.Fatalf("hot came back %s as %+v", got.how, got.page)
	}
	if got := fetchPage(t, c, "hot"); got.how != "memo" {
		t.Fatalf("hot read from disk is not in memory: %s", got.how)
	}
	if got := fetchPage(t, c, "cold"); got.how != "vm" {
		t.Fatalf("cold came from %s", got.how)
	}
	render, _ := c.stats()
	if d := render.Disk; d.Hits != 1 || d.Writes == 0 || !d.Ready {
		t.Fatalf("disk stats %+v", d)
	}
	if render.Hits != 2 || render.Misses != 1 {
		t.Fatalf("hits %d misses %d, want the disk hit counted as a hit", render.Hits, render.Misses)
	}
}

// A page read back from disk counts as hit, but is not written again while its copy is on disk.
func TestAPageReadFromDiskIsNotWrittenAgain(t *testing.T) {
	c := diskMemo(t, 30)
	c.put("hot", cachedPage{html: "0123456789", n: 10})
	c.get("hot")
	for i := range 4 {
		c.put(fmt.Sprintf("a-%d", i), cachedPage{html: "xxxxxxxxxx", n: 10})
	}
	waitOnDisk(t, c, "hot")
	fetchPage(t, c, "hot")
	writes := c.diskStats().Writes
	for i := range 4 {
		c.put(fmt.Sprintf("b-%d", i), cachedPage{html: "xxxxxxxxxx", n: 10})
	}
	if _, ok := c.pages["hot"]; ok {
		t.Fatal("hot is still in memory")
	}
	c.disk.Close()
	if got := c.diskStats().Writes; got != writes {
		t.Fatalf("writes %d, then %d", writes, got)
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
