---
summary: 'Watch a running app with `tifa.Stats()`: what each count of the VM pool and the render memo means, what to do when one looks wrong, the counts of each route, a metrics route for Prometheus, how often to read it'
audience: app
order: 25
read_when:
  - Watching the VM pool and the render memo of a live app, with Prometheus or another monitoring system
  - Deciding from the numbers whether the machine needs more CPU, a larger `ssr.memo_size` or more `ssr.vm_memory`
  - A page hits the render memo less than you expected, or `SamePage` grows
---

# Watching a running app

`tifa.Stats()` says how busy the program is and how much render work the [render memo](../reference/memo.md) saves. Read it from a route of your own, write it in the format your monitoring system takes, and look at it when the app feels slow or the machine looks too small or too large. Tifa has no metrics route of its own, and the health check at `/healthz` is in [Deploy by hand](deploy-by-hand.md#health-check).

## What it returns

Counts run from the start of the program. The other fields are the state at the moment you call it. Before the server starts and after it stops, `tifa.Stats()` returns zeros. An app without pages has no VMs. Under `tifa dev` the counts of the VM pool start again from zero each time the front end is rebuilt.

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

## How often to read it

The counts are atomic, and reading the number of entries and VMs takes a short lock, so reading it every few seconds, as Prometheus does, costs nothing you can measure. Each call builds the map of the routes anew, a few hundred bytes for an app of a few dozen routes, so it is safe from many requests at once but has no place in the path of every page.
