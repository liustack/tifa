package server

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
	"github.com/liustack/tifa/internal/ssr"
)

// This file finds pages whose data changes while what they show does not: a time, a random value,
// a slice in the order of a Go map or the rows of a query without ORDER BY in the data of a Load.
// The render memo keys a page by its data, so such a page renders on every request. tifa dev
// compares a render with the last one of the same URL (dataCheck), and tifatest.StartPages runs
// the Loads of each request twice (loadAgain, checkAgain). Both only say what differs: a field of
// the data the page does not show may still be one it needs, such as one it shows only sometimes.

// TestLog is what StartTest reports what it finds in the pages to: testing.TB in tifatest. Errorf
// fails the test, Logf only notes something.
type TestLog interface {
	Errorf(format string, args ...any)
	Logf(format string, args ...any)
}

// pageTests is what a server of StartTest checks in its pages and reports to log, each finding once:
// warned holds the routes and the reads already reported.
type pageTests struct {
	log    TestLog
	mu     sync.Mutex
	warned map[string]bool
}

// once reports whether key is new, and remembers it.
func (p *pageTests) once(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.warned[key] {
		return false
	}
	p.warned[key] = true
	return true
}

// Bounds of what dataCheck remembers: the last render of at most lastURLs URLs, whose data comes
// to at most lastBytes. The oldest go first. tifa dev only.
const (
	lastURLs  = 1024
	lastBytes = 16 << 20
)

// dataCheck remembers, under tifa dev, the data and what the page showed of the last render of
// each URL, for seen.
type dataCheck struct {
	mu     sync.Mutex
	last   map[string]*lastRender
	order  []string // the URLs of last, oldest first
	bytes  int
	warned map[string]bool // the routes warned about
}

// lastRender is the last render of a URL: the input of the render and the hash of what it showed.
type lastRender struct {
	in    ssr.Input
	shown uint64
}

func (r *lastRender) size() int {
	n := len(r.in.Data) + len(r.in.Session)
	for _, t := range r.in.Texts {
		n += len(t)
	}
	return n
}

// seen compares the render of in, which gave html, with the last render of the same URL, and
// returns the warning when the data of the Loads differs, the session does not, and the page shows
// the same: once for each route. It then remembers this render as the last one.
func (d *dataCheck) seen(pattern string, in ssr.Input, html string) string {
	now := &lastRender{in: ssr.Input{URL: in.URL, Data: in.Data, Texts: in.Texts, Session: in.Session, SessionKey: in.SessionKey}, shown: shownHash(html)}
	d.mu.Lock()
	was := d.last[in.URL]
	d.rememberLocked(now)
	if was == nil || d.warned[pattern] || was.shown != now.shown || !bytes.Equal(was.in.Session, in.Session) || was.in.SessionKey != in.SessionKey ||
		slices.Equal(was.in.Texts, in.Texts) {
		d.mu.Unlock()
		return ""
	}
	diffs := dataDiffs(was.in, in)
	if len(diffs) == 0 {
		d.mu.Unlock()
		return ""
	}
	d.warned[pattern] = true
	d.mu.Unlock()
	return "Two requests for " + in.URL + " (the route " + pattern + ") gave other data, and the page came out the same: " +
		"its HTML did not change, apart from the data it carries to the browser. What differs from the last request:\n" +
		strings.Join(diffs, "\n") + "\n" + sameDataAdvice + " tifa dev says this once for each route."
}

func (d *dataCheck) rememberLocked(r *lastRender) {
	if d.last == nil {
		d.last, d.warned = map[string]*lastRender{}, map[string]bool{}
	}
	if old, ok := d.last[r.in.URL]; ok {
		d.bytes -= old.size()
		d.order = slices.DeleteFunc(d.order, func(u string) bool { return u == r.in.URL })
	}
	d.last[r.in.URL] = r
	d.order = append(d.order, r.in.URL)
	d.bytes += r.size()
	for len(d.order) > 0 && (len(d.order) > lastURLs || d.bytes > lastBytes) {
		d.bytes -= d.last[d.order[0]].size()
		delete(d.last, d.order[0])
		d.order = d.order[1:]
	}
}

// sameDataAdvice says why data that changes while the page does not costs renders and what to do,
// for the warning of tifa dev and the failure of tifatest.StartPages.
const sameDataAdvice = "The render memo reuses a page only for the same data, so data that differs on every request, " +
	"such as the time, a random value, a slice in the order of a Go map or the rows of a query without ORDER BY, " +
	"makes it render this page again for every request. " +
	"If these values differ on every request, return one that changes only when the page should: " +
	"round a time to the minute, the hour or the day, or leave it out, sort a slice built by ranging over a map, and give the query an ORDER BY. " +
	"A page that needs a new value for each request can write const Memo = false in its route.go."

// loadAgain runs the Loads of chain a second time for the request of c, as tifatest.StartPages
// does for a page the memo keeps, and returns their results. Their headers, cookies and versions in
// other languages are dropped: the request goes on with those of the first run. A Load that fails
// the second time is reported, and loadAgain returns nil.
func (s *server) loadAgain(c *tifa.Ctx, chain []load) map[string]routeResult {
	var values []any
	var errs []error
	core.LoadAgain(cc(c), func() { values, errs = runLoads(c, chain) })
	items := make(map[string]routeResult, len(chain))
	for i, l := range chain {
		if errs[i] != nil {
			if s.tests.once("load " + l.id) {
				s.tests.log.Errorf("tifa: %s ran a second time for the same request of %s, as tifatest.StartPages runs the Loads of a page, and failed: %v. "+
					"A Load and a Layout function may run more than once for a visit, so they must only read.", loadLabel(l.id), c.Request().URL.Path, errs[i])
			}
			return nil
		}
		items[l.id] = routeResult{Status: 200, Data: values[i], html: l.html}
	}
	return items
}

// checkAgain renders in and the input of again, the results of the second run of the Loads, when
// their data differs, and fails the test when the two pages show the same (see dataCheck.seen).
func (s *server) checkAgain(c *tifa.Ctx, f *front, in ssr.Input, again map[string]routeResult, key string) {
	data, texts, pageTexts, err := renderInput(again)
	if err != nil || slices.Equal(texts, in.Texts) {
		return
	}
	in2 := in
	in2.Data, in2.Texts, in2.PageTexts = data, texts, pageTexts
	in2.Preload = f.preloadOf(key, again)
	first, err := f.render(c.Context(), in)
	if err != nil {
		return
	}
	second, err := f.render(c.Context(), in2)
	if err != nil || shownPart(first.HTML) != shownPart(second.HTML) {
		return
	}
	diffs := dataDiffs(in, in2)
	if len(diffs) == 0 || !s.tests.once("data "+c.Pattern()) {
		return
	}
	s.tests.log.Errorf("%s", "tifa: tifatest.StartPages ran the Loads of "+in.URL+" (the route "+c.Pattern()+") twice for one request, "+
		"and they gave other data, while the page came out the same: its HTML did not change, apart from the data it carries to the browser. What differs:\n"+
		strings.Join(diffs, "\n")+"\n"+sameDataAdvice)
}

// maxDiffs is how many differences the message lists.
const maxDiffs = 8

// dataDiffs lists where the data of the Loads in b differs from that in a, a line for each place,
// such as "  the Load of /products/product+: product.at: "2026-12-01T08:00:00.1Z" then "2026-12-01T08:00:00.2Z"",
// at most maxDiffs and a line that counts the rest. A slice that holds the same elements in another
// order is one line.
func dataDiffs(a, b ssr.Input) []string {
	ta, tb := inputTexts(a), inputTexts(b)
	var lines []string
	for _, id := range slices.Sorted(maps.Keys(ta)) {
		textB, ok := tb[id]
		if !ok || textB == ta[id] {
			continue
		}
		var va, vb any
		if json.Unmarshal([]byte(ta[id]), &va) != nil || json.Unmarshal([]byte(textB), &vb) != nil {
			continue
		}
		for _, d := range diffValues("", va, vb, nil) {
			lines = append(lines, "  "+loadLabel(id)+d)
		}
	}
	if len(lines) > maxDiffs {
		lines = append(lines[:maxDiffs], fmt.Sprintf("  and %d more", len(lines)-maxDiffs))
	}
	return lines
}

// inputTexts returns the data text of each successful Load of in by route ID.
func inputTexts(in ssr.Input) map[string]string {
	var results map[string]renderResult
	if json.Unmarshal(in.Data, &results) != nil {
		return nil
	}
	out := map[string]string{}
	for id, r := range results {
		if r.Text != nil && *r.Text < len(in.Texts) {
			out[id] = in.Texts[*r.Text]
		}
	}
	return out
}

// diffValues adds to out a line for each place where b differs from a, under path: ", path: a then
// b", or ": a then b" for the whole value.
func diffValues(path string, a, b any, out []string) []string {
	if reflect.DeepEqual(a, b) {
		return out
	}
	switch x := a.(type) {
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			keys := slices.Sorted(maps.Keys(x))
			for k := range y {
				if _, ok := x[k]; !ok {
					keys = append(keys, k)
				}
			}
			for _, k := range keys {
				va, inA := x[k]
				vb, inB := y[k]
				switch {
				case !inA:
					out = append(out, place(path+field(k))+": none then "+short(vb))
				case !inB:
					out = append(out, place(path+field(k))+": "+short(va)+" then none")
				default:
					out = diffValues(path+field(k), va, vb, out)
				}
			}
			return out
		}
	case []any:
		if y, ok := b.([]any); ok {
			if len(x) == len(y) && sameElements(x, y) {
				return append(out, place(path)+": the same "+strconv.Itoa(len(x))+" elements in another order")
			}
			for i := range min(len(x), len(y)) {
				out = diffValues(path+"["+strconv.Itoa(i)+"]", x[i], y[i], out)
			}
			if len(x) != len(y) {
				out = append(out, place(path)+": "+strconv.Itoa(len(x))+" elements then "+strconv.Itoa(len(y)))
			}
			return out
		}
	}
	return append(out, place(path)+": "+short(a)+" then "+short(b))
}

func place(path string) string {
	if path == "" {
		return ""
	}
	return ", " + strings.TrimPrefix(path, ".")
}

// field is the path to the key k of an object: .k for a name, ["k"] for other keys.
func field(k string) string {
	for i, r := range k {
		if !(r == '_' || r == '$' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || i > 0 && '0' <= r && r <= '9') {
			return "[" + strconv.Quote(k) + "]"
		}
	}
	if k == "" {
		return `[""]`
	}
	return "." + k
}

// sameElements reports whether a and b hold the same elements, each as often.
func sameElements(a, b []any) bool {
	texts := func(list []any) []string {
		out := make([]string, len(list))
		for i, v := range list {
			text, _ := json.Marshal(v, json.Deterministic(true))
			out[i] = string(text)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(texts(a), texts(b))
}

// short is v as JSON, cut to about 60 characters.
func short(v any) string {
	text, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return "?"
	}
	const most = 60
	s := string(text)
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most-1]) + "…"
}
