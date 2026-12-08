---
summary: 'Monitor a running app with `tifa.Stats()`: what each count of the VM pool, the render memo, the Go runtime and the process means, what to do when one looks wrong, the counts of each route, `tifa.AddStats`, a Prometheus metrics route, how often to read it'
description: 'Tell from the numbers whether your machine needs more CPU, more memory or a larger render memo, and feed them to Prometheus with stats of your own.'
audience: app
order: 25
read_when:
  - Watching the VM pool and the render memo of a live app, with Prometheus or another monitoring system
  - Deciding from the numbers whether the machine needs more CPU, a larger `ssr.memo_size` or more `ssr.vm_memory`
  - A page hits the render memo less than you expected, or `SamePage` grows
  - Adding the stats of a library, such as SQLite, or of your own code to `tifa.Stats()`
---

# Monitoring and Prometheus metrics

`tifa.Stats()` is how you monitor a Tifa app: it says how busy the program is, how much render work the [render memo](../reference/memo.md) saves and how much memory and CPU the Go runtime uses, with the stats your app adds for its libraries and its own code. Read it from a route of your own, write it in the format your monitoring system takes (Prometheus metrics, for one), and look at it when the app feels slow or the machine looks too small or too large. Tifa has no metrics route of its own, and the health check at `/healthz` is in [Deploy manually with systemd](deploy-by-hand.md#health-check).

## What it returns

Counts run from the start of the program. The other fields are the state at the moment you call it. Before the server starts and after it stops, `SSR` and `Memo` are zero and `App` is empty, while `Runtime` and `Process` are filled. An app without pages has no VMs. Under `tifa dev` the counts of the VM pool start again from zero each time the front end is rebuilt.

`SSR`, the VM pool that renders pages:

| Field | What it is |
| --- | --- |
| `VMs` | VMs loaded now: up to `ssr.vms`, one more while a VM that grew is replaced, one fewer while a failed one is |
| `Busy` | VMs rendering now |
| `Queued` | Renders waiting for a VM now, at most `ssr.queue_limit` |
| `Renders` | Renders that ran in a VM |
| `Failed` | Renders that failed: an exception, `ssr.timeout` or `ssr.vm_memory` |
| `RenderTime` | How long the renders took together. `RenderTime / Renders` is the mean |
| `Rejected` | Renders refused with `ErrSSRBusy` and answered 503: the queue was full, or the wait passed `ssr.wait_timeout` |
| `Replaced` | VMs replaced because they grew: after a collection one held more than half of `ssr.vm_memory` |
| `Memory` | What the VMs hold now, in bytes: the sum of the size each had after its last collection |

`Memo`, the render memo, and the size it may grow to:

| Field | What it is |
| --- | --- |
| `Entries` | Pages and site files kept now |
| `Hits` | Requests answered from an entry, without a render |
| `Misses` | Requests that rendered the page or built the file |
| `Shared` | Requests that waited for the render another request had started at the same time |
| `Evictions` | Entries dropped to make room for another, those hit only once first |
| `SamePage` | Misses whose page came out the same as the last render of the same URL: the data changed and the page did not. See [SamePage](#samepage) |
| `Routes` | The same counts for each route, see [The counts of each route](#the-counts-of-each-route) |
| `MemoBytes` | What the memo holds now, in bytes (a field of the result, next to `Memo`) |
| `MemoSize` | What it may hold, `ssr.memo_size` (next to `Memo` too) |

A 304 is answered before the memo is asked, and counts in none of them. Navigation data (the requests of a link click), pages with `Memo = false` and requests with a render clock do not go through the memo, so they do not count either. `/sitemap.xml`, `/llms.txt`, `/llms-full.txt` and the `.md` version of a page count with the pages: a miss there is a file built.

`Runtime`, the Go runtime, read from `runtime/metrics` without stopping the program:

| Field | What it is |
| --- | --- |
| `Goroutines` | Goroutines now |
| `GOMAXPROCS` | Threads that may run Go code at once |
| `LiveHeapBytes` | The heap the last collection kept |
| `HeapGoalBytes` | The heap size at which the next collection starts |
| `TotalMemoryBytes` | All the memory the Go runtime has mapped: heap, stacks and its own. The VMs are Go memory too |
| `GCCycles` | Collections that ran |
| `GCPauses` | Times a collection stopped the program |
| `GCPauseP50Time`, `GCPauseP99Time`, `GCPauseMaxTime` | The median, the 99th percentile and the longest of those pauses since the start, rounded up to the bucket of the runtime's histogram |
| `GOGC` | `GOGC`, `-1` when it is off |
| `GOMEMLIMITBytes` | `GOMEMLIMIT`, the largest `int64` when there is none |
| `CPUTime` | CPU time the Go code and the runtime used, as of the end of the last collection |
| `GCCPUTime` | The part of `CPUTime` the collections used |

`CPUTime` and `GCCPUTime` are estimates of the runtime, which counts them at the end of each collection: compare them with each other, not with the CPU time `top` shows.

`Process`, the program:

| Field | What it is |
| --- | --- |
| `PID` | Its process ID |
| `Started` | When it started |
| `UpTime` | How long it has run |
| `Module`, `Version` | The module of the app and its version, as `go version -m` shows them |
| `Revision`, `Modified` | The commit it was built from, and whether files had changed |
| `Tifa` | The version of Tifa it was built with |
| `GoVersion` | The Go it was built with |

`App` holds the sections your app added, by name: see [Adding the stats of a library or of your app](#adding-the-stats-of-a-library-or-of-your-app).

## The counts of each route

`Memo.Routes` holds `Hits`, `Misses`, `Shared` and `SamePage` for each route, by the route pattern that `c.Pattern()` gives, such as `/store/products/{product}`. The totals of `Memo` are their sums.

- **A page in several languages is one route.** The pattern has no language prefix.
- **A URL that matches no page counts under `""`.** Its 404 page is rendered for each request and never kept, so it is a miss each time.
- **The error page of a route counts under that route.** A `Load` that fails, such as a product that does not exist, gives a page that is never kept: each one is a miss of the route.
- **The site files count by name.** `/sitemap.xml` and its parts count as `/sitemap.xml`, `/llms.txt` and `/llms-full.txt` under their own names, and the `.md` version of a page under the pattern of the page with `.md`, such as `/store/journal/{post}.md`.

The routes are those your app registered and the names above, so the map stays small: `Routes` grows by a route the first time one is asked for, and never by URL.

## SamePage

`SamePage` counts a render whose page shows the same as the last render of the same URL that the memo still keeps, while the data was different, so the memo had to render it. What a page shows is its HTML before the scripts that carry the data of the `Load` functions to the browser.

A `SamePage` close to the `Misses` of a route means its data changes on almost every request while the page does not. The usual cause is a value that differs on every request: the time, a random value, a slice built by ranging over a Go map, or rows of a query without `ORDER BY`. The program does not log which value: run the page under `tifa dev` and request it twice, or test it with `tifatest.StartPages`, and both name the fields that differ. [Data that changes on every request](../reference/memo.md#data-that-changes-on-every-request) has the fixes.

Read it with these in mind:

- **It is a count, not a verdict.** Data that the page uses only in the browser, such as in an effect or in a component that renders only there, counts too. So does a value the page shows only in some cases, such as a stock it shows below 10. A real change that the page does not show, such as an order placed in between, counts once.
- **It needs a page the memo keeps.** A URL seen for the first time, or one whose pages the memo dropped, has nothing to compare with. With `ssr.memo_size: 0` it stays at zero.
- **It compares with the last render of the URL, whoever asked.** Two visitors with other sessions on the same URL count when their pages show the same.

What it costs: for each page that enters the memo, a hash of what it shows, under 10 microseconds for a page of 100 KB, next to a render of several milliseconds. A hit costs nothing more. The memo keeps that hash on each entry and, for each URL, which entry is its last, a few dozen bytes and the URL per entry, outside `ssr.memo_size`. An entry the memo drops takes its URL with it, so the memo never remembers more URLs than it holds pages.

## What to look at, and what to do

| What you see | What it means | What to do |
| --- | --- | --- |
| `Rejected` grows | Renders found the queue full or waited past `ssr.wait_timeout`, and got 503 | More CPU and `ssr.vms`, or fewer renders: see [Sizing a machine](../reference/performance.md#sizing-a-machine) and [Render queue](tuning.md#render-queue) |
| `Busy` is `VMs` most of the time, `Queued` above 0 | Every VM renders and others wait | The same: the program is at its limit |
| `RenderTime / Renders` grows (in Prometheus, `rate(tifa_render_seconds_total[5m]) / rate(tifa_renders_total[5m])`) | The mean render got slower | Find the page that got slower: the `Misses` of each route say which pages render most |
| `Failed` grows | Renders throw, run past `ssr.timeout` or use up `ssr.vm_memory` | The log has each failure |
| `Memory` keeps climbing, or `Replaced` grows | The VMs hold more after each collection, and one that holds more than half of `ssr.vm_memory` is replaced | Find what the pages keep, or the leak in the app. If VMs are replaced again within minutes, raise `ssr.vm_memory` (see [Memory](../reference/performance.md#memory)) |
| `Hits` low next to `Misses` | The memo renders most pages | Look at `Routes`: find the routes with the most misses, then read the two rows below |
| A route's `SamePage` close to its `Misses` | Its data changes on every request, and its page does not | Find the value with `tifa dev` or `tifatest.StartPages`, and fix the `Load`: [Data that changes on every request](../reference/memo.md#data-that-changes-on-every-request) |
| `Evictions` grows, `MemoBytes` near `MemoSize` | The memo drops pages before they are asked for again | A larger `ssr.memo_size` |

Some misses are normal. The first request for each URL renders, a write changes the data of the pages that show it, and a search or a page number nobody asked for before is a new page.

## Adding the stats of a library or of your app

Add a section with one call in `OnStart`. A library gives a function that returns its stats, and you name the section after the library:

```go
// app/hooks.go
func OnStart(ctx context.Context) error {
	// ...open the database...
	tifa.AddStats("sqlite", func(ctx context.Context) (any, error) { return sqlite.Stats(), nil })
	return nil
}
```

- **Tifa calls the function only when the stats are read,** never for a request, with a context that ends after about a second. An error, a panic or a missed deadline shows in that section as `tifa.StatsError{Error: "..."}`, and the other sections still come back. Return quickly: no query that can wait on a lock.
- **One section per library,** named after it, with the numbers of the whole process. Sections of your own code take names of your own, such as `cache-users` and `cache-orders`. A name is lowercase letters, digits, `-`, `_` and `.`, and starts with a letter.
- **Return a plain struct.** The section is written with `encoding/json`, so its fields keep their Go names: give them no json tags. Say the unit in the type and the name: a `time.Duration` named `...Time` or `...Duration` (written in nanoseconds), a byte count named `...Bytes`, a moment as a `time.Time`. Counters only grow from the start of the process, and every other number is its value now.
- **What `OnStart` adds lasts until the server stops.** Tifa removes the sections before `OnStart` runs and when the server stops.
- **A name added again replaces its section,** so a test can call `OnStart` as often as it likes. A nil function removes the section.

`AddStats` panics, when the program starts, for one of Tifa's sections (`ssr`, `memo`, `runtime`, `process`), a name with other characters, and a call once the server listens.

In Go, the section is `tifa.Stats().App["sqlite"]`, the value your function returned. In JSON, `tifa.Stats()` has one key for each section: `ssr`, `memo` (with `MemoBytes` and `MemoSize`), `runtime`, `process`, then your sections by name:

```text
{
  "ssr": {"VMs": 4, "Busy": 1, ...},
  "memo": {"Entries": 120, "Hits": 5130, ..., "MemoBytes": 9437184, "MemoSize": 67108864},
  "runtime": {"Goroutines": 31, "GOMAXPROCS": 4, ...},
  "process": {"PID": 812, "Started": "2026-12-01T09:12:03Z", ...},
  "sqlite": {...}
}
```

A section whose value does not encode as JSON shows its error as `{"Error": "..."}`, and the others still come back.

## A metrics route for Prometheus

This route writes the stats in the text format Prometheus reads, with no library, and the counts of each route under a `route` label:

```go
// app/metrics/route.go
package metrics

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/liustack/tifa"
)

func GET(c *tifa.Ctx) error {
	s := tifa.Stats()
	var b strings.Builder
	metric := func(name, kind, help string, value float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %g\n", name, help, name, kind, name, value)
	}
	metric("tifa_vms", "gauge", "VMs loaded.", float64(s.SSR.VMs))
	metric("tifa_vms_busy", "gauge", "VMs rendering.", float64(s.SSR.Busy))
	metric("tifa_renders_queued", "gauge", "Renders waiting for a VM.", float64(s.SSR.Queued))
	metric("tifa_renders_total", "counter", "Renders that ran in a VM.", float64(s.SSR.Renders))
	metric("tifa_renders_failed_total", "counter", "Renders that failed.", float64(s.SSR.Failed))
	metric("tifa_render_seconds_total", "counter", "Time the renders took.", s.SSR.RenderTime.Seconds())
	metric("tifa_renders_rejected_total", "counter", "Renders answered 503 as busy.", float64(s.SSR.Rejected))
	metric("tifa_vms_replaced_total", "counter", "VMs replaced because they grew.", float64(s.SSR.Replaced))
	metric("tifa_vms_memory_bytes", "gauge", "Bytes the VMs hold after their last GC.", float64(s.SSR.Memory))
	metric("tifa_memo_entries", "gauge", "Entries kept.", float64(s.Memo.Entries))
	metric("tifa_memo_hits_total", "counter", "Answered from an entry.", float64(s.Memo.Hits))
	metric("tifa_memo_misses_total", "counter", "Rendered by the request.", float64(s.Memo.Misses))
	metric("tifa_memo_shared_total", "counter", "Waited for another request.", float64(s.Memo.Shared))
	metric("tifa_memo_evictions_total", "counter", "Dropped to make room for another.", float64(s.Memo.Evictions))
	metric("tifa_memo_same_page_total", "counter", "Rendered again for other data, and the page came out the same.", float64(s.Memo.SamePage))
	metric("tifa_memo_bytes", "gauge", "Bytes the render memo holds.", float64(s.MemoBytes))
	metric("tifa_memo_size_bytes", "gauge", "Bytes the render memo may hold.", float64(s.MemoSize))
	// The counts of each route, under a route label, the routes in the order of their names.
	routes := slices.Sorted(maps.Keys(s.Memo.Routes))
	label := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	byRoute := func(name, help string, value func(tifa.MemoRouteStats) uint64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		for _, route := range routes {
			fmt.Fprintf(&b, "%s{route=\"%s\"} %d\n", name, label.Replace(route), value(s.Memo.Routes[route]))
		}
	}
	byRoute("tifa_memo_route_hits_total", "Answered from an entry, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Hits })
	byRoute("tifa_memo_route_misses_total", "Rendered by the request, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Misses })
	byRoute("tifa_memo_route_shared_total", "Waited for another request, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Shared })
	byRoute("tifa_memo_route_same_page_total", "Rendered again for other data, and the page came out the same, by route.", func(r tifa.MemoRouteStats) uint64 { return r.SamePage })
	c.SetHeader("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, err := io.WriteString(c.Writer(), b.String())
	return err
}
```

- An app that already uses `client_golang` can write a `prometheus.Collector` instead, whose `Collect` reads `tifa.Stats()` once and sends each value with `prometheus.MustNewConstMetric`, with the route as a label.
- The numbers say nothing about visitors, but they say how loaded the program is and which pages it serves. Keep the route away from the public: let the proxy in front refuse `/metrics` from outside, or check a token in the handler.
- The counts start at zero with each start of the program, which Prometheus reads as a restart, as after a deploy.

## Reading a running program on its machine

Set `server.debug_socket` to a path, and the program opens a Unix socket there that only its own user may open (mode `0600`), and answers `GET /stats` on it with the JSON of `tifa.Stats()`. `stats`, a command of every program, reads the same setting and prints that JSON:

```sh
SERVER_DEBUG_SOCKET=/run/shop/debug.sock ./shop &
SERVER_DEBUG_SOCKET=/run/shop/debug.sock ./shop stats
```

- It is off by default: a program run by hand or in a container opens nothing it was not asked to.
- [`tifa deploy setup`](deploy-setup.md#the-settings-setup-writes-into-env) turns it on in the `.env` of the app, with `SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-<app>/debug.sock`. [`tifa deploy status` and `tifa deploy stats`](deploy-operate.md#what-the-program-says-about-itself) run `stats` over ssh in the folder of the service, so it reads the same `.env`: the checks of `status` say what to change, and `stats` shows every number. To turn it off there, `go tool tifa deploy env unset SERVER_DEBUG_SOCKET`.
- It only reads, and answers nothing else. It has no route under the address of the site and no port, so visitors never reach it. Who can read it is who can log in as the user of the program.
- At start, a socket file that a program left when it died is removed. When another program answers on the path, or the path is a file that is not a socket, the program does not start and says why. The file goes when the program stops.
- It works on Windows 10 and later too.
- A team that scrapes with Prometheus keeps the route above: the socket gives it nothing new.

## How often to read it

The counts are atomic, reading the number of entries and VMs takes a short lock, and `runtime/metrics` reads in microseconds without stopping the program, so reading it every few seconds, as Prometheus does, costs nothing you can measure. Each call builds the map of the routes anew, a few hundred bytes for an app of a few dozen routes, and calls the functions of `tifa.AddStats` at once, so it takes as long as the slowest of them, a second at most. It is safe from many requests at once but has no place in the path of every page.
