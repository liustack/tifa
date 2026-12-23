# Rendering on the server

Contents: how a render works, what the server has and lacks, dates and numbers that must match, Temporal, browser-only components, libraries, `head` and the document shell, `SSR` and `Memo`, styles.

Full docs (in the folder `go tool tifa docs` prints): `docs/pages-and-data/ssr-and-cache.md`, `docs/pages-and-data/server-render.md`, `docs/pages-and-data/styles.md`.

## How it works

Go runs the page's `Load` and every `Layout` function, injects the data, then renders the React tree to complete HTML in a beastjs VM inside the process. There is no streaming and no React Server Components. Rendering does no application I/O. The browser then hydrates the HTML, and TanStack Router takes over for later navigation.

Two consequences drive almost every rendering bug:

1. The page must render the same HTML on the server and in the browser's first render, or React reports a hydration mismatch.
2. The server has no browser, no network and no timers.

A VM renders one page after another. A render that throws, times out or runs out of memory ends there, and the VM is replaced.

## What the server has and lacks

Has: the JavaScript language, `URL`, `URLSearchParams`, `TextEncoder`/`TextDecoder` (UTF-8, and windows-1252 to decode), `AbortController`, `Headers`, `Response`, `queueMicrotask`, `atob`/`btoa`, `crypto.getRandomValues` and `crypto.randomUUID`, `structuredClone`, `AsyncLocalStorage` (global and `node:async_hooks`), `Intl`, `Temporal`, `Date.now()`, `Math.random()`, and a `console` where `log`, `info`, `debug` and `warn` print nothing in a built program and to the log under `tifa dev` (read it with `go tool tifa dev logs`), `error` and a failed `assert` throw, and `table`, `dir`, `group`, `time`, `count` and `trace` do not throw.

Lacks:

- Timers (`setTimeout`, `setInterval`, `requestAnimationFrame`).
- `performance`, `crypto.subtle`.
- The browser: `window`, `document`, `navigator`, `location`, `localStorage`, `matchMedia`, `ResizeObserver`, `Event`, `Blob`, `FormData`.
- I/O: `fetch`, `XMLHttpRequest`, `WebSocket`, `require`, `process`, `Buffer`. Only `process.env.NODE_ENV` is replaced at build time.

React does not run effects on the server, so these are fine in `useEffect`, `useLayoutEffect` and event handlers. Using them while rendering fails the render. Using them at the top level of a module stops the VM from loading, so the server does not start. Fix by checking `typeof` first, moving the code into an effect, or moving the component to a `.client.tsx` file.

More server-side facts:

- The SSR bundle is one ES module in strict mode. Top-level `await` works only for promises that settle without timers or I/O.
- A package that imports a Node module such as `node:fs` still loads: each import is a stand-in that throws only when used. `tifa build` lists them. If a render uses one, import that package from a `.client.tsx` file or pick a build of it for browsers or workers.
- A component may suspend only on work that promises settle by themselves: `React.lazy(() => import('./panel'))` of a module in the bundle, or `use` of a promise made from data the page already has. Waiting on a timer or request never ends, and the render fails. Give the page the data with `Load`.
- Code that recurses without end gets `RangeError: Maximum call stack size exceeded`, as in Node.

## Module state is shared between renders

What a module keeps at the top level (variables, caches, store instances) stays between renders in the same VM, and every VM has its own copy. Another user's request can see it. So create stores, query clients and the like inside a component or provider, for example `useState(() => createStore())`. A module-level value is fine when it is the same for every request, such as a formatter or a parsed constant. Real shared state belongs in Go.

## Formatting so hydration matches

A browser fills in what a call leaves out with its user's language and time zone. The server uses `en-US` and `UTC`. So:

- Pass the locale, and for dates the `timeZone`, to every call. Get them from `Load` or Layout data. Where they come from is up to the app (a saved setting, a cookie, `c.Header("Accept-Language")`). Validate a value that came from a request: an unknown time zone throws `RangeError` and fails the render.
- Do not render with the local-time methods of `Date` (`getHours`, `getDate`, `toString`, `new Date(2026, 0, 1)`). They give UTC on the server and the user's zone in the browser. Use UTC methods, or Intl with a `timeZone`.
- Text that depends on now ("3 minutes ago") differs whatever you pass. Compute it in `Load`, or render it in an effect.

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

Under `tifa dev`, a render that calls an Intl constructor or `toLocale*` without a locale (or a date one without `timeZone`) logs a warning with the place in your source. Treat each one as a bug. A built program does not check.

### Temporal

`Temporal` works on the server (`Instant`, `ZonedDateTime`, `PlainDate`, `Duration` and the rest) with the same time zone data as Intl, never the machine's zoneinfo. Return ISO strings plus locale and zone from `Load`, and build the same values on both sides:

```tsx
const { day, locale } = page.useLoaderData()
return <time>{Temporal.PlainDate.from(day).toLocaleString(locale, { dateStyle: 'long' })}</time>
```

Do not put `Temporal.Now` results in hydrated HTML. Tifa gives Temporal to the server only. For browsers that lack it, load a polyfill before the page code or avoid it there.

## Components that draw only in the browser

Some components render nothing useful on the server: charts and maps that measure their box or draw on a canvas, or components that need `window` at import time. Their code still costs memory and time in every VM. Put them in a `.client.tsx` file and load them with `clientOnly`, with a placeholder of the same size:

```tsx
import { clientOnly } from 'tifa/client'
import { page } from './route.gen'

// sales-chart.client.tsx default-exports the chart.
const SalesChart = clientOnly(() => import('./sales-chart.client'), <div className="h-64 w-full" />)

export default function StatsPage() {
  const { days } = page.useLoaderData()
  return <SalesChart days={days ?? []} />
}
```

- Nothing the `.client.tsx` file imports reaches the SSR bundle.
- Server and hydration both render the placeholder, so hydration matches. The component appears a moment later.
- Test: view the page source. If the server writes an empty box or a loading state for a component, it belongs here.
- Keep text people or search engines should see first (the key numbers behind a chart) in the server render, as plain text next to it.

## Libraries that render differently on the server

- react-spring: do not pass `from` to `useSpring`, and give `useTransition` `initial: null`.
- react-hook-form: write fields with `Controller`. Keep the submit button disabled until the page has hydrated (for example `useSyncExternalStore(() => () => {}, () => true, () => false)`), so Enter before hydration does not send a plain HTML form.
- Radix Select (shadcn Select): when the field has a value, pass the label as children of `SelectValue`, or the server renders an empty button.
- recharts 3 renders an empty wrapper on the server. Give the box a fixed height and use `clientOnly` for it.
- i18next: load translations synchronously (see [i18n.md](i18n.md)).

## head and the document shell

The framework writes `<html>`, `<head>`, asset tags and the data script as a string, so the page is a full document even when a level fails. React renders only the app root inside `<body>`.

A page or Layout exports `head`:

```tsx
export const head = ({ loaderData }: { loaderData?: PageData }) => ({
  meta: loaderData ? [{ title: loaderData.title }, { name: 'description', content: loaderData.summary }] : [],
})
```

- `title` and meta tags with the same name come from the deepest route. Link, style and script tags are deduplicated in route order. A `<meta charset>` and a viewport meta are always added.
- Tag attributes use React names (`className`, `httpEquiv`, `crossOrigin`). Event attributes (`onClick`), `javascript:` links and the `style` attribute are not allowed in head tags.
- Never write `<title>` or `<meta>` in a component: the server HTML puts it in `<body>`, where crawlers do not read it, and `tifa check` warns. Use `head`. A `<title>` inside an `<svg>` is fine.
- `loaderData` can be undefined when the `Load` failed. Handle it.
- Share cards: `og:title`, `og:description`, `og:image` and `twitter:card` go in `meta` as `{ property: 'og:image', content }`. `og:image` must be a full URL to a 1200x630 JPEG under 300 KB (WhatsApp shows no image above that), with `og:image:width` and `og:image:height`. Tifa does not resize images: make it once into `public/`. Write a path such as `/og/a.jpg` and Tifa puts `site.url` in front of it (also for `og:image:url`, `og:image:secure_url`, `twitter:image`). With `site.url` Tifa writes `og:url` itself. See `docs/guides/seo.md`.
- `head` may also return `htmlAttributes` for `<html>` (see [i18n.md](i18n.md) for `lang`).
- The root Layout (`app/layout.tsx`) may export `documentHead`: the tags every page carries, also for unmatched URLs, and the `htmlAttributes` of `<html>` (default `{ lang: 'en' }`), in the same shape as the return of a `head`. Put the site default `title` in it. A separate `export const htmlAttributes` fails the build:

```tsx
export const documentHead = {
  htmlAttributes: { lang: 'en' },
  meta: [{ title: 'Shop' }, { name: 'theme-color', content: '#f2f4f5' }],
  links: [{ rel: 'icon', href: '/favicon.ico' }],
}
```

The tab icon is `public/favicon.ico`, linked as `/favicon.ico`. Do not import it from `app/`: it would get a hashed name, and `/favicon.ico`, which browsers and crawlers ask for, would answer 404.

Exporting `Document` fails the build. Files in the `public/` folder (set by `build.public`) are served from `/`, for files that need a fixed name (see Styles below).

## SSR and Memo switches

In `route.go` next to a `page.tsx`:

```go
const SSR = false              // the page, default true
const Memo = false             // the page, turns the render memo off, default on
const Cache = true             // the page, the same for everyone, a CDN may keep it for cache.s_maxage, default off
// const Cache = 10 * time.Minute  // the same, with its own time
```

- `SSR = false`: `OnRequest` and every `Load` still run, beastjs is skipped, and the browser renders a minimal document with the data. A Layout has no switch of its own: write `SSR = false` in the `route.go` of each page under it. Use it for pages behind a login that need no SEO, or components that cannot render on the server.
- The render memo is on for every page: the HTML is kept by build, URL, session and the data of the `Load` and Layout functions, which still run on every request. Do not let `Date.now()`, `Math.random()` and the like reach the HTML. `tifa dev` renders each page twice and says when the two differ. A page that shows the time or a random number on purpose writes `Memo = false`. `Memo = true` is the default and changes nothing. Burst requests for a cold page share one render. `SSR` and `Memo` fail the build in a `route.go` with no `page.tsx`, and the names need their capitals.
- A successful page response has an ETag, and `If-None-Match` gets 304 when the data is unchanged. This is separate from the render memo. The render memo does not change `Cache-Control`, which is `private, no-cache` unless your code sets it.
- `Cache` (`true`, or a `time.Duration` of at least a second) tells the CDN or proxy in front that a public page is the same for everyone and may be kept for that long (`true` takes `cache.s_maxage`, 1m by default). Tifa keeps nothing of it itself: its `Load`s run on every request. Use it for articles, docs and landing pages. Such a page is anonymous: `Cookie` and `Authorization` are dropped before `OnRequest`, `tifa.Session` is nil, `SetSession` fails, and the build fails when its `Load`, a Layout whose pages all have `Cache`, or a function they call reads `c.Cookie`, `c.Header` or `tifa.Session`. A Layout shared with other pages may read them, and gets what an anonymous visitor has. Do not use it on pages that depend on who is signed in.  What depends on the visitor, such as a cart or a list of products they looked at, comes from a handler the browser calls after the page has loaded. Add `?_tifa=` data requests to what you check with `curl`. See "Cache for CDNs" in docs/start/app.md.
- `ssr.memo_size` in `tifa.yaml` sizes the render memo (default 64MiB, 32MiB below 768 MiB of memory, 0 turns it off).

## Styles

Import CSS from a Layout or page, such as `import './styles.css'` in `app/layout.tsx`. Vite builds one stylesheet with all the CSS of the app. Import what pages use, so the file gets a content hash and a one-year cache under `/assets/`: `import logo from './logo.svg'` in TSX, `url(./font.woff2)` in CSS. A URL starting with `/` (`/logo.svg`) is left as is and names a file in `public/`, which is served with `no-cache` and an ETag. Keep `public/` for files that need a fixed name: `favicon.ico`, `robots.txt`, an og image other sites link to, a manifest, downloads. `tifa build` warns when source names an image or font of `public/` by path. See docs/start/app.md, "Static files".

Tailwind CSS v4 through its Vite plugin:

```sh
pnpm add -D tailwindcss @tailwindcss/vite
```

```ts
// vite.config.ts
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import tifa from './.tifa/vite.js'

export default defineConfig({
  plugins: [tifa(), react(), tailwindcss()],
})
```

```css
/* app/styles.css, imported by app/layout.tsx */
@import "tailwindcss";
```

Tailwind skips files `.gitignore` lists (`.tifa/`, `bin/`). Add other folders with `@source`.

shadcn/ui, once Tailwind works:

```sh
pnpm dlx shadcn@latest init
pnpm dlx shadcn@latest add button card
```

Then point the aliases in `components.json` into `components/` so what shadcn writes stays in one folder and the app root gets no `hooks/` or `lib/` beside its Go files:

```json
"aliases": {
  "components": "@/components",
  "ui": "@/components/ui",
  "hooks": "@/components/hooks",
  "lib": "@/components/lib",
  "utils": "@/components/lib/utils"
}
```

`@/` is the app root, from `paths` in the app's `tsconfig.json`. Leave `base`, entries, outputs and the `ssr` environment of Vite to Tifa, and add other Vite plugins after `tifa()` and `react()`.

## Debugging a render

- Under `tifa dev`, a failed render shows an overlay with the stack in your source files, and `curl -i` on the page shows the status and error. `go tool tifa errors` lists failed requests, hydration mismatches and other browser errors of the pages loaded in a browser, and pages whose two renders differ. `go tool tifa errors --visit /path` renders a page first without a browser. A built app shows only the status and the public message.
- Look at the HTML: `curl -s http://127.0.0.1:9527/path`. The response header `X-Tifa-Render` says `vm`, `shared`, `memo` or `none`.
- Hydration mismatch: search the page code for the causes above, in this order: current time or randomness, locale or time zone defaults, local-time `Date` methods, browser-only values read while rendering, data that differs between the server and browser (a user-specific value from a cookie that `Load` did not return).
