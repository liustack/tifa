package core

import (
	"sync"
	"time"
)

// Stats is what the running server reports about its VM pool and its render memo, see ReadStats.
type Stats struct {
	SSR SSRStats
	// Memo counts the renders of pages and the answers for the files of the site (sitemap.xml, llms.txt
	// and the Markdown of a page).
	Memo MemoStats
	// MemoBytes is what the render memo holds now, and MemoSize what it may hold (ssr.memo_size).
	MemoBytes, MemoSize int64
}

// SSRStats is the state of the VM pool now, and what it did since the program started.
type SSRStats struct {
	VMs    int // VMs loaded now: up to ssr.vms as the pool grows, one more while a grown VM is replaced, fewer while a failed one is
	Busy   int // VMs rendering now
	Queued int // renders waiting for a VM now
	// Renders counts the renders that ran in a VM, Failed those of them that failed (an exception,
	// ssr.timeout, ssr.vm_memory), and RenderTime is how long they took together.
	Renders, Failed uint64
	RenderTime      time.Duration
	// Rejected counts the renders refused with ErrSSRBusy, answered 503: the queue was full or the
	// wait for a VM ran past ssr.wait_timeout.
	Rejected uint64
	// Replaced counts the VMs replaced because they grew: a full GC left one holding more than half of
	// ssr.vm_memory (or 1.75 times what it held after loading, if that is more). VMs retired after a failed render are not counted, Failed
	// counts those renders.
	Replaced uint64
	// Memory is what the loaded VMs hold now, in bytes by the engine's count: the sum over the VMs of
	// the size each had after its last GC between renders, the size ssr.vm_memory limits per VM.
	Memory int64
}

// MemoStats counts what the render memo did since the program started, and holds how many entries it
// keeps now.
type MemoStats struct {
	Entries int
	// Hits are answered from an entry. Misses made the page or the file, and Shared waited for a page another
	// request was making at the time. Evictions are the entries dropped to make room for another,
	// those hit only once first.
	Hits, Misses, Shared, Evictions uint64
	// SamePage counts the misses whose page came out showing the same as the last render of the same
	// URL that the memo still keeps, from other data: the data changed and what the page shows did
	// not. Only a page the memo keeps counts. What a page shows is its HTML before the scripts that
	// carry its data to the browser (see shownHash in package server).
	SamePage uint64
	// Routes holds the counts of each route, by its pattern (Ctx.Pattern), with "" for the URLs that
	// match no page. The files of the site count under their name, the parts of the sitemap under
	// /sitemap.xml and the Markdown of a page under its pattern with .md. Hits, Misses, Shared and
	// SamePage are their sums. Nil until a request went through the memo.
	Routes map[string]MemoRouteStats
	// Disk is the disk tier of the memo (ssr.memo_disk), zero without one.
	Disk MemoDiskStats
}

// MemoDiskStats is the disk tier of the render memo. Ready is true while it holds its folder and
// read what was in it. Entries and Bytes are what it holds now. Hits counts the pages read from it,
// which count in Hits of the memo too, Writes the pages written, Dropped the writes left out because
// the disk was behind or past its write rate, and Errors the errors of the disk, the first of which
// turns it off. A page larger than a write buffer is never written, and counts in none of them.
type MemoDiskStats struct {
	Ready                         bool
	Entries                       int
	Bytes                         int64
	Hits, Writes, Dropped, Errors uint64
}

// MemoRouteStats counts what the render memo did for the pages of one route, see MemoStats.
type MemoRouteStats struct {
	Hits, Misses, Shared, SamePage uint64
}

// Server is a server that runs, as ReadStats sees it.
type Server interface {
	Stats() Stats
}

var running struct {
	mu      sync.Mutex
	servers []Server
}

// Running adds s to the servers ReadStats reaches, until the function it returns is
// called.
func Running(s Server) (stop func()) {
	running.mu.Lock()
	running.servers = append(running.servers, s)
	running.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			running.mu.Lock()
			defer running.mu.Unlock()
			for i, r := range running.servers {
				if r == s {
					running.servers = append(running.servers[:i:i], running.servers[i+1:]...)
					return
				}
			}
		})
	}
}

func servers() []Server {
	running.mu.Lock()
	defer running.mu.Unlock()
	return running.servers
}

// ReadStats returns the stats of the running server, the sum of all of them when a test runs
// several, and the zero Stats when none runs.
func ReadStats() Stats {
	var out Stats
	for _, s := range servers() {
		st := s.Stats()
		out.SSR.VMs += st.SSR.VMs
		out.SSR.Busy += st.SSR.Busy
		out.SSR.Queued += st.SSR.Queued
		out.SSR.Renders += st.SSR.Renders
		out.SSR.Failed += st.SSR.Failed
		out.SSR.RenderTime += st.SSR.RenderTime
		out.SSR.Rejected += st.SSR.Rejected
		out.SSR.Replaced += st.SSR.Replaced
		out.SSR.Memory += st.SSR.Memory
		out.Memo = out.Memo.add(st.Memo)
		out.MemoBytes += st.MemoBytes
		out.MemoSize += st.MemoSize
	}
	return out
}

func (a MemoStats) add(b MemoStats) MemoStats {
	out := MemoStats{Entries: a.Entries + b.Entries, Hits: a.Hits + b.Hits, Misses: a.Misses + b.Misses, Shared: a.Shared + b.Shared,
		Evictions: a.Evictions + b.Evictions, SamePage: a.SamePage + b.SamePage}
	out.Disk = MemoDiskStats{Ready: a.Disk.Ready || b.Disk.Ready, Entries: a.Disk.Entries + b.Disk.Entries, Bytes: a.Disk.Bytes + b.Disk.Bytes,
		Hits: a.Disk.Hits + b.Disk.Hits, Writes: a.Disk.Writes + b.Disk.Writes, Dropped: a.Disk.Dropped + b.Disk.Dropped, Errors: a.Disk.Errors + b.Disk.Errors}
	if len(a.Routes)+len(b.Routes) > 0 {
		out.Routes = make(map[string]MemoRouteStats, max(len(a.Routes), len(b.Routes)))
		for _, routes := range []map[string]MemoRouteStats{a.Routes, b.Routes} {
			for route, r := range routes {
				out.Routes[route] = out.Routes[route].add(r)
			}
		}
	}
	return out
}

func (a MemoRouteStats) add(b MemoRouteStats) MemoRouteStats {
	return MemoRouteStats{Hits: a.Hits + b.Hits, Misses: a.Misses + b.Misses, Shared: a.Shared + b.Shared, SamePage: a.SamePage + b.SamePage}
}
