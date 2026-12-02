package main

// tifa deploy stats, and the checks of tifa deploy status: what the program of the app says about
// itself on its debug socket (server.debug_socket), read over ssh with the stats command of the
// release that runs.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/liustack/tifa"
	"github.com/spf13/cobra"
)

// statsBody runs as the deploy user. It runs the stats command of the program of the release, in
// the folder of the service, so the program reads server.debug_socket from the .env there or from
// tifa.yaml, as the service does, and prints the JSON it answers. When there is nothing to read it
// prints one line "tifa-stats: <why>" instead: no app, no release, a service that does not run,
// the setting empty (with the path setup would write), a release older than the stats command,
// or nothing that answers on the socket of a service that runs. statsGateBody runs stats only in a release that has the
// command of Tifa. It reads the words of the errors of the program, which
// server/debugsocket.go writes and tests. Any other failure of the program is its failure.
const statsBody = `d="$HOME/$app"
rt="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
if [ ! -f "$HOME/.config/systemd/user/tifa-$app.service" ]; then echo "tifa-stats: no-app"; exit 0; fi
if [ ! -x "$d/current/$app" ]; then echo "tifa-stats: no-release"; exit 0; fi
# As status does: a service that does not run has nothing to read, whatever .env says.
state=$(XDG_RUNTIME_DIR="$rt" systemctl --user show "tifa-$app.service" -p ActiveState 2>/dev/null | sed -n 's/^ActiveState=//p')
if [ "$state" != active ]; then echo "tifa-stats: stopped"; exit 0; fi
cd "$d/shared" || exit 1
` + statsGateBody + `exec 3>&1
said=$("$d/current/$app" stats 2>&1 >&3)
code=$?
exec 3>&-
if [ "$code" = 0 ]; then exit 0; fi
case "$said" in
*'unknown command "stats"'*) echo "tifa-stats: old-release" ;;
*'server.debug_socket is empty'*) echo "tifa-stats: off $rt/tifa-$app/debug.sock" ;;
*'nothing answers on '*) echo "tifa-stats: no-socket" ;;
*) printf '%s\n' "$said" >&2; exit "$code" ;;
esac
`

// statsGateBody stops statsBody with old-release unless the release has the stats command of
// Tifa, from v0.10.3 on. Before that an app could name a command of its own stats, which may change
// data. It asks the program with version, a command of Tifa since before v0.0.1 that no command of
// the app could ever take, for the line "tifa <version>". A Tifa replaced by a folder ("v... =>
// path") is taken as new, any version it cannot read as old. A pseudo-version of v0.10.3 comes
// before it.
const statsGateBody = `tifa_version=$("$d/current/$app" version 2>/dev/null | sed -n 's/^tifa //p' | head -n 1)
stats_known=
case "$tifa_version" in
*" => "*) stats_known=1 ;;
v[0-9]*.[0-9]*.[0-9]*)
	core=${tifa_version#v}
	core=${core%%[-+]*}
	major=${core%%.*}
	rest=${core#*.}
	minor=${rest%%.*}
	patch=${rest#*.}
	pre=
	case "${tifa_version#v}" in "$core"-*) pre=1 ;; esac
	case "$major$minor$patch" in *[!0-9]*) ;; *)
		if [ "$major" -gt 0 ] || [ "$minor" -gt 10 ] || { [ "$minor" -eq 10 ] && { [ "$patch" -gt 3 ] || { [ "$patch" -eq 3 ] && [ -z "$pre" ]; }; }; }; then
			stats_known=1
		fi ;;
	esac ;;
esac
if [ -z "$stats_known" ]; then echo "tifa-stats: old-release"; exit 0; fi
`

func statsScript(app string) string { return script(statsBody, "app", app) }

// liveStats is what the program answers, the JSON of tifa.Stats.
type liveStats struct {
	SSR     tifa.SSRStats
	Memo    liveMemo
	Runtime tifa.RuntimeStats
	Process tifa.ProcessStats
	// App holds the sections the app added with tifa.AddStats, as the program wrote them.
	App map[string]json.RawMessage
}

// liveMemo is the memo section: the fields of tifa.MemoStats, the bytes it holds and may hold.
type liveMemo struct {
	tifa.MemoStats
	MemoBytes, MemoSize int64
}

func parseLiveStats(data []byte) (liveStats, error) {
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		return liveStats{}, fmt.Errorf("the program answered no JSON: %w", err)
	}
	var s liveStats
	for name, dst := range map[string]any{"ssr": &s.SSR, "memo": &s.Memo, "runtime": &s.Runtime, "process": &s.Process} {
		raw, ok := sections[name]
		if !ok {
			return liveStats{}, fmt.Errorf("the program answered no %s section", name)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return liveStats{}, fmt.Errorf("the %s section: %w", name, err)
		}
		delete(sections, name)
	}
	if len(sections) > 0 {
		s.App = sections
	}
	return s, nil
}

// liveRead is what one server said: the stats, or why there are none.
type liveRead struct {
	raw     json.RawMessage
	stats   liveStats
	notRead string // why the stats were not read, empty when they were
	err     error  // a failure: ssh, or a program that answered wrong
}

// notReadText says why statsBody read nothing, and what to do about it, for the app.
func notReadText(app, why string) string {
	why, arg, _ := strings.Cut(why, " ")
	switch why {
	case "no-app":
		return "the app has no service on this server: run go tool tifa deploy"
	case "no-release":
		return "the app has no release yet: run go tool tifa deploy"
	case "off":
		return fmt.Sprintf("server.debug_socket is empty for %s, so its program opens no debug socket. An app set up by an older Tifa gets it from go tool tifa deploy setup, run once. Else turn it on: go tool tifa deploy env set SERVER_DEBUG_SOCKET, with the value %s", app, arg)
	case "old-release":
		return "the release that runs was built with a Tifa older than v0.10.3, which has no debug socket: deploy again"
	case "no-socket":
		return "the program runs but nothing answers on its debug socket: it started before .env set server.debug_socket, or it was built with a Tifa older than v0.10.3. Deploy again"
	case "stopped":
		return "the service does not run"
	}
	return strings.TrimSpace(why + " " + arg)
}

// readLive asks the server of t for the stats of the program of its app.
func readLive(ctx context.Context, t deployTarget) liveRead {
	var out, errOut bytes.Buffer
	if err := t.ssh(ctx, deployUser, statsScript(t.app), nil, &out, &errOut); err != nil {
		if said := lastLine(errOut.String()); said != "" {
			err = fmt.Errorf("%w: %s", err, said)
		}
		return liveRead{err: err}
	}
	if why, ok := strings.CutPrefix(strings.TrimSpace(out.String()), "tifa-stats: "); ok {
		return liveRead{notRead: notReadText(t.app, why)}
	}
	s, err := parseLiveStats(out.Bytes())
	if err != nil {
		return liveRead{err: err}
	}
	return liveRead{raw: json.RawMessage(bytes.TrimSpace(out.Bytes())), stats: s}
}

// lastLine is the last line of s that is not empty.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// finding is something the numbers say should change, and what to change.
type finding struct {
	Kind  string `json:"kind"`
	Route string `json:"route,omitempty"`
	Says  string `json:"says"`
	Do    string `json:"do"`
}

// The thresholds of the checks. Each counts from the start of the program.
const (
	samePageMinMisses  = 20  // a route needs this many misses before its SamePage says anything
	memoFullShare      = 0.9 // the memo holds at least this share of ssr.memo_size
	memoFullEvictions  = 100 // and dropped at least this many pages
	memoFullOfMisses   = 0.1 // which are at least this share of its misses
	rejectedMin        = 10  // requests turned away with 503 at least this many times
	rejectedPerMille   = 1   // and at least this many in a thousand of those that needed a render
	replacedMin        = 3   // VMs replaced at least this many times
	replacedEvery      = 30 * time.Minute
	failedMin          = 5    // renders failed at least this many times
	failedShare        = 0.01 // and at least this share of the renders
	memoryLimitShare   = 0.9  // Go holds at least this share of GOMEMLIMIT
	routesShownInStats = 10
)

// checksOf turns the stats of one program into findings: only what the numbers show, nothing when
// all is well.
func checksOf(s liveStats) []finding {
	var out []finding
	since := "since the start " + ago(s.Process.UpTime) + " ago"
	for _, route := range slices.Sorted(maps.Keys(s.Memo.Routes)) {
		r := s.Memo.Routes[route]
		if route == "" || r.Misses < samePageMinMisses || r.SamePage*2 < r.Misses || r.Hits >= r.Misses {
			continue
		}
		out = append(out, finding{Kind: "memo-data-changes", Route: route,
			Says: fmt.Sprintf("%s: %d of its %d renders showed the same page as the last one of their URL, from other data, and %d requests hit the memo. The data of its Load or Layout changes on every request, such as a time, a random value, a slice built from a map or rows without ORDER BY, so the memo renders it again.", route, r.SamePage, r.Misses, r.Hits),
			Do:   "Find the value: request the page twice under go tool tifa dev, or test it with tifatest.StartPages, which name the fields that differ. Then round or drop it, sort, or add ORDER BY. See docs/reference/memo.md, section Data that changes on every request."})
	}
	m := s.Memo
	if m.MemoSize > 0 && float64(m.MemoBytes) >= memoFullShare*float64(m.MemoSize) && m.Evictions >= memoFullEvictions && float64(m.Evictions) >= memoFullOfMisses*float64(m.Misses) {
		out = append(out, finding{Kind: "memo-full",
			Says: fmt.Sprintf("The render memo is full, %s of %s, and dropped %d pages to make room %s, against %d renders.", mib(m.MemoBytes), mib(m.MemoSize), m.Evictions, since, m.Misses),
			Do:   "Raise ssr.memo_size, if the server has the memory for it."})
	}
	p := s.SSR
	// Rejected and Renders count what was asked of the VMs: a render that got a VM or was turned
	// away before it got one. Memo hits never ask, and with ssr.memo_size 0 the memo counts nothing,
	// so the share is of the renders asked, Renders plus Rejected, compared in whole numbers so that
	// one in a thousand exactly speaks.
	if asked := p.Renders + p.Rejected; p.Rejected >= rejectedMin && p.Rejected*1000 >= rejectedPerMille*asked {
		out = append(out, finding{Kind: "turned-away",
			Says: fmt.Sprintf("%d requests were turned away with 503 %s, of %d that needed a render: the render queue was full, or the wait for a VM passed ssr.wait_timeout.", p.Rejected, since, asked),
			Do:   "The server renders less than it is asked to. Give it more CPUs and raise ssr.vms, or render less, with the memo checks above. For short bursts, a larger ssr.queue_limit or ssr.wait_timeout lets requests wait instead. See docs/reference/performance.md, section Sizing a machine."})
	}
	if p.Replaced >= replacedMin && s.Process.UpTime < time.Duration(p.Replaced)*replacedEvery {
		every := s.Process.UpTime / time.Duration(p.Replaced)
		out = append(out, finding{Kind: "vms-replaced",
			Says: fmt.Sprintf("%d VMs were replaced for their memory %s, one every %s: after a collection each held more than half of ssr.vm_memory.", p.Replaced, since, ago(every)),
			Do:   "Raise ssr.vm_memory, or find what the pages keep from one render to the next. See docs/reference/performance.md, section Memory."})
	}
	if p.Failed >= failedMin && float64(p.Failed) >= failedShare*float64(p.Renders) {
		out = append(out, finding{Kind: "renders-failed",
			Says: fmt.Sprintf("%d of %d renders failed %s: an exception, ssr.timeout or ssr.vm_memory.", p.Failed, p.Renders, since),
			Do:   "go tool tifa deploy logs shows each failure."})
	}
	r := s.Runtime
	if r.GOMEMLIMITBytes > 0 && r.GOMEMLIMITBytes < math.MaxInt64 && float64(r.TotalMemoryBytes) >= memoryLimitShare*float64(r.GOMEMLIMITBytes) {
		gc := ""
		if r.CPUTime > 0 {
			gc = fmt.Sprintf(" The collector took %.0f%% of the CPU time.", 100*r.GCCPUTime.Seconds()/r.CPUTime.Seconds())
		}
		out = append(out, finding{Kind: "go-memory-limit",
			Says: fmt.Sprintf("Go holds %s of its limit of %s (GOMEMLIMIT). Near the limit the collector runs more often and takes CPU from the renders.%s", mb(int64(r.TotalMemoryBytes)), mb(r.GOMEMLIMITBytes), gc),
			Do:   "Give the server more memory, or lower ssr.vms, ssr.vm_memory or ssr.memo_size."})
	}
	return out
}

// checksReport is the checks of status for one server, in its JSON.
type checksReport struct {
	Read   bool      `json:"read"`
	Reason string    `json:"reason,omitempty"`
	Found  []finding `json:"found"`
}

func checksReportOf(l liveRead) checksReport {
	switch {
	case l.err != nil:
		return checksReport{Reason: l.err.Error(), Found: []finding{}}
	case l.notRead != "":
		return checksReport{Reason: l.notRead, Found: []finding{}}
	}
	found := checksOf(l.stats)
	if found == nil {
		found = []finding{}
	}
	return checksReport{Read: true, Found: found}
}

// checksText is the checks part of the text of status.
func checksText(c checksReport) string {
	var b strings.Builder
	switch {
	case !c.Read:
		fmt.Fprintf(&b, "  checks   not read: %s\n", c.Reason)
	case len(c.Found) == 0:
		b.WriteString("  checks   nothing to change (render memo, render queue, VMs, Go memory)\n")
	default:
		fmt.Fprintf(&b, "  checks   %d to look at\n", len(c.Found))
		for _, f := range c.Found {
			fmt.Fprintf(&b, "           - %s\n             %s\n", f.Says, f.Do)
		}
	}
	return b.String()
}

// mib writes bytes in MiB, as ssr.memo_size is written, and in KiB below 1 MiB, where MiB would
// read 0.0.
func mib(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// mb writes bytes in MB, as status writes the memory of the program.
func mb(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

// deployStats prints the stats of the program of the app on each server of ts, and with several
// the sum of their VM pools and render memos. A server that could not be read is an error after
// the others printed.
func deployStats(ctx context.Context, ts []deployTarget, asJSON bool, stdout io.Writer) error {
	reads := make([]liveRead, len(ts))
	for i, t := range ts {
		reads[i] = readLive(ctx, t)
	}
	var errs []error
	var read []liveStats
	for i, l := range reads {
		switch {
		case l.err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", ts[i].host, l.err))
		case l.notRead != "":
			errs = append(errs, fmt.Errorf("%s: %s", ts[i].host, l.notRead))
		default:
			read = append(read, l.stats)
		}
	}
	total := sumStats(read)
	if asJSON {
		if err := writeStatsJSON(ts, reads, total, stdout); err != nil {
			return err
		}
		return errors.Join(errs...)
	}
	for i, l := range reads {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprint(stdout, serverStatsText(ts[i], l, len(ts) == 1))
	}
	if len(ts) > 1 && len(read) > 0 {
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "%s on %d of %d servers, summed\n", ts[0].app, len(read), len(ts))
		fmt.Fprint(stdout, poolText(total))
	}
	return errors.Join(errs...)
}

// statsTotal is the VM pools and render memos of several programs added up.
type statsTotal struct {
	SSR  tifa.SSRStats
	Memo liveMemo
}

func sumStats(all []liveStats) statsTotal {
	var t statsTotal
	for _, s := range all {
		a, b := &t.SSR, s.SSR
		a.VMs += b.VMs
		a.Busy += b.Busy
		a.Queued += b.Queued
		a.Renders += b.Renders
		a.Failed += b.Failed
		a.RenderTime += b.RenderTime
		a.Rejected += b.Rejected
		a.Replaced += b.Replaced
		a.Memory += b.Memory
		m, n := &t.Memo, s.Memo
		m.Entries += n.Entries
		m.Hits += n.Hits
		m.Misses += n.Misses
		m.Shared += n.Shared
		m.Evictions += n.Evictions
		m.SamePage += n.SamePage
		d, e := &m.Disk, n.Disk
		d.Ready = d.Ready || e.Ready
		d.Entries += e.Entries
		d.Bytes += e.Bytes
		d.Hits += e.Hits
		d.Writes += e.Writes
		d.Dropped += e.Dropped
		d.Errors += e.Errors
		m.MemoBytes += n.MemoBytes
		m.MemoSize += n.MemoSize
		for route, r := range n.Routes {
			if m.Routes == nil {
				m.Routes = map[string]tifa.MemoRouteStats{}
			}
			got := m.Routes[route]
			got.Hits += r.Hits
			got.Misses += r.Misses
			got.Shared += r.Shared
			got.SamePage += r.SamePage
			m.Routes[route] = got
		}
	}
	return t
}

// serverStatsText is the stats of one server: the program, the VM pool and the memo, with its
// routes when it is the only server, the Go runtime and the sections of the app.
func serverStatsText(t deployTarget, l liveRead, only bool) string {
	var b strings.Builder
	switch {
	case l.err != nil:
		fmt.Fprintf(&b, "%s on %s: not read: %v\n", t.app, t.host, l.err)
		return b.String()
	case l.notRead != "":
		fmt.Fprintf(&b, "%s on %s: not read: %s\n", t.app, t.host, l.notRead)
		return b.String()
	}
	s := l.stats
	p := s.Process
	build := p.Version
	if p.Revision != "" {
		build = "commit " + p.Revision[:min(len(p.Revision), 12)]
		if p.Modified {
			build += "-dirty"
		}
	}
	fmt.Fprintf(&b, "%s on %s, up %s, %s, Tifa %s, %s\n", t.app, t.host, ago(p.UpTime), build, p.Tifa, p.GoVersion)
	total := statsTotal{SSR: s.SSR, Memo: s.Memo}
	if !only {
		total.Memo.Routes = nil
	}
	b.WriteString(poolText(total))
	r := s.Runtime
	limit := "no GOMEMLIMIT"
	if r.GOMEMLIMITBytes > 0 && r.GOMEMLIMITBytes < math.MaxInt64 {
		limit = "GOMEMLIMIT " + mb(r.GOMEMLIMITBytes)
	}
	gcShare := 0.0
	if r.CPUTime > 0 {
		gcShare = 100 * r.GCCPUTime.Seconds() / r.CPUTime.Seconds()
	}
	line := func(label, text string) { fmt.Fprintf(&b, "  %-8s %s\n", label, text) }
	line("go", fmt.Sprintf("%d goroutines, GOMAXPROCS %d, heap %s live and %s goal, %s mapped of %s", r.Goroutines, r.GOMAXPROCS, mb(int64(r.LiveHeapBytes)), mb(int64(r.HeapGoalBytes)), mb(int64(r.TotalMemoryBytes)), limit))
	line("gc", fmt.Sprintf("%d cycles, pauses p50 %s, p99 %s, max %s, %.0f%% of %s CPU time", r.GCCycles, r.GCPauseP50Time, r.GCPauseP99Time, r.GCPauseMaxTime, gcShare, r.CPUTime.Round(time.Millisecond)))
	for _, name := range slices.Sorted(maps.Keys(s.App)) {
		line(name, sectionText(s.App[name]))
	}
	return b.String()
}

// poolText writes the VM pool and the render memo, and the routes of the memo when it has them.
func poolText(t statsTotal) string {
	var b strings.Builder
	line := func(label, text string) { fmt.Fprintf(&b, "  %-8s %s\n", label, text) }
	p, m := t.SSR, t.Memo
	mean := "no renders"
	if p.Renders > 0 {
		mean = fmt.Sprintf("%s each on average", (p.RenderTime / time.Duration(p.Renders)).Round(10*time.Microsecond))
	}
	line("renders", fmt.Sprintf("%d, %s, %d failed, %d turned away with 503", p.Renders, mean, p.Failed, p.Rejected))
	line("vms", fmt.Sprintf("%d loaded, %d busy, %d renders waiting, %d replaced for memory, %s held", p.VMs, p.Busy, p.Queued, p.Replaced, mb(p.Memory)))
	asked := m.Hits + m.Misses + m.Shared
	if m.MemoSize == 0 {
		line("memo", "off (ssr.memo_size is 0)")
	} else {
		line("memo", fmt.Sprintf("%s of requests hit (%d of %d), %d pages in %s of %s, %d dropped to make room", percent(m.Hits, asked), m.Hits, asked, m.Entries, mib(m.MemoBytes), mib(m.MemoSize), m.Evictions))
	}
	// The disk tier shows while it holds its folder, or after an error turned it off. Without
	// ssr.memo_disk all its numbers are zero.
	if d := m.Disk; d.Ready || d.Errors > 0 {
		state := "ready"
		if !d.Ready {
			state = "off after an error"
		}
		line("disk", fmt.Sprintf("%s, %d pages in %s, %d hits, %d written, %d dropped, %d errors", state, d.Entries, mib(d.Bytes), d.Hits, d.Writes, d.Dropped, d.Errors))
	}
	if len(m.Routes) == 0 {
		return b.String()
	}
	routes := slices.Collect(maps.Keys(m.Routes))
	requests := func(route string) uint64 { r := m.Routes[route]; return r.Hits + r.Misses + r.Shared }
	// The routes asked for most first, then by name.
	slices.SortFunc(routes, func(a, c string) int { return cmp.Or(cmp.Compare(requests(c), requests(a)), strings.Compare(a, c)) })
	fmt.Fprintf(&b, "  %-8s %8s %8s %8s %9s  %s\n", "routes", "hits", "misses", "shared", "same page", "route")
	for _, route := range routes[:min(len(routes), routesShownInStats)] {
		r := m.Routes[route]
		name := route
		if name == "" {
			name = `"" (no route)`
		}
		fmt.Fprintf(&b, "  %-8s %8d %8d %8d %9d  %s\n", "", r.Hits, r.Misses, r.Shared, r.SamePage, name)
	}
	if more := len(routes) - routesShownInStats; more > 0 {
		fmt.Fprintf(&b, "  %-8s and %d more routes, which --json has\n", "", more)
	}
	return b.String()
}

func percent(n, of uint64) string {
	if of == 0 {
		return "0%"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(n)/float64(of))
}

// sectionText writes a section of the app on one line: the fields of an object by name, a time
// of a field named ...Time or ...Duration as a duration, a count of a field named ...Bytes in MB,
// anything else as JSON.
func sectionText(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return string(raw)
	}
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		v := string(fields[name])
		var n float64
		if err := json.Unmarshal(fields[name], &n); err == nil {
			switch {
			case strings.HasSuffix(name, "Time") || strings.HasSuffix(name, "Duration"):
				v = time.Duration(n).Round(time.Microsecond).String()
			case strings.HasSuffix(name, "Bytes"):
				v = mb(int64(n))
			}
		}
		parts = append(parts, name+" "+v)
	}
	return strings.Join(parts, ", ")
}

// statsJSON is what --json prints: the program of each server as it answered, and the sum of the
// VM pools and render memos of those that answered.
type statsJSON struct {
	App     string            `json:"app"`
	Servers []serverStatsJSON `json:"servers"`
	Total   *statsTotalJSON   `json:"total"`
}

type serverStatsJSON struct {
	Server serverRef       `json:"server"`
	Stats  json.RawMessage `json:"stats,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// statsTotalJSON has the keys of the program's own JSON for the two sections it sums.
type statsTotalJSON struct {
	Servers int           `json:"servers"`
	SSR     tifa.SSRStats `json:"ssr"`
	Memo    liveMemo      `json:"memo"`
}

func writeStatsJSON(ts []deployTarget, reads []liveRead, total statsTotal, w io.Writer) error {
	out := statsJSON{App: ts[0].app, Servers: []serverStatsJSON{}}
	n := 0
	for i, l := range reads {
		s := serverStatsJSON{Server: serverRefOf(ts[i])}
		switch {
		case l.err != nil:
			s.Error = l.err.Error()
		case l.notRead != "":
			s.Error = l.notRead
		default:
			s.Stats = l.raw
			n++
		}
		out.Servers = append(out.Servers, s)
	}
	if n > 0 {
		out.Total = &statsTotalJSON{Servers: n, SSR: total.SSR, Memo: total.Memo}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func newDeployStatsCmd(dir *string, host *[]string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Print what the program of the app says about itself on each server",
		Long: `stats asks the program of the app on each server, over ssh as the user tifa, for its stats:
the renders and the VMs, the render memo with its routes, the Go runtime and the sections the
app added with tifa.AddStats. With several servers it adds up the renders, the VMs and the memo.
--json prints one object, with the stats of each server as the program wrote them.

It runs the stats command of the program in the folder of the service, so the program reads
server.debug_socket from the .env there, where tifa deploy setup turns it on. A server whose
program cannot be read is an error, after the others printed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ts, err := loadDeployTargets(*dir, *host, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			return deployStats(cmd.Context(), ts, asJSON, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object")
	return cmd
}
