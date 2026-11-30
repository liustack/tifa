package tifa

import (
	"time"

	"github.com/liustack/tifa/internal/core"
)

// ServerStats is what Stats returns: the VM pool that renders pages and the render memo. Counts
// run from the start of the program, the other fields are the state now. Under tifa dev the counts
// of SSR start again when the front end is rebuilt.
type ServerStats struct {
	SSR SSRStats // the VM pool
	// Memo counts the renders of pages, whose Hits skip the VM, and the answers for the files of
	// the site (sitemap.xml, llms.txt and the Markdown of a page).
	Memo      MemoStats
	MemoBytes int64 // what the render memo holds now, in bytes
	MemoSize  int64 // what it may hold, ssr.memo_size
}

// SSRStats is the VM pool in ServerStats.
type SSRStats struct {
	VMs    int // VMs loaded now: ssr.vms, one more while a VM that grew is replaced, one fewer while a failed one is
	Busy   int // VMs rendering now
	Queued int // renders waiting for a VM now, at most ssr.queue_limit
	// Renders counts the renders that ran in a VM, and Failed those of them that failed: an
	// exception, ssr.timeout or ssr.vm_memory.
	Renders, Failed uint64
	// RenderTime is how long the renders took, together. RenderTime / Renders is the mean.
	RenderTime time.Duration
	// Rejected counts the renders refused with ErrSSRBusy and answered 503: the queue was full, or
	// the wait passed ssr.wait_timeout.
	Rejected uint64
	// Replaced counts the VMs replaced because they grew: after a collection one held more than
	// half of ssr.vm_memory.
	Replaced uint64
	// Memory is what the VMs hold now, in bytes: the sum of the size each had after its last
	// collection.
	Memory int64
}

// MemoStats is the render memo in ServerStats.
type MemoStats struct {
	Entries   int    // entries kept now
	Hits      uint64 // answered from an entry
	Misses    uint64 // rendered by the request
	Shared    uint64 // waited for the same page another request was rendering at the time
	Evictions uint64 // entries dropped to make room for another, those hit only once first
	// SamePage counts the misses whose page came out showing the same as the last render of the
	// same URL, from other data: the data changed and the page did not. What a page shows is its
	// HTML before the scripts that carry the data to the browser, so data only the browser uses
	// counts too. Only a page the memo keeps counts.
	SamePage uint64
	// Routes holds the counts of each route by its pattern, as Ctx.Pattern gives it, with "" for
	// URLs that match no page. sitemap.xml and its parts count as /sitemap.xml, llms.txt and
	// llms-full.txt under their names, the Markdown of a page under the pattern of the page with
	// .md. Hits, Misses, Shared and SamePage are their sums. Nil before the first request.
	Routes map[string]MemoRouteStats
}

// MemoRouteStats is a route in MemoStats.Routes: its Hits, Misses, Shared and SamePage as in
// MemoStats.
type MemoRouteStats struct {
	Hits     uint64
	Misses   uint64
	Shared   uint64
	SamePage uint64
}

// Stats returns the state of the server now. It is cheap and safe to call from many requests at
// once, such as from a route that a monitoring system reads. Before the server starts and after
// it stops it returns the zero ServerStats. An app without pages has a zero SSR.
func Stats() ServerStats {
	s := core.ReadStats()
	// The conversions of SSRStats and MemoRouteStats compile only while the two sides have the same
	// fields, so a field added in core and not here fails the build. MemoStats holds a map, so it is
	// copied field by field, which TestServerStatsHasTheFieldsOfCore checks.
	return ServerStats{SSR: SSRStats(s.SSR), Memo: memoStats(s.Memo), MemoBytes: s.MemoBytes, MemoSize: s.MemoSize}
}

func memoStats(m core.MemoStats) MemoStats {
	out := MemoStats{Entries: m.Entries, Hits: m.Hits, Misses: m.Misses, Shared: m.Shared, Evictions: m.Evictions, SamePage: m.SamePage}
	if m.Routes != nil {
		out.Routes = make(map[string]MemoRouteStats, len(m.Routes))
		for route, r := range m.Routes {
			out.Routes[route] = MemoRouteStats(r)
		}
	}
	return out
}
