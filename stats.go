package tifa

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"time"

	"github.com/liustack/tifa/internal/core"
)

// ServerStats is what Stats returns: the VM pool that renders pages, the render memo, the Go
// runtime, the process and the sections the app added with AddStats. Counts run from the start of
// the program, the other fields are the state now. Under tifa dev the counts of SSR start again
// when the front end is rebuilt.
//
// Its JSON has one key per section: ssr, memo (with MemoBytes and MemoSize), runtime, process and
// the names of AddStats, with the Go names of the fields inside.
type ServerStats struct {
	SSR SSRStats // the VM pool
	// Memo counts the renders of pages, whose Hits skip the VM, and the answers for the files of
	// the site (sitemap.xml, llms.txt and the Markdown of a page).
	Memo      MemoStats
	MemoBytes int64 // what the render memo holds now, in bytes
	MemoSize  int64 // what it may hold, ssr.memo_size
	// Runtime is the Go runtime of the process, read from runtime/metrics without stopping it.
	Runtime RuntimeStats
	// Process is the program: its build and when it started.
	Process ProcessStats
	// App holds the sections that AddStats added, by name: what each function returned, or a
	// StatsError when it returned an error, panicked or did not answer in time. Nil when the app
	// added none.
	App map[string]any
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
	// Disk is the disk tier of the memo, ssr.memo_disk, zero without one.
	Disk MemoDiskStats
}

// MemoDiskStats is the disk tier of the render memo in MemoStats.
type MemoDiskStats struct {
	// Ready is true while the program holds the folder of its build and has read what was in it.
	// A second program of the same build runs without the disk until the first exits.
	Ready   bool
	Entries int    // pages on disk now
	Bytes   int64  // bytes of the files on disk now
	Hits    uint64 // pages read from disk, which count in MemoStats.Hits too
	Writes  uint64 // pages written
	// Dropped counts the pages not written because the disk was behind or past its write rate of
	// 16 MB/s. A page that takes more than 1 MiB in the memo is never written, and counts in neither.
	Dropped uint64
	// Errors counts the errors of the disk. The first turns the disk tier off until the program
	// restarts, and is logged.
	Errors uint64
}

// MemoRouteStats is a route in MemoStats.Routes: its Hits, Misses, Shared and SamePage as in
// MemoStats.
type MemoRouteStats struct {
	Hits     uint64
	Misses   uint64
	Shared   uint64
	SamePage uint64
}

// RuntimeStats is the Go runtime in ServerStats.
type RuntimeStats struct {
	Goroutines int // goroutines now
	GOMAXPROCS int // the threads that may run Go code at once
	// LiveHeapBytes is the heap the last collection kept, and HeapGoalBytes the size at which the
	// next one starts.
	LiveHeapBytes, HeapGoalBytes uint64
	// TotalMemoryBytes is all the memory the Go runtime has mapped: the heap, the stacks and its
	// own. The VMs that render pages are Go memory too.
	TotalMemoryBytes uint64
	GCCycles         uint64 // collections that ran
	GCPauses         uint64 // the times a collection stopped the program
	// GCPauseP50Time, GCPauseP99Time and GCPauseMaxTime are the median, the 99th percentile and the
	// longest of those pauses since the start, each rounded up to the bucket of the runtime's
	// histogram it falls in.
	GCPauseP50Time, GCPauseP99Time, GCPauseMaxTime time.Duration
	GOGC                                           int   // GOGC, -1 when it is off
	GOMEMLIMITBytes                                int64 // GOMEMLIMIT, math.MaxInt64 when there is none
	// CPUTime is the CPU time the Go code and the runtime used, and GCCPUTime the part of it the
	// collections used, both as of the end of the last collection, when the runtime counts them. The
	// runtime estimates both: compare them with each other, not with the CPU time the system reports.
	CPUTime, GCCPUTime time.Duration
}

// ProcessStats is the program in ServerStats.
type ProcessStats struct {
	PID     int
	Started time.Time     // when the program started
	UpTime  time.Duration // how long it has run
	// Module and Version are the module of the app and its version, Revision and Modified the
	// commit it was built from and whether files had changed, as go version -m shows them.
	Module, Version, Revision string
	Modified                  bool
	Tifa                      string // the version of Tifa it was built with
	GoVersion                 string
}

// StatsError is the value of a section of ServerStats.App that could not be read: the function
// returned an error, panicked or did not answer within about a second, or its value does not
// encode as JSON.
type StatsError struct {
	Error string
}

// Stats returns the state of the server now. It is safe to call from many requests at once, such
// as from a route that a monitoring system reads. Before the server starts and after it stops SSR
// and Memo are zero and App is nil, and Runtime and Process are filled. An app without pages has a
// zero SSR. It calls the functions of AddStats, so it takes as long as the slowest of them, at
// most about a second.
func Stats() ServerStats {
	s := core.ReadStats()
	// The conversions of SSRStats and MemoRouteStats compile only while the two sides have the same
	// fields, so a field added in core and not here fails the build. MemoStats holds a map, so it is
	// copied field by field, which TestServerStatsHasTheFieldsOfCore checks.
	out := ServerStats{SSR: SSRStats(s.SSR), Memo: memoStats(s.Memo), MemoBytes: s.MemoBytes, MemoSize: s.MemoSize,
		Runtime: readRuntime(), Process: readProcess()}
	if sections := core.ReadSections(); sections != nil {
		out.App = make(map[string]any, len(sections))
		for name, r := range sections {
			if r.Err != nil {
				out.App[name] = StatsError{Error: r.Err.Error()}
			} else {
				out.App[name] = r.Value
			}
		}
	}
	return out
}

func memoStats(m core.MemoStats) MemoStats {
	out := MemoStats{Entries: m.Entries, Hits: m.Hits, Misses: m.Misses, Shared: m.Shared, Evictions: m.Evictions, SamePage: m.SamePage, Disk: MemoDiskStats(m.Disk)}
	if m.Routes != nil {
		out.Routes = make(map[string]MemoRouteStats, len(m.Routes))
		for route, r := range m.Routes {
			out.Routes[route] = MemoRouteStats(r)
		}
	}
	return out
}

// AddStats adds the section name to Stats, whose value is what read returns. Call it in OnStart,
// once per section: one per library, named after it, and names of your own for the sections of
// your app.
//
//	tifa.AddStats("sqlite", func(ctx context.Context) (any, error) { return sqlite.Stats(), nil })
//
// Tifa calls read only when the stats are read, never per request, with a context that ends after
// about a second. An error, a panic or a missed deadline shows as a StatsError in that section, and
// the other sections still come back. The value is written with encoding/json: a struct with the
// Go names of its fields, a time.Duration (named ...Time or ...Duration) in nanoseconds, a byte
// count named ...Bytes, a moment as a time.Time.
//
// What OnStart adds belongs to that start: Tifa removes it before OnStart runs and when the server
// stops. A name added again replaces the section, and a nil read removes it. A name is lowercase
// letters, digits, '-', '_' and '.', starting with a letter. AddStats panics for one of Tifa's
// sections (ssr, memo, runtime, process), another name, and once the server listens.
func AddStats(name string, read func(ctx context.Context) (any, error)) {
	core.AddStats(name, read)
}

// MarshalJSON writes one key per section, in the order ssr, memo, runtime, process and then the
// sections of App by name. memo holds MemoBytes and MemoSize beside the fields of Memo. A section
// of App that does not encode is written as a StatsError.
func (s ServerStats) MarshalJSON() ([]byte, error) {
	type memo struct {
		MemoStats
		MemoBytes, MemoSize int64
	}
	var b bytes.Buffer
	b.WriteByte('{')
	write := func(name string, v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(name)
		b.Write(key)
		b.WriteByte(':')
		b.Write(data)
		return nil
	}
	for _, sec := range []struct {
		name string
		v    any
	}{{"ssr", s.SSR}, {"memo", memo{s.Memo, s.MemoBytes, s.MemoSize}}, {"runtime", s.Runtime}, {"process", s.Process}} {
		if err := write(sec.name, sec.v); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(s.App))
	for name := range s.App {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := write(name, s.App[name]); err != nil {
			if err := write(name, StatsError{Error: err.Error()}); err != nil {
				return nil, err
			}
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// The metrics readRuntime reads, in the order of runtimeSamples.
var runtimeMetrics = []string{
	"/sched/goroutines:goroutines",
	"/sched/gomaxprocs:threads",
	"/gc/heap/live:bytes",
	"/gc/heap/goal:bytes",
	"/memory/classes/total:bytes",
	"/gc/cycles/total:gc-cycles",
	"/sched/pauses/total/gc:seconds",
	"/gc/gogc:percent",
	"/gc/gomemlimit:bytes",
	"/cpu/classes/total:cpu-seconds",
	"/cpu/classes/idle:cpu-seconds",
	"/cpu/classes/gc/total:cpu-seconds",
}

func readRuntime() RuntimeStats {
	samples := make([]metrics.Sample, len(runtimeMetrics))
	for i, name := range runtimeMetrics {
		samples[i].Name = name
	}
	metrics.Read(samples)
	u := func(i int) uint64 {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0 // a metric this Go no longer has
		}
		return samples[i].Value.Uint64()
	}
	seconds := func(i int) time.Duration {
		if samples[i].Value.Kind() != metrics.KindFloat64 {
			return 0
		}
		return time.Duration(samples[i].Value.Float64() * float64(time.Second))
	}
	r := RuntimeStats{
		Goroutines:       int(u(0)),
		GOMAXPROCS:       int(u(1)),
		LiveHeapBytes:    u(2),
		HeapGoalBytes:    u(3),
		TotalMemoryBytes: u(4),
		GCCycles:         u(5),
		GOGC:             int(int64(u(7))),
		GOMEMLIMITBytes:  int64(min(u(8), math.MaxInt64)),
		CPUTime:          seconds(9) - seconds(10),
		GCCPUTime:        seconds(11),
	}
	if samples[6].Value.Kind() == metrics.KindFloat64Histogram {
		h := samples[6].Value.Float64Histogram()
		r.GCPauses, r.GCPauseP50Time, r.GCPauseP99Time, r.GCPauseMaxTime = pauses(h)
	}
	return r
}

// pauses returns the count of h, a histogram of seconds, its median, 99th percentile and maximum,
// each the upper bound of its bucket, or the lower bound for the last bucket, which has none.
func pauses(h *metrics.Float64Histogram) (n uint64, p50, p99, maxTime time.Duration) {
	for _, c := range h.Counts {
		n += c
	}
	if n == 0 {
		return 0, 0, 0, 0
	}
	bound := func(i int) time.Duration {
		v := h.Buckets[i+1]
		if math.IsInf(v, 1) {
			v = h.Buckets[i]
		}
		return time.Duration(v * float64(time.Second))
	}
	var seen uint64
	for i, c := range h.Counts {
		if c == 0 {
			continue
		}
		seen += c
		if p50 == 0 && seen*2 >= n {
			p50 = bound(i)
		}
		if p99 == 0 && seen*100 >= n*99 {
			p99 = bound(i)
		}
		maxTime = bound(i)
	}
	return n, p50, p99, maxTime
}

// started is when the program started, near enough: when this package was initialized.
var started = time.Now()

func readProcess() ProcessStats {
	p := ProcessStats{PID: os.Getpid(), Started: started, UpTime: time.Since(started), GoVersion: runtime.Version()}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return p
	}
	p.Module, p.Version = info.Main.Path, info.Main.Version
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			p.Revision = setting.Value
		case "vcs.modified":
			p.Modified = setting.Value == "true"
		}
	}
	if info.Main.Path == "github.com/liustack/tifa" {
		p.Tifa = info.Main.Version
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/liustack/tifa" {
			p.Tifa = dep.Version
		}
	}
	return p
}
