---
summary: 'How Tifa works inside: which package does what, the path of a request from HTTP to HTML and of a navigation in the browser, what `tifa build` and `tifa dev` do step by step, how the pool of JavaScript VMs is kept healthy, and how the render memo works with the Cache-Control of a page with `Cache`'
audience: dev
order: 1
read_when:
  - Starting to work on Tifa itself and looking for the package that owns a behavior
  - Tracing a request, a render or a memo hit through the code
  - Changing the order of steps in a request, in `tifa build` or in `tifa dev`
  - Changing internal/ssr or the render memo
  - Answering why a page is slow, stale or rendered twice
---

# How Tifa works inside

This page is for someone who wants to understand Tifa or change it. To write an app, start with [Folders, routes and static files](../start/app.md). The diagrams show the steps in order, and each one names the package that does the work.

## The parts

A built Tifa app is one executable. Inside it, Go answers every request and calls JavaScript only to turn data into HTML.

```mermaid
flowchart LR
  B["Browser"]
  subgraph P["The executable"]
    G["Go: routes, hooks, Load, render memo (server, internal/core)"]
    V["VM pool: ssr.js in beastjs (internal/ssr)"]
    S["Embedded files: assets, public, content"]
  end
  B -- "HTTP" --> G
  G -- "URL and data of the Loads" --> V
  V -- "HTML" --> G
  G -- "static files" --> S
  G -- "HTML, JSON" --> B
```

| Package | What it owns |
| --- | --- |
| `tifa`, `tifatest`, `content` | The public API. `tifa` defines its own types, so `go doc` and pkg.go.dev show their fields and methods: `tifa.Ctx` is `type Ctx core.Ctx`, whose methods call those of `internal/core`, and the server converts between the two pointers for free. `tifatest` makes a `Ctx` for tests |
| `internal/core` | The state of a request behind `tifa.Ctx` and the functions the server builds and reads it with, the errors of a client mistake (turned into `tifa.Error` where they leave), the JSON rules, sessions and the session store, the render clock |
| `server` | The HTTP server: routing, `OnRequest`, page and data requests, the render memo, compression, HTTPS, cross-site check, graceful stop |
| `internal/ssr` | The pool of [beastjs](https://github.com/liustack/beastjs) VMs and the render call |
| `internal/config` | Settings: sources, flags, values and their errors |
| `internal/analyze` | Static analysis of the app's Go code into the route manifest |
| `internal/codegen` | Writes `.tifa/`: the Go main, the route registration, the TypeScript route tree |
| `internal/bundle` | Runs the app's Vite on Node and builds `dist/` |
| `internal/devserver` | The core of `tifa dev`: watching, rebuilding, restarting, proxying |
| `internal/content`, `internal/deverrors`, `internal/testproc` | Content collections, the errors `tifa errors` prints, and the programs tests start |
| `js/runtime` | The TypeScript that runs in the VM and the browser: router, hydration, `tifa/client` |
| `js/vite`, `js/host` | The Vite plugin, and the polyfills the VM needs (crypto, base64, structuredClone and so on) |
| `cmd/tifa` | The command line: `new`, `build`, `dev`, `check`, `routes`, `errors`, `docs` |

## The path of a request

`server.Main` starts the program in this order: read the settings, register the routes, load the content, compile `ssr.js` and prewarm the VMs, run `OnStart`, then listen. A bundle that does not load stops the start, so a broken build never answers a request.

Every request goes through `server.route`:

```mermaid
flowchart TD
  R["Request"] --> W["Handler set with tifa.SetHTTPHandler"]
  W --> Z["Compression (gzhttp), when server.compress is on"]
  Z --> X{"Cross-site write?"}
  X -- "yes" --> F403["403"]
  X -- "no" --> ST{"A file under /assets/ or public/?"}
  ST -- "yes" --> FILE["Send the file"]
  ST -- "no" --> SS["Split the _tifa parameter off the URL"]
  SS --> M["Match the route (ServeMux)"]
  M --> SE["Read the session from the cookie"]
  SE --> OR["OnRequest, if the app has one"]
  OR --> H{"What matched?"}
  H -- "a method handler" --> MH["Decode the input, Validate, run the handler"]
  H -- "a page" --> PH["Page handler, see below"]
  H -- "nothing" --> NF["Run the Layouts the 404 shows inside"]
  MH --> E["An error goes to classify: redirect, ErrNotFound, tifa.Error, else OnError"]
  PH --> E
  NF --> E
```

- `next(c)` in `OnRequest` is the step from `OnRequest` to the route. A route error comes back out through `next`, and the server turns it into an answer only after `OnRequest` returns.
- The request of a page with `Cache` is made anonymous before the session is read, so none of the later steps see a cookie.
- A call from a page of an older build gets 409 before the handler runs.

### What a page handler does

```mermaid
flowchart TD
  P["Page GET"] --> D{"Has _tifa in the URL?"}
  D -- "yes" --> DR["Run only the listed Loads, answer JSON by route"]
  D -- "no" --> L["Run every Load of the chain at once"]
  L --> S{"SSR is false?"}
  S -- "yes" --> DO["Answer a small document with the data"]
  S -- "no" --> RP["Render the page (renderPage)"]
```

`renderPage` makes the input of the VM from the results of the `Load`s, computes the ETag from it, and answers 304 when `If-None-Match` matches. Otherwise it asks the render memo, which renders in the VM pool on a miss. Data goes to the VM as text, and the pool fills it into the page after the VM is free again, so the VM does not copy large JSON. With `server.csp` the render marks the scripts and styles it writes with the nonce of the render, and the pool takes the marks out again and hashes those elements, so the page goes out with a policy that lets only them run (see [Content-Security-Policy](../build-and-deploy/headers-and-origins.md#content-security-policy)).

When a render fails, the server renders again with the error in place of the page (`rescue` in `server/page.go`). If that fails too, Go writes a plain error page. Requests for the same input with the same error share these renders. Outside `tifa dev`, the memo remembers a render that a component or the memory limit failed, and the answer that shows its error, for 5 seconds (`failMemory` in `server/memo.go`, at most 256 of them and 8 MiB of pages), so a page that fails for every request does not render and replace a VM on every request.

### Navigation in the browser

After the first page, TanStack Router takes over. It asks Go for data only, never for HTML:

```mermaid
sequenceDiagram
  participant U as User
  participant R as Router in the browser
  participant S as server
  U->>R: Click a link
  R->>R: Load the route chunks for the new page
  R->>S: GET page URL with _tifa=build.digits
  S->>S: Read the session, run OnRequest
  S->>S: Run only the Loads whose digit is 1
  S-->>R: JSON with routes and session
  R->>R: Render the new page with the data
```

The digits have one place per `Load` or `Layout` on the chain of the URL, and a `1` asks for that one. Data the router still holds is not asked for again. If the build in `_tifa` is not the build of the server, the server answers 409 and the browser reloads the page once. See [Data protocol](../reference/data-protocol.md#data-protocol).

## What `tifa build` does

`tifa build` (`cmd/tifa/build.go`) runs four steps. Nothing in them runs the app's Go code.

```mermaid
flowchart LR
  A["Analyze (internal/analyze)"] --> G["Generate (internal/codegen)"]
  G --> V["Bundle (internal/bundle)"]
  V --> B["go build"]
  A -. "route manifest" .-> G
  G -. ".tifa/*.go, *.ts" .-> V
  V -. ".tifa/dist: assets, ssr.js, build.json" .-> B
  B --> E["bin/app: one executable"]
```

1. **Analyze.** `analyze.Analyze` loads the app with `golang.org/x/tools/go/packages`, type checks it, and reads the conventions from the syntax tree and the types: the folders, the `Load`, `Layout` and handler signatures, the constants, the hooks, the session type, `content.go`. It collects every rule violation and prints them all with `file:line`. Static analysis only reads, so a failed analysis leaves no `.tifa/` behind.
2. **Generate.** `codegen.Generate` turns the manifest into files in `.tifa/`: `main.go`, which calls `server.Main`, and `tifaapp/app.go`, the application table that the main and the tests of the app use (the Go side), and `routes.tsx`, the `route.gen.ts` modules, `server.ts` and `client.ts` (the TypeScript side). The same manifest gives the same bytes, so unchanged files are not rewritten.
3. **Bundle.** `bundle.App` starts one Node process that runs the app's own Vite with the Tifa plugin from `js/vite`. It builds the browser bundle (split per route, content hashed, with `.gz` files) and then the SSR bundle `ssr.js`, which knows the tags of the browser bundle. It also copies `public/` and writes `build.json` with the build ID. An app without pages skips this step and needs no Node.
4. **go build.** `CGO_ENABLED=0 go build` compiles `.tifa/`, which embeds `dist/` with `//go:embed`.

Each program compiles `ssr.js` into bytecode once at start, and every VM loads that bytecode (`ssr.NewPool`).

## What `tifa dev` does

`tifa dev` runs the same four steps, but keeps the pieces running between changes.

```mermaid
flowchart TD
  BR["Browser"] --> PX["tifa dev proxy (internal/devserver)"]
  PX -- "pages, data, calls" --> APP["The app: server.DevMain"]
  PX -- "/__tifa/vite/, HMR" --> VT["Vite dev server on Node"]
  FS["File watcher"] --> CH{"What changed?"}
  CH -- "front end file" --> BN["Bring the ssr modules up to date"]
  BN -- "POST /__tifa/dev/reload" --> APP
  VT -- "hot update" --> BR
  CH -- "Go file or route change" --> RB["Analyze, generate, bundle, go build"]
  RB --> RS["Restart the app"]
  RS --> APP
  RS -- "SSE reload" --> BR
```

- The browser talks only to the proxy. It sends module and hot update requests to Vite, and everything else to the app.
- A front end change updates open pages through Vite. `tifa dev` also runs the bundle step, and the running app takes the changed modules in place without a restart, so `OnStart` does not run again (see the module runner below). With `dev.ssr: bundle` the step rebuilds `ssr.js` and the app loads it in place: an `ssr.js` and source map that are byte for byte the ones the app runs keep the VM pool. An edit of a plain stylesheet skips the step: the server render holds no CSS, and Vite's dev server checks the stylesheets instead.
- With `dev.ssr: runner`, the default (`--ssr` of `tifa dev` for one run, see `devSSR` in `cmd/tifa/dev.go`), the bundle step builds no `ssr.js`. Op `ssrGraph` of the driver drops the modules of the changed files from the ssr environment of Vite's dev server, transforms every module the server render reaches from `.tifa/server.ts`, so an error fails the step as the SSR build does, waits until the dependency optimizer is idle, and answers with the modules whose code changed. When `package.json`, a lockfile or the records a package manager keeps in `node_modules` changed since the optimizers last ran, it first restarts the dev server with them forced to run again, since Vite reads the lockfile only as its dev server starts and the VMs import the packages from what the optimizer made of them. `build.json` then has a `dev` field: the address and token of a small HTTP endpoint of the driver, the epoch (restarts of the dev server and the `browserHash` of the optimizer), the count of bundle steps and the changed modules. `server.DevMain` makes a dev pool (`ssr.NewDevPool`, `internal/ssr/devvm.go`) whose VMs run `vite/module-runner` and import the modules through that endpoint. Before a render, and right after a reload, a VM drops the changed modules and every module that imports them, then imports the entry again. A VM loaded under another epoch, one whose answers named two epochs, or one further behind than the pool remembers, is replaced. When `ssr.Pool.Update` cannot bring a VM to an update, an error a module throws as it is imported, the renders keep the update before, as the front end served keeps its build, and the VM that failed drops those modules again with the next update. Every load of a dev VM has the time limit of a first load. Only dev VMs get the two functions that reach the dev server. `server.Main` never makes a dev pool. `tifatest.StartPages` does, for the `.tifa/dist` such a tifa dev wrote: its pages render through the running tifa dev, and once tifa dev stopped the test fails and says to keep it running or to run `tifa build`.
- A Go change, or a change of the routes, runs the steps it needs and restarts the app. `.tifa/` content decides whether the route manifest changed, so a change inside a function body skips generation and bundling.
- A failed step keeps the running app, and the error shows in the terminal and on the page. `tifa errors` prints the same errors.
- The app under `tifa dev` stops when `tifa dev` ends, because it reads a pipe that `tifa dev` holds (`--lifeline-fd`).

The full table of changes and steps is in [What each change triggers](../build-and-deploy/dev-reloads.md#what-each-change-triggers).

## The VM pool

`ssr.NewPool` loads up to 4 VMs before the program listens (1 under `tifa dev`), and the pool loads more, one at a time, while every VM is busy and renders wait, up to `ssr.vms`. Loaded VMs stay. A VM renders one page at a time.

```mermaid
stateDiagram-v2
  [*] --> Idle: loaded at start, or while renders wait
  Idle --> Rendering: a render takes it
  Rendering --> Collecting: render ended normally
  Collecting --> Idle: garbage collected between renders
  Rendering --> Retired: exception, timeout, memory limit or panic
  Retired --> Idle: a fresh VM from the same bytecode, loaded in the background
  Idle --> Retired: grown too large, a spare is loaded first
```

- A render takes the idle VM that came back last, so with little traffic the same warm VMs render. With none idle it waits, and gets the next VM that comes back, first come first served. At most `ssr.queue_limit` renders wait, one more while a VM loads to grow the pool, each for up to `ssr.wait_timeout`. The first limit reached returns `tifa.ErrSSRBusy`, and the server answers 503.
- A render that ends normally returns its VM. A young garbage collection runs between renders, a full one now and then, and a VM that sat idle gives its free memory back to the system. The callbacks of a `FinalizationRegistry` that a collection queues run right after it, before the VM renders again, and one that throws retires the VM.
- A render that fails in any way, or runs past `ssr.timeout`, or uses up `ssr.vm_memory`, retires its VM. Stopping a render halfway leaves the VM in an unknown state, so it is closed. A new VM loads in the background, retried with a growing delay, and the pool keeps its size. Only the VMs the program starts with load under a time limit (a minute, against a bundle whose top level code never ends). A VM that replaces one has none, since the bundle has loaded already: on a machine short of CPU a load can take longer than a minute, and a limit threw the work away on every try, which left the pool with no VM until the load eased. Stopping the program interrupts a load still running.
- A render that ends in a redirect (the router rewrote the URL) is an answer and keeps its VM.
- A VM that holds more than half of `ssr.vm_memory` after a collection is replaced, with the spare loaded before the old one leaves, so renders never lose capacity. If the fresh VM grows past that within 2,048 renders too, the pool logs that `ssr.vm_memory` is too low and waits before it replaces a grown VM again.
- Page code cannot catch a timeout or a memory error. No `catch` or `finally` runs for it.

See [Performance](../reference/performance.md) for sizing and [Tune rendering and long requests](../build-and-deploy/tuning.md#render-queue) for the queue.

## The render memo

The memo is an LRU of `ssr.memo_size` bytes.

```mermaid
flowchart TD
  Q["Page GET"] --> LD["Run the Loads"]
  LD --> ET{"ETag matches If-None-Match?"}
  ET -- "yes" --> N304["304 without a render"]
  ET -- "no" --> RC{"Render memo has the HTML?"}
  RC -- "yes" --> RH["Send it (X-Tifa-Render: memo)"]
  RC -- "no" --> FL{"Same render already running?"}
  FL -- "yes" --> SH["Wait for it (shared)"]
  FL -- "no" --> VMR["Render in a VM (vm), keep the HTML"]
```

- **Render memo** ([details](../reference/memo.md)). The key is a hash of the build ID, the SSR bundle, the path with the query parameters the `Load`s read, the data of every `Load`, the module preloads, the language of the page and its versions in other languages, the session the browser gets and the policy of `server.csp`. The head of the matched routes needs no part of its own: it is made from the data and the URL. `TestRenderKeyCoversEveryFieldOfTheInput` fails when a field of `ssr.Input` is in neither the key nor its list of fields that cannot change the HTML. The same key always gives the same HTML, so a hit skips the VM. Each request still runs `OnRequest` and its `Load`s, so data is never stale. The page is kept in one form: gzip with `server.compress` on, HTML otherwise.
- **Shared renders.** Requests that miss the same key at the same time wait for one render, even when `ssr.memo_size` is 0. The render runs in a goroutine that belongs to none of them, so one client leaving does not cancel it.
- **ETag.** It is a hash of the same things as the render key. A matching `If-None-Match` is answered before the memo is asked. The ETag saves the transfer to a browser, and the memo saves the render for everyone else.
- **Pages with `Cache`.** The memo is all Tifa keeps for them. The request is made anonymous (`anonymize`), the Loads run on every request, and once they are done the Cache-Control for shared caches is set (`setShared`), unless OnRequest, a Load or a Layout made the answer private. A CDN in front holds the page, not Tifa.
- `tifa.Stats` reads the counts of the pool and of the memo. Renders and memo lookups count with atomics, under no new lock. It also reads `runtime/metrics` and calls the functions of `tifa.AddStats` at once, each with a one-second deadline (`core.ReadSections`). Those are kept beside the wiring of `OnStart` and cleared before `OnStart` and when the server stops (`core.StartStats`).

Rules for apps are in [SSR and cache](../pages-and-data/ssr-and-cache.md#ssr-and-cache) and [Cache for CDNs](../pages-and-data/ssr-and-cache.md#cache-for-cdns). The answers Tifa sends for each case are in [Page requests](../reference/page-requests.md#page-requests).
