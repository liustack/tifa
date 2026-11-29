---
summary: 'The full tables behind Performance: render times against C QuickJS and Node, the traffic of the whole-visits comparison, throughput by cores, requests that do not render, overload steps, memory per VM and how a VM is collected and replaced, how the pool grows, compression costs, and how to measure again'
audience: dev
read_when:
  - Looking for the method or the full table behind a number in Performance
  - Changing how the pool collects garbage, gives memory back, replaces a VM or grows
  - Measuring render times, scaling, overload or memory again
measured: '2026-10-24 to 2026-11-30'
versions: 'Each section says what it was measured with: Tifa c729ad2 with quickjs v0.28.6 (2026-10-24), Tifa aacb96bf with quickjs v0.30.1 (2026-11-06), Tifa v0.1.0 with slowjs v0.31.6 (2026-11-18)'
---

# Capacity measurements

[Performance](../reference/performance.md) has the conclusions for sizing a machine. This study keeps the tables and methods behind them, each with the date and versions it was measured with. Later releases change the numbers: read a ratio from one table, not across tables.

quickjs v0.29 replaced the engine that translated QuickJS from C to Go. The C engine renders the pages of the shop, MUI and bench apps in 0.83 to 0.86 of the time of the engine before it ([Engine](optimizations.md#engine)). Most of the render numbers below were measured on 2026-10-24 with quickjs v0.28.6, the engine before it, so each Tifa time in them is now about 15% lower. [Against Next.js and TanStack Start](../reference/performance.md#against-nextjs-and-tanstack-start) (2026-11-06, quickjs v0.30.1), [How it scales with cores](#how-it-scales-with-cores) (2026-11-06, quickjs v0.30.1), the redesigned shop, [Memory](#memory), [Extreme pages](optimizations.md#extreme-pages) and the profile were measured with the C engine.

The example shop was redesigned on 2026-10-28 and its pages got heavier. Only the comparison below, the render times in [The redesigned shop](optimizations.md#the-redesigned-shop) and the memory numbers use the new pages. Every other number here was measured on the pages from before.

## How the numbers were measured

The numbers in the sections after the comparison were measured on 2026-10-24, on the same machine, with the same build, except those of [How it scales with cores](#how-it-scales-with-cores), [The redesigned shop](optimizations.md#the-redesigned-shop), [Memory](#memory) and [Extreme pages](optimizations.md#extreme-pages), which say when and with what they were measured. The comparison has its own method.

- **Machine**: a Google Cloud VM with 8 vCPUs of an AMD EPYC 7B13 (Zen 3), Linux. The 8 vCPUs are 4 physical cores with 2 hyperthreads each: cpu `n` and cpu `n+4` share a core. Each run took locks on the cores it used and waited for them to be idle for 30 seconds. Other work stayed under 8% of a CPU.
- **Build**: Tifa c729ad2, quickjs v0.28.6, Go 1.27.2, built by `tifa build` as it ships. quickjs v0.28.6 translated QuickJS from C to Go, with the interpreter loop in Go assembly on linux/amd64. The profile (PGO) that Tifa built with then is gone.
- **Apps**: the production build of [examples/shop](../../examples/shop), React 19.3 and TanStack Router, with Tailwind CSS and shadcn/ui. The workbench is six pages: the order list, an order and the stats of each of two shops. The storefront is 14 pages, seven in each of two languages, translated with i18next. Some tables also render the MUI test app (`test/apps/mui`) and the pages without `Intl` of `test/apps/bench`.
- **One render**: one warm VM on one thread of a core whose other thread is idle, as `BenchmarkShop` in `test/ssr` renders. 256 renders to warm up, then 500 (workbench), 300 (storefront) or 200 (MUI) timed, five rounds, the median of the per-round P50.
- **Node**: Node 24.13.0 runs the same `ssr.js` with the same inputs on another idle core, 600 renders to warm up, then five rounds of 200. The HTML is the same as Tifa's.
- **C QuickJS**: QuickJS 2026-06-04, built and run by quickjs's [engine comparison](https://github.com/liustack/beastjs/blob/main/docs/use/benchmarks.md), on the same bundles. C has no `Intl`, so it runs the FormatJS polyfill on pages that need it.
- **Whole requests**: the built `bin/shop` started with `SHOP_OPEN=1` (the workbench needs a sign-in otherwise) and `--ssr-memo-size 0`, so every page request renders (requests for the same page that arrive together share one render even then, so a run with several in flight renders less than once for each), loaded with [oha](https://github.com/hatoo/oha) from other cores. Pages go out as gzip unless a table says otherwise. Each step warms up for a few seconds and runs for 15 to 20 seconds, two or three rounds.

## How fast a page renders

P50 of one render in ms, lower is faster. The workbench rows are one of its two shops (the other is within 4%), the storefront rows are its English pages (the Chinese ones are within 2%, except the journal post).

| Page | HTML | Tifa | C QuickJS | Node `--jitless` | Node with JIT |
| --- | --- | --- | --- | --- | --- |
| Workbench: order list | 87 KB | 23.6 | 28.3 | 11.3 | 3.56 |
| Workbench: order | 40 KB | 8.43 | 8.24 | 3.86 | 1.13 |
| Workbench: stats | 35 KB | 7.12 | 7.07 | 3.24 | 0.91 |
| Storefront: home | 102 KB | 20.3 | 22.9 | 10.5 | 3.26 |
| Storefront: products | 207 KB | 38.2 | 38.5 | 20.3 | 6.58 |
| Storefront: product | 132 KB | 22.8 | 25.4 | 11.7 | 3.65 |
| Storefront: cart | 76 KB | 14.1 | 16.0 | 7.27 | 2.38 |
| Storefront: checkout | 87 KB | 17.9 | 18.3 | 8.86 | 3.09 |
| Storefront: journal | 26 KB | 4.73 | 5.11 | 2.30 | 0.66 |
| Storefront: journal post, English | 50 KB | 79.8 | 61.5 | 34.9 | 10.9 |
| Storefront: journal post, Chinese | 49 KB | 60.9 | 47.3 | 26.7 | 9.86 |
| MUI: home | | 36.8 | 130 | 31.7 | 8.30 |
| MUI: order | | 35.1 | 56.2 | 30.5 | 7.97 |
| MUI: orders | | 80.0 | 255 | 69.8 | 17.4 |

Tifa's time divided by the others', the geometric mean over the pages (below 1, Tifa is faster):

| Pages | Against C QuickJS | Against Node `--jitless` | Against Node with JIT |
| --- | --- | --- | --- |
| The shop, 20 pages | 0.94 | 2.04 | 6.58 |
| MUI, 3 pages | 0.38 | 1.15 | 4.5 |
| `test/apps/bench`, 2 pages without `Intl` | 1.15 | not measured | not measured |

The MUI rows were measured again with the C engine (quickjs 0cc6d332, 2026-10-29, one VM on one core of the same kind of machine, 3 rounds at 8 code positions); their C QuickJS and Node columns are from 2026-10-24. Every other Tifa figure here is the engine before the C engine, which renders the same pages in 0.83 to 0.86 of that time, and the shop pages of this table no longer exist in the redesigned shop, so they are not measured again.

- **Against C**: on the same JavaScript, polyfill included, the engine before the C engine took 1.17 to 1.26 times as long as C on the bench and shop pages. Tifa is still ahead on most pages because its `Intl` is written in Go while C runs the FormatJS polyfill, and on the MUI pages because the engine hashes emotion's styles for Tifa, outside JavaScript. The journal posts are behind C: most of their time is the syntax highlighter's regular expressions. The C column and its ratios come from quickjs's comparison tool, whose Tifa times are within 5% of the Tifa column.
- **Against Node**: the gap is the JIT. Without it, Node is about 2 times as fast on the shop and 1.3 times on MUI.
- **P99**: Tifa's P99 stays within 11% of its P50 on every workbench page, since the pool collects garbage between renders, after the answer has gone out (see [Memory](#memory)). Node's P99 on the same pages is 5.3 to 20.5 ms with JIT and 9.2 to 26.2 ms with `--jitless`.
- **First render**: the program listens 293 ms after it starts with 1 VM, 342 ms with 2 and 413 ms with 4, and answers its first page 44 to 46 ms later, at its steady speed. A fresh Node process takes 55 ms for its first order page.

## Whole visits: the traffic and the method

The numbers are in [Performance](../reference/performance.md#whole-visits-to-the-shop-2026-11-18).

[Testing](../internals/testing.md#whole-visits-compare-plans-record-links-deps-and-browse) has every rule with where it is checked.

- **Visits.** A shopper visit is 4 page views on average, one landing and three actions on the page. An action is a click on a link, a search, filters, a sort or the next page of a list, done in a real browser with the control of the page. 6.6% of shopper visits add to the cart and 1.3% check out (medians of 438 Shopify stores, [Littledata](https://www.littledata.io/benchmarks)). 20% are returning visitors with a cart of their own, and 2% of all visits are staff. Writes are 2.1% of the actions.
- **Warm-up.** Every server gets the same warm-up before the clock of each round: visits of the mix with their writes, as many as the longest round of any server. Tifa's render memo is empty before the warm-up, and the Node apps get no other warm-up.
- **Crawlers.** 9% of the HTML requests come from crawlers, a stream of their own on the same server (Cloudflare Radar 2025): the public pages of the storefront and a few old URLs that answer 404. The shop's `robots.txt` keeps them out of the searches and the filtered lists.
- **Landing parameters.** 15% of the shopper landings carry a click id and 5% a parameter of an email, each different for every visit. Tifa leaves them out of what a render sees, so they do not make new pages for its memo.
- **Searches and filters.** 20% of the shopper visits search once, for a word drawn by a Zipf law from 300 to 500 words for each language, and 1 search in 20 is for a word no other visit uses. Of the visits that see a product list, 25% filter it and 10% change the sort, and of those that see a list of several pages 9% see the second page and 1% the third. These make many URLs that few visits ask for, which a memo answers less often.
- **The expected hit rate.** Beside the share of the documents Tifa's memo answered, the report sets the share the plans allow a memo that drops nothing, worked out from the plans and the writes alone, by kind of page, with the searches and the filtered lists apart.
- **What is not equal.** The recording keeps the pointer off the page but for its clicks, so it does not pass over other links on the way to the next click. Tifa and TanStack Start preload the link a pointer lies on, and none of that is recorded or replayed, while Next.js prefetches the links that come into view, with no pointer, and all of that is. This leans towards Tifa and TanStack Start, by an amount that was not measured. How much Next.js prefetches also depends on the machine that recorded: two machines recorded 84,807 and 94,578 prefetches for the same visits, of which 32% and 51% ran to the end. So all the traces of one comparison are recorded on the same machine.

## How it scales with cores

Measured on 2026-11-06 with Tifa aacb96bf, quickjs v0.30.1 and the machine of [How the numbers were measured](#how-the-numbers-were-measured), on the six workbench pages of the redesigned shop, gzip. This is render capacity: every cache is off (`ssr.memo_size` 0), there is one request in flight per VM, and every URL is unique so that no two requests share a render. [Sizing a machine](#sizing-a-machine) sizes with it. The render memo raises what a core serves a lot, and [the comparison](../reference/performance.md#against-nextjs-and-tanstack-start) shows it on one core. Only Tifa is here: Next.js, TanStack Start and React Router run one process with their default start command, so they do not scale with cores.

The server ran on the CPUs the row names, with one VM per CPU (`--ssr-vms` and `GOMAXPROCS`). The client ran on cpu 3, the fourth physical core, with its sibling idle. All four core pairs were locked for the whole run. Each cell is the median of three rounds with fresh servers, 30 s steady after 1,000 cold requests per connection, with the range in brackets.

| CPUs and VMs | Requests/s | Against one core | P50 | P99 | RSS after start | Peak RSS |
| --- | --- | --- | --- | --- | --- | --- |
| 1 physical core | 42.1 (42.0 to 42.3) | 1 | 19.3 ms | 44.8 ms | 47 MiB | 57 MiB |
| 2 physical cores | 83.7 (83.3 to 84.1) | 1.99 | 19.4 ms | 45.9 ms | 56 MiB | 75 MiB |
| 3 physical cores | 123.8 (123.5 to 124.1) | 2.94 | 19.7 ms | 46.8 ms | 65 MiB (64 to 65) | 92 MiB |
| 1 core, both hyperthreads | 52.9 (52.8 to 52.9) | 1.26 | 31.7 ms | 72.6 ms | 56 MiB | 75 MiB |
| 3 cores, all 6 hyperthreads | 153.3 (152.8 to 154.3) | 3.64 | 32.5 ms | 74.9 ms | 90 MiB | 143 MiB (143 to 145) |

- Throughput follows the cores: 1.99 times one core on two and 2.94 times on three. A request takes about 24 ms of a core, so a physical core answers about 42 requests a second.
- A second hyperthread on a busy core adds about 25% (1.26 times on one core, 1.24 times on three), but each render takes about 1.65 times as long, because the two threads share one core.
- One more VM costs 8.7 MiB when the server starts, and 17.5 MiB at peak, from 57 MiB with one VM to 143 MiB with six.
- Not measured: 4 physical cores, because the client would then have no core of its own, and the storefront.

## Sizing a machine

### CPU and `ssr.vms`

- [`ssr.vms`](../reference/settings.md#settings) defaults to one VM for each CPU Go sees (`GOMAXPROCS`, which follows a container's CPU limit), as many as the memory holds at 40 MiB each and at most 32, and the program sets `GOMEMLIMIT` and `GOMAXPROCS` to go with it. The measurements behind the numbers are in [Sizing from the machine](#sizing-from-the-machine). The pool starts with up to 4 VMs and loads the others as renders wait for them ([Growing the pool](#growing-the-pool)).
- Plan on about 42 page requests a second per physical core for pages like the shop's workbench, about 24 ms of a core each with HTTP, measured with the render memo off ([how it scales](#how-it-scales-with-cores)). The storefront took about 29 ms a request, so about 34 a second, on 2026-10-24 before the redesign. Pages with a different render time scale with it.
- A cloud vCPU is usually one hyperthread, so 2 vCPUs are often one physical core. When all hyperthreads are busy, plan on about 0.6 of a physical core per vCPU: 6 busy hyperthreads answered 153 requests a second, 26 per vCPU, against 42 on a physical core. Renders are then about 1.65 times slower: a P50 of 32.5 ms against 19.4 ms.
- More VMs than CPUs adds no throughput and slows every render. On 7 CPUs, with the shop's pages of 2026-10-24, 8 VMs answered 338 requests a second at a P50 of 16.6 ms and 7 VMs 334 at 14.7 ms.
- Fewer VMs than CPUs does not help either: on the same 7 CPUs, 4 VMs answered 235 requests a second at a P50 of 11.9 ms, because the system still puts two of them on the hyperthreads of one core. Giving the program as many CPUs as physical cores is better on both counts: 4 VMs on 4 physical cores answered 279 at 9.6 ms.
- A cpuset, such as Docker's `--cpuset-cpus`, can pin the program to one hyperthread of each core, but cannot keep other programs off the siblings. The static CPU manager policy of Kubernetes hands out whole cores, both hyperthreads, which is the busy hyperthread case above. A plain CPU quota, such as Docker's `--cpus`, does not pin threads. That case was not measured.

Only a full page load renders. Navigating in the browser fetches JSON that Go writes without a VM, and API routes do not render either. The render memo is on for every page unless it writes `Memo = false`, and a hit is about 80 times faster than a render: with one VM and one request in flight, 2,865 requests a second against 38 (see [the study](nextjs-and-tanstack-start.md#cache-hit-against-cache-hit)). A hit still runs the `Load` functions and hashes their data, which the table shows as 0.15 ms of CPU. 6 VMs on 3 physical cores (6 hyperthreads), 64 requests in flight, gzip:

| Request | Requests/s | P50 | P99 | CPU per request |
| --- | --- | --- | --- | --- |
| Navigation data of a list | 17,989 | 2.65 ms | 14.4 to 14.9 ms | 0.32 ms |
| Navigation data of an order | 26,949 | 1.68 to 1.74 ms | 9.7 to 10.0 ms | 0.21 ms |
| Navigation data of the stats | 18,448 | 2.57 to 2.60 ms | 14.0 ms | 0.31 ms |
| A page from the render memo | 37,094 | 1.30 to 1.33 ms | 6.2 to 6.3 ms | 0.15 ms |
| The same page answered with 304 | 36,985 | 1.33 to 1.34 ms | 6.1 to 6.2 ms | 0.15 ms |
| API `PATCH` of an order | 53,275 | 1.51 to 1.53 ms | 3.5 to 3.6 ms | 0.07 ms |

Much of their cost was the app's: when this was measured, the shop's `Load` functions copied and sorted every order on each request. They now read indexes and running totals that the writes keep. The `PATCH` row may be limited by the load tool, which used a whole CPU.

Requests for a page that miss the cache at the same time share one render (see [Requests that miss together](../reference/memo.md#requests-that-miss-together)), so a burst on a cold page, such as right after a deploy, costs one render instead of one per request. 50 requests at once for a cold order page, a fresh process each round, five rounds: one render each round, and all 50 answered in 32.5 to 33.2 ms with 10 VMs on 8 CPUs, and in 30.9 to 38.0 ms with 2 VMs on 2 CPUs. The one render is the first in a fresh VM, which is slower than a warm one.

### Overload

Keep the usual arrival rate below measured render capacity. At capacity, small changes in render time can grow a queue. More VMs than the CPUs can run do not fix sustained overload.

The defaults allow 32 renders to wait for a VM, each for at most 3 seconds. A full queue or an expired wait answers 503 with `Retry-After: 1` and `Cache-Control: no-store`. The answer comes from Go and uses no VM. These are expected rejections and do not call `OnError`. See [Render queue](../build-and-deploy/tuning.md#render-queue).

Both bounds matter. A time limit alone still lets the number waiting grow with the arrival rate. A count limit alone can leave requests waiting while every VM is slow or being replaced. With the shop's capacity, 32 waiting renders are about a third of a second of work. The 3 second wait equals the default render time limit (`ssr.timeout`), so a request waits at most 3 seconds and then renders at most 3 seconds, 6 seconds in all for the SSR part, inside the 10 second HTTP write timeout. `OnRequest`, `Load`, encoding, compression and writing the answer share that timeout, so leave room for them when you raise either value. When 32 waiting renders would need more than 3 seconds of VM time (renders over about 100 ms on one VM), the time limit comes first. Otherwise the count limit comes first and the wait limit only matters when VMs are slow or being replaced. On one core with the six workbench pages (about 11 ms a render), a wait limit of 1 second and of 3 seconds showed no measurable difference in throughput, 503 count or latency under twice the capacity for 40 seconds. For pages with a different cost, set `ssr.queue_limit` and `ssr.wait_timeout` from their measured capacity and acceptable wait. `ssr.queue_limit: 0` rejects whenever no VM is idle.

The six workbench pages, unique URLs so that each request renders, the default 2 VMs on the two hyperthreads of one core, `MemoryMax=1G` without swap. An open-loop client on another core sends gzip requests at a fixed rate for 60 seconds per step, as a fraction of the measured capacity of 89.5 requests a second, two rounds:

| Arrival rate | Answered 503 | Successful P50 / P99 | 503 P99 | Peak RSS |
| --- | --- | --- | --- | --- |
| 50% | 0% | 12 / 31 ms | | 77 MiB |
| 75% | 0% | 16 / 40 ms | | 78 MiB |
| 100% | 0% | 104 to 147 / 153 to 289 ms | | 82 to 83 MiB |
| 150% | 34% | 385 to 389 / 445 to 452 ms | 45 ms | 84 MiB |
| 200% | 51% | 389 to 390 / 469 to 473 ms | 47 ms | 84 MiB |
| 300% | 68% | 395 to 399 / 493 to 499 ms | 50 to 52 ms | 85 MiB |
| 300%, 180 seconds | 67% | 395 / 490 ms | 52 ms | 84 MiB |

- No request failed in transport or timed out, every rejection carried `Retry-After: 1`, and after each step the server answered 10 recovery requests out of 10. Successful answers kept coming until the end of every step.
- At 300%, the P50 of all requests is only 26 ms, because most of them are rejected quickly. Watch the latency of successful requests, not of all requests.
- At exactly 100%, small changes in render time decide how long the queue gets, so the two rounds differ.
- The queue limit counts render jobs, not bytes or HTTP requests. `Load` runs before admission, and requests that share one cache miss still hold their own HTTP state. These RSS figures do not cover many connections, large loader data or the app's own memory. `ssr.vm_memory` limits each VM, not the process, and the queue does not guarantee that the process never runs out of memory.

### Memory

Peak RSS (the high-water mark the kernel reports) of the whole program, rendering the six workbench pages, with as many VMs and requests in flight as the top row says, on 3 CPUs. Measured on 2026-10-24 with quickjs v0.28.6, before the C engine. A VM of the C engine takes 12.8 MiB of the process for the shop after rendering and 7.4 to 7.6 MiB for MUI (the table below), inside the 12 to 16 MiB per VM that the sizing here assumes:

| VMs and requests in flight | 1 | 2 | 4 | 8 |
| --- | --- | --- | --- | --- |
| Uncompressed | 57 to 58 MiB | 67 to 68 MiB | 92 to 93 MiB | 141 to 142 MiB |
| gzip | 56 MiB | 70 MiB | 100 to 101 MiB | 158 MiB |
| zstd | 57 to 58 MiB | 73 to 74 MiB | 108 MiB | 174 to 175 MiB |

The storefront, one VM per physical core, gzip: 66 MiB with 1 VM, 88 to 89 MiB with 2 and 129 to 131 MiB with 4.

So plan on about 45 MiB plus 12 MiB per VM, and for each request being compressed at the same time about 2 MiB more with gzip and 4 MiB with zstd. These numbers were measured when a client that offered both got zstd. Tifa now answers it with gzip, so plan on about 14 MiB per VM, and on 16 MiB if your clients rank zstd higher. The storefront, whose pages are larger, takes about 21 MiB per VM. The redesigned shop, measured on 2026-11-06 ([how it scales](#how-it-scales-with-cores)): 47 MiB after the start and 8.7 MiB more for each VM, and at peak with caches off about 40 MiB plus 17.5 MiB per VM.

What one VM of the shop holds by the engine's count (quickjs's `MemorySize`, which `ssr.vm_memory` limits), rendering every page in turn 300 times as the pool does: 8.47 MB after loading and 9.09 MB after the renders. The bytecode of the bundle, 4.52 MB, is shared by all VMs. The engine counts what its own allocator holds, 13% to 15% less than the engine before it counted for the same heap, so the same `ssr.vm_memory` leaves that much more room. It takes its memory from the system in chunks, so the VM takes more than it counts: 10.7 MB in 18 chunks after loading and 13.4 MB in 19 chunks after the renders. A full collection after the renders frees nothing more: the young collection after each render already freed what could be freed. The rest of a VM's share of RSS is Go memory and the engine's own stack, 32 MiB of address space for each VM of which the pages touched by rendering the shop's pages are about 1 MiB.

**Idle VMs give their free memory back.** A render needs memory beyond what the VM keeps, and leaves it behind as free pages: 2.6 MiB for the shop and 1.4 MiB for MUI, plus the part of the engine's stack the render touched, 0.8 and 1.0 MiB. A VM that has not rendered for a second (`idleRelease` in `internal/ssr/pool.go`) gives those pages back to the system, and so does the full collection between renders. What one VM takes of the process, as (RSS with 8 VMs minus RSS with 1 VM) / 7 after loading, after the pool rendered every page 32 times, then again after it waited 1.5 seconds with the VMs idle (`TestShopVMResident`, three runs each for the shop, two for MUI, AMD EPYC 7B13, quickjs v0.29 as of 0cc6d332):

| App | After loading | After rendering | After waiting idle | Less |
| --- | --- | --- | --- | --- |
| The shop | 8.5 to 8.6 MiB | 12.8 MiB | 9.6 MiB | 3.2 MiB (25%) |
| MUI | 3.9 MiB | 7.4 to 7.6 MiB | 5.3 to 5.5 MiB | 2.1 MiB (28%) |

The first render after the wait takes the pages again, 1 to 2.5 ms more (3% to 9%) on the shop's pages and 1.2 to 2.5 ms (2.5% to 6.6%) on MUI's, where a version without the release took up to 1.3 ms more after the same pause. A VM that renders at least once a second keeps its memory, since giving it back would cost each render that refill, about 0.9 ms for each MiB: under steady load the figures above stand, and so does the sizing of 12 to 16 MiB per VM. Render times are the same with and without the release, within 0.5% on each page with 1 VM and within 0.4% with 2 VMs (3 rounds at 8 code positions, so the ratio is not a layout accident).

- The pool loads the bundle with quickjs's `SharedBytecode`, so the bytecode, the source text of the bundle's functions, which their `toString` returns, and the tables that give error stacks their line numbers are kept once for the process, outside every VM and its `ssr.vm_memory`.
- Each VM keeps the shapes of the last 2048 plain objects after the objects are gone (a shape records which keys an object has, in which order), and a list per size of freed small blocks, which a garbage collection hands back. Between collections the lists hold up to 1.6 MiB of blocks. The engine's collection threshold counts them, and an allocation that hits the memory limit hands the cached blocks back and tries again.
- The kept shapes count against `ssr.vm_memory`. A page that makes many objects whose keys no other object has can fill the 2048 with such shapes: a shape of 32 keys of about ten characters takes about 3 KiB with its key names, so about 6 MiB per VM. The engine's `VM.SetShapeCache` sets how many shapes a VM keeps, `quickjs.DefaultShapeCache` (2048) by default. Tifa keeps the default and has no setting for it.

When the garbage is collected: QuickJS collects when it makes an object past a threshold, and then sets the threshold to 1.5 times what the collection left. The pool keeps what a VM held after its last full collection between renders, or after loading, as its live size. After each render, once the answer has gone out, it runs a young collection (quickjs's `VM.RunYoungGC`), which looks only at the objects made since the last collection and frees the garbage among them, and only then lets the VM take the next render. Objects a young collection keeps become old, and a later young collection does not look at them again. It runs a full collection instead when a young one leaves 1.5 times the live size, after a render in which the engine collected by itself, and every 256 renders, for the old garbage young collections leave, such as a cycle through an old object or the values of a WeakMap. During a render the threshold is twice the live size, so a render rarely collects. A page that holds more than the live size until its render ends, such as the spiral of `test/apps/bench`, makes the engine collect during its render once, and the threshold the engine set then is kept for the VM's next renders. It is kept up to four times the live size, and each render that does not collect brings it 1/1024 of the way back to twice the live size: a VM that ran one large page gets its usual threshold back, and a page that needs the room collects during a render about once in 1000 renders. The threshold never goes past half way from the live size to `ssr.vm_memory`, so a render that makes more garbage than that still collects before it runs out of memory.

The pool replaces a VM in the background when its live size after a full collection is more than half of `ssr.vm_memory`: 64 MiB of the default 128 MiB, which leaves the other half for a render, where a page of the shop takes 2 to 3 MiB above the live size while it renders. The bound is never below 175% of the live size right after loading (the baseline), so a bundle that starts near the limit does not cause repeated reloads without recovering space. These sizes use the engine's `MemorySize`, not process RSS. The bound follows the limit and not the baseline because a healthy VM grows well past its baseline and then stays: each kind of page loads its modules and libraries the first time it renders, the engine makes code for each function at its first call, and caches of the app and its libraries fill as new pages render. On a Mac, one VM of the shop at 8.96 MB after loading holds 17 to 18 MB after its 155 pages in turn and nothing more after two more passes, 22.2 MB with the pool's own collections and the pages in random order, 25.5 MB after 391 pages, and 37 to 39 MB with the price of every product new on every render, which levels off after about 3,000 renders. A fresh VM grows the same way, so the bound of twice the baseline used before replaced such VMs over and over.

- An app whose VMs leak keeps up to half of `ssr.vm_memory` in each VM before the swap: 64 MiB a VM with the default limit, so 64 MiB on 1 CPU and up to 256 MiB with the default 4 VMs, plus the VM that loads. On a machine with 1 GB and 1 or 2 CPUs, a leaking app reaches 64 or 128 MiB of VM memory before a swap, where an app that does not leak stays at what its VMs settle at. Set `ssr.vm_memory` lower to swap sooner.
- When a VM loaded to replace a grown VM grows past the bound within 2,048 renders too, the app's pages need more than the limit leaves, and a fresh VM would not help: the pool logs once that `ssr.vm_memory` should be raised and does not replace a grown VM for a minute, then twice as long each time it happens again, up to an hour. A VM that runs out of memory in a render is still replaced at once.
- The pool loads one spare in the background, leaving the old VM available for renders. It starts a load only with an eligible idle VM and no requests in the render queue. Once loaded, it swaps with an eligible idle VM only while the queue is empty, then closes the removed VM. Only one such replacement runs at a time across the pool. Budget for one extra VM while it loads and until an idle slot permits the exchange, including that VM's Go memory and engine stack. Sustained load can postpone replacement. A single render can still exceed the memory limit before the next collection between renders.
- A failed load keeps the old VM serving and retries after 1 second, doubling up to 30 seconds, with one warning until recovery. Each successful swap logs the baseline, old live size, bound and new live size, and increments the pool's replacement counter. Shutdown waits for loading and closes any unused spare. Module state in a replaced VM is lost, as after a failed render. Persistent application state belongs in Go.
- A VM left in an unknown state by an exception, timeout, memory failure or panic still leaves service at once, and the pool runs one VM short until its replacement has loaded. Replacement in the background only handles VMs whose renders have succeeded.

`ssr.vm_memory` (128 MiB per VM by default) is far above this. One case needs room on top, described in [Stack depth](../build-and-deploy/tuning.md#stack-depth), which says how to lower it on a small machine: code that recurses without end can add up to about 26 MB per VM for a moment.

## Sizing from the machine

Measured on 2026-11-30 with this repository's `main` plus the sizing change, beastjs v0.33.7, Go 1.27.4, on a Linux VM with 4 cores of an AMD EPYC 9354P (no hyperthreads) and 16 GB. The shop and the MUI test app were built by `tifa build`. Memory limits came from `systemd-run --user --scope -p MemoryMax=... -p MemorySwapMax=0`, CPUs from `taskset`, and the client (closed loop, gzip, a redirect `GET /` as the short request on 2 connections with a 5 ms pause) ran on the fourth core. Each row is one run of 20 to 90 seconds after 5 seconds of warm-up. Peak RSS is `VmHWM`, which counts the pages of the program file. The rules behind the defaults are in [Sizing the program from the machine](../internals/decisions.md#sizing-the-program-from-the-machine).

What one more VM costs, server on 3 cores with `GOMAXPROCS=3`, two requests in flight for each VM, 30 seconds, two rounds:

| App and memo | Peak RSS, 1 VM | Peak RSS, 3 VMs | One more VM |
| --- | --- | --- | --- |
| The shop, memo off, 336 pages with a unique query | 80 to 81 MiB | 130 to 132 MiB | 25 to 26 MiB |
| The shop, memo on | 96 to 99 MiB | 134 to 135 MiB | 18 to 19 MiB |
| MUI, memo off, 47 pages | 50 to 51 MiB | 71 MiB | 10 MiB |

`GOMAXPROCS` equal to `ssr.vms` against one more, the six workbench pages with the memo off, two requests in flight for each VM, 20 seconds, two rounds:

| CPUs and VMs | `GOMAXPROCS` | Renders a second | Render P50 / P99 | Short P50 / P99 | Peak RSS |
| --- | --- | --- | --- | --- | --- |
| 1 and 1 | 1 | 59.3 | 31 / 63 to 67 ms | 13.8 / 35 ms | 66 MiB |
| 1 and 1 | 2 | 66.0 to 68.2 | 28 to 29 / 53 to 57 ms | 0.85 / 7.2 to 7.7 ms | 69 MiB |
| 2 and 2 | 2 | 150.3 to 150.4 | 26 / 57 ms | 7.1 to 7.3 / 25 ms | 84 MiB |
| 2 and 2 | 3 | 159.8 to 163.3 | 24 / 52 ms | 0.90 / 7.2 to 7.5 ms | 88 MiB |

Old and new defaults under memory limits, 2 CPUs, the memo on, 64 requests in flight over 4,336 URLs (the 336 pages and 4,000 product lists with another `min`, each its own memo entry), 90 seconds, two rounds. 280 MiB is what a server with 512 MB has free after the start, so it stands for that server, where the program reads 458 MiB of RAM and sizes itself for 0.4 of it. The new defaults there were set by hand, since the cgroup would give the program a different number. The last row is the built program with nothing set, reading the cgroup itself. No run was killed, and every run answered the rest of the requests with 503 for want of a VM:

| Limit | Settings | Pages a second (200) | 200 and 503 P50 / P99 | Short P50 | Peak in the cgroup | Peak RSS | Killed |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 280 MiB | before: 2 VMs, `GOMAXPROCS` 2, no limit | 637 to 668 | 20 / 693 to 752 ms | 14.2 to 14.6 ms | 246 to 247 MiB | 270 to 272 MiB | no |
| 280 MiB | new: 1 VM, `GOMAXPROCS` 2, `GOMEMLIMIT` 143 MiB | 786 to 791 | 12 / 925 to 934 ms | 7.4 to 7.6 ms | 167 MiB | 191 MiB | no |
| 280 MiB | 2 VMs at the same share, `GOMEMLIMIT` 103 MiB | 468 to 477 | 19 / 1,015 to 1,077 ms | 10.3 to 10.5 ms | 145 to 147 MiB | 169 to 170 MiB | no |
| 512 MiB | before: 2 VMs, `GOMAXPROCS` 2, no limit | 659 to 663 | 20 / 709 to 711 ms | 14.2 to 14.5 ms | 245 to 250 MiB | 269 to 275 MiB | no |
| 512 MiB | new: 2 VMs, `GOMAXPROCS` 3, `GOMEMLIMIT` 304 MiB | 681 to 689 | 16 / 830 to 845 ms | 9.3 to 9.5 ms | 241 to 251 MiB | 265 to 275 MiB | no |
| 512 MiB | the built program with nothing set | 675 to 689 | 16 / 855 to 857 ms | 8.9 to 9.0 ms | 243 to 249 MiB | 267 to 273 MiB | no |

- With 1 VM on 2 CPUs, the second CPU serves the requests the memo answers, so the server answered more pages than with 2 VMs. With 2 VMs and only 103 MiB for Go, whose heap held 80 MB, Go collected so often that it answered the fewest.
- 512 MiB leaves the old and new defaults far from the limit, so they peak alike. The new limit of 304 MiB is above what the heap reached (174 MB).
- The kill of 2026-11-28 on a real server with 512 MB did not happen here: a cgroup reclaims the page cache of the program file before it kills, and a real server also runs other services. The test shows how much the new defaults save, not where the old ones die.
- The built program printed, under `taskset -c 0,1` and these limits: 2 VMs, `GOMEMLIMIT=304MiB` and `GOMAXPROCS=3` with 512 MiB, 2 VMs and 688 MiB with 1 GiB, 2 VMs and 1456 MiB with 2 GiB, and with no limit on all 4 cores 4 VMs, 6234 MiB and `GOMAXPROCS=5`.

## Growing the pool

The pool starts with up to 4 VMs (`startVMs` in `internal/ssr/pool.go`) and loads one more at a time while every VM is busy and renders wait, up to `ssr.vms`. The idle VM that came back last renders next. The rules are in [Growing the VM pool on demand](../internals/decisions.md#growing-the-vm-pool-on-demand).

Measured on 2026-11-30 on the 4-core AMD EPYC 9354P of [Sizing from the machine](#sizing-from-the-machine), Go 1.27.4, beastjs v0.33.7, the shop built by `tifa build` from `main` before the change (0ee1b6ae) and with it. The server ran on 3 cores (`taskset -c 0-2`, `GOMAXPROCS` the default `ssr.vms` + 1), the render memo off (`--ssr-memo-size 0`) so that every request renders, and a closed-loop client on the fourth core with 16 requests in flight over 400 pages of the storefront and the workbench, found by following links from `/store` and `/projects`. Each run 5 seconds of warm-up and 30 seconds measured:

| `ssr.vms` | Build | Pages a second | P50 | P99 | Peak RSS |
| --- | --- | --- | --- | --- | --- |
| 4 | before | 88.4 to 91.4 (mean 89.4) | 174 to 180 ms | 248 to 263 ms | 162 to 168 MiB |
| 4 | after | 85.1 to 90.3 (mean 88.4) | 176 to 188 ms | 250 to 267 ms | 163 to 166 MiB |
| 8 | before, 8 VMs at the start | 79.4, 81.7 | 195 to 200 ms | 300 to 309 ms | 257 to 260 MiB |
| 8 | after, 4 at the start | 81.7, 82.1 | 194 ms | 295 to 299 ms | 257 to 258 MiB |

- With `ssr.vms: 4` the pool starts with all of them, as before, so only the order in which idle VMs render changed. Six runs each: the first two rounds ran the build before first and the second 2% to 4% slower, then eight runs in the order after, before, before, after, twice, gave 89.0 and 89.1 pages a second on average. The difference is within the spread of the runs.
- With `ssr.vms: 8` the pool had grown to 8 within the warm-up, and served as the pool that started with 8. 8 VMs on 3 cores answer fewer pages than 4, as [above](#cpu-and-ssrvms) says.

How long the pool takes to grow from 4 VMs to 8, `ssr.vms: 8`, the same 16 requests in flight from the first request on, `tifa_vms` of the shop's `/metrics` read every 20 ms, 10 seconds, two rounds:

| Build | VMs over time | Pages in the first second | Pages in 10 seconds | P99 over 10 seconds |
| --- | --- | --- | --- | --- |
| before | 8 from the start | 52, 56 | 766, 767 | 352 to 358 ms |
| after | 5 at 0.11 to 0.15 s, 6 at 0.27 to 0.31 s, 7 at 0.41 to 0.42 s, 8 at 0.61 to 0.65 s | 49, 51 | 780, 804 | 348 to 365 ms |

Each VM loaded in 0.09 to 0.24 seconds while the others rendered, and the first second answered 1 to 7 pages fewer. Start and idle memory with `ssr.vms: 32`, all 4 cores, the memo on, three rounds: the time from starting the program to the first answer of `/healthz`, and RSS 3 seconds after:

| Build | VMs loaded | Ready after | RSS at idle |
| --- | --- | --- | --- |
| before | 32 | 1.64 to 1.70 s | 343 to 344 MiB |
| after | 4 | 0.45 s | 81 to 82 MiB |

Loading 28 more VMs at the start took 1.2 seconds, about 45 ms each on an idle core, and 262 MiB.

## Compression

With [`server.compress`](../reference/settings.md#settings) on, the default (see [Compression](../reference/server-program.md#compression)), compressing a page costs 1% to 2% of its render time, and the browser bundle goes out as the gzip files the build wrote, at no CPU.

What compressing one page takes, on one core, with the encoders reused as the server reuses them, the mean of 200 runs, next to the render P50 from [How fast a page renders](#how-fast-a-page-renders):

| Page | HTML | gzip, level 5 | zstd, default level | Share of the render |
| --- | --- | --- | --- | --- |
| Order list | 82 to 87 KB | 9.5 to 10.0 KB in 261 to 281 µs | 9.2 to 9.7 KB in 146 to 155 µs | gzip 1.1% to 1.2%, zstd 0.6% to 0.65% |
| Order | 39 to 40 KB | 8.4 to 8.6 KB in 181 to 185 µs | 8.7 to 8.8 KB in 128 to 131 µs | gzip 2.2%, zstd 1.5% |
| Stats | 35 KB | 7.1 to 7.2 KB in 133 to 138 µs | 7.4 to 7.5 KB in 109 to 111 µs | gzip 1.9%, zstd 1.5% |

Whole requests, the server on one physical core (both hyperthreads, 2 VMs) and oha on another, 15 seconds per step, two rounds. Pages render with `--ssr-memo-size 0`, and the cached order pages, two in turn, come from the render memo. The zstd column asks with `Accept-Encoding: zstd`, since a client that offers both now gets gzip:

| Request | Uncompressed | zstd | gzip |
| --- | --- | --- | --- |
| Six pages in turn, 1 in flight | 75.8 requests/s, P50 8.84 ms, 52 KB each | 75.0 to 75.5, P50 9.10 ms, 8.5 KB | 72.8 to 73.3, P50 9.12 to 9.15 ms, 8.5 KB |
| Six pages in turn, 2 in flight | 95.4 to 98.0, P50 13.7 to 13.9 ms | 95.2 to 97.3, P50 13.9 to 14.0 ms | 95.4, P50 14.1 ms |
| Navigation data of a list, 64 in flight | 7,852 to 7,860, 6,632 bytes | 7,368 to 7,448, 1,227 bytes | 6,934 to 6,987, 1,258 bytes |
| Navigation data of an order, 64 in flight | 12,880 to 12,920, 1,350 bytes | 11,268 to 11,280, 739 bytes | 10,677 to 10,694, 737 bytes |
| Navigation data of the stats, 64 in flight | 8,077 to 8,280, 2,947 bytes | 7,601 to 7,622, 777 bytes | 7,372 to 7,380, 734 bytes |
| Cached order page, 1 in flight | 6,076 to 6,163, P50 0.15 ms, 39,412 bytes | 6,900 to 6,903, P50 0.14 ms, 8,796 bytes | 6,780 to 6,854, P50 0.14 ms, 8,502 bytes |
| Cached order page, 64 in flight | 10,812 to 10,974, P99 15.0 ms | 12,813 to 13,044, P99 12.5 to 12.7 ms | 12,716 to 12,927, P99 12.7 to 12.9 ms |
| Largest chunk of the browser bundle, 64 in flight | 7,039 to 7,300, 456,594 bytes | the `.gz` file: 14,958 to 15,287, 147,331 bytes | the same `.gz` file |

- For pages, the three encodings stay within 4% of each other, and pages go out about 6 times smaller.
- Navigation data is cheap to answer, so compressing it shows: 6% to 17% fewer requests a second on a saturated core, for answers 1.8 to 5.4 times smaller.
- A cache hit for a client that takes gzip sends the gzip form the cache stored with the page, so it takes less CPU than a hit on HTML, since there are fewer bytes to write. The render memo keeps that one form alone, made once when the page is made, and `ssr.memo_size` counts the bytes it keeps, so a page of the shop takes about a fifth of its HTML. A client that takes no compression gets the HTML unzipped as it is written, a few hundredths of a millisecond more, and a client that prefers zstd gets zstd made from the stored page as it is written, a few tenths more.
- What it costs, on the Mac with the shop and one VM, `compare measure` with reads and writes, 3 rounds of 10 seconds, `ssr.memo_size` 64 MiB. The Mac had other work running, so read the ranges, not the middles:

  | | Hit P50 | Hit P99 | Miss P50, with writes | Peak RSS, reads | Peak RSS, writes |
  | --- | --- | --- | --- | --- | --- |
  | `server.compress` off | 0.27 ms | 8.1 to 10.5 ms | 7.0 to 11.0 ms | 176 to 185 MiB | 177 to 184 MiB |
  | on, client takes no compression | 0.33 to 0.34 ms | 8.3 to 12.9 ms | 7.3 to 8.0 ms | 79 to 91 MiB | 95 to 135 MiB |
  | on, client sends gzip | 0.15 to 0.18 ms | 8.9 to 11.8 ms | 7.7 to 8.1 ms | 81 to 88 MiB | 95 to 115 MiB |
  | on, client sends only zstd | 0.49 to 0.59 ms | 9.9 to 12.4 ms | 7.7 to 16.5 ms | 82 to 88 MiB | 103 to 126 MiB |

  Compressing the page once on a miss costs about 0.1 ms of a 7.3 ms miss. With the cache full of old versions, the program takes about 60 MiB less than with compression off, and the live heap of the cache stays within `ssr.memo_size`.
- The bundle sent as its `.gz` file answers about 2 times the requests a second of the file itself, since there are fewer bytes to write.

## Content-Security-Policy

With `server.csp` on, Go takes the marks out of each page the VM renders and hashes the scripts and styles they mark (see [Content-Security-Policy](../build-and-deploy/headers-and-origins.md#content-security-policy)). `BenchmarkTakeMarks` in `internal/ssr`, a page of 140 KB with five marked elements, one of them holding 6 KB of data, takes about 31 µs on the Apple M4, most of it one more copy of the page and the search for the nonce. A render of a workbench page of the shop takes tens of milliseconds on one core, so this is about 0.1% of a render. A hit of the render memo keeps the header with the page and costs nothing more. With `server.csp` off a render does none of it.

## Measuring again

[Testing](../internals/testing.md#performance-comparisons) has the commands for the render benchmark and VM memory, [Reading BenchmarkShopParallel](../internals/testing.md#reading-benchmarkshopparallel) how to check that several VMs still scale. Rules that keep numbers comparable:

- Compare on the same machine, alternating between the old and new build, round after round. Only ratios from the same rounds compare: a busy machine can change absolute times several times over.
- Pin each run to one core and keep its hyperthread sibling idle. On Linux, `/sys/devices/system/cpu/cpuN/topology/thread_siblings_list` names the sibling. Note the load of the machine during each round, and run again when other work used more than about 10% of the CPU.
- Compare the HTML of every page between the two builds. The router writes the time of the render into each match (`u:` followed by 13 digits), so mask that first.
- A benchmark with one VM cannot see contention between VMs. For a change near memory allocation, also render with several VMs at once and read the mutex profile.

Whole requests: build `examples/shop`, start `bin/shop --server-addr 127.0.0.1:0 --ssr-memo-size 0` with `SHOP_OPEN=1` in its environment, pinned to some cores with `taskset`, and load it from another physical core with as many requests in flight as VMs. Warm up for a few seconds before each run, and for the scaling curve pin the service to as many CPUs as VMs.

Next.js and TanStack Start: `go run ./test/compare/cmd/compare measure` builds the apps and runs this method with the cores as flags (see [Testing](../internals/testing.md#comparison-with-nextjs-and-tanstack-start-testcompare)).

Node: copy the same `.tifa/dist/ssr.js` to `ssr.mjs` and load it with `import()`, since the bundle is an ES module, render the same inputs, warm up for several hundred renders, and run once with JIT and once with `--jitless` on the same core as the QuickJS benchmark. Before the import, make the getters Node has on `globalThis`, such as `crypto` and `navigator`, plain values, since the bundle assigns them, and add `Iterator.concat`, which TanStack Router calls and Node 24.13 lacks. To find what to change next, compare the time each function takes in QuickJS with the time it takes in Node with `--jitless`: a function far slower than the average ratio is a candidate.
