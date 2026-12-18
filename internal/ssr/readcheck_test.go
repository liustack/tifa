package ssr

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
)

// readBundle reads the time and random numbers from a package, from the page and from the runtime
// of tifa, as the source map says, and once as it loads.
const readBundle = `function lib() { return Date.now() }
function page() { return '<p>' + new Date().getFullYear() + ' ' + Math.random() + ' ' + lib() + ' ' + new Date(0).getTime() + ' ' + __tifa_random_bytes__(4) + ' ' + (new Date(0) instanceof Date && new Date(0).constructor === Date) + '</p>' }
globalThis.startRender = () => { Date.now(); Math.random(); globalThis.renderResult = page() }
globalThis.loadedAt = Date.now()
`

func readMap() []byte {
	return sourceMapOf(
		mapping{0, 0, "node_modules/lib/index.js", 0, 0},
		mapping{1, 0, "app/page.tsx", 0, 0},
		mapping{2, 0, ".tifa/runtime/server.tsx", 0, 0},
		mapping{3, 0, "app/init.ts", 0, 0},
	)
}

// Under tifa dev a render says where the code of the app read the time or a random number. A read
// inside a package is named by the call of the app that led to it, and the reads of the runtime and
// those of the bundle as it loaded are left out. The page renders as without the check.
func TestDevRendersNameWhereTheAppReadTheTime(t *testing.T) {
	defer captureLogs(func(string) {})()
	p, err := NewPool(readBundle, readMap(), testConfig(1), true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// A render nobody asks about forgets its reads.
	if _, err := p.Render(context.Background(), Input{URL: "/"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ctx, reads := WithReads(context.Background())
		html, err := p.Render(ctx, Input{URL: "/"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(html, "<p>20") || !strings.HasSuffix(html, "== true</p>") || !strings.Contains(html, " 0 ") {
			t.Errorf("html %s", html)
		}
		got := reads.Places()
		want := []string{
			"new Date() at app/page.tsx:1:1",
			"Date.prototype.getFullYear() at app/page.tsx:1:1",
			"Math.random() at app/page.tsx:1:1",
			"Date.now() at app/page.tsx:1:1",
			"crypto.getRandomValues() or crypto.randomUUID() at app/page.tsx:1:1",
		}
		if !slices.Equal(got, want) {
			t.Errorf("places %q, want %q", got, want)
		}
	}
}

// A built app neither wraps nor writes down anything.
func TestBuiltRendersNameNoReads(t *testing.T) {
	p, err := NewPool(readBundle, readMap(), testConfig(1), false)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, reads := WithReads(context.Background())
	if _, err := p.Render(ctx, Input{URL: "/"}); err != nil {
		t.Fatal(err)
	}
	if got := reads.Places(); len(got) != 0 {
		t.Errorf("places %q", got)
	}
}

// A subclass of Date keeps its prototype under the check of tifa dev, also when a page puts it in
// place of Date.
func TestDevKeepsSubclassesOfDate(t *testing.T) {
	const bundle = `globalThis.startRender = () => {
  class CustomDate extends Date { hi() { return 'hi' } }
  const saved = globalThis.Date
  globalThis.Date = CustomDate
  const d = new Date(0)
  globalThis.Date = saved
  const e = new CustomDate(0)
  globalThis.renderResult = '<p>' + (d instanceof CustomDate) + ' ' + (d instanceof Date) + ' ' + d.hi() + ' ' + (e instanceof CustomDate) + ' ' + e.getTime() + '</p>'
}`
	for _, dev := range []bool{false, true} {
		p, err := NewPool(bundle, nil, testConfig(1), dev)
		if err != nil {
			t.Fatal(err)
		}
		html, err := p.Render(context.Background(), Input{URL: "/"})
		p.Close()
		if err != nil || html != "<p>true true hi true 0</p>" {
			t.Errorf("dev %t: %q %v", dev, html, err)
		}
	}
}

// warnBundle reads on its own lines, each mapped to a file: the clock, a random number, the local
// hours of a date, performance.now and a read inside a package called from the app (which is the
// package's, not the app's), a random number the host script asks for on the app's behalf, and a date the app reads in UTC or builds from a number (which does
// not depend on the zone or the moment). performance comes with the bundle, as with the host script.
const warnBundle = `globalThis.performance = { now() { return Date.now() } }; globalThis.hostRandom = () => __tifa_random_bytes__(4)
function lib() { return Date.now() }
function clock() { return Date.now() }
function rand() { return Math.random() }
function hours() { return new Date(0).getHours() }
function perf() { return performance.now() }
function viaLib() { return lib() }
function token() { return hostRandom() }
function fixed() { return new Date(0).getTime() + new Date(0).getUTCHours() }
globalThis.startRender = () => { globalThis.renderResult = '<p>' + [clock(), rand(), hours(), perf(), viaLib(), token(), fixed()].length + '</p>' }
`

func warnMap() []byte {
	return sourceMapOf(
		mapping{0, 0, ".tifa/runtime/host.js", 0, 0},
		mapping{1, 0, "node_modules/lib/index.js", 0, 0},
		mapping{2, 0, "app/clock.tsx", 0, 0},
		mapping{3, 0, "app/rand.tsx", 0, 0},
		mapping{4, 0, "app/hours.tsx", 0, 0},
		mapping{5, 0, "app/perf.tsx", 0, 0},
		mapping{6, 0, "app/via.tsx", 0, 0},
		mapping{7, 0, "app/token.tsx", 0, 0},
		mapping{8, 0, "app/fixed.tsx", 0, 0},
		mapping{9, 0, ".tifa/runtime/server.tsx", 0, 0},
	)
}

// Under tifa dev a render of a page logs a warning for each place where the code of the app reads
// the clock, a random number, the local time of a date or performance.now, once, whatever
// renders it and whichever pool, and says what to do. A read inside a package, and one that gives
// the same value in every zone, are not the app's and say nothing. The page renders as before.
func TestDevWarnsAboutReadsOfTheApp(t *testing.T) {
	resetReadWarnings()
	var mu sync.Mutex
	var logs []string
	defer captureLogs(func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, msg)
	})()
	for range 2 {
		p, err := NewPool(warnBundle, warnMap(), testConfig(2), true)
		if err != nil {
			t.Fatal(err)
		}
		for range 4 {
			if html, err := p.Render(context.Background(), Input{URL: "/"}); err != nil || html != "<p>7</p>" {
				t.Fatalf("%q %v", html, err)
			}
		}
		// A render that asks for its reads warns too, and also only once.
		ctx, _ := WithReads(context.Background())
		if _, err := p.Render(ctx, Input{URL: "/"}); err != nil {
			t.Fatal(err)
		}
		p.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"Date.now() at app/clock.tsx:1:1",
		"Math.random() at app/rand.tsx:1:1",
		"Date.prototype.getHours() at app/hours.tsx:1:1",
		"performance.now() at app/perf.tsx:1:1",
		"crypto.getRandomValues() or crypto.randomUUID() at app/token.tsx:1:1",
	}
	if len(logs) != len(want) {
		t.Fatalf("want %d warnings, got %d:\n%s", len(want), len(logs), strings.Join(logs, "\n"))
	}
	for _, w := range want {
		found := 0
		for _, l := range logs {
			if strings.Contains(l, w) {
				found++
				for _, advice := range []string{"differs between the server render and the browser", "if it reaches the HTML", "useEffect", "Load"} {
					if !strings.Contains(l, advice) {
						t.Errorf("%q lacks %q", l, advice)
					}
				}
			}
		}
		if found != 1 {
			t.Errorf("%q warned %d times:\n%s", w, found, strings.Join(logs, "\n"))
		}
	}
	if !strings.Contains(logs[2], "time zone") {
		t.Errorf("the local time warning says nothing of the zone: %q", logs[2])
	}
}

// A built app does not wrap the clock, so it warns about nothing.
func TestBuiltRendersWarnAboutNoReads(t *testing.T) {
	resetReadWarnings()
	var mu sync.Mutex
	var logs []string
	defer captureLogs(func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, msg)
	})()
	p, err := NewPool(warnBundle, warnMap(), testConfig(1), false)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Render(context.Background(), Input{URL: "/"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) != 0 {
		t.Errorf("logs %q", logs)
	}
}

// The pool of tifatest.StartPages writes down the reads of the app for a render that asks, with
// what tifa dev would say of each read the app made itself, and logs nothing: the test decides
// what to show.
func TestTestPoolListsTheReadsAndLogsNothing(t *testing.T) {
	resetReadWarnings()
	var mu sync.Mutex
	var logs []string
	defer captureLogs(func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, msg)
	})()
	p, err := NewTestPool(readBundle, readMap(), testConfig(1))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, reads := WithReads(context.Background())
	if _, err := p.Render(ctx, Input{URL: "/"}); err != nil {
		t.Fatal(err)
	}
	if got := reads.Places(); len(got) != 5 {
		t.Errorf("places %q", got)
	}
	// The read inside the package is the page's place, but not a read the page made itself.
	got := reads.Warnings()
	if len(got) != 4 || !strings.HasPrefix(got[0], "new Date() at app/page.tsx:1:1 while the server renders. ") || !strings.Contains(got[0], "useEffect") {
		t.Errorf("warnings %q", got)
	}
	for _, w := range got {
		if strings.HasPrefix(w, "Date.now()") {
			t.Errorf("a read inside a package: %q", w)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) != 0 {
		t.Errorf("logs %q", logs)
	}
}

// timerBundle sets timers from the page and from a package, with the timers of the host script, whose
// callbacks never run.
const timerBundle = `globalThis.setTimeout = function setTimeout() { return 1 }; globalThis.setInterval = function setInterval() { return 2 }
function lib() { return setTimeout(() => {}) }
function page() { setTimeout(() => {}, 10); setInterval(() => {}, 10); lib(); return '<p>ok</p>' }
globalThis.startRender = () => { globalThis.renderResult = page() }
`

// Under tifa dev a render says, once for each place, where the code of the app sets a timer, whose
// callback never runs on the server. A timer a package sets is not the app's to change, and a timer
// is no read: the list of places that make a page render differently leaves it out.
func TestDevWarnsAboutTimersTheAppSets(t *testing.T) {
	resetReadWarnings()
	var mu sync.Mutex
	var logs []string
	defer captureLogs(func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, msg)
	})()
	timerMap := sourceMapOf(
		mapping{0, 0, ".tifa/runtime/host.js", 0, 0},
		mapping{1, 0, "node_modules/lib/index.js", 0, 0},
		mapping{2, 0, "app/page.tsx", 4, 2},
		mapping{3, 0, ".tifa/runtime/server.tsx", 0, 0},
	)
	p, err := NewPool(timerBundle, timerMap, testConfig(1), true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for range 2 {
		ctx, reads := WithReads(context.Background())
		if html, err := p.Render(ctx, Input{URL: "/"}); err != nil || html != "<p>ok</p>" {
			t.Fatalf("%q %v", html, err)
		}
		if places := reads.Places(); len(places) != 0 {
			t.Errorf("places %q, want none", places)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"setTimeout() at app/page.tsx:5:3", "setInterval() at app/page.tsx:5:3"}
	if len(logs) != len(want) {
		t.Fatalf("want %d warnings, got %d:\n%s", len(want), len(logs), strings.Join(logs, "\n"))
	}
	for i, w := range want {
		if !strings.Contains(logs[i], w) || !strings.Contains(logs[i], "never runs timer callbacks") || !strings.Contains(logs[i], ".client.tsx") {
			t.Errorf("warning %q, want %q and the advice", logs[i], w)
		}
	}
}
