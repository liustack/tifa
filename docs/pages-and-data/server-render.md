---
summary: 'Server rendering in a Tifa app: what the server render has and lacks (beastjs), `window is not defined`, hydration errors, Intl and Temporal'
description: 'Fix "window is not defined" and "Hydration failed" in a server-rendered React page, and know which browser and Node APIs the Go server render has.'
audience: app
order: 12
read_when:
  - A page fails with `window is not defined` or `document is not defined`, or the browser logs `Hydration failed because the initial UI does not match`
  - A page fails to render on the server or does not hydrate, and you want to know which browser APIs and library features the server has
  - A component shows nothing until the browser draws it, such as a chart or a map, and you wonder whether to render it on the server
  - Formatting numbers or dates in a page, or `tifa dev` warns about an Intl call
  - Using Temporal, or a hydration mismatch shows in a date or a time
  - 'A `tifa dev` warning says the server render read the time or a random number'
  - A package breaks on the server with a message about a Node module, a top-level await or strict mode
  - Keeping state at the top level of a module, or a store or cache that sees another visitor's data
---

# Server rendering and hydration errors

A page that uses `window` or `document` while it renders on the server fails with `window is not defined` or `document is not defined` (in Tifa the engine words it `ReferenceError: 'window' is not defined`). A page whose first render in the browser differs from the HTML the server wrote makes React report "Hydration failed because the initial UI does not match what was rendered on the server" (React 19 words it "Hydration failed because the server rendered HTML didn't match the client"). Below you find what the server render has and lacks, and how to fix both.

## Fix `window is not defined` and `document is not defined`

The server render runs in a VM with no browser, so `window`, `document`, `navigator` and `localStorage` do not exist there. A component that reads one while it renders makes the render fail. Under `tifa dev` the 500 page shows the error and the line of your source, and a built program answers a plain 500 page without the error text. Use them in `useEffect` or in an event handler, or load the component with `clientOnly` or from a `.client.tsx` file (see [Components that draw only in the browser](#components-that-draw-only-in-the-browser)). Packages that draw maps, rich text editors or PDFs, such as leaflet (react-leaflet), quill (react-quill) and pdf.js (react-pdf), read `window` or `document` as soon as they load: import them only from a `.client.tsx` file. The full list of what the VM has and lacks is in [What the server render has](#what-the-server-render-has).

## Hydration failed because the initial UI does not match

React reports this in the browser when the first render there gives other HTML than the server wrote. In a Tifa page the usual causes are text that depends on the time zone or the language of the browser, the current time, a random value, and a component that draws something else in the browser. [Formatting so hydration matches](#formatting-so-hydration-matches) shows how to make dates and numbers match, and [Components that draw only in the browser](#components-that-draw-only-in-the-browser) how to keep a browser-only component out of the server render. `tifa dev` warns about the calls that cause a mismatch (see [Warnings in `tifa dev`](#warnings-in-tifa-dev)). A browser extension that changes the HTML before React loads gives the same message.

Hooks that read the browser in their first render give one answer on the server and another in the browser: screen size, media queries, `localStorage`, the device or the theme, as in usehooks-ts, react-use, react-responsive, react-device-detect and next-themes. With usehooks-ts, pass `initializeWithValue: false`: the first render in the browser then matches the server, and the hook updates right after hydration. For the others, show what depends on them only after the page has hydrated, for example when `useSyncExternalStore(() => () => {}, () => true, () => false)` is true, or put it in a `.client.tsx` component.

## What the server render has

Pages render on the server in a VM of beastjs (the pure Go JavaScript engine Tifa renders with), not in Node or a browser. The VM has the JavaScript language itself, `Proxy`, `WeakRef`, `FinalizationRegistry` and `new Function` included, and these:

- `URL` and `URLSearchParams`, the whole standard, parsed in Go by the engine. Hosts go through UTS 46 with its Bidi and joiner checks, as in a browser. A URL has no properties of its own, an invalid one throws `TypeError: Failed to construct 'URL': Invalid URL`, and `URL.createObjectURL` and `URL.revokeObjectURL` are missing, as there is no `Blob`.
- `TextEncoder`, `TextDecoder`, `AbortController`, `Headers`, `Response` and `queueMicrotask`. `TextDecoder` knows UTF-8 and windows-1252, which `ascii`, `latin1` and `iso-8859-1` also name: another encoding, such as `new TextDecoder('shift_jis')`, throws a `RangeError`.
- `atob` and `btoa` for Base64 binary strings, and `DOMException` for Web API errors. `btoa` rejects characters above U+00FF.
- `performance.now()` and `performance.timeOrigin`, and nothing else of `performance`. `timeOrigin` is `Date.now()` when the VM loaded the host code. `now()` is the milliseconds since then, as a number, and never smaller than the value the last call returned. Both read the `Date.now` the VM had at load, so a page that replaces `Date.now` does not change them, and they follow a render clock set with `tifa.WithRenderClock`. A `performance` the VM already has stays.
- `crypto.getRandomValues` fills integer typed arrays in place, up to 65,536 bytes per call. Views on shared or resizable buffers throw `TypeError` before element type or quota checks. `crypto.randomUUID` makes version 4 UUIDs. Both read fresh bytes from Go's `crypto/rand`, including during module loading. There is no random byte pool. This host operation can read the OS entropy source. It does not expose file or network access to application code. Keep random values out of hydrated HTML, just as with `Math.random`.
- `structuredClone` preserves cycles and shared references in primitives, objects, arrays, Date, RegExp, Map, Set, errors (including cause and AggregateError), ArrayBuffer, typed arrays, DataView and boxed primitives. Buffers are copied, including resizable buffers. Views on resizable ArrayBuffers throw `DataCloneError`, whether their length is fixed or tracks the buffer. Functions, symbols and weak collections throw `DataCloneError`. Promise, FinalizationRegistry, native iterators and unsupported host objects are rejected by their prototype chain. Removing or replacing that chain can make these values look like ordinary objects, so only their enumerable own properties are copied. Unlike supported built-ins identified by intrinsic brand checks, these types cannot always be recognized in pure JS. Unlike browsers, transparent proxies of ordinary objects or arrays are cloned through their traps as ordinary objects or arrays. Objects that only imitate a supported built-in prototype are rejected. SharedArrayBuffer and nonempty transfer lists are unsupported and throw `DataCloneError`. An empty transfer list is allowed. Custom prototypes, accessors and property attributes are not preserved, and only enumerable own string keys of ordinary objects and arrays are copied.
- `AsyncLocalStorage`, as a global and as an export of `node:async_hooks` with `AsyncResource`, as Cloudflare Workers has them: `run`, `exit`, `getStore`, `AsyncLocalStorage.bind` and `AsyncLocalStorage.snapshot`, without `enterWith` and `disable`. A store follows `await` and promise callbacks, so a package that keeps the state of a request in one works. There are no timers or events for it to follow.
- `Intl` and the `toLocale*` methods, see [Intl in server rendering](#intl-in-server-rendering).
- `Temporal` and `Date.prototype.toTemporalInstant`, see [Temporal in server rendering](#temporal-in-server-rendering).
- `console`. `log`, `info`, `debug` and `warn` print nothing in a built program, and under [`tifa dev`](#console-in-tifa-dev) they print to its log. `error` and a failed `assert` throw in both, so the render fails with their message. `table`, `dir`, `group`, `groupCollapsed`, `groupEnd`, `time`, `timeEnd`, `timeLog`, `count`, `countReset` and `trace` exist and do nothing, except that under `tifa dev` `table`, `dir` and `group` print as `log`.
- `setTimeout` and `setInterval`, which register nothing. A render ends when its microtasks run out and never waits for time, so a callback never runs on the server. Each call returns a new id, and `clearTimeout` and `clearInterval` do nothing. Packages that set timers while they render, such as nanostores, react-virtuoso and @tiptap/react, or keep `setTimeout` when they load, such as gsap and @splidejs/react-splide, render without errors, but their animations, sliders, lists and editors start only in the browser. Load components built on them with `clientOnly` from a `.client.tsx` file (see [Components that draw only in the browser](#components-that-draw-only-in-the-browser)). Under `tifa dev` a timer your code sets while rendering logs a warning, see [Warnings in `tifa dev`](#warnings-in-tifa-dev).
- `Date.now()` and `Math.random()`. They work, but their values must not reach the HTML, see [SSR and cache](ssr-and-cache.md#ssr-and-cache).

It does not have:

- `requestAnimationFrame`, `cancelAnimationFrame` and `requestIdleCallback`.
- The rest of `performance` (beyond `now()` and `timeOrigin`) and `crypto.subtle`.
- The browser: `window`, `document`, `navigator`, `self`, `location`, `localStorage`, `matchMedia`, `ResizeObserver`, `Event`, `Blob`, `FormData` and the like.
- I/O: `fetch`, `XMLHttpRequest`, `WebSocket`, `require`, `process`, `Buffer`. The build replaces `process.env.NODE_ENV` in the bundle, so code that reads only that works.

React does not run effects on the server, so code that uses these in `useEffect`, `useLayoutEffect` or event handlers is fine. Code that uses them while rendering fails the render. Code that uses them at the top level of a module fails when that module runs (see [When a module's top-level code runs](#when-a-modules-top-level-code-runs)): in the root Layout the server does not start, in a page only that page answers 500. Check with `typeof` first, use them in an effect, or move the component into a `.client.tsx` file.

### When a module's top-level code runs

Each VM runs the code at the top level of a module once, at one of two times:

- When the VM loads: the root Layout, every page or Layout that exports `head`, and every module they import. An error there stops the VM from loading, so the server does not start, and the error names the place in your source.
- The first time one of its pages renders in that VM: every other page and Layout, and the modules only they import. An error there fails that render, so the page answers 500 while the rest of the site works. The next render of the page in that VM runs the module again and fails the same way.

So a package that touches `window` or calls a missing API while it loads breaks only the pages that import it, unless the root Layout imports it.

### Top-level await and strict mode

The SSR bundle is one ES module, and a module in it, of the app or of an npm package, may use top-level `await`: the code that imports it waits for it. No timer fires in the VM and it does no I/O, so such an `await` must settle with promises alone, as `await import('./mod')` of a module in the bundle does. One that waits for a timer or a request never settles. In a module that runs when the VM loads, the server does not start: the VM fails to load with the error that the module's top-level await is still pending. In a module that runs with its page, that page fails with the error that the render left unresolved work.

As a module, the whole bundle runs in strict mode, as the browser bundle does. A package that works only outside strict mode fails on the server too. Syntax that only sloppy mode allows, such as a `with` statement, two parameters with the same name or an assignment to `eval`, fails `tifa build` with the place in the source file: the build compiles the SSR bundle as the server does, without running it. Under `tifa dev` the same error shows when the app loads the rebuilt bundle. What strict mode stops only as the code runs throws there: assigning to a variable that was never declared throws a `ReferenceError`, and reading `arguments.callee` a `TypeError`.

### Packages that import Node modules

A package may import a Node module, such as `node:fs` or `node:path`, for code that runs only on Node. The server has no Node modules, but the import does not stop the app: each name it imports is a stand-in that throws when a render uses it, by calling it, constructing it or reading one of its properties. `tifa build` lists the Node modules left in the SSR bundle with the packages that import them. The list is a hint, as a page that never reaches that code renders. A module that only an `import()` reaches runs only when that import runs.

When a render uses a stand-in, the error names the export, the module, the package and the place in its source. One used at the top level of a module fails when that module runs, see [When a module's top-level code runs](#when-a-modules-top-level-code-runs). Then import the package from a `.client.tsx` file, or use a build of it that does not need Node, as many packages have for the browser or for workers. A `require` of a Node module stays a `require`, which the server does not have, and the build warns of it the same way. `AsyncLocalStorage` and `AsyncResource` of `node:async_hooks` are not stand-ins, see above.

The SSR bundle takes the main file of a package, not its browser file, since browser files often read `window` or `self`. Most main files work on the server, but a few are written for Node and read `Buffer`, `process` or `require` with no import the build could list:

- nanoid: `nanoid()` reads `Buffer` and the `crypto` of Node, so calling it while rendering fails. An id made in the render would differ in the browser anyway: make it in `Load`, or use React's `useId`.
- picocolors, which postcss and so sanitize-html import, reads `process` while it loads.
- debug 2, which react-youtube and other older packages import, calls `require` while it loads. debug 4 works.
- @react-pdf/renderer: its packages read `Buffer` while they make a PDF. Load the component that uses it, such as `PDFDownloadLink`, with `clientOnly` from a `.client.tsx` file: the PDF is then made in the browser.

Import such a package from a `.client.tsx` file, or do its work in Go in `Load`.

### Components that wait

A component may suspend on work that promises settle by themselves: a `React.lazy` component whose module is in the bundle, as `lazy(() => import('./panel'))` is, or `use` of a promise made from what the page already has. The server waits for it and writes the page whole, with no fallback in the HTML, as the browser shows it once everything has loaded.

No timer fires on the server and it does no I/O, so it waits only while promise jobs are left. A component that waits for a timer or a request never gets there: the render fails with the error that a component suspended and never settled. Give the page that data with `Load`, or render the component in the browser only. A page that does not suspend renders in one pass, as it did before.

### What one render leaves for the next

A VM is loaded once and then renders one page after another, one at a time. What a module keeps at its top level stays between renders: variables, caches, closures and the state of libraries, such as a store created outside a component. The next render in that VM sees it, whichever user it is for. Each of the `ssr.vms` VMs has its own copy, and a VM that is replaced (after an error, a timeout, running out of memory or growing too much) starts again from a fresh load. A Node server keeps module state for the life of the process in the same way.

So keep data of a request or a user out of module scope: create stores, query clients and the like inside a component or a provider, for example with `useState(() => createStore())`. A module-level cache is fine when what it holds is the same for every request, such as a formatter or a parsed constant.

### Libraries that render differently on the server

Some libraries do part of their work in effects, so the server renders less than the browser shows later. The page still hydrates without errors when it is written like this:

- react-spring: do not pass `from` to `useSpring`, and give `useTransition` `initial: null`. The first render, on the server and in the browser, then shows the final value, and only later changes animate.
- react-hook-form: write the fields with `Controller`. The server writes the value of a controlled field into the HTML, a field from `register` gets its value only after hydration. Keep the submit button disabled until the page has hydrated, for example with `useSyncExternalStore(() => () => {}, () => true, () => false)`, so that Enter before hydration does not send the form as a plain HTML form.
- Radix Select (the shadcn Select): the label of the chosen item moves into the trigger only after hydration. When the field has a value, pass the label as the children of `SelectValue`, or the server renders an empty button. Without a value the placeholder renders as usual.
- recharts 3 renders only its empty wrapper on the server and draws after hydration. Give the chart box a fixed height so the page does not jump, and show the key numbers as text too. To keep the chart out of the server render altogether, see [Components that draw only in the browser](#components-that-draw-only-in-the-browser).

### Components that draw only in the browser

Some components show nothing on the server: they measure their box, draw on a canvas, or wait for an effect before they render their content. The server writes an empty box or a loading state, and the browser replaces it after hydration. Such a component still costs its full price on the server: its code is in the SSR bundle, every VM loads it, and every render of the page runs it.

Load a component like that with `clientOnly`, with a placeholder of the same size. To tell whether a component qualifies, look at the HTML the server writes for it (view the page source). If it is an empty box, a loading state or markup the browser throws away, the server gains nothing from rendering it. Text that people should see before the scripts run, or that search engines should read, such as the key numbers behind a chart, belongs in the server render: write it next to the component as plain text.

```tsx
import { clientOnly } from 'tifa/client'
import { page } from './route.gen'

// sales-chart.client.tsx default-exports the chart.
const SalesChart = clientOnly(() => import('./sales-chart.client'), <div className="h-64 w-full" />)

export default function StatsPage() {
  const { days } = page.useLoaderData()
  return <SalesChart days={days} />
}
```

- The `.client.tsx` file default-exports the component, and props pass through as usual.
- The server and the hydration both render the placeholder, so the page hydrates without errors. Then the browser loads the module and shows the component. Give the placeholder the size the component will take, so the page does not move.
- Nothing the `.client.tsx` file imports reaches the SSR bundle. In the browser it is a chunk of its own, fetched the first time the component renders in the browser (the fetch starts with that first render, not after hydration), also when the page itself is part of the entry script (the root Layout is).
- The component shows a moment after the rest of the page the first time, since its code has to arrive. The module is kept, so a later mount (going away from the page and back) shows the component at once, without the placeholder and without a new fetch. If the fetch fails, the component throws and the nearest `ErrorBoundary` shows. A later mount tries the fetch again.

Keeping a browser-only library out of the SSR bundle this way made the bundle of the example shop a third smaller and its stats page render 21% faster. [Optimizations](../studies/optimizations.md#build) has the full numbers.

## Intl in server rendering

Pages can use `Intl` while they render on the server, in every locale Chromium has. `Intl.DateTimeFormat.format()` and `formatToParts()` without a date read the same render clock as Date and Temporal.Now, including a clock supplied with `tifa.WithRenderClock`. All of it works as in Chromium:

- `Intl.NumberFormat`, `Intl.DateTimeFormat` with `formatRange`, `Intl.PluralRules`, `Intl.Collator`, `Intl.Segmenter`, `Intl.RelativeTimeFormat`, `Intl.ListFormat`, `Intl.DisplayNames`, `Intl.DurationFormat`, `Intl.Locale`, `Intl.supportedValuesOf`, `Intl.getCanonicalLocales` and the `supportedLocalesOf` of each constructor.
- `toLocaleString`, `toLocaleDateString` and `toLocaleTimeString` of `Date`, `toLocaleString` of `Number` and `BigInt`, `localeCompare`, which sorts by the locale's rules, and `toLocaleUpperCase` and `toLocaleLowerCase`.
- Every calendar Chromium has, asked for with `-u-ca-` or the `calendar` option.

Without a locale the server formats in `en-US`, without a `timeZone` in `UTC`, whatever the language and zone of the machine. The local time of `Date` on the server is always UTC too: `getTimezoneOffset()` is 0, and `new Date(2026, 0, 1)`, `getHours` and `toString` work in UTC. The Go code of the app is not affected: the process keeps the zone it was started with, so `time.Local`, the log and SQLite use that zone as in any Go program.

Time zones come from tz 2026e, built into the program: the machine's zoneinfo is never read. The output is compared with Chromium 156 on about 75,000 expressions. Numbers, dates and plurals match in full. The rest differs in a few places: `Intl.Segmenter` breaks words in some languages differently, `Intl.DisplayNames` has more names than Chromium, and Winnipeg is on permanent daylight time, which tz 2026e has and Chromium 156 does not yet. Error messages are worded differently. Firefox and Safari ship their own copy of the data. Recent versions are close, but Safari before macOS 26.4 has older data (CLDR 46) and may differ in a few formats.

### Formatting so hydration matches

The same call gives the same text on the server and in the browser only with the same locale and time zone. A browser fills in what a call leaves out with the language and zone of its user, the server with `en-US` and `UTC`, and then React reports a hydration mismatch. So:

- Pass the locale and, for dates, the `timeZone` to every call, from the data of `Load` or a Layout. Where they come from is up to the app: a setting the user saved, a cookie in which the browser stored `Intl.DateTimeFormat().resolvedOptions().timeZone`, or `c.Header("Accept-Language")`. Check a value that comes from the request before it reaches the page: an unknown time zone throws a `RangeError` and the render fails.
- Do not render with the local time methods of `Date` (`getHours`, `getDate`, `toString`, `new Date(2026, 0, 1)`): they give UTC on the server and the user's zone in the browser. Use the UTC methods, or Intl with a `timeZone`.
- Text that depends on the current time, such as "3 minutes ago", differs between the render and hydration whatever you pass. Compute it in `Load`, or render it in a `useEffect`.
- A random number or an id made in the render, such as `Math.random()` or `crypto.randomUUID()`, differs too. Make it in a `useEffect`, compute it in `Load`, or use React's `useId`.

`tifa dev` warns about each of these, see [Warnings in `tifa dev`](#warnings-in-tifa-dev).
```go
type Receipt struct {
	Amount   float64 `json:"amount"`
	PaidAt   string  `json:"paidAt"`
	Locale   string  `json:"locale"`
	TimeZone string  `json:"timeZone"`
}
```

```tsx
import { page } from './route.gen'

export default function ReceiptPage() {
  const { amount, paidAt, locale, timeZone } = page.useLoaderData()
  return (
    <p>
      {new Intl.NumberFormat(locale, { style: 'currency', currency: 'CNY' }).format(amount)}
      {new Date(paidAt).toLocaleDateString(locale, { timeZone })}
    </p>
  )
}
```

With `locale: 'zh-CN'`, `timeZone: 'Asia/Shanghai'` and `paidAt: '2025-08-16T20:05:09Z'` this renders `¥1,234.50` and `2025/8/17` on the server and in the browser.

### Console in `tifa dev`

Under [`tifa dev`](../build-and-deploy/dev.md), what a page prints while it renders on the server goes to the log of the app, which is the terminal of `tifa dev` and what `tifa dev logs` prints. Each line has the page and the place of the call in your sources:

```text
2026/11/26 08:00:00 INFO console.log: cart {"items":3} path=/store/cart at=app/store/cart/page.tsx:14:5
```

`log`, `info` and `debug` are `INFO` lines, `warn` is a `WARN` line, and `console.table(rows)` and `console.dir(value)` print their first argument as `log` does. `%s`, `%d`, `%i`, `%f`, `%j`, `%o`, `%O` and `%%` in the first argument work as in Node. An object prints as JSON, and a value JSON cannot hold prints as `String` gives it. A render keeps its first 100 calls and each is cut at 4,000 characters, and a line says how many more there were. The place is the first line of your code in the stack, so a call inside a package is named by your code that led to it, and it is left out when the bundle has no source map.

A page the render memo keeps is rendered twice under `tifa dev` (see [`tifa dev`](../build-and-deploy/dev-errors.md#log)), and only the first render prints. A render that fails prints what it wrote before it failed. `error` and a failed `assert` throw as they do in a built program, so a page that renders under `tifa dev` renders in the built program too. A built program prints nothing, and the VM never writes anything itself: it hands the text to Go, which logs it.

### Warnings in `tifa dev`

Under [`tifa dev`](../build-and-deploy/dev.md), a render that calls an Intl constructor or a `toLocale*` method without a locale, or a date one without a `timeZone`, logs a warning with the place of the call in your sources and its stack:

```text
2026/10/16 08:00:00 tifa: ssr: Number.prototype.toLocaleString without a locale at app/orders/order+/items.tsx:12:7. The server formats in en-US and UTC, a browser in the language and time zone of its user, so the text can differ from the HTML and React reports a hydration mismatch. Pass the locale and, for a date, the timeZone, from data Load returns, as in toLocaleDateString('zh-CN', {timeZone: 'Asia/Shanghai'}), or format in a useEffect.
    at Price (app/orders/order+/items.tsx:12:7)
    at ...
```

Each place is logged once, and again after `tifa dev` reloads the SSR bundle. The warning does not change the render. A built program does not check. A call inside a package names the package's file first, and your code further down the stack.

A render that reads the time, the local time or a random number in your code logs a warning too, once for each place until `tifa dev` stops:

```text
2026/10/16 08:00:00 WARN tifa: ssr: Date.now() at app/orders/order+/header.tsx:9:21 while the server renders. The value differs between the server render and the browser, so if it reaches the HTML React reports a hydration mismatch. Read it in a useEffect, or compute it in Load and pass it to the page as data.
```

The calls it names are `Date.now()`, `new Date()` and `Date()` without a value, `performance.now()`, `Math.random()`, `crypto.getRandomValues()` and `crypto.randomUUID()`, and the methods of a date that give its local time: `getFullYear`, `getMonth`, `getDate`, `getDay`, `getHours`, `getMinutes`, `getSeconds`, `getMilliseconds`, `getTimezoneOffset`, `toString`, `toDateString` and `toTimeString`. For the local time methods the advice is to use the UTC methods or a fixed time zone. Tifa cannot tell whether the value reaches the HTML, so a read that only feeds a `useEffect` handler or a log line gets the warning too, and you can leave it. A read inside a package, React, TanStack Router or Tifa's runtime is not named, and neither is a read in code that runs only in the browser. `new Date(2026, 0, 1)` with several numbers reads the local time as well, and has no warning.

A timer your code sets while rendering logs a warning the same way, once for each place:

```text
2026/10/16 08:00:00 WARN tifa: ssr: setTimeout() at app/orders/page.tsx:12:3 while the server renders. The server render never runs timer callbacks, so this one runs only in the browser. Set the timer in a useEffect, or load the component with clientOnly from a .client.tsx file.
```

It names `setTimeout()` and `setInterval()`. A timer a package sets is not named.

### Cost

A VM carries only stand-ins for Intl, about 10 KB, until one of its renders uses it, which adds about 30 to 45 KB to that VM. A VM of the example shop takes about 11 MB, so that is under 1% of it. Under `tifa dev` every VM pays this at once, because the warnings need Intl installed. Each language is read into memory once per process, 100 to 180 KB, plus about 1 MB shared by all languages the first time any is used. The locale data makes the program about 1.7 MB larger, and the time zone database the generated `main.go` embeds about 450 KB more. The locale data comes with a license notice to ship with the program, see [Notices to ship with the program](../build-and-deploy/build.md#notices-to-ship-with-the-program).

## Temporal in server rendering

Pages can use `Temporal.Now`, `Instant`, `ZonedDateTime`, `PlainDate`, `PlainTime`, `PlainDateTime`, `PlainYearMonth`, `PlainMonthDay`, `Duration` and `Date.prototype.toTemporalInstant`, including at module load. beastjs provides the methods V8 ships, IANA time zones and the calendars supported by Intl. Temporal uses the same embedded tz 2026e data as Intl, without reading the machine's zoneinfo.

`Date.now()`, `new Date()`, `Date()`, `Temporal.Now` and Intl date formatting without a date share the VM clock. By default it stays live during a render. Go can supply a clock for one render with `tifa.WithRenderClock`, see [Render clock](testing-apps.md#render-clock). `Temporal.Now.instant().epochMilliseconds` and `Date.now()` sample that clock separately, so they can differ if time passes between calls. `Temporal.Now.timeZoneId()` is `UTC`, the default zone of Intl, and the other Now methods use UTC when no zone is passed. The process's Go time zone stays unchanged.

`toLocaleString` uses Intl. Pass an explicit locale. A plain date or time has no zone and ignores `timeZone`, an `Instant` uses the formatter's zone, and a `ZonedDateTime` uses its own zone. Use an explicit zone when constructing a zoned value or formatting an instant. ISO `PlainYearMonth` and `PlainMonthDay` need `calendar: 'iso8601'` when formatting.

For hydration, return ISO strings and the locale and zone from `Load` or a Layout, then reconstruct the same Temporal values on both sides. For example, with `day: '2026-10-22'` and `locale: 'en-US'`:

```tsx
const { day, locale } = page.useLoaderData()
return <time>{Temporal.PlainDate.from(day).toLocaleString(locale, { dateStyle: 'long' })}</time>
```

This renders `October 22, 2026`. Do not put `Temporal.Now` results into hydrated HTML: the browser runs later and its default zone can differ. Compute a fixed value in `Load`, or show the current time after hydration in an effect. Browser locale data can differ, as described under Intl. Tifa provides Temporal only to the server VM, not a browser polyfill or TypeScript declarations. Browsers that lack Temporal need a polyfill loaded before the page code, or the page must avoid it there.

Temporal is installed lazily per VM on the first read of `Temporal` or call to `toTemporalInstant`. Pages that do not use it keep only the stand-ins. The bytecode used to install it is compiled once per process. See [Memory](../reference/performance.md#memory) for measured size, VM memory and first-use costs. The existing [six notice files](../build-and-deploy/build.md#notices-to-ship-with-the-program) cover Temporal too.

