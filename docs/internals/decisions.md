---
summary: 'What is settled in the design of Tifa and why: names, conventions, defaults and ideas that were turned down, each with what would reopen it, reading query parameters with a call in Load, the browser guessing the type of a query value, a Layout with query parameters passed to tifa.Use'
audience: dev
order: 3
read_when:
  - Before proposing, questioning or listing for discussion any API, convention, file name, setting or default of Tifa
  - Someone asks why Tifa does not do something another framework does
  - Reopening one of these, to see what would have to change first
---

# Decisions

What is settled, by area. An entry is an idea that was weighed, with the verdict and its date, the reason, what Tifa does instead, and what would reopen it. "Turned down" is an idea that was never built or was taken out. "Kept as it is" is a name, a file or a rule that was questioned and stays.

Read the area you are about to touch before you propose a change or list something as open. An entry is reopened only when its "Reopen when" has happened or the user asks. An entry without one is not waiting for anything. Add an entry on the day something is settled, in the commit that makes the change when there is one. Speed experiments that were measured and dropped are in [What was tried and not done](../studies/optimizations.md#what-was-tried-and-not-done).

## How ideas are weighed

In this order (2026-11-25):

1. Safety and stability. No way in that nobody decided on, and no behavior that rests on something Go, the browser or a library does not promise.
2. Simplicity. One way to write a thing, and the way Go does it when Go has one. No second spelling for convenience.
3. Speed.
4. Convenience.

A lower one never buys out a higher one: routes are folders, and each write has its own folder, at the price of more small packages. When an idea is turned down, the docs for apps say what to write instead and what the idea would have risked.

Safety here is what Tifa itself promises: the render memo gives the right page, its own cookie and session are right, and visitors of a live app cannot get in where nobody decided. A check, a refusal or a guard costs code, a rule to learn and often an exception in the API, and it is worth that only for those promises. A mistake in the app that Tifa cannot stop for good, such as a goroutine of its own that panics, an object it shares between goroutines and changes, or a response it writes over, is the app's to avoid, as it is in Go: the docs say it, and nothing is refused for it (2026-11-26). A check in the build costs far less than one at run time, so the build reports a mistake it can see by default. A guard at run time is only for those promises (2026-11-26).

When Tifa panics (2026-12-02). A panic is for a mistake that has no sane meaning: a call after the server listens, a name of Tifa's own, a setting key or a collection folder that clashes, content read before it is loaded, and a state Tifa itself must never reach. When a call has a plain meaning, it gets it instead: a name added again replaces the first, a value listed twice counts once, a lookup that cannot match finds nothing. When the caller can take an error, it gets one: `tifa.Redirect` with a status that is not 3xx returns an ordinary error, and a `SetHTTPHandler` wrapper that panics or returns nil stops the start with an error.

## Routing and the files of a folder

### Folders that group pages without a URL segment

**Turned down (2026-11-01), and for good (2026-11-25).** A folder such as `(shop)` that gives the pages in it a Layout and adds nothing to the URL, as Next.js, SvelteKit, Nuxt, TanStack Router and React Router have.

**Why not.**
- A path under `app/` is the URL, and it is the Go import path too. A folder that is in one and not in the other ends that.
- No app needed it. The one case in `examples/shop`, a storefront that must not show the workbench around it, is one part of the site leaving the Layouts above it, which `layout_.tsx` does.
- The shape it alone can write, pages at the same URL level that share a Layout other pages at that level do not have, can be written today with a remount of the frame as its cost.

**Instead.**
- [`layout_.tsx`](../pages-and-data/layouts.md#a-layout-without-the-layouts-above) for a part of the site with a frame of its own.
- For folders at the same URL level that share a frame: a URL prefix (`/app/settings`), or a Layout in each folder that renders the same component. The second remounts the frame and loads its data again when the visitor moves between the folders.
- Each case is written out in [Instead of route groups](../pages-and-data/layouts.md#instead-of-route-groups).

**Not to be reopened.** The docs for apps say that route groups are not planned, so apps are written on that.

### Dropping a chosen number of Layouts

**Turned down (2026-11-01).** A file name that says how many of the Layouts above to drop, or which one to keep, as SvelteKit's `+page@item.svelte` does.

**Why not.** More rules to learn, the file name has to carry the name of a level, and adding or removing a Layout in between changes what the file does without a word.

**Instead.** `layout_.tsx` has one meaning: every Layout above is dropped, the root Layout too.

### More convention files in a folder

**Turned down (2026-10-31, 2026-11-01).** `layout.go` for the `Layout` function, `not-found.tsx` and `error.tsx`, a `NotFound` export next to the error export, and two generated modules, `./page.gen` and `./layout.gen`.

**Why not.**
- A folder is easier to remember with at most three convention files.
- A 404 is one status among others, so the export that shows errors shows it too, as in SvelteKit and React Router.
- With two generated modules, a folder that only has method handlers would need a third name.

**Instead.** `route.go` holds every Go name of the folder, `ErrorBoundary` shows every status, and each folder has one `./route.gen`: [The files of a folder](../pages-and-data/routing.md#the-files-of-a-folder).

### Another mark for a parameter folder

**Turned down (2026-10-31).** `$order`, `[order]`, `@order` or `_order` in place of `order+`.

**Why not.** A folder under `app/` is a Go package. An element of a Go import path may only hold letters, digits and `- . _ ~ +`, and the go command skips folders that start with `_` or `.`.

**Instead.** `order+` for a parameter and `path++` for the rest of the path: [URLs come from folders](../pages-and-data/routing.md#urls-come-from-folders).

### Generated types by a module name or a path string

**Turned down (2026-10-31).** Importing the types of a route from a module without a path, such as `'tifa:page'`, or looking them up by the path of the route.

**Why not.** TypeScript cannot resolve a module without a path by the file that imports it, so the type of the data would be lost. A path string writes the URL a second time, and it no longer matches once a folder is renamed.

**Instead.** A relative import of `./route.gen`, the way SvelteKit's `./$types` and React Router's `./+types` work. Since 2026-12-08 `@/app/x/route.gen` works too (the user settled it: both ways): `tifa new` maps `@/*` to `./*` and then `./.tifa/*`, which TypeScript and Vite both follow.

### Functions the browser calls by name

**Turned down (2026-11-25).** Three ways to reach server code that has no folder of its own:

- Server functions: a function anywhere in the app that the build gives an address, as the Server Actions of Next.js and the server functions of TanStack Start.
- Named handlers in a `route.go`, such as `POSTShip` for `POST /orders/42/ship`.
- Every exported function of a `route.go` with the signature of a handler, called with a query parameter such as `?_action=Ship`, as the named actions of SvelteKit (`?/ship`).

**Why not.**
- A write needs an address that `OnRequest`, a proxy, a rate limit and the log can see. A generated address is in no folder, and writes that differ only in the query string share one path.
- An exported name in Go says that other packages may use it. If it also said that the network may call it, a helper with the signature of a handler would become a way in without anyone deciding so.
- A URL segment that no folder gives ends "the path is the URL", as a route group would.
- A second way to write a handler is a choice to make in every app.
- What they save is a folder and a file of a few lines for each operation.

**Instead.** A folder for each operation: [Where a write goes](../pages-and-data/handlers.md#where-a-write-goes).

**Reopen when** apps suffer from the number of small packages. The third way is the closest to workable, with a prefix or a mark in place of "every exported function".

### Leaving the `.client.tsx` suffix out

**Kept as it is (2026-11-25).** Loading a component in the browser only with `clientOnly` alone, whatever its file is called.

**Why not.** The suffix is how the build knows the module: the SSR bundle replaces every `*.client` module with a stub, so the package it imports never loads on the server. `clientOnly` alone would still put the module into the SSR bundle.

**Instead.** Both together: [Components that draw only in the browser](../pages-and-data/server-render.md#components-that-draw-only-in-the-browser).

### Another name for layout_.tsx

**Turned down (2026-11-01).** `layout.root.tsx`, `root.tsx`, `layout.reset.tsx`, `layout.alone.tsx`, `layout-.tsx`, `layout@.tsx`, `layout~.tsx`, `layout+.tsx` and `layout!.tsx`.

**Why not.** React Router and TanStack Router end a name with `_` for a route that leaves what is above it, so the mark is known. `reset` is the word of SvelteKit, where it keeps the root. `-` looks like a typing mistake, files that end in `~` are often ignored by git, `+` already marks a parameter, and `!` is special in a shell.

**Instead.** `layout_.tsx`. Unlike in those two routers it drops the root Layout too, and the docs say so: [A Layout without the Layouts above](../pages-and-data/layouts.md#a-layout-without-the-layouts-above).

### Calling the error export Error

**Turned down (2026-11-18).** `export function Error` in `page.tsx` and `layout.tsx`, and two error classes in the browser, `RouteError` and `TifaError`.

**Why not.** A component named `Error` hides the global `Error` in its module: `e instanceof Error` then compares with the component and is always false, and `tsc` says nothing. React Router and Remix say `ErrorBoundary`, the name an agent that never saw Tifa tries first.

**Instead.** `ErrorBoundary`, and one class, `TifaError`, with `status`, `message` and `fields`: [Errors and 404](../pages-and-data/errors.md).

### When a page or a Layout remounts

**Settled (2026-11-26).** A page or a Layout remounts when a path parameter of its folder or of a folder above it changes, whatever its `Load` or `Layout` function reads. Another value of a query parameter loads the data again and keeps the component. It used to remount only for the path parameters its function read, found by reading the code (2026-10-14).

**Why.**
- The path names the thing a page shows, and the query says how to look at it. State kept across another order is state about the wrong thing: a form whose inputs took their first values from order 1 (`defaultValue`, `useState(data.x)`) still shows them on order 2, and a save writes them there. Keeping it is a silent wrong write. Remounting when it was not needed loses a scroll position or an open panel, which shows at once and which the app fixes by keeping that state in a Layout above the folder.
- What a function reads does not tell what the page shows: a page without a `Load` that fetches in the browser shows another thing for another parameter too. And the reads were found by reading the code, which needed [rules on where a Ctx may go](#rules-on-where-a-ctx-may-go), since taken out.
- Next.js keys each segment in the browser by its parameters, "so navigation preserves or resets component state according to the segment's actual identity" (`create-segment-key.browser.ts`). TanStack Router, React Router, SvelteKit and Vue Router keep the component and leave a `key` or `remountDeps` to the app, which an app forgets.
- The 2026-10-14 reason, a root Layout whose route path was the common prefix of its pages and so held `projectId`, is gone: the route path of a Layout is the path of its folder.

**Instead of a way to opt out.** State that should outlive another value of the parameter, such as the scroll of a list next to the details of an item, goes in a Layout above the folder of the parameter, as in Next.js.

**Reopen when** apps need a page that keeps its state across its own parameter, such as an animation between items, and a Layout above cannot hold it.

## Requests, handlers and errors

### The methods route.go serves

**Settled (2026-11-27).** `route.go` takes a handler for eight standard methods of RFC 9110: `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, `OPTIONS` and `TRACE`. `HEAD`, `OPTIONS` and `TRACE` take the Ctx alone and write their own answer. Without `HEAD`, `GET` answers HEAD, and with `HEAD` and no `GET` a GET gets 405. Without `OPTIONS`, Tifa answers 204 with `Allow`, after `OnRequest`. A function that takes the Ctx first, is named after one of the eight in another case (`Post`, `get`) and is called by nothing fails the build, since it would be skipped without a word. CONNECT goes to the wrapper of `tifa.SetHTTPHandler`, because it is about the connection, not a route: a function `CONNECT` in `route.go` that takes the Ctx first fails the build and points there, and `Allow` never lists CONNECT. A first version the same day failed the build on `HEAD` and `OPTIONS`, and a second one served CONNECT in `route.go` too: the user turned down both.

**Why.**
- A path may answer HEAD alone, and OPTIONS has uses beyond CORS. Refusing a standard method breaks plain HTTP.
- What a method risks is the app's choice, as with any of the many things an app can write. TRACE sends back what its handler writes, cookies and `Authorization` included when it writes the headers, and the docs say so in one line, without a refusal. Go's `ServeMux` takes any method in a pattern, Express routes `trace`, Fastify has `TRACE` in its default list, Hono takes any method with `app.on`, ASP.NET Core has `HttpMethods.Trace` and `Connect`, and Spring has `RequestMethod.TRACE` (dispatched when the app turns it on). Next.js serves seven, without CONNECT and TRACE. Node never routes CONNECT: it goes to the `connect` event of the server, so Express and Next.js cannot see one.
- CONNECT asks for a tunnel, and what it opens is the connection, not an answer of a route. One for a host and port, as a client asks a proxy, has no path, so no route could match it. `tifa.SetHTTPHandler` sees every request before routing with the original `ResponseWriter`, so a wrapper checks `r.Method == http.MethodConnect` and takes the connection with `Hijack`, the one for a host and port and the one with a path alike (tested over HTTP/1.1). Over HTTP/2 a CONNECT is a stream and cannot be hijacked, and Go turns extended CONNECT (RFC 8441) off by default (`GODEBUG=http2xconnect=1`, golang/go#71128). Without a wrapper, a CONNECT for a host and port gets 404 and one with the path of a route 405.
- The automatic answer to OPTIONS sends `Allow`, as RFC 9110 9.3.7 asks, with 204 and no body, as Next.js does. Every route lists `OPTIONS` in its `Allow`, the one of a 405 too.
- No input and no result for HEAD, OPTIONS and TRACE: HEAD has no body, OPTIONS answers with headers and TRACE sends the request back. `route.gen` has no function for them: a page has no use for them, and `fetch` refuses TRACE.
- A folder with `page.tsx` takes no `HEAD`, as it takes no `GET`: Tifa answers HEAD of a page as its GET, and a HEAD of its own would send other headers than the page. It may take `OPTIONS`.
- The cross-site check is Go's `CrossOriginProtection`, which lets GET, HEAD and OPTIONS through and checks every other method, TRACE included. A CONNECT taken in the wrapper is outside it, like any path the wrapper answers itself.

**Instead, for CORS.** The preflight stays in `OnRequest`, since its headers go on every answer of the routes it opens: [Calls from another site](../guides/cors.md).

### A query string on the handler functions of POST, PUT and PATCH

**Not done (2026-11-25).** The functions `route.gen` writes for `POST`, `PUT` and `PATCH` send the input as the body and have no place for a query string, though the handler can read one with `c.Query`.

**Why not.** A write seldom needs one: a switch such as `?dryRun=1` can be a field of the body. Giving it types would take a second struct in the signature of a handler.

**Reopen when** an app needs it. An option without types, `search`, is the first step then.

### Route constants for what a request can set

**Turned down (2026-11-23).** `BodyLimit`, `ReadTimeout` and `LayoutSSR` as constants in `route.go`. All three existed and were removed.

**Why not.** What a request can set needs no constant, and no app used `LayoutSSR`.

**Instead.** `c.SetBodyLimit` and `c.SetReadTimeout` in `OnRequest` ([Body limit and read time of a route](../pages-and-data/handlers.md#body-limit-and-read-time-of-a-route)), and `const SSR = false` on each page. `SSR`, `Cache` and `Memo` stay, because the build needs them.

### Loading page data again after a write

**Turned down (2026-11-03).** After a method handler answers, loading the data of the page and its Layouts again without being asked, as Remix and React Router do.

**Why not.** Tifa does not know what a write changed, and every request sent on a guess is load on the server. TanStack Router, which Tifa follows in the browser, has no such step.

**Instead.** The page calls `router.invalidate()` when it should show what the write changed: [Calling method handlers from the browser](../pages-and-data/handlers.md#calling-method-handlers-from-the-browser).

A redirect from the handler to the address the page already has does load it again (2026-11-27): the server asked for that page, a form without script would load it, and TanStack Router loads a navigation to the same address too. Tifa still loads nothing it was not asked for.

### Renaming c.Param

**Turned down (2026-11-25).** `c.PathParam`, or `c.PathValue` after the standard library, in place of `c.Param`.

**Why not.** The page calls the same thing params: the generated `Params` type and the `params` of a link. TanStack Router, React Router, Next.js, SvelteKit, Express, gin and echo all say params for the parameters of the path. A new name on the Go side alone would give one thing two names.

### Path parameters in the input struct

**Turned down (2026-11-25).** Decoding the parameters of the path into the second argument of `Load`, `Layout` or a handler, next to the query string or the body.

**Why not.** The folders already declare them. A second declaration in a struct could disagree with the folder, and one struct would be filled from two places.

**Instead.** `c.Param("name")`.

### Dropping Validate, or giving it another return type

**Turned down (2026-11-25).** Two ideas: removing the `Validate` method of an input struct so every handler calls its own checks, and `Validate() tifa.Fields` in place of `Validate() error`.

**Why not.**
- `Validate` runs every time the framework decodes the input, so a handler cannot forget it.
- With `tifa.Fields` as the return type, the version that takes a Ctx would have another shape than the one that does not, and a check that needs to answer 409 would have to move into the handler.
- The one real fault was that a plain error from `Validate` reached the caller with its text. That is fixed: it is now answered like a plain error of a handler.

**Instead.** `Validate() error` and `Validate(c *tifa.Ctx) error` as they are, under the one rule for errors: [What an error you return becomes](../pages-and-data/errors.md#what-an-error-you-return-becomes).

### A form tag on the fields of an input

**Turned down (2026-11-18).** Taking the name of a field from a `form` tag first, then from `json`, then from the Go name.

**Why not.** Two tags are two names for one field, and a struct could decode one way from JSON and another way from a form.

**Instead.** The `json` tag names a field everywhere: in JSON, in a form, in the query string and in TypeScript. A `form` tag that names a field otherwise than its `json` tag fails the build (2026-11-26: one with the same name is let through, since a type shared with gin or gorilla/schema is right and Tifa reads it the same).

### Renaming tifa.Use

**Kept as it is (2026-11-18).** `tifa.LayoutData`, because `Use` attaches middleware in gin and echo.

**Why not.** `Use` is short and close to `use()` in React. Someone who takes it for middleware gets a compile error about the signature, so the mistake costs little.

### An API for private data that is big or written often

**Turned down (2026-11-03).** `useClientData`, `usePrivate` or `definePrivateData` for a cart, recommendations or an unread count, and adapters for state libraries.

**Why not.** Such data is big and written often, which a session is not. When to load it, and whether to load it ahead, is for the app to choose.

**Instead.** An API route and its generated `GET` function, which works as the `queryFn` of TanStack Query. The cart of a visitor who is not signed in is kept on the server under a cookie, by the app.

**Reopen when** real apps need more than that.

### A refresh option on a write

**Turned down (2026-11-03, confirmed 2026-11-25).** `refresh: true` on a call of a handler, so one answer carries the result and the new data of the page and its Layouts.

**Why not.** It was built and taken out. Loading the routes inside the request of the write means doing again everything a navigation request does: the middleware, the paths of cookies, the session, the order of answers. Each fix showed a new corner. It saves one round trip, and the `Load` functions do the same work either way.

**Instead.** The page calls `router.invalidate()`, which is an ordinary navigation request and right for that reason.

### Removing c.Bind and c.BindQuery

**Turned down (2026-11-25).** Leaving the second parameter of a handler as the only way to decode an input, and reading the raw body with `c.Request()` otherwise.

**Why not.**
- They are for a handler that writes its own response: a stream, a download, server-sent events. A handler with a second parameter has its response written by the framework, so such a handler cannot take one. The ones that read the query string are common, since `EventSource` only sends GET.
- `c.Bind` does more than parse JSON: it reads JSON, a URL-encoded form or a multipart form with files by the content type, refuses data after the JSON value, and answers 413, 408, 415 and 400 for a body that is too big, too slow, of another type or broken. A handler that reads `c.Request().Body` itself would get most of these wrong.
- They are no second decoder: the second parameter is decoded by the same code.

**Instead.** Both stay, for handlers only. In `Load`, `Layout` and `Validate` they fail the build.

### Reading query parameters with a call in Load

**Turned down (2026-11-25).** `Load(c)` reads each query parameter with `c.Query("name")`, and Tifa follows the Ctx through the functions `Load` calls to find the names. The other way, `c.BindQuery(&q)` in `Load`, was refused before for the same reason.

**Why not.**
- The names come from reading the code, so a Ctx the build cannot follow (a helper outside the module, an interface, a stored Ctx) hides a parameter. The page does not load again when it changes, and the server render and the memo key do not see it. The runtime also gave `Load` the whole query string, whatever the build found.
- A parameter had no type, so every page parsed its own numbers, and a value that did not parse was left out without a word.

**Instead.** `Load(c, q Filter)` and `Layout(c, q Filter)`: the parameters are the fields of the struct in the signature, which the build reads without following anything, and the runtime gives `Load` the declared ones only. The types, the loading again on a change, the render URL, the memo key and the canonical link all come from the same fields. `c.Query`, `c.QueryValues` and `c.BindQuery` are for method handlers (and `Validate`, `OnRequest` for the first two), and a call in `Load` or `Layout` that the build sees fails it. One it does not see reads the copy of the request the function gets, which holds the declared parameters only (see [The raw request in a Load](#the-raw-request-in-a-load)).

**Reopen when** an app needs query parameters whose names are not known when it is built, such as a free list of filters. A field that holds the rest of them would be the first thing to try.

### The browser guessing the type of a query value

**Turned down (2026-11-25).** The router parses `?page=2` as the number 2 and `?stock=true` as a bool, as TanStack Router does by default, and the page uses what it finds.

**Why not.** A guess by the look of the value gives a different type for the same parameter on different URLs: `?q=1.0` became the number 1 and `?q=007` became 7, so a search for those words changed (commit 665a754d turned it off for this reason). Go and the browser would have to guess alike for every text, floats included, or the server render and the hydration would differ.

**Instead.** The Go struct of the `Load` says the type of each field, and the browser converts by that declaration and by nothing else. Go and the browser read a text as the same value by the same rules, and one table of cases tests both (`internal/core/testdata/query-values.txt`). This is for the query string of a page: a handler has no address to keep and no memo key, so `c.BindQuery` and the input of a `GET` or `DELETE` handler decode as they did. The browser converts so since 2026-11-26 (`searchCodec` in `js/runtime/searchcodec.ts`, and the table is read in Go, in Node and in beastjs).

**Reopen when** a type that the rules cannot say is needed in a query string, such as a date or an id with its own text form.

### Answering 400 for a number written another way

**Turned down (2026-11-26).** Reading a number only in the one way Go writes it, and answering 400 for `?page=007`, `?rating=1.0`, `?price=.5` or `?price=%2B1e3`. This was the rule of the first typed query, so that Go and the browser would read the same text the same way.

**Why not.** A visitor who edits the address bar writes `007` or `1.0`, and a number input sends `1e3` or `.5`. The page can take them without the two sides disagreeing, since both read the same number, and the address ends up as the shortest text anyway: the server renders for it (one render, one memo entry, one ETag and one canonical link for `?page=007` and `?page=7`, and the render URL is what the router would write, so it does not redirect), and the browser rewrites the address bar before it takes the page over, with no request for data. The only things the strict rule protected were the memo key and the canonical link, and the shortest text does that too. A 400 for a number the visitor meant, and a workaround that declared the field a `string`, were a worse answer.

**Instead.** The set of spellings is small and fixed. A whole number is digits with an optional `+` or `-` and an optional point with only zeros after it, a `float64` is digits with an optional sign, fraction and exponent, `-0` is 0, and both are read as the same number in Go and in the browser (`internal/core/testdata/query-values.txt` has the cases, with the shortest text of each, and is read in Go, in Node and in beastjs, next to 120,000 random spellings that Go and the browser must read alike). A bool is `true` and `false` only: the one other thing a plain form sends for a checkbox is `on`, and a field that should take it can be a string. A string is never changed (`?q=007` stays `007`). Still 400: a text that is no number of its type (`10.50` or `1e3` for a whole number, `abc`, `0x10`, `NaN`, a space), a number out of the range of its type or of 2^53-1, a float outside 1e-6 and 1e21 (a browser writes those with an exponent), a text of more than 64 bytes (Go and a browser round a decimal of hundreds of digits differently, and no number a person types is near that), and a name given twice for a field that is not a list. The input of a method handler is not part of this.

**Reopen when** a spelling that people really write (a space around the number, a thousands separator, `on` for a bool) shows up in the logs of an app.

### Reading a query value that is not valid as not passed

**Turned down (2026-11-26).** Reading `?page=abc` for a whole number as if `page` were not there, and dropping it from the address, as TanStack suggests with `.catch()` or `fallback()` on each field. It came up when an agent that had not seen Tifa built a filtered list, read that such a value answers 400, and declared every field a `string` to check by hand.

**Why not.** A typed field is there to be checked: a value of the wrong type is a wrong address, as a path with no page is, and the page should say so rather than show something the visitor did not ask for. Read as not passed, a typo in a link or a form goes unseen.

**Instead.** It stays a 400 before `Load` runs, in Go and in the browser alike, and the `ErrorBoundary` of the page decides what the visitor sees. The docs on query parameters say not to declare the field a `string` to get around it.

**Reopen when** apps are seen working around the 400 even with those docs, or a field needs a default for values that are not valid.

### A float32 field in a query struct

**Turned down (2026-11-26).** Accepting a `float32` field, or a slice of them, in the struct a `Load` or `Layout` takes as its second parameter, as other Go frameworks do. gin, echo, gorilla/schema, go-playground/form and grpc-gateway parse such a field with `strconv.ParseFloat(value, 32)` and keep the rounded value, huma marks it `format: float` in OpenAPI, and tools that write TypeScript from Go map `float32` and `float64` both to `number`, so with them Go and the browser can hold different numbers for the same address.

**Why not.** The typed query exists so that Go and the browser read every query value as the same number, and `float32` would be the one silent exception. A browser has only 64 bit numbers and no way to write the shortest text of a 32 bit float: `?price=1234567.89` is 1234567.9 in a float32 and the page would show 1234567.89, and `String(Math.fround(0.1))` is `0.10000000149011612`, where Go writes `0.1`. Handler inputs are not part of this, since they have no address to keep.

**Instead.** `float64`, and the build says so.

**Reopen when** apps are seen to need `float32` in the query of a page for a reason `float64` does not serve.

### A pointer field in a query struct

**Turned down (2026-11-26).** Accepting `*int` and other pointer fields in the struct a `Load` or `Layout` takes, so that a parameter not passed is `nil` and `?page=0` can be told from no `page`.

**Why not.** It adds a second way to write every field for a need that is rare: in Go the zero value is the default, and a page number or a price limit of 0 reads well as "the first page" or "no limit". A choice that needs its own on and off is clearer as a `bool` field of its own.

**Instead.** Value fields only, and the docs on query parameters say to let the zero value be the default.

**Reopen when** apps are seen needing to tell 0 from no value in a way a `bool` field does not serve.

### A build warning for a link built on prev

**Turned down (2026-11-26).** `tifa build` warning of `search={(prev) => ({ ...prev, ... })}` or `search` alone on a `Link`, which reads the whole query while rendering.

**Why not.** Spreading `prev` is how TanStack teaches links that change one parameter, and the navigation docs show it. The link differs from the server's only on an address with a parameter no `Load` reads, such as `utm_source`, and a production build keeps the server's `href` and reports nothing. A warning on every such link would be noise for a rare case that does no harm.

**Instead.** The router writes every address with its parameters in the order of their names, so the order never makes a difference, and the docs on the memo say how to name the keys a link keeps when the `href` must match: [Query parameters](../reference/memo.md#query-parameters).

**Reopen when** the differing `href` causes real problems in apps, such as a crawler or a click that should not carry a tracking parameter.

### The raw request in a Load

**Settled (2026-11-26).** `c.Request()` and `c.Writer()` work in a `Load` and a `Layout`. There `c.Request()` gives a copy of the request whose URL holds only the query parameters that function declares, spelled as the memo key spells them, with no body, and a `Layout` sees only the path parameters of its own folder: the others are `""`, in the copy and from `c.Param`. `URL.Path` stays the path of the page, which goes stale in a `Layout` as `c.Path()` does. Each run of a function gets its own copy, made on its first call. `c.Writer()` is the writer of the response, as everywhere.

**Why.** They were refused there (2026-10-14) because the build found what a `Load` read by reading its code, and a read through the raw request hid it. The query parameters now come from the declared struct and the path parameters from the folder, so that reason is gone. What is left is a part of the address the browser does not load the function again for, which would show old data. The copy leaves it out, so such a read is always empty and shows the first time it runs. A method that the package exports and then refuses was a rule to learn that kept nothing safe, and a library that takes an `*http.Request` works. Changing the request, which the `Load`s of a page share while they run at once, or writing the response from a `Load`, breaks the page. `net/http` only documents the first for its handlers ("Except for reading the body, handlers should not modify the provided Request"), and Tifa does the same for both.

**Instead.** The docs on loading data say it plainly, and that logging, counting and anything that needs the whole request belong in `OnRequest`, which sees it as it came. `c.JSON`, `c.Text` and `c.NoContent`, which write the response too, fail the build where it sees them in a `Load` or `Layout`, and return an error without writing where it does not. The generated app gives the server each `Load` and `Layout` function (`Func`), and the server keeps what each sees of the request by the code address of the function: one map lookup when a function starts, and the copy only when it is asked for.

### Reading the visitor on a page with Cache

**Settled (2026-11-26).** `c.Cookie`, `c.Header` and `tifa.Session` are not refused at run time in a `Load` or `Layout` of a page with `Cache`: they give what an anonymous visitor has. The build reports such a read only in code that runs for pages with `Cache` alone, such as the `Load` of the page, and no longer in a `Layout` shared with pages without it.

**Why.** The request is made anonymous before `OnRequest`, so a read cannot leak, and the anonymous answer is the right one for a page that is the same for everyone: a `Layout` that shows a sign-in link to a visitor it does not know shows it there. Next.js refuses `cookies()` in `use cache` because it does not make the request anonymous, and the error is what keeps one visitor's data out of the shared cache. Tifa does not have that reason. A 500 would take down every page with `Cache` under such a `Layout` for a read whose answer was right. In code that only pages with `Cache` run, the read is always empty, which is surely a mistake, so the build reports it there.

### Validate on the query struct of a Load

**Settled (2026-11-26).** A `Validate` method on the struct a `Load` or `Layout` takes runs after the query is decoded and before the function, and its error is the error of that function: a `tifa.Error` or `tifa.Fields` as it is, any other error through `OnError` as a 500. It used to fail the build. It has the signature of the `Validate` of a handler input, and a `Validate(c *tifa.Ctx)` runs with the Ctx of the function, so the build checks it as a function that `Load` or `Layout` calls.

**Why.** `Validate` says when a value of the type is valid, which does not depend on where it is decoded, so a page and a handler can share a filter type. The browser does not run it: a value it refuses reaches the `ErrorBoundary` as the 400 of the data request, the same as a `Load` that returns one.

### Rules on where a Ctx may go

**Turned down (2026-11-26), and taken out.** A list of the places a value that holds a Ctx may stand in a `Load`, a `Layout`, a `Validate` and the functions they call (the receiver of a method, an argument of a function of the module, a field of a struct literal, a new local variable), with a build error for a `go` statement, an interface method, a function value and a function outside the module that gets it, for a name of `c.Param` that is not a constant, and for `c.Param` or `tifa.Use` taken as a value. They were in place from 2026-10-14.

**Why not.** They were there so that the build could find every path parameter a function read and every `tifa.Use` by reading the code. The path parameters that remount a page now come from its folder and the query parameters from the struct in the signature, so nothing the build writes depends on finding them all. What was left refused code that is right in any Go program: `errgroup`, a Ctx in an interface or a struct, a generic function, a library that takes the Ctx. gin, echo, Next.js and TanStack Router have no such rule.

**Instead.** The build follows the Ctx where it is passed to a function of the module, as an argument or as the receiver of a method, and reports the mistakes it sees there. Where it cannot see which function runs, it stops without a word. A name of `c.Param` that is a constant is still checked against the path of the folder, in a method handler as well (2026-11-26).

### Runtime guards for Ctx in Load and Layout

**Turned down (2026-11-26).** Checks at run time for what the build cannot see once the rules above are gone: a table of every `Load` and `Layout` by code address to check each call against, the identity of the Ctx kept for those checks, and a panic or an error for `c.Path()` in a `Layout`, a path parameter below its folder, a `tifa.Use` of a Layout that does not wrap the page, a call in `Validate` that changes the response, and a write after the function returned.

**Why not.** The build reports what it can see, and a guard at run time does not catch the rest either: a Ctx handed to a library, or the raw request, goes past it. A panic in a goroutine the app started has no `recover` above it and ends the process. The table and the field are a cost every request pays for mistakes of the app, not for a promise of Tifa ([How ideas are weighed](#how-ideas-are-weighed)).

**Instead.** The build reports what it sees, and the rest is the app's to get right, as in an `http.Handler`: the docs on loading data say not to keep the Ctx after the function returns, and to wait for a goroutine of its own before returning. At run time a `Load` that passes itself to `tifa.Use` gets an error, since it would wait for ever, and `c.JSON`, `c.Text` and `c.NoContent` in a `Load` return one. What a function sees of the request is the copy of [The raw request in a Load](#the-raw-request-in-a-load), which checks nothing: it only holds less.

### The path of the page in a Layout

**Settled (2026-11-26).** `c.Path()` in a `Layout` function, or in a function it calls, fails the build, and the message says to read the address in `layout.tsx` with `useRouterState({ select: (s) => s.location.pathname })`. Nothing checks it at run time.

**Why.**
- The data of a Layout is not loaded again when the visitor moves between the pages below it, so a path it read would stay the one of the first page. Next.js gives a layout no pathname for the same reason, and its breadcrumbs use a hook in the browser. TanStack Router and React Router read the address in components, with `useRouterState` and `useMatches`.
- Not as SvelteKit does it: there a `load` that reads `url.pathname` runs again on every move, a switch nobody sees in the code, and a Layout that keeps its data across its pages is lost.
- No `layoutPath`, the URL of the folder of the Layout: the folder and `c.Param` give it already, and it does not help breadcrumbs.

**Instead.** [Breadcrumbs and the current page](../pages-and-data/layouts.md#breadcrumbs-and-the-current-page).

### An empty number or bool in a query string

**Turned down (2026-11-26).** Answering `?page=` with a redirect to the address without it, or keeping the empty text as a value in the browser.

**Why not.** The router reads an empty number as not passed and writes the address back without it, so the server render found the address spelled differently and answered 308. A browser keeps a 308 for good, and a plain GET form that is sent with its fields left empty (`?q=&min=&max=`) would cost a round trip each time. Keeping the empty text as a value cannot work for a number.

**Instead.** An empty value of a field that is not a string counts as not passed, in Go and in the browser. The server leaves it out of the URL it renders the page at (and so out of the memo key and the canonical link) and answers 200. A number is written the shortest way there too (see the entry above). Before the browser takes the page over, it writes the address as the router reads it, without the empty value, so the router has nothing to load again: no request for data, no reload, no hydration warning. A page without SSR carries its boot URL without the empty values for the same reason. For a string, empty is a value and stays.

**Reopen when** the router stops comparing the address it reads with the one it writes, or a browser shows a flash or a warning for the address change before the page is taken over.

### A Layout with query parameters passed to tifa.Use

**Not done (2026-11-25).** `tifa.Use(c, Layout)` for a Layout that takes a second parameter, `Layout(c, q Filter)`.

**Why not.** `tifa.Use` takes `func(*Ctx) (T, error)`, and Go cannot infer a generic function from two signatures. A second function name, such as `tifa.UseWith(c, Layout, q)`, is a new name to learn for a case no app has yet: every `tifa.Use` in the apps and tests of the repository passes a Layout that reads only path parameters. The build explains the type error of the compiler when a call does not compile.

**Instead.** A Layout whose result other `Load` functions need takes no query parameters, and the `Load` of the page reads them.

**Reopen when** an app needs the result of a Layout that depends on query parameters from another `Load`. Then add the second function name.

### The write deadline of a stream

**Settled (2026-11-30).** Once a handler flushed its answer, the writer of Tifa gives each write and flush `server.write_timeout` from its start and takes the deadline away when it returns, so the wait between writes has no limit, and before the handler returns it gives the end of the answer the same time. An answer that never flushes keeps the deadline of the whole answer. A writer that cannot reach the connection, such as one a middleware wraps without `Unwrap`, keeps it too.

**Why.** Every stream had to copy a helper that did exactly this, and one that forgot it ended after `server.write_timeout`, or, worse, left a deadline running while it waited, which over HTTP/2 ends the stream for good. The first flush is the one sign a handler gives that its answer is a stream, and a handler that waits before its first piece flushes the header first, as server-sent events do anyway.

**Cost.** A deadline the handler sets itself is replaced at each write after the first flush. A limit on a whole stream is a context.

## Head, setup and page exports

### The title and meta tags as elements in a component

**Turned down (2026-11-23).** Dropping the `head` export for `<title>` and `<meta>` written in components, which React 19 moves into the head.

**Why not.** Tifa writes the head of the document as a string, the heads of nested routes are merged, and a 404 or error page needs a head when its component did not render.

**Instead.** The `head` export and `documentHead` of the root Layout. The build warns about a `<title>` or `<meta>` written as JSX: [Title and meta tags](../pages-and-data/head.md#title-and-meta-tags).

### Renaming the head export to metadata

**Turned down (2026-11-23, again 2026-11-25).** Calling the `head` export of `page.tsx` and `layout.tsx` `metadata`, as Next.js does.

**Why not.**
- The exports of a `page.tsx` are the options of its route. `head` is passed on as the route option `head` of TanStack Router, with the same name and the same shape.
- `metadata` in Next.js is an object of meanings (`title`, `description`, `openGraph`) that Next.js turns into tags. `head` returns the tags themselves (`meta`, `links`, `styles`, `scripts`). Under the name `metadata`, people and agents would write the shape of Next.js.
- The build warns about an exported `metadata` object and says to write `head`. With the same name for another shape it could not.

**Instead.** [`head`](../pages-and-data/head.md#title-and-meta-tags).

**Reopen when** Tifa stops passing `head` to TanStack Router and takes an object of meanings.

### Setup code at the top of the root Layout

**Turned down (2026-11-23).** Dropping `setup.ts` and putting what every page needs at the top of `app/layout.tsx`.

**Why not.** A `layout_.tsx` drops the root Layout, the root Layout may be left out, and a reader could not tell the code of the Layout from the code of the app.

**Instead.** [`app/setup.ts`](../pages-and-data/hooks.md#setupts).

### One head export in the root Layout

**Turned down (2026-11-23).** Dropping `documentHead` and letting the `head` export of the root Layout carry the tags of every document.

**Why not.** `head` of the root Layout gets the data of the `Layout` function. A 404 page, an error page and a page under a `layout_.tsx` have a document but not that data, so they would get none of these tags.

**Instead.** `documentHead` is a plain object for what every document carries, with `htmlAttributes` inside it in the shape `head` returns: [The document shell and documentHead](../pages-and-data/head.md#the-document-shell-and-documenthead).

### hooks.ts for setup code

**Turned down (2026-11-23).** A `hooks.ts` at the root that exports `onStart()`.

**Why not.** Next to `hooks.go` it reads as the same thing, and `hooks` in a `.ts` file reads as React hooks.

**Instead.** `app/setup.ts`: plain top-level code with nothing to export.

## Hooks and wiring

### A scheduled job API

**Turned down (2026-11, again 2026-11-18).** A function such as `tifa.Every(interval, fn)`.

**Why not.** Go already has goroutines and `time.Ticker`, and a job needs nothing that only the framework knows.

**Instead.** Start the goroutine in `OnStart` and stop it in `OnShutdown`: [Background jobs and cron](../guides/jobs.md).

**Reopen when** a job needs something only Tifa has, as sitemaps need the routes.

### A rule on what the root package imports

**Turned down, then taken (2026-11-30).** A convention that the root package of an app imports nothing from `app/`.

**Why it was turned down.** How an app arranges its own imports seemed the app's business, not the framework's.

**Why it was taken.** With the hooks in the root package, `OnStart` could not register what a domain offers without an import cycle, and apps worked around it with `init` and blank imports. The rule is now part of [the layout of the root package and app/](#the-layout-of-the-root-package-and-app). The build checks no rule of its own: an import that closes a cycle fails as Go fails it, with a message that says where the code goes.

### Another name for hooks.go, or hooks in any file

**Turned down (2026-11-01).** `middleware.go`, `server.go` or `app.go` in place of `hooks.go`. On 2026-11-30 the file moved to `app/hooks.go` (see [the layout of the root package and app/](#the-layout-of-the-root-package-and-app)). The name stays.

**Why not.** `middleware.go` fits only `OnRequest`, `server.go` says too little, and `app.go` reads as `app/`. `hooks` is the one name that holds start, shutdown, every request and every error, as `hooks.server.ts` does in SvelteKit. A fixed file name also tells a reader, and the build, where to look.

**Instead.** `app/hooks.go` and `app/setup.ts`, with `options.go` and `content.go` at the root, each with one job: [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md).

### The layout of the root package and app/

**Settled (2026-11-30).** Three layers. The root package is the bottom: `options.go`, `content.go`, `db.go`, `sessions.go`, `migrations/` and the other clients the whole app shares, each a file with a package variable and its open and close functions. It imports nothing of `app/`. A shared client that grows moves to its own package at the module root, named after its job (`cache/`, `queue/`, `mail/`). The domains under `app/` import the root package. `app/hooks.go`, in package `app`, is the top: `OnStart` opens the shared clients in order and registers what the domains offer, `OnShutdown` closes them in reverse, and `OnCommand`, `OnRequest` and `OnError` sit beside them. `app/setup.ts` sits next to it. A `hooks.go` or a `setup.ts` at the root fails the build and names the new place.

**Why.** Go refuses import cycles. Domains import the root package for `DB` and the options, so hooks in the root package could not import a domain: registering the job handlers of a domain took an `init` in the domain and a blank import, which links the package only when something imports it and hides the wiring. Wiring at the top, with shared things at the bottom, is how others lay out the same problem: Phoenix keeps each shared resource as one file, `repo.ex` and `mailer.ex`, and `application.ex` starts them in order and stops them in reverse ([Directory structure](https://hexdocs.pm/phoenix/directory_structure.html)). Ben Johnson's [Standard Package Layout](https://www.gobeyond.dev/standard-package-layout/) puts each dependency in a package named after it and wires them together in `main`, and Gitea keeps the database in [`models/db`](https://github.com/go-gitea/gitea/blob/main/models/db/context.go), a package the models import.

**Turned down.**
- Hooks at the root: the cycle above.
- A catch-all package such as `infra/` or `middleware/`: it names a kind of code, not a job, and grows into what nobody owns. A client gets a package named after its job, and `OnRequest` is the middleware.
- Reading a root `hooks.go` or `setup.ts` as before, or with a warning: two places for one thing. The build error says where to move it.
- `content.go` in `content/`, as package `content` next to the Markdown (2026-11-30): it clashes with Tifa's own `content` package, so `content.go` would read `package content` and call `content.Define` of the other one, and a page that needs both an entry type and `content.Heading` would need an import alias. Astro 5 moved its collection config out of the content folder to `src/content.config.ts`, and Nuxt Content keeps `content.config.ts` at the root: the content folder holds content only.

**Instead.** [Project structure](../start/structure.md) and [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md).

**Reopen when** Go accepts import cycles between packages, or apps show a shared client that cannot sit below the domains.

### Names in hooks.go that are not events

**Turned down (2026-11-02).** A `Wrap` function in `hooks.go` for `net/http` middleware, a `Session` function there, `tifa.SetLogger` and `tifa.UseSessions`.

**Why not.**
- `hooks.go` holds what happens: `OnStart`, `OnShutdown`, `OnRequest`, `OnError`. Wiring is not an event.
- Tifa logs with `log/slog`, so `slog.SetDefault` already sets its logger.
- `UseSessions` reads like the `useSession` of the page.

**Instead.** Wiring is a call in `OnStart`: `tifa.SetSessionStore`, `tifa.SetHTTPHandler`, `slog.SetDefault`. `OnRequest` is the middleware of the routes. `tifa.SetHTTPHandler` wraps the whole server, for `net/http` middleware and for handlers outside the routes, such as pprof: [Setting up in OnStart](../pages-and-data/hooks.md#setting-up-in-onstart).

### Commands of the app

**Settled (2026-11-27).** `func OnCommand(root *cobra.Command)` in `app/hooks.go`. The app adds plain Cobra commands to the root command of the program before the program reads its command line. A command gets the flags of the settings, the settings loaded as `serve` loads them, a context that ends on SIGINT and SIGTERM, and its error printed once with exit status 1. It runs no `OnStart` and no `OnShutdown`, and starts no server and no VMs: it opens what it needs, such as `OpenDB(DBPath)`. A name of the program (`serve`, `config`, `version`, `help`, `completion`) or a flag of the settings stops the program at start. `tifa deploy run` runs a command on the server as the service runs, and `tifatest.Command` runs one in a test.

**Why.** Not every command needs the database or the setup of serving, so a command comes before `OnStart` and not after it. Cobra is already a dependency of Tifa, and agents and Go developers know it, so subcommands, flags, help, required arguments and completion need no API of Tifa's.

**Turned down.**
- `commands.go` with typed functions: a new convention file, for what Cobra already does.
- `OnCommand(ctx, args []string)`: raw arguments, so every app writes its own parsing, help and errors.
- Running `OnStart` before a command: it brings the setup of serving and the background loops, such as jobs and the backup copy, that a command does not want. A second backup copy next to the one of the service breaks it.
- A wrapper of Tifa over Cobra: an API only Tifa has, which agents do not know.
- A separate migrate step in `tifa deploy`: migrations run in `OnStart` (see [Tifa has no database layer](#tifa-has-no-database-layer-migrations-are-app-code-that-uses-goose)).

**Instead.** [CLI commands and seeding](../guides/commands.md).

### Checks on how an app uses cookies and headers

**Turned down (2026-11-03).** A warning in `tifa dev` when an app sets a cookie without a `Path`, and a note in the docs about what that breaks.

**Why not.** How an app uses a standard part of the web is the app's business. Tifa sets its own cookie right and checks nothing about the others.

## Sessions

### A check of the session in a Layout alone

**Settled (2026-12-01).** `tifa build`, `tifa check` and `tifa dev` fail for a `Layout` function that turns visitors away by their session while a `Load` or `Layout` below it does not check too. Turning away is returning `tifa.Redirect`, `tifa.ErrNotFound` or a `tifa.Error` with a constant 4xx status, in the function or in one of the module it passes the Ctx to and keeps the error of, on a path that depends on `tifa.Session` and that a visitor who is not signed in can take. A `Load` below checks when it reads `tifa.Session` (also through a function it passes the Ctx to) or passes that Layout to `tifa.Use`, also through another Layout that does. The message names the Layout and each `Load` and `Layout` to change, and says to add `tifa.Use(c, pkg.Layout)` (or the function that checks) at the top, or to move the check into `OnRequest`. Before, only the docs said not to check in a Layout alone.

**Why.** Such a check guards nothing below it, and visitors of a live app get in where nobody decided, which is one of the promises of [How ideas are weighed](#how-ideas-are-weighed). A data request runs only the Loads it lists: a link click between pages below the Layout leaves the Layout out when the browser still has its data, and anyone can send one for a page alone. The server cannot tell such a request from a safe one, since it never runs the Layout. The build can see the pattern, and the fix is one line, so there is no switch to turn it off. Until 2026-12-01 the answer also carried the data of the page when the Layout ran and refused, see [The routes below a failed route](#the-routes-below-a-failed-route).

**Left out on purpose, so that the check never fires for an app that is safe.** Every Layout of an app whose `OnRequest` reads the session, since the build cannot tell which routes it guards. A `Load` that passes the Ctx to code the build cannot read, such as an interface method or a function value. A refusal only signed-in visitors meet, such as a sign-up area that sends them on: the build takes what a visitor who is not signed in reads from the session as its zero value. A refusal on anything but the session (a cookie or a header of the app's own). A page without a `Load`.

**Reopen when** an app that is safe is refused, such as a page below a checking Layout whose data is meant for every visitor and where the one line does not fit.

### The routes below a failed route

**Settled (2026-12-01).** When the `Load` or `Layout` of a route fails (an error, `tifa.ErrNotFound` or `tifa.Redirect`), every route below it on the chain gets the result of that route in the answer: in the render input and the hydration data of the page, in the boot data of a page without SSR, and in the answer to a data request. Their own data and errors are dropped. The routes above keep theirs. The Loads still all run at the same time, and only what is sent is chosen. Before, the answer carried every result that succeeded, so a page's data went out under a Layout that refused (every release from v0.0.1 to v0.9.4).

**Why.** A route below a failed one never shows, so its data has no use in the answer, and a Layout that refuses is how apps say who may see the pages below. The result of the failed route is what a `Load` that passes that Layout to `tifa.Use` returns already, so the router shows the same page, and a route without a result would make the render and the boot data ask for it again. Running the Loads one level after another would keep a Load below from running at all, but costs every page that succeeds the time of each level of its chain.

**What it does not cover.** A `Load` below still runs: what it does besides returning data (a header, a cookie, a write, the time it takes) still happens, which is why a `Load` only reads. `OnError` still sees an unexpected error of such a `Load`. A data request that leaves the Layout out never runs it, which the build check in [A check of the session in a Layout alone](#a-check-of-the-session-in-a-layout-alone) covers.

**Reopen when** an app needs the Loads below a Layout not to run at all when it refuses, and `OnRequest` cannot do the check.

### Stronger promises about the session in the browser

**Turned down (2026-11-02).** A full page load after sign-in, comparing a hash of who is signed in, keeping tabs in step with each other, a promise about pages the browser restores from its back and forward cache, a session that lasts longer each time it is used, and a second cookie that only says "signed in".

**Why not.** Next.js, Nuxt and React Router promise none of these, and each one adds a mechanism that can go wrong. A session that grows with use needs a conditional update in every store and can bring back a session that was just deleted.

**Instead.** The page loads its data again after sign-in and sign-out, a session ends at a fixed time, and the browser keeps one copy of what `Exposed()` returns. The app implements the store, and a memory store is the default: [Sessions](../pages-and-data/sessions.md).

### Session.In, Session.Out and Browser()

**Turned down (2026-11-03).** `Session.In` and `Session.Out` components that put a `span` around their children, a public `data-session` attribute as a second way to do the same, and `Browser()` as the name of the method that says what the browser gets.

**Why not.** A `span` is wrong around a `div`. Two ways to do one thing mean nobody decided. A misspelled component does not compile, and a misspelled attribute fails without a word.

**Instead.** `SignedIn` and `SignedOut` from `tifa/client`, which add no element, and `Exposed()`: [In the browser](../pages-and-data/sessions.md#in-the-browser).

### A built-in Redis or SQL store, and sign-in itself

**Turned down (2026-11-02).** Stores for Redis and SQL in Tifa, a file store for `tifa dev`, and passwords, OAuth or users as part of the framework.

**Why not.** A session has one job, keeping the page and the person apart. Where it is kept and who a user is belong to the app.

**Instead.** The app implements `Get`, `Put` and `Delete` and sets the store in `OnStart`: [Where to store sessions](../pages-and-data/sessions.md#where-to-store-sessions). Signing in is a guide: [Sign in and sign out](../guides/sign-in.md).

**Also turned down (2026-11-30).** Sign-in code in the app `tifa new` writes (a users table, password hashing, sign-up, sign-in and sign-out, as the authentication generator of Rails 8 and `phx.gen.auth` do), and a separate generator command for it. Signing in stays the guide, [docs/guides/sign-in.md](../guides/sign-in.md).

### A CSRF token

**Turned down (2026-11-02).** A token in every form.

**Why not.** Every write passes `http.CrossOriginProtection` of the standard library, which reads `Sec-Fetch-Site` and otherwise compares `Origin` with `Host`, and the session cookie is `SameSite=Lax`.

**Instead.** The check is always on: [Cross-site writes](../build-and-deploy/headers-and-origins.md#cross-site-writes).

### A setting that turns Secure off

**Turned down (2026-11-18).** `session.secure`.

**Instead.** The cookie stays as it is, and the log gets one warning when `tifa.SetSession` answers a request that is neither local nor HTTPS. That is Tifa checking its own cookie, not the app's.

## Database

### Tifa has no database layer (migrations are app code that uses goose)

**Settled (2026-11-27).** Tifa ships no database package: no migration runner, no schema tool, no ORM. `tifa new` writes the database code into the app, as it writes `db.go`: `migrations/001_init.sql` in goose's format, `migrate` in `db.go`, which runs the files with github.com/pressly/goose/v3 (the Provider API, dialect `sqlite3`) at `OpenDB` and in the command `migrate` (see [When migrations run](#when-migrations-run-at-start-or-before-the-switch)), `migrate_test.go` (`TestSchema`, `TestDropsSayWhy`) and `schema.sql`, which `TestSchema` writes. Tifa keeps only what depends on how it deploys, and the docs say it: what `tifa deploy` needs from any migration tool ([Another migration library](../guides/database.md#another-migration-library)), the rules that keep a rollback working, and the SQLite table rebuild.

What `migrate` adds around goose, each a few lines: goose gets a `*sql.DB` of its own with one connection, closed before the app opens its pool, so a `-- +goose NO TRANSACTION` file that turns foreign keys off never hands that connection to the app. goose runs every statement of such a file on one `*sql.Conn` (the Provider API, v3.30.2), but returns that connection to the pool it was given. One `slog.Warn` when the database is at a version above the newest file, since goose skips such versions without a word. Without `db.backup`, a `VACUUM INTO` copy before files run on a database that ran some.

**Why goose.** Applying migrations is a library's job, not Tifa's. goose is MIT licensed, widely used (about 11.8k stars and 8.8k dependent modules), released every few weeks, works with any `database/sql` driver, links three small packages besides the standard library, builds with `CGO_ENABLED=0`, and starts on a database a newer release migrated. A Postgres app keeps the same code with another dialect.

**Turned down.** A runner of Tifa's own, as `tifa new` wrote it for a day (`migrate.go`, with SHA-256 records of each file): it was SQLite only, coding agents do not know it, and a bug in it lives on in the copy of every app, which only an "Upgrading:" note can reach. A declarative schema that a tool diffs into `ALTER` statements: it cannot tell a rename from a drop and an add, SQLite table rebuilds are where such tools lose rows, and an older release after a rollback would "fix" the newer tables. Go migrations: data work in Go goes in an app command or a job. A drop check in `tifa check`, and a CI step that fails when a merged migration changes: the app's `TestDropsSayWhy` covers the first.

**Instead.** [Change the tables](../guides/database.md#change-the-tables).

**Reopen when** goose stops being kept up, or a deploy need comes up that goose cannot meet.

### Rolling back the database with a release

**Turned down (2026-11-27).** Down files, or `tifa deploy rollback` (or the automatic rollback of a failed deploy) undoing the migrations of the release it leaves, or restoring the database from before them.

**Why not.** It would throw away what visitors wrote after the migration: a down step that drops a column drops what was written into it, and a restore loses every write since, on every table. A down file is also known only to the newer release, which is the one being thrown away.

**Instead.** The database stays where it is and older releases run on it. Each release must run on the tables of the next ones: add, then stop using, then drop in a later release. To undo data, restore from `db.backup` or from the copy `OpenDB` keeps: [Roll back](../build-and-deploy/deploy.md#roll-back).

### A program that finds migrations it does not have

**Settled (2026-11-27).** When the database is at a version above the newest file of the program (a newer release ran more files and was rolled back), goose skips those versions and `migrate` logs one `slog.Warn` line with the version of the database and the newest file, then starts. Flyway does the same by default.

**Why.** Refusing to start turns the automatic rollback of a failed deploy into an outage: the older release would refuse the database the newer one left. golang-migrate does refuse (`no migration found for version N`), which is why the docs name it. The rules above make the older release work on those tables.

### Checking that a migration did not change after it ran

**Turned down (2026-11-27).** A check at start that a file which ran is the same as when it ran, as the runner of Tifa's own did with SHA-256 records. goose keeps versions only.

**Why not.** It would mean code of Tifa's own around goose again, kept in every app's copy. The edit of a file that ran never reaches the databases that ran it, so the rule "never edit a file that ran anywhere but on your machine" stays, in the docs, the notes of the app and the skill.

**Reopen when** apps lose data or time to edited migrations, or goose gets such a check.

## Rendering, memo and Cache

### React Server Components

**Turned down (a hard constraint from the start, written down 2026-11-26).** Components that run only on the server, fetch their own data while they render and reach the browser as the RSC payload, as in the App Router of Next.js and the RSC mode of React Router.

**Why not.**
- Go loads all the data of a page before the render and hands it in, and the render does no application I/O. A component that waits on a database or an API while it renders would put that I/O into the JavaScript engine, where the pool of VMs and the render time limit assume there is none.
- The render memo keys a page by the data its `Load` functions returned. With data fetched inside components, the key could not tell when the HTML changes.
- RSC needs a second module graph for the server, the serializer of its payload with references to client components, and a streamed answer. Tifa renders complete HTML in one pass without streaming, so it would be a second way to render and a second protocol to keep safe. The security advisories of React in 2025 and 2026 are in RSC and Server Functions: decoding what a request sends to them is attack surface that a page render without them does not have.
- Data has one place: `Load` and `Layout` in `route.go`, with their types written to `route.gen.ts`.

**Instead.** `Load` and `Layout` in Go, and `Suspense` with a fetch in the browser for what only the browser can load. Code that must not reach the browser stays in Go. [Philosophy](../start/philosophy.md) gives the short version to app authors.

**Reopen when** apps show a measured cost that only server components remove, such as large browser bundles from components that only format data, and Go cannot take that work.

### Keeping the site files for a short time

**Turned down (2026-11-26).** Keeping `/sitemap.xml`, `/llms.txt`, `/llms-full.txt` and the `.md` versions for a short time, the first idea being 10 seconds, so that a crawler that loops on them does not cost a build each.

**Why not.** A file would be old for that time, and a post would not be in the sitemap from the moment it comes out, which [the SEO guide](../guides/seo.md) promises. The [render memo](../reference/memo.md#site-files) gives the same saving with nothing old.

**Instead.** The function of `SetSitemap` and `OnRequest` run on every request, and the files are keyed by what the function returned, in the one memo with the pages and its one size. The list is the same, so the file is not built again, and a changed list shows at once. Only a 200 is kept.

### Markdown to HTML in Go

**Turned down (2026-10-29).** A `Load` that turns Markdown or other content into HTML in Go, with goldmark or a template.

**Why not.** Tifa is not a template engine. Rendering in Go would lose the React ecosystem: remark and rehype plugins, and components inside the content.

**Instead.** `Load` returns the content and React renders it: [Markdown and front matter](../pages-and-data/content.md).

### A react-markdown parse cache

**Turned down (2026-11-16).** Keeping the parsed Markdown between renders.

**Why not.** When the render memo hits, nothing is parsed anyway, so the cache would only help misses, for its memory.

**Instead.** The [render memo](../reference/memo.md). An optimization that overlaps with the memo is first measured on what is left after memo hits.

### A cache version set by the app

**Turned down (2026-11-18).** Letting an app declare a version so the render memo hits more often, or changing the data of `examples/shop` to raise its hit rate.

**Why not.** It moves the framework's job to every app, and tuning the example for a score makes the measurement say nothing about real apps.

**Instead.** Better memo hits come from the framework side only.

### A switch that lets renders yield the CPU

**Turned down (2026-11-08).** A setting that makes a long render give the CPU to short requests.

**Why not.** It would rest on behavior of the Go scheduler that Go does not promise.

**Instead.** Keep `GOMAXPROCS` above `ssr.vms`. Since 2026-11-30 the program does it by default: it sets `GOMAXPROCS` to `ssr.vms` + 1 when the CPUs are not more than the VMs and nobody set it (see [Sizing the program from the machine](#sizing-the-program-from-the-machine)). The measured cost of not doing so is in [Settings](../reference/settings.md) under `ssr.vms`.

### A place for styles collected after the render

**Turned down (2026-11-25).** A way for an app to put text into the head once the render is over, which styled-components (`ServerStyleSheet`) and the cssinjs of Ant Design need: they keep the styles of a render in a sheet and expect the server to write the sheet into the head afterwards.

**Why not.** Both libraries are on their way out, and Tifa does not add API for them. Libraries that write a style next to each component as they render (Emotion, so MUI and Chakra UI), that ship a CSS file (Mantine, daisyUI) or that have no styles of their own (Base UI, React Aria, Radix) need no such place.

**Instead.** Nothing in Tifa. `test/apps/uilibs` shows what an app can do by itself: write the sheet out at the end of the page for styled-components, and the static `antd/dist/antd.css` for Ant Design. Those two pages are there because their code once made the build run without end, not to keep the libraries working: when an upgrade breaks what the test says about their styles, that part of the test goes.

**Reopen when** a library that many new apps choose needs it.

### Timers in the server render

**Settled (2026-12-18, replaces the entry of 2026-12-17).** The VM has `setTimeout` and `setInterval`: they register nothing, never run their callback and return a new id each, from 1 up. `clearTimeout` and `clearInterval` do nothing. `requestAnimationFrame`, `cancelAnimationFrame` and `requestIdleCallback` stay missing. Under `tifa dev` a timer the code of the app sets while rendering logs a warning, once for each place. The docs still say to load components built on packages that use timers with `clientOnly` from a `.client.tsx` file.

**Why.** A render ends when its promise jobs run out and never waits for time, so no timer can fire. Without `setTimeout`, packages that set one while they render to clean up later (nanostores, @tiptap/react), debounce (react-virtuoso) or keep it when they load (gsap, @splidejs/react-splide) failed every page that imported them with a `ReferenceError`. Renderers that run React in an engine with no event loop do the same: react_on_rails stubs `setTimeout`, `setInterval` and `clearTimeout` and drops the calls, react-rails stubs `setTimeout` and `clearTimeout` and logs each call. A scan of 286 packages with the stubs changed the result of these 5 only, the other pages rendered the same HTML byte for byte, and React, TanStack Router, seroval and Tifa's runtime take no other path when `setTimeout` exists. The cost is that a timer set in a render does nothing where it threw: the warning of `tifa dev` names the place, and code that waits for a timer still fails, as a render that never settles. `requestAnimationFrame` stays missing as no package in the scan needed it, and a package that finds no `requestAnimationFrame` picks a timer or does the work at once.

**Reopen when** a package that many apps use renders wrong HTML because its timer did not fire, or fails for want of `requestAnimationFrame`.

### import.meta.url in the server render

**Turned down (2026-12-18).** Building the SSR bundle with `import.meta.url` set to a URL such as `file:///ssr.js`, in place of the `file://<eval>` the VM gives it, which `new URL` refuses. pdfkit, which @react-pdf/renderer uses, resolves a path against it while it loads.

**Why not.** Vite rewrites `new URL('./logo.png', import.meta.url)` in the code of an app to the URL of the asset in the browser bundle only. With a URL in the server render, such a page would render `file:///logo.png` on the server and `/assets/logo-<hash>.png` in the browser, a wrong address with no error, where it now fails with `Invalid URL`. And it would not make @react-pdf/renderer work: its packages read `Buffer` as soon as they make a PDF.

**Reopen when** a package that many apps use fails for want of it and renders right with it.

### Keeping whole pages in the program

**Removed (2026-11-09).** A store of finished pages in memory, with the settings `cache.whole_page` and `cache.ignore_query`.

**Why not.** The render memo is always right and covers every page. Keeping a page for a while, at the price of showing an old one, is the job of a CDN, and the two should not share a name or a setting.

**Instead.** The [render memo](../reference/memo.md), and `const Cache`, which only makes the request anonymous and sets `Cache-Control` for a CDN: [Cache for CDNs](../pages-and-data/ssr-and-cache.md#cache-for-cdns).

### A memo of pieces smaller than a Layout

**Turned down (2026-11-08, 2026-11-09).** Keeping the HTML of a part of a page that does not change with the request, and keeping the page while rendering its Layout again.

**Why not.** Tifa cannot know how an app writes its pages, so it cannot tell which part stays the same. A Layout whose data changes while the data of the page does not is rare.

**Instead.** One memo entry for each page, whose key is also the ETag.

**Reopen when** there is a design that keeps the rendered Layout and renders only the page into it, with nothing for the app to write. Nothing smaller than a Layout.

### One memo entry for every visitor of a page that does not read the session

**Turned down (2026-12-02).** Leaving the session out of the key of a render that never called `useSession`, so that signed-in visitors share one entry, with their session put into the page after the lookup.

**Why not.** Each way it can go wrong shows one visitor's page to another: a read of the session that the tracking misses, or a browser that gets a 304 for the page of the person who used it before, since the key is also the ETag. Saving memory is not worth that.

**Instead.** The session stays in the key. Room for more entries comes from a disk tier of the memo.

### How the memo chooses what to drop

**Settled (2026-11-26).** The memo is a segmented LRU. A new page enters a probation list, and a second hit moves it to a protected list that holds up to 80% of `ssr.memo_size`. When protected is full, its least recently used page goes back to the head of probation, and pages are dropped only from the tail of probation. A page larger than the protected share stays in probation.

**Why.** With a plain LRU, a run of addresses that come once (a search term, a page number nobody asked before) pushes the home page and the popular products out, and every normal visitor then misses. A page seen once is the first to go now, and one that is asked for again and again stays.

**Not chosen: W-TinyLFU** (Caffeine, Ristretto). It needs one more structure for counting how often each key is seen. For a memo of pages, a segmented LRU is enough.

### How the disk tier of the memo stores pages

**Settled (2026-12-01, 2026-12-02), shipped in v0.12.0.** A disk tier below the memo in memory keeps pages the memory drops. It writes files of 64 MiB only at their end, gathers entries in memory and writes them in large pieces, and drops the oldest file whole when the folder is full. Nothing is written in place. It treats every page alike, signed in or not. Until the folder first reaches `ssr.memo_disk_size` after a start, every page the memory drops goes to disk. From then on, a page goes to disk only when the memory drops it after it was hit at least once there. The tier stays simple: the memo is there for the pages a CDN cannot keep, those that change with the visitor, and pages that look the same for everyone are often kept by a CDN anyway.

**Why.** Disks and the page cache are fast at large writes in order and slow at small ones in place, as Kafka, Bitcask and CacheLib's Navy all build on. Writing every page the memory drops wrote 3.5 to 28 GB per million requests in a simulation of a real CDN trace and of sites of 50,000 to 500,000 pages. Writing only those hit once wrote 45 to 500 times less and kept 60% to 98% of the hits gained. But when the whole set of pages fits in the folder, it kept a site of 50,000 pages at 71% hits against 99.5%, and the example shop gained 1 to 6 points instead of more. Filling the folder first costs one write of its size, and gave the hits of writing every page on the synthetic sites (2026-12-02).

**Not chosen.** One file per page (a file system makes a poor store of many small files), bbolt, pebble or SQLite (more than a cache of pages needs), writing every page the memory drops (see above), writing every page while the folder is under 75% (0.5 to 1.5 points fewer hits for a little less writing), and writing only the pages of visitors not signed in (the memo treats every page alike).

### The default size of the memo follows the memory

**Settled (2026-12-04).** `ssr.memo_size` is `32MiB` when the program knows the memory of the machine (internal/config/machine.go: the RAM, or the limit of the cgroup when lower) and it is below 768 MiB, and `64MiB` otherwise, which includes a system where the memory is not read. A server with 1 GB reads about 960 MiB and keeps `64MiB`. Load decides it at run time, when no source sets `ssr.memo_size`, and sizes `ssr.vms` and `GOMEMLIMIT` with that value. `config` says "the default for <machine>" for it, as for `ssr.vms`. `tifa deploy setup` writes no `SSR_MEMO_SIZE`.

**Why.** Two VPS with 1 CPU and 512 MB (458 MiB for the system), the shop on SQLite with a database of 208 MB, requests at a fixed rate (91.5% anonymous storefront pages over more URLs than the memo holds, 2.5% signed-in workbench pages, 6% writes): `32MiB` and `64MiB`, both with the disk tier, carried the same 50 requests a second, and 503s began at 55 for both, from the full render queue of one VM. Over 30 minutes at 28 requests a second, anonymous memory was flat at about 148 MiB with `32MiB` and 168 MiB with `64MiB`, and `MemAvailable` stayed above 137 MiB and 111 MiB. The smaller memo costs nothing there and leaves room on a box with no swap. The disk tier gave little under writes: the page data carries exact stock, so a checkout gives the pages it touches new keys. Only 318 to 1,414 of 46,600 anonymous requests were read from disk, while the folder wrote 870 to 915 MB in 40 minutes and the free disk of a 5 GB box fell from 1.7 GB to 0.4 GB. That is why setup sizes the disk tier from the free disk.

**Turned down.** A `SSR_MEMO_SIZE` written into `.env` by `tifa deploy`: the runtime default also covers Docker, Kubernetes and a plain binary, which no deploy command touches, and a line in `.env` would beat `tifa.yaml` and need a rerun to change when the server is resized.

**Reopen when** a measurement on a machine below 768 MiB shows a memo of `32MiB` costs more than a fifth of the requests answered, or the limit of 768 MiB cuts a size class of machines in the wrong place.

### A priority for the memo in route.go

**Turned down (2026-11-26).** A priority, or any value besides `false`, for `Memo` in `route.go`, to say which pages the memo should keep when it is full.

**Why not.** The pattern of requests already shows which pages are hot. A priority written by hand is guessed, and everyone writes high for their own pages. It is also one more switch to learn. Redis, Varnish, CDNs and Next.js `cacheLife` have no priority for each entry either.

**Instead.** `Memo` stays `false` or nothing, and the memo keeps what is asked for again and again (see the entry above).

**Reopen when** there is data that pages which cost a lot to render but are asked for rarely are pushed out again and again. Look first at weighing by render time and size, done by Tifa itself, and not at a setting the app has to fill in.

### Finding data that changes on every request

**Settled (2026-12-01).** A `Load` whose data differs on every request (the time, a random value, a slice in the order of a Go map, rows without `ORDER BY`) makes its page miss the memo every time. Tifa reports it in three places, and only says what it saw: the fields that differ, their values, and that the HTML did not change. It never says a field is unused, never guesses why, and never changes the data.

- `tifa dev` compares a render with the last render of the same URL for the same session, and warns once for each route while it runs. It remembers at most 1024 URLs and 16 MiB of their data, the oldest going first.
- `tifatest.StartPages` runs the `Load` and `Layout` functions of each request of a page the memo keeps twice, renders both, and fails the test (`t.Errorf`) when the data differs and the page shows the same. It also fails on the clock check of `tifa dev` (a second render with the clock 36 hours on) and notes the time reads that left the HTML the same with `t.Logf`.
- A running program logs nothing. `tifa.Stats().Memo` counts `Hits`, `Misses` and `Shared` for each route (by `c.Pattern()`, `""` for no route, the site files by name), and `SamePage`, the renders whose page shows the same as the last entry of the same URL in the memo. The memo keeps a hash of what each entry shows and the last entry of each URL it holds, so this costs a hash on each render that enters the memo and nothing on a hit, and its memory follows the entries.

What a page shows is its HTML before the last `</div><script`, where the scripts that carry the data begin.

**Why.** Running the `Load` functions again in `tifa dev` after the answer would cost every request and need the Ctx after the handler returned, which Ctx forbids. Comparing with the last request misses a page asked for once, which is why `StartPages` runs them twice in one request. A test does not compare two requests, since a write between them would fail it for a real change. Data the page shows only in the browser, or only sometimes, looks the same as data it never uses, so the message cannot say more than the facts.

**Not chosen.** A log line in production: it would repeat for every request of a busy page, and the counts say the same. Counting by URL: a site with many URLs would grow the map without end.

### Fewer page switches

**Kept as they are (2026-11-23).** Dropping one of `const SSR`, `const Cache` and `const Memo`, or moving them out of `route.go`.

**Why not.** The build needs each of them: `SSR` for what goes into the SSR bundle, `Cache` for the check that no `Load` of the page reads a cookie or the session, and `Memo` for the check in `tifa dev`. `LayoutSSR`, `BodyLimit` and `ReadTimeout` were removed in the same round, see [Route constants for what a request can set](#route-constants-for-what-a-request-can-set).

### A list of query parameters written by hand

**Turned down (2026-11-09).** A setting that lists the query parameters that count for the render memo, and making the first render in the browser use the reduced URL too.

**Why not.** The list exists already: the parameters that the `Load` and the Layouts of the page take. A second list would drift from the code. The second idea was built and dropped: nothing tells when an app's own Suspense boundaries are done, and it raced with early navigation and with history entries. It was built again on 2026-11-26, so that links built from the query of the page hydrate as the server wrote them: the router hydrated at the render URL and then moved to the address bar. It was dropped for the same reason, since it relied on React hydrating the dehydrated Suspense boundaries before the move, and for two more: an effect that ran on mount could not read a parameter of the address that no `Load` reads, and a write built on `prev` then wiped it, and a landing page with `utm_source` got a second router event, which counted the visit twice in analytics.

**Instead.** The memo key and the URL given to the render hold the path and those parameters, sorted by name, so `?x=random` makes no new entry. A 404 and a page whose `Load` failed are not kept: [Query parameters](../reference/memo.md#query-parameters). The router writes every query parameter in the order of its name, those no `Load` reads too, and the browser puts the address bar in that order before it takes the page over, so a link built from the query of the page has the same href on the server and in the browser whatever the order of the address. A parameter no `Load` reads still makes such a link differ, which the docs on that rule say how to avoid.

**Reopen when** that difference, on landing pages with a parameter no `Load` reads, causes problems in real apps.

### A cache switch on a Layout

**Turned down (2026-11-02).** HTTP caching of the data of one Layout, and navigation data that a CDN may keep.

**Why not.** No framework caches by Layout at the HTTP level, and Cloudflare does not look at `Vary`.

**Instead.** Navigation data is always `private, no-cache`, under a URL that differs from the page's (`?_tifa=`), so a CDN never answers it with the HTML. To keep the data of a Layout, cache it in Go.

### A long cache time for public/

**Turned down (2026-11-02, again 2026-11-20).**

**Why not.** A file in `public/` keeps its name, so any cache time shows the old file for that long after a deploy. Next.js, Vercel, Netlify and SvelteKit do not add one either.

**Instead.** Files under `/assets/` have a hash in the name and are kept a year, `immutable`. `public/` is `no-cache` with an ETag: [Start an app](../start/app.md).

### Renaming `_tifa` to `__tifa`

**Kept as it is (2026-11-18).** The query parameter of navigation data, next to the path prefix `/__tifa/`.

**Why not.** It would only look tidier, and docs and CDN rules are written with `_tifa`.

**Instead.** The names an app or a CDN can meet are fixed: [Compatibility](../reference/compatibility.md).

## Build, types and tools

### Default imports of CommonJS packages

**Turned down (2026-12-18).** Having the Vite plugin set `legacy.inconsistentCjsInterop: true` for every app, or dropping `"type": "module"` from the `package.json` of `tifa new`, so that `import X from 'pkg'` of a CommonJS package that sets `exports.default` gives `exports.default` again. Under Vite 8 such an import in an app with `"type": "module"` gives the whole module, as in Node, and React fails with `Element type is invalid ... but got: object` on the server and in the browser. A scan of popular packages found 9 that do this (react-slick, react-countup, highcharts-react-official and others).

**Why not.** Vite made the change on purpose and has deprecated the option, which it means to remove (vitejs/vite#23145). A framework that turns on a deprecated option for every app goes against the tool it is built on and breaks again when the option goes. Dropping `"type": "module"` helps new apps only and makes Vite warn about the ES module files of `.tifa/`. The problem is the same in every Vite 8 app, and the fix in the app is one line.

**Instead.** [Find out why `tifa dev` shows an error](../build-and-deploy/dev-errors.md#element-type-is-invalid-expected-a-string-but-got-object) has the error and the line that takes the component out of the module.

**Reopen when** Vite offers a way to keep the old default import that it does not deprecate.

### Other ways to keep the generated types fresh

**Turned down (2026-11-25).** Three ways to make sure `route.gen.ts` is never older than its `route.go` when `tifa dev` is not running: a TypeScript language service plugin that writes the types again, `tifa gen --watch`, and keeping `.tifa/` in git.

**Why not.**
- A language service plugin runs in an editor only. `tsc` does not load it, and an agent runs commands, not an editor.
- `tifa gen --watch` is a second process to start and to forget. `tifa dev` already writes `.tifa/` again on every save.
- Files kept in git are as old after a change to `route.go` as files that are not, until a command writes them again. They would also add a diff, and conflicts, to every change of a route.

**Instead.** The same as for the entry above.

### Checks that only tifa dev runs

**Turned down.** Relying on `tifa dev` to catch a mistake.

**Why not.** An agent may build, test and deploy without ever starting `tifa dev`.

**Instead.** Checks go into `tifa build` and `tifa check`, which every path runs.

### The flags of go build

**Settled (2026-11-27).** `tifa build` passes `-trimpath` and `-ldflags=-w` by default, and never `-s`. `build.debug_info: true` leaves out both, for Delve. The flags of `GOFLAGS` stay: a `-trimpath` there in any form, or a `-w` or `-s` in its `-ldflags`, decides instead. `tifa dev` never passes `-trimpath`, so its panics give full paths an editor can open, and it follows `build.debug_info` for `-w` (2026-11-30: DWARF cost about 0.1 s of a 0.86 s Go rebuild there). `--debug-info` of both commands sets it for one run.

**Why.** A program with no folders of the build machine shows no user name or home folder in its panics, and the same code builds the same program on another machine. `-s` would take the symbol table that `go tool nm` reads, for little size.

**Reopen when.** A tool an app needs reads the full paths of a built program.

### A browser target in tifa.yaml

**Turned down (2026-11-30).** `build.target` in `tifa.yaml`, which gave the browser bundle a syntax target of `es2020` by default, in place of Vite's.

**Why not.** It was a second place for a setting Vite already has, with a default older than Vite's, and every app paid for it in bundle size and speed for browsers few visitors still use. Vite's default follows what Baseline calls widely available and moves with each Vite release, which is the best practice an app gets without reading anything.

**Instead.** The browser bundle has Vite's default target. An app that must reach older browsers writes `build.target` in its `vite.config.ts`, and the Tifa plugin moves it to the browser bundle only, so the SSR bundle stays ES2022 for the engine.

**Reopen when** apps keep needing older browsers and setting the target in `vite.config.ts` proves hard to find.

### A build without Node

**Turned down (2026-12-08, put off on 2026-11-19).** Bundling with esbuild inside `tifa`, or growing the JavaScript engine into a runtime that runs npm and build tools. The user dropped it for good: it is not on the roadmap and is not brought up again.

**Why not.** An app would only save one install, and it still needs npm for its packages. It would lose what comes with Vite: Fast Refresh, Vite plugins, remark and rehype, the rewrites that make renders faster, and the way of writing an agent already knows. The engine cannot load native modules such as Rolldown.

**Instead.** `tifa build` and `tifa dev` run the app's own Vite on Node. The running app needs no Node.

### How tifa dev renders pages on the server

**Settled (2026-12-01).** `tifa dev` renders through Vite's module runner by default: the beastjs VMs of the dev program import the server modules from Vite's dev server, and after a save each VM drops the changed modules and those that import them and imports them again. `dev.ssr: bundle` in `tifa.yaml`, or `tifa dev --ssr=bundle` for one run, builds an SSR bundle on every change as before. `tifa build` and the built program do not change, and only the dev program gets the functions that reach the dev server.

**Why.** On the example shop (Apple M4, warm caches, the two modes taken in turns): a page or component edit took 0.25 s from save to new HTML against 2.6 s, a change of the route manifest 1.9 s against 4.5 s, a change inside a Go function 1.84 to 1.89 s against 1.68 to 1.77 s (the restarted app imports the modules into its new VM, about 0.2 s more). On 2026-12-01 the new VM took the answers of the runner endpoint in one request and left the source maps with it, which brought the runner to 1.55 to 1.68 s against 1.29 to 1.38 s for the bundle, measured again with the same method in turns. What is left of the 0.3 s is the 0.2 s that QuickJS takes to compile the 8.6 MB of source of the shop (the bundle is tree shaken and holds less) and the module bodies that run, and Node held 0.82 to 0.87 GB with peaks of 0.94 GB against 1.1 to 1.3 GB with peaks of 1.7 GB. All 400 pages of the shop and the pages of the test apps (MUI, Radix, i18next, lucide, Tailwind CSS, TanStack Query among them) rendered the same HTML in both modes, apart from pages that differ on every render. Other Vite frameworks render this way in dev. The cost is the app: about 280 MB after 20 page edits against 120 MB, and 360 MB after 600, since the modules are neither bundled nor trimmed. A dev VM past half its memory limit is replaced, which bounds it.

**Turned down.**
- An SSR bundle on every change as the default. The full build on each save is what made an edit take seconds and Node hold over a gigabyte. It stays as `bundle`, for a library that breaks only under `tifa dev` and for the build path production takes.
- A short-lived child process for each SSR build, so that Node gives back what a build leaves behind. A worker thread per build already gives it back (v0.9.3), and the build itself, which is what a save waits for, stays as slow.
- Vite inside beastjs, so that `tifa dev` needs no Node. Vite needs most of Node (the file system, servers, file watching, worker threads, child processes) and native bundlers such as Rolldown that a pure Go engine cannot load.

**Reopen when** the module runner renders a page differently from the build in a way the dev environment cannot be made to match, upgrades of Vite keep breaking the parts Tifa uses (the dependency optimizer of the ssr environment, `perEnvironmentStartEndDuringDev`, `vite/module-runner`), or the memory of the dev program becomes a complaint on small machines.

### Running go build beside the analysis in tifa dev

**Turned down (2026-12-01).** Starting `go build` at the same time as the static analysis after a save of Go code, and building again when the analysis changes the route manifest.

**Why not.** It was built and measured on the example shop (Apple M4, 48 saves each, taken in turns with `main`): "ready in" went from 1.37 s to 1.27 s at the median, less than the 0.2 s of the analysis, since the two compete for the same cores. It took about 360 lines in the dev build: a lock on the generated code, a fingerprint of the code each build used, and stopping and waiting for a build whose code went stale. That much concurrency in the path every save takes is not worth 0.1 s.

**Instead.** The steps run one after another. A Go save also runs the bundle when Tailwind CSS scans `.go` files for class names, which is needed.

**Reopen when** the analysis or `go build` of a common app takes much longer, so the overlap would save far more than 0.1 s.

### A watchdog thread for a stuck Vite driver

**Turned down (2026-12-02).** A thread in the Node driver that ends it when its main thread hangs, for the case where a Vite plugin blocks the main thread and `tifa dev` alone is killed with SIGKILL, so the driver is left running.

**Why not.** It takes two rare things at once, a plugin that blocks Node and a SIGKILL of `tifa dev`, and the watchdog would run in every dev session to cover it.

**Reopen when** apps hit it.

### A looser check of the TanStack Router version

**Turned down (2026-11-16).** Accepting the version before the pinned one too, and asking TanStack for public API in place of the internal parts Tifa uses.

**Why not.** Server rendering stands on parts of TanStack Router that are marked for frameworks only. With one exact version, what was tested is what runs.

**Instead.** A test names every internal member Tifa uses, and another keeps a fingerprint of each piece of TanStack source Tifa copied. When an upgrade breaks one, it names the function to look at.

### A setting to build with another TanStack Router

**Turned down (2026-11-30).** `build.skip_tanstack_check`, which let `tifa build` and `tifa dev` take a TanStack Router version Tifa is not tested with.

**Why not.** The way out of the check was a way to ship pages that stay blank in the browser, and the user who reached for it could not know that. With the pins brought along by `tifa dev` and `tifa check` (below), the version in `package.json` is the tested one without anybody writing it.

**Instead.** The check has no way around it. To use a newer TanStack Router, upgrade Tifa.

### What tifa dev and tifa check bring along

**Settled (2026-11-30).** Each time they start, `tifa dev` and `tifa check` do steps 3 and 4 of `tifa upgrade`: pinned versions of `package.json` that are behind the Tifa in `go.mod` are set and installed, and the skill and the managed block of `AGENTS.md` are written again when the app has either and they are out of date. Each change gets a line. When `CI` is set (GitHub Actions and most other services set it), they change no file and install nothing: they fail with what is behind and the command to run. `tifa build` does neither.

**Why.** After a `go get` by hand or a bot's pull request, the app was left with old pins and old notes until someone knew to run `tifa upgrade` or `tifa agents`. CI checks what was committed, so a file changed there is lost when the job ends and hides that the commit is behind. `tifa build` runs where the program is made, such as a deploy job, and must not change what it builds from.

**Reopen when** bringing files along surprises people more than the old pins and notes did, or a CI service that does not set `CI` is common.

### pnpm recommended, npm accepted

**Settled (2026-11-30).** Tifa recommends pnpm and accepts npm. `tifa new` uses the pnpm on PATH when it is 10.16 or later, and otherwise npm, with one line that says why and how to get pnpm: no error and no question. An npm app gets a `.npmrc` with `min-release-age=3` in place of `pnpm-workspace.yaml`, and its `package.json`, `README.md`, `AGENTS.md` and CI workflow name npm, so the files of each app show one way. An existing app uses the package manager of its lock file: `pnpm-lock.yaml` means pnpm, and a missing pnpm stops with `npm install -g pnpm`, since npm would write another lock file. `package-lock.json` means npm, installed with `npm ci`. With neither, `packageManager` of `package.json` decides, then what is on PATH. The docs, the skill and the templates of Tifa show pnpm only, and one note in Create an app says npm works too.

**Why.** npm 11.10 has `min-release-age`, so holding back new versions no longer needs pnpm, and a machine with only Node should just work. Two ways in every doc confused beginners, so the docs keep one.

**Turned down.** yarn and bun, which Tifa does not run. Stopping `tifa new` without pnpm (a first version on 2026-11-30), and asking to install pnpm on a terminal.

**Reopen when** apps made with npm keep running into problems that pnpm apps do not have, or yarn or bun is what many apps use.

### Installing for the user

**Settled (2026-11-30).** `tifa new` runs `go mod tidy` and `pnpm install` in the new app, and `tifa dev`, `tifa build` and `tifa check` run `pnpm install --frozen-lockfile` (`pnpm install` without a lock file, and `npm ci` or `npm install` in an npm app) when the app has a `package.json` and no Vite in `node_modules`. When a step of `tifa new` fails, as it does offline, the app stays written, and it names the step, prints the steps left and exits with 0. In CI (`CI` set) none of them installs: `tifa new` prints every step, and the others stop with the install command, which CI runs in a step of its own. A `tifa new` built in a checkout prints every step too, since its `go.mod` needs a replace first.

**Why.** The steps after `tifa new`, and `pnpm install` after a clone, were commands a beginner had to read and type, with nothing to decide. The frozen install takes the versions of the lock file, so it changes nothing that is committed. A failed download is not a failed `tifa new`: the files are right, and the steps left are what the user runs once the network works.

**Reopen when** running the installs surprises people, or a step needs a choice that only the user can make.

### tifa new makes a git repository

**Settled (2026-11-30).** After the files are written and after `go mod tidy` and the install, `tifa new` runs `git init` in the new app and commits what `git add -A` takes, with the message `Initial commit from tifa new`, so `go.sum` and the lock file are in the first commit and the `.gitignore` of the app decides the rest. It skips both, with one line that says why, when `git` is not on PATH or the folder is already inside a git work tree. When the commit fails, most often for want of `user.name` and `user.email`, the repository stays made with nothing committed, one line says to commit yourself, and the exit status is 0, as with a failed install. In CI and from a tifa built in a checkout the step is printed with the others and not run.

**Why.** The app ships `.gitattributes` and a CI workflow, which only work in a repository, and `tifa deploy` writes the git commit of each release to `deploys.log`. `create-next-app`, `rails new` and `cargo new` make the repository too, so a new user expects it.

**Reopen when** the commit surprises people, for example in a folder that a parent repository tracks by a means the check does not see, or a step needs a choice that only the user can make.

### Telling Windows users to use WSL

**Turned down (2026-11-22).** Docs or commands that need WSL on a developer's machine.

**Why not.** Many developers work on Windows, and "use WSL" turns them away.

**Instead.** `tifa dev`, `tifa build` and `tifa deploy` run on Windows itself, and CI tests them on a Windows runner. Nothing on the developer's machine may need `sh`, Unix sockets or Unix signals without a Windows path. The server that `tifa deploy` sets up is Linux.

### Static export, and the app as wasm on a Worker

**Turned down (2026-11-04).** Writing the site out as files, and compiling the app to wasm to run on Cloudflare Workers.

**Why not.** Tifa is for a Go program on a VPS. A static export would need a second set of rules for everything that expects a server, and people choose Next.js for its server rendering and Astro for static sites. wasm on a Worker would be a second Tifa, not a way to deploy this one.

**Instead.** `const Cache` and a CDN in front of the program.

**Reopen when**, for wasm only, someone clearly needs a dynamic Tifa app on Workers.

### An npm package

**Put off (2026-11-07).** `@liustack/tifa`, holding the JavaScript of Tifa and TanStack Router.

**Why not.** It is a second place to release from and a new mistake to make: a CLI and a package of different versions. It would save a few lines of `package.json` and the version check.

**Instead.** The JavaScript ships inside the Go module, and one `go get` upgrades all of it.

**Reopen when** apps keep meeting version problems with TanStack or Vite, or having no types before `.tifa/` is written becomes a real problem.

### A build check that may fail code that is right

**Turned down (2026-11-07).** Checks that guess.

**Why not.** A build that fails code that is right is worse than one that misses a mistake.

**Instead.** A build check fails only what is surely wrong, and catching part of the mistakes is enough. What it cannot be sure of is a warning or nothing.

### Browser errors printed in the terminal

**Turned down (2026-11-03).** `tifa dev` writing the errors of the browser into its own output.

**Why not.** An agent cannot see the browser console, and often not the terminal of `tifa dev` either.

**Instead.** `tifa errors` asks the running `tifa dev` for the errors since the last build, with `--json` and exit code 1 when there are any.

### What the page prints on the server

**Settled (2026-11-26).** Under `tifa dev`, `console.log`, `info`, `debug` and `warn` of a server render go to the log of the app, with the URL of the page and the place of the call in the sources. A built program prints nothing. `error` and a failed `assert` throw in both, and `table`, `dir`, `group`, `groupCollapsed`, `groupEnd`, `time`, `timeEnd`, `timeLog`, `count`, `countReset` and `trace` exist in both and do nothing, except that `table`, `dir` and `group` print as `log` under `tifa dev`.

**Why.** A developer had no way to see what a component printed on the server, and a library that called `console.time` failed the render with a `TypeError`. Printing only changes the log, never whether a render works, so it does not break [Checks that only tifa dev runs](#checks-that-only-tifa-dev-runs): `tifa dev` and the built program succeed and fail together. The VM keeps the calls in a list and Go logs it after the render, so a render still does no I/O. It is not [Browser errors printed in the terminal](#browser-errors-printed-in-the-terminal): that was the browser console, this is the server's.

### A line for each request in `tifa dev`

**Settled (2026-11-26).** The app under `tifa dev` logs one line per request of a route: method, URL, status, time, route and what the render memo did (`memo hit`, `memo miss`, `memo shared`, `memo off`) or `data` for navigation data. Files of the bundle and `public/`, and the requests of `tifa dev` and Vite, get none. A built program has its own line, see [A request line in the built program](#a-request-line-in-the-built-program).

**Why.** A developer who asks "was that a hit?" or "what did the click ask for?" had to read response headers. The app writes the line itself, in the `serve` of a route, so `tifa dev` needs no second place to know the route, and no header is added: the memo word comes from `X-Tifa-Render`, which pages carry anyway.

### A request line in the built program

**Settled (2026-11-30).** A built program writes one `INFO` line, `request`, for each request of a route: `method`, `route` (the template, or the path when no route matched), `status`, `duration` and `bytes` (the body the app wrote, before compression). It goes through `slog.Default()` with the context of the request, so `slog.SetDefault` in `OnStart` decides its format and where it goes. It is on by default, and `server.request_log: false` (`--server-request-log=false`, `SERVER_REQUEST_LOG=false`) turns it off for a very busy app. Files of the bundle and of `public/`, the built-in `/healthz`, `robots.txt`, the session poll of the browser and the 403 of a refused cross-site write get no line (that one has its `WARN`), as Phoenix and Rails leave out static files in production. Under `tifa dev` its own line stays, and the built program's line is never written there. `tifatest` turns the line off, so the output of an app's tests stays as it was.

**Why.** The docs taught a wrapper of about 25 lines for it, with a status writer that must pass `Unwrap` on or streams break, and a live app is hard to run without the line. The maintainer's rule is to choose for the user: the best practice is a line per request with the route template, and an app that does not want it has one setting to turn it off. The name follows `server.compress`, a switch of the server with a noun.

**Turned down.** A level or a sampling setting: the handler of `slog` is where a level lives, and sampling would hide the request that failed. The query string and the URL in the line: a query can carry tokens, and the template groups lines of one page. The journald limits of the server, which `tifa deploy` leaves alone: the default already caps the journal at 10% of the disk and 4 GB, the server may run the owner's other programs, and [Logging with log/slog](../guides/logs.md#where-the-logs-go) says how to change it.

**Reopen when** a busy app measures the line as a cost that the setting does not cure, or apps ask for fields (the user, the request ID) that a handler of `slog` cannot add.

### More in tifatest

**Turned down (2026-11-05).** Assertions of its own, browser automation, a mock of `fetch`, and a parameter that overrides settings.

**Instead.** `tifatest.Start` and `tifatest.StartPages` return a `*httptest.Server`, and a test uses `net/http` and `testing` from there: [Testing apps](../pages-and-data/testing-apps.md).

### A tifatest helper for the URL and status of a redirect

**Turned down (2026-11-30).** `tifatest.RedirectTo(err)` and the like, which return the URL and the status of the redirect a handler returned.

**Why not.** `var r *tifa.RedirectError` and `errors.As(err, &r)` is plain Go, and it is the one way to write it: a helper would be a second way, and the test would read as Tifa code and not as Go.

**Instead.** [Testing apps](../pages-and-data/testing-apps.md#testing-a-function) shows the `errors.As` form.

### Public types as aliases of internal ones

**Turned down (2026-11-30).** `tifa.Ctx`, `Error`, `Fields`, `RedirectError`, `Alternate`, `Sitemap`, `SitemapPage`, `SessionStore`, `ServerStats`, `SSRStats` and `MemoStats` as aliases of the types of `internal/core`, such as `type Ctx = core.Ctx`. They were aliases from the start.

**Why not.** `go doc` and pkg.go.dev show an alias of a type of another package as one line, with none of its fields or methods: `go doc tifa.Ctx.Text` said there was no such method, and pkg.go.dev listed no methods of `Ctx`. An agent or a reader without an editor could not find what `c *tifa.Ctx` does, and the link pkg.go.dev gives leads to a package an app cannot import, next to functions only the server may call. Go turned down showing them: the proposal [golang/go#44905](https://github.com/golang/go/issues/44905) was declined in 2021, with the advice to document everything in the package that has the alias. The Go team meets the same limit in `encoding/json/jsontext` ([golang/go#73435](https://github.com/golang/go/issues/73435), [CL 771860](https://go-review.googlesource.com/c/go/+/771860)) and has no fix yet. Gin, Echo, chi and Fiber define their context in the public package.

**Instead.** `tifa.Ctx` is `type Ctx core.Ctx`, a type of its own with the struct of `core.Ctx` under it: the two pointers convert into each other for free, so the server and `internal/core` keep their access to its fields, and each method of `tifa.Ctx` is a one line call of the method of core that the compiler inlines. The other types are defined in package `tifa`. `internal/core` returns its `ClientError` for a mistake of the client, and each function that hands one to an app turns it into a `tifa.Error` with `core.Public`. Tests fail when an exported type of `tifa`, `content` or `tifatest` is an alias of an internal type again, when `go doc` would not list a method of `Ctx` or a method has no comment, and when a new exported function of `internal/core` may return a `ClientError`.

**Reopen when** `go doc` and pkg.go.dev show the fields and methods of an alias of a type of another package.

## Configuration

### Variants of .env and names for environments

**Turned down (2026-11-03).** `.env.production` and `.env.local`, and a built-in name such as `NODE_ENV` or `production`.

**Why not.** `.env` is not in git, so each machine has its own, and that file is the environment.

**Instead.** One `.env`, read from the working directory, below the real environment. Vite does not read it: [Environment variables](../guides/environment.md).

### The Go runtime names in .env

**Settled (2026-11-28).** `GOMEMLIMIT`, `GOGC` and `GOMAXPROCS` in `.env` take effect: the program sets them with `debug.SetMemoryLimit`, `debug.SetGCPercent` and `runtime.GOMAXPROCS` when it starts, before the settings load, so `ssr.vms` follows a `GOMAXPROCS` of `.env`. The real environment wins, and an invalid value stops the program. Why: `.env` is the environment of a machine, and `tifa deploy env set` writes it, so a memory limit set there was silently ignored. Small machines need `GOMEMLIMIT`: on a 512 MB server the heap of the default settings grew to twice what it held and the kernel killed the program. Other names Go reads, such as `GODEBUG`, stay environment only, since some take effect only at start. No Tifa setting such as `server.memory_limit`: the Go name is the one people and agents know. Since 2026-11-30 the program sets `GOMEMLIMIT` and `GOMAXPROCS` itself when neither the environment nor `.env` does (see [Sizing the program from the machine](#sizing-the-program-from-the-machine)), so a small machine no longer needs them.

### Sizing the program from the machine

**Settled (2026-11-30).** When nobody set them, the program sizes `ssr.vms`, `GOMEMLIMIT` and `GOMAXPROCS` for the machine (`config.Size`, applied by serve):

- It counts the CPUs Go sees as the program starts (`GOMAXPROCS`, which follows a container's CPU limit, or a `GOMAXPROCS` of the environment or `.env`) and, on Linux, the memory: the lowest `memory.max` (cgroup v2) or `memory.limit_in_bytes` (v1) of its cgroup and the cgroups above it, when it is below `MemTotal`, else `MemTotal`. Outside Linux it reads no memory, keeps at most 4 VMs and sets no `GOMEMLIMIT`.
- The process sizes itself for 0.75 of a cgroup's limit, which holds only the program, and 0.4 of the RAM of a whole machine, which the system and other programs share. `ssr.vms` is one VM for each CPU while each VM keeps 40 MiB of that and the Go side keeps 64 MiB plus `ssr.memo_size`, at least one VM. `GOMEMLIMIT` is the rest after 40 MiB for each VM, which take their memory outside Go's, at least 64 MiB.
- `GOMAXPROCS` is `ssr.vms` + 1 when the CPUs are not more than the VMs.
- A value set in `tifa.yaml`, a flag, the environment or `.env` wins, and `GOMEMLIMIT` follows a `ssr.vms` that was set. `./bin/app config` says what was counted, such as `From the default for 2 CPUs and 1.0 GiB of memory (the limit of the cgroup)`, and prints both Go names at its end.

**Why.** A server with 512 MB and 2 CPUs got 2 VMs and no limit, and the kernel killed the program under load, while the docs asked beginners to set `ssr.vms: 1` and `GOMEMLIMIT` by hand. Measured on 2026-11-30 on a 4-core AMD EPYC 9354P with 16 GB, Linux, the shop and the MUI test app as `tifa build` makes them, cgroup limits from `systemd-run --user --scope -p MemoryMax=...`, CPUs from `taskset`:

- One more VM cost 26 MiB of peak RSS for the shop with the render memo off (80 MiB with 1 VM, 130 to 132 MiB with 3, 30 seconds of renders over 336 pages), 18 to 19 MiB with the memo on, and 10 MiB for MUI. A VM of the shop grows to about 39 MB over thousands of renders with new data ([Memory](../studies/capacity.md#memory)), so 40 MiB a VM.
- `GOMAXPROCS` = `ssr.vms` + 1 was better on both counts. On 1 CPU with 1 VM, renders went from 59.3 to 66.0 and 68.2 a second and short requests (a redirect) from a P50 of 13.8 ms to 0.85 ms. On 2 CPUs with 2 VMs, renders went from 150.3 to 159.8 and 163.3 a second and short requests from 7.1 to 7.3 ms to 0.90 ms.
- 0.4 of the RAM gives a 512 MB server (458 MiB of RAM) 1 VM and a `GOMEMLIMIT` of 143 MiB, close to the 150 MiB that ran the shop for 30 minutes on such a server on 2026-11-28. With the server's free memory (280 MiB) as a cgroup limit, 2 CPUs and 64 requests in flight over 4,336 URLs that fill the memo, the old defaults (2 VMs, no limit) peaked at 245 to 247 MiB in the cgroup, the new ones at 167 MiB and answered more pages (786 to 791 against 637 to 668 a second), since one CPU is left for the requests the memo answers. 2 VMs at the same share would leave Go 103 MiB with a heap that holds 80 MB, and answered 468 to 477 a second. No run was killed: a cgroup reclaims the page cache of the program file before it kills, and a real server runs other services, so the test shows what the new defaults save, not where the old ones die.
- 0.75 of a cgroup's limit leaves room for the files the kernel counts in the cgroup. In a cgroup of 512 MiB on 2 CPUs the new defaults (2 VMs, `GOMAXPROCS` 3, `GOMEMLIMIT` 304 MiB) peaked where the old ones did, at 241 to 251 MiB against 245 to 250 MiB, without being killed, and short requests took 9.3 to 9.5 ms at P50 in place of 14.2 to 14.5 ms. The tables are in [Sizing from the machine](../studies/capacity.md#sizing-from-the-machine).
- The cap of 4 VMs went where the memory is read: it was there for memory, and the memory now limits the VMs.

**Several apps on one machine.** Each program sizes itself for the whole machine, since it cannot see the others. The share stays at 0.4: `GOMEMLIMIT` is a ceiling a program reaches only when it holds that much, and two apps at 0.4 each still fit in the RAM. The docs tell people with several apps on one server to set `GOMEMLIMIT` and `ssr.vms` for each.

**Reopen when** a measured app needs more than 40 MiB a VM, or a machine where the shares make the kernel kill the program.

### Growing the VM pool on demand

**Settled (2026-11-30).** `ssr.vms` is the most VMs, not the VMs loaded at the start (`internal/ssr/pool.go`):

- The pool loads up to 4 VMs (`startVMs`) before the program listens, so a bundle that does not load still stops the start. It loads one more when a render finds every VM busy and has to wait, one at a time, never above `ssr.vms`. A VM renders only once it has loaded, as at the start, and the render that waits for it waits within `ssr.wait_timeout`. While it loads, the queue holds one render more than `ssr.queue_limit`: that render would have found the VM idle had the pool loaded it at the start, and with `ssr.queue_limit: 0` it would be refused otherwise.
- Under `tifa dev` with the SSR bundle (`TIFA_DEV_SSR=bundle`) the pool loads 1 VM before the app listens, as the pool of the module runner does, because `tifa dev` starts the app again after each edit of Go code. On the example shop on an M4 Mac that took the restart from about 570 ms to 470 ms (the bundle compile, 114 ms, is still there). The render that finds no idle VM loads the next one.
- Loaded VMs stay. Idle ones already give their free memory back after a second (`idleRelease`), the memory of `ssr.vms` VMs is budgeted anyway (`GOMEMLIMIT` leaves 40 MiB for each), and closing VMs after a quiet hour would make the next busy minute pay for loading them again, with one more state in the pool.
- The idle VM that came back last renders next. With little traffic the same few VMs render, warm, and the others give their memory back and stay out of the way. A render that waits gets the next VM that comes back, first come first served.
- The default `ssr.vms` is at most 32 (`maxDefaultVMs` in `internal/config`). A value that is set is used as it is.

**Why.** Since the default followed the CPUs, a machine with 128 CPUs and 1 TB loaded 128 VMs before it listened, and a Kubernetes pod with a CPU request and no CPU limit sees every CPU of its node. The 40 MiB a VM and the rest of the sizing were measured on up to 4 cores, so the cap stays until a bigger machine is measured.

Measured on 2026-11-30 on the 4-core machine of [Sizing the program from the machine](#sizing-the-program-from-the-machine), the shop: with `ssr.vms: 32` the program answered 0.45 seconds after the start and held 81 to 82 MiB, where loading all 32 took 1.64 to 1.70 seconds and 343 MiB. With the render memo off, 3 cores and 16 requests in flight, the pool grew from 4 VMs to 8 in 0.61 to 0.65 seconds and answered as many pages in the first 10 seconds as 8 VMs loaded at the start (780 and 804 against 766 and 767). Pages a second and P50 and P99 with `ssr.vms` 4 and 8 stayed within the spread of the runs. The tables are in [Growing the pool](../studies/capacity.md#growing-the-pool).

**Reopen when** a machine with more than 4 cores is measured (to move or lift the cap), or an app needs its idle VMs closed, such as several apps on one machine that each grew once.

### The tifa.yaml of a new app

**Settled (2026-11-30).** The `tifa.yaml` that `tifa new` writes lists every setting, commented out at its default with a one-line note on what it does, and `deploy.front: cloudflare` turned on. The comment at the top points to the settings doc and to `./bin/<app> config`, which prints every setting with its value and where it comes from. The notes say what a setting does and give no advice on when to change it, such as turning `server.compress` off behind a proxy. A test keeps the list in step with the settings of `internal/config`.

**Why.** People read this file, not the docs, to learn what they can set. A file with only `deploy.front` and `site.url` was tried and turned down for that reason.

**Reopen when** the list grows so long that people stop reading it.

### A prefix for environment variables

**Turned down (2026-11-03, again 2026-11-18).** `TIFA_SERVER_ADDR`, or a prefix an app may turn on.

**Why not.** One `.env` with three kinds of names is two too many, and a prefix that may be on or off gives one setting two names.

**Instead.** One rule for the settings of Tifa and the options of the app: `db.url` is `--db-url` and `DB_URL`. A key has at least two parts, since a key of one part would read `LANG` or `PATH`: [Why not a name prefix](../guides/environment.md#why-not-a-name-prefix). The inputs of `tifa deploy` are not settings, and they all start with `TIFA_DEPLOY_`.

**Reopen when** two programs in one environment want the same name.

### HOSTNAME next to PORT and HOST

**Turned down (2026-11-03).**

**Why not.** Shells and Docker set `HOSTNAME` to the name of the machine or the ID of the container.

**Instead.** `PORT` and `HOST`, which platforms such as Cloud Run set, below `SERVER_ADDR`.

### Options of the app through a getter, init or a struct

**Turned down (2026-11-03, the file name 2026-11-07).** A function such as `dbURL()`, registering in `init`, a struct with a call to parse it, and `config.go` or `settings.go` as the name of the file.

**Why not.** A getter is how a signal works in JavaScript, not how Go reads a value. `init` and a struct are more to write and more to explain. "Settings" is the word for what `tifa.yaml` holds.

**Instead.** A package-level `var` in `options.go` that is a plain value: `var DBURL = tifa.String("db.url", "app.db", "Database file")`. See [Options of the app](../build-and-deploy/config.md#options-of-the-app).

### Lists and nested values in settings

**Turned down (2026-11-03).**

**Why not.** Every setting is one value that a flag and an environment variable can carry.

**Instead.** Data with a structure goes in a file of the app, and an option holds its path.

**Reopen when** a real app has a list that can only be written in settings.

### Leaving unknown keys of tifa.yaml alone

**Turned down (2026-11-25).** Reading only the keys Tifa knows from `tifa.yaml` and saying nothing about the others.

**Why not.** `tifa.yaml` holds the settings of the framework and nothing else, so a key Tifa does not know there is a spelling mistake. The app has its own place, `options.go`, and its own ways.

**Instead.** A key in `tifa.yaml` that is no setting of Tifa fails `tifa check` and `tifa build`, and a flag nobody defined stops the program. A setting Tifa retires is deleted at once, with no warning for it (2026-11-26): what is left of it in a file is an unknown key like any other, and it fails. Other environment variables, and other keys in the file of `-c`, are left alone: [Configuration](../build-and-deploy/config.md).

### Copying every dot file of public/

**Turned down (2026-11-25).** A switch that copies every dot file of `public/`.

**Why not.** A `.env` or a `.git` that was left there by mistake would be published with it.

**Instead.** `build.public_dotfiles` names the dot files and folders to copy, and `tifa build` says which ones it left out: [Settings](../reference/settings.md).

### camelCase or hyphens in the keys of tifa.yaml

**Kept as it is (2026-11-25).** `server.bodyLimit` or `server.body-limit` in place of `server.body_limit`.

**Why not.** Each key is also an environment variable and a flag, and with underscores the three match word for word: `server.body_limit`, `SERVER_BODY_LIMIT`, `--server-body-limit`. camelCase would need a guess at where a word ends, as in `tlsCA`. Hyphens would map as well and bring nothing new. Docker Compose, Prometheus and fly.toml use underscores, Kubernetes and Hugo camelCase, GitHub Actions hyphens, so there is no standard to follow.

### A Content-Security-Policy that limits scripts by default

**Turned down (2026-11-30).** Sending `script-src 'self'` and the hashes of Tifa's inline scripts on every answer unless an app turns it off.

**Why not.** No major framework does. Rails, Django and Next.js ship the tools for a policy (an initializer, middleware, nonces) and leave it off, and SvelteKit has `kit.csp`, off until an app sets it. A strict script policy breaks apps that add an analytics tag, a payment widget or a script from a CDN, and the breakage shows only in the browser. Phoenix 1.8 sends `base-uri 'self'; frame-ancestors 'self'` and nothing that limits scripts, which is the part of a policy that cannot break a page.

**Instead.** `server.csp` is `base` by default: every answer carries `object-src 'none'; base-uri 'self'; frame-ancestors 'self'`. `on` is the script policy with the hashes, `report-only` sends the script policy as a report next to the base policy, and `off` sends none: [Content-Security-Policy](../build-and-deploy/headers-and-origins.md#content-security-policy). Under `tifa dev`, what a policy blocks goes to `tifa errors`, so an agent that turns `on` sees the script it broke. Links: [Phoenix 1.8 changelog](https://phoenix.hexdocs.pm/changelog.html), [Django](https://docs.djangoproject.com/en/6.0/howto/csp/), [Next.js](https://nextjs.org/docs/app/guides/content-security-policy).

**Reopen when** Rails, Django, Next.js or SvelteKit send a script policy with no setting, or a way to turn it on without breaking third-party scripts appears (such as a nonce Tifa can hand to apps).

## Languages

### Choosing the language from the request

**Turned down (2026-11-07).** Redirecting by `Accept-Language`, a cookie or the address of the visitor. Showing another language when a translation or a content entry is missing. A prefix rule for each part of the site. An optional route parameter for the language.

**Why not.** A URL shows one language, and nothing is chosen behind the visitor's back. An optional parameter cannot be written for Go's `ServeMux`: `/{lang}/cart` next to `/projects/{project}` panics.

**Instead.** A `_locales/` folder says which languages the pages below it have. The default language has no prefix, as in Astro, Nuxt i18n and the pages router of Next.js, and the others come first in the path (`/en-US/store`). A content entry that is missing in a language is a 404 there: [What Tifa does not do](../guides/i18n.md#what-tifa-does-not-do).

### A translation library in the core

**Turned down (2026-11-07).**

**Instead.** The core has none. `tifa/i18n` is an adapter for i18next, the most used one, and `tifa new` sets it up: [Translate the interface](../guides/i18n.md#translate-the-interface).

### Where the language switch goes when a page has no version

**Settled (2026-12-08).** `useLanguages()` returns each language of the area with the page in it, or the home page of the area there when the page has none, marked `samePage: false`. `useAlternates()` stays the list of the versions the page has. A page that fails with another status than 404, such as 403 or 500, keeps the same page in each language: it exists there, and the frameworks we checked (Next.js, VitePress, Docusaurus) link the same path too.

**Why.** A site with posts in one language needs a switch that always goes somewhere, and every app wrote the same fallback with the list of languages and the rule for the prefix. Filling the gaps in `useAlternates()` instead would change what it means: it is the list the hreflang links are written from. A plain list of languages would leave the URL of each home page to the app.

## Content

### Validate and drafts

**Settled (2026-12-08).** `Validate` runs on every entry, a draft among them, in `tifa dev` and in `tifatest.LoadContent` (so in `go test` and the test step of `tifa check`). The draft is still left out of the collection, and of the program of `tifa build`, so the program does not run `Validate` on it at start.

**Why.** A rule about drafts, such as "`status: draft` goes with `draft: true`", had to be a test that scans the files, because `Validate` never saw a draft in a build or a test, while `tifa dev` did. Now all three agree and a rule relaxes with `p.Draft`. Turned down: a second method `ValidateDraft`, which is a second way to write one thing. Shipping the front matter of drafts in the program so it could check them: a draft must not reach the program.

### Dated collections

**Settled (2026-12-08).** `content.Source` has `Dated bool`. With `true`, an entry without a `date` fails the build with the line to add, and the TypeScript type of the entries has `date: string`. Without it, nothing changes: `date` stays optional.

**Why.** Whether a collection has dates is a fact about the whole collection, so it is said once there. `Entry.Date` has `omitzero` because docs have no date, and the optional `date?` in TypeScript is right for them, but a blog had to repeat the check in `Validate` and write `post.date!` in pages. Turned down: a second embedded type `DatedEntry` that hides `Date`, which makes two ways to write the schema.

### Missing translations are not a warning

**Settled (2026-12-08).** `tifa build` and `tifa dev` no longer warn that entries have no version in a language. `tifa check` prints one line per collection and language, such as `2 entries of docs have no zh-CN version: guide, guide/routing`, with the first three IDs.

**Why.** A missing version is a normal state here: its page is a 404 and the language switch leaves it out, as the i18n guide says. A warning on every build that no one can silence is noise, and the blog that moved to Tifa had 23 of them. The list stays one command away. Turned down: a `Partial` option on `content.Source` or a front matter key that silences it, which are new ways to write the same thing the default now gives.

### MDX and components inside content

**Turned down (2026-11-04).** MDX, and Markdown compiled to React components or to a JSON tree. Also not done: Markdown at run time, references between collections, collections of JSON or YAML, generated pages for tags, number prefixes for the order, `expiryDate`, `aliases`, a `url` in the front matter, resizing local images, and a search index.

**Why not.** HTML made at build time costs a render nothing: with 1000 entries (10 MB) the bundles for the server and the browser are the same byte for byte as with none, and turning them into HTML takes about 2 seconds.

**Instead.** The build turns Markdown into HTML with unified, `Load` returns it as `tifa.HTML` and the page shows it with `<HTML value={...} />`: [Markdown and front matter](../pages-and-data/content.md). Content that lives in a database is read by the app's own `Load`.

### Collections for many thousands of entries

**Not a goal (2026-11-23, 2026-11-25).** Saying that collections are for sites of any size.

**Why not.** They were measured at 1,000 entries of about 10 KB: the program grows by about 10 MB and the build takes about 2 seconds more. 2,000 or more work too, with a slower build and a bigger program, but 1,000 is already a lot: a personal blog does not get there in ten years, and it covers the articles of a small product site.

**Instead.** The docs say "up to about 1,000 entries". Beyond that, or for writing that people edit while the site runs, the content goes in a database and the app is its CMS.

## Search engines and language models

### Renaming Tifa

**Kept as it is (2026-11-05, again 2026-11-24).** The name Tifa, though searches for the bare word show a game character first. More than a dozen rounds of other names were turned down, and so was renaming it to match the engine.

**Why.** Searches for "tifa golang" and "tifa framework" already find this project first. A trademark covers related goods, and a web framework is not related to a game. The owner judges a name by sound (short and easy to say), not by meaning or by name clashes on GitHub or npm.

**Instead.** Prose writes Tifa, and commands, package names, paths and file names write tifa. Wherever the project is shown, Go and Tifa appear together. Names are not proposed again unless the owner asks.

### Leaving sitemap.xml, robots.txt and llms.txt to the app

**Turned down (2026-11-19).** An app writing these itself as handlers, since the standard library can serve a file.

**Why not.** They need what only the framework has: the table of routes, the content collections, the languages of each page and the Markdown source.

**Instead.** Tifa answers `/sitemap.xml`, `/robots.txt`, `/llms.txt`, `/llms-full.txt` and the `.md` version of a page: [SEO](../guides/seo.md).

### A name in route.go for the sitemap

**Turned down (2026-11-20).** A constant such as `Index`, and a function in each `route.go` that lists its URLs.

**Why not.** Next.js, Nuxt, Astro and SvelteKit all set the sitemap up in one place, and `route.go` has names enough.

**Instead.** `site.url` is the switch that says the site is public, and `tifa.SetSitemap` in `OnStart` lists the pages with parameters. A page leaves the index with the `robots` meta tag of its `head`.

### Resizing images and making share images

**Turned down (2026-12-08).** Tifa resizing or compressing images, at run time (as `next/image` and Nuxt Image do) or at build time (as Astro's `<Image>` and SvelteKit's `enhanced:img` do), and making share images from React (as `ImageResponse` does).

**Why not.** At run time it needs sharp, which breaks pure Go, or a Go encoder, which has no WebP or AVIF, and it takes CPU from renders. At build time it is a Vite plugin the app can already add, `vite-imagetools`, which is what `enhanced:img` wraps. Neither reaches the case that started this: a blog whose covers live on its own image host, and whose share images were too big for WhatsApp. An imported share image would also break, since its hashed name is gone after the next deploy while crawlers keep the card.

**Instead.** The docs say the size of a share image (1200 by 630, a JPEG under 300 KB, with its width and height in the tags), give a command that makes one into `public/` ([Share cards](../guides/seo.md#share-cards)), and show `vite-imagetools` for images in pages ([Images and fonts](../start/app.md#images-and-fonts)). Resizing local images of Markdown was turned down on 2026-11-04 (see [MDX and components inside content](#mdx-and-components-inside-content)).

## Deploying

### Keeping the assets of older builds

**Turned down (2026-11-03, again 2026-11-20).** A new build would keep serving the `/assets/` files of the builds before it, so a page of an older build still finds its scripts. Vercel's Skew Protection works this way.

**Why not.**
- Nobody knows which build a visitor has open: a tab can stay open for days, so no number of kept builds is enough.
- Each kept build adds about 6 to 7 MB to the program.
- The build would need the assets of the build before it, from CI or a folder kept somewhere.

**Instead.**
- A page of an older build reloads once when it meets the new one: [Pages open while you deploy](../build-and-deploy/deploy-by-hand.md#pages-open-while-you-deploy). Next.js self-hosted, SvelteKit and Nuxt do the same.
- Old HTML that a CDN still holds is taken away by clearing the CDN cache on deploy, when the app gives a token: [Clearing the CDN cache](../build-and-deploy/deploy-cloudflare.md#clearing-the-cdn-cache). Without one, the old copy stays until it runs out, which is the accepted cost of a CDN.

**Reopen when** old HTML in a CDN still breaks pages in practice although the cache is cleared on deploy, or an app needs open pages to keep working through a deploy without a reload.

### A reload that skips the CDN

**Turned down (2026-11-21).** When a page meets a new build, it would reload to its own URL plus a build ID, such as `?_tb=<build>`, so the CDN misses and the new page comes from the program. Clearing the cache would then only make new pages show up sooner.

**Why not.** The reload is code in the page's scripts, and the pages that need it most cannot run it. A visitor who opens an old page from the CDN gets HTML whose scripts the new build no longer has: no script runs, so nothing reloads. The idea only helps a tab that was already open and working, which the plain reload already handles once the CDN copy runs out. No framework or CDN removes this gap entirely: Vercel, Netlify and Cloudflare Workers route old pages to old builds only on their own platforms and only for a limited time.

**Instead.** Clear the CDN cache on deploy when the app gives a token. Without one, a page with `Cache` can be up to its `Cache` time old after a deploy, an accepted cost: [Clearing the CDN cache](../build-and-deploy/deploy-cloudflare.md#clearing-the-cdn-cache).

**Reopen when** a page can recover even when its entry script is gone.

### Clearing the CDN cache from the running program

**Turned down (2026-11-23).** The new build clearing the CDN cache when it starts.

**Why not.** Clearing the cache is a step of a deploy. The program that serves visitors does not do it.

**Instead.** `tifa deploy` clears it after a deploy. The token stays on the server and is read over ssh at that moment: [Clearing the CDN cache](../build-and-deploy/deploy-cloudflare.md#clearing-the-cdn-cache).

### Hints that tell the user to run gh

**Turned down (2026-11-21).** A message of `tifa deploy` that says to run `gh secret set` or another tool by hand.

**Why not.** `tifa deploy` is there to make deploying simple, so what it needs it asks for with its own command, also when that command runs `gh` underneath.

**Instead.** A `tifa deploy setup` flag for each thing to add or replace, such as `--cache-purge-token`. Only what a vendor's own page must do, such as making an API token, points there.

### The server in tifa.yaml

**Turned down (2026-11-21).** `deploy.host`, also with a warning when it is there.

**Why not.** `tifa.yaml` is in git and the address of a server should not be. Nobody reads a warning, and a commit does not pass through setup.

**Instead.** `--host`, or `TIFA_DEPLOY_HOST` in the environment or `.env`, or the one server that `~/.tifa/config.yaml` knows, a file that holds no secret: [Deploy](../build-and-deploy/deploy.md).

### The user tifa deploy logs in as

**Settled (2026-11-27).** The host may name an admin user, as `ubuntu@203.0.113.7` or `ssh://ubuntu@203.0.113.7:2222`. The steps that need root log in as that user and run through `sudo -n`, which needs passwordless sudo. Setup checks it at its first look at the server and stops before it changes anything when it is missing. The steps of the apps always log in as `tifa`, whatever user the host names, and setup gives `tifa` the keys of the admin user. With no user, or `root@`, root logs in as before.

**Why.** The images of AWS, Google Cloud and Azure do not let root log in, and their default user has passwordless sudo. Telling people to turn the root login on would make their servers less safe to use Tifa. Keeping `tifa` for the apps means a deploy never needs more than the user that owns them.

**Turned down.** Asking for a sudo password: a deploy runs without a terminal, and a coding agent must never get the password.

### Who writes the servers of ~/.tifa

**Settled (2026-11-27).** A `tifa deploy` whose release went live and passed its health check remembers the server in `~/.tifa/config.yaml`, as setup does: the machine ID the deploy read from the server, the host as named (with its admin user), and the app. It prints one line when the file changed, and a file it cannot write is a warning, since the release is live. In GitHub Actions it writes nothing, because CI never reads the file.

**Why.** Only setup wrote the file, so a server set up before the file existed, or from another machine or CI, never got an entry, and `status --all` and the default server did not know it. A separate command to add it would be one more thing to learn.

### Several targets, and the options of GitHub Actions in tifa.yaml

**Turned down (2026-11-20 to 2026-11-23).** Environments such as staging and production in `tifa.yaml`, and keys for the runner, the Node version, approvals, timeouts or path filters.

**Why not.** `tifa.yaml` holds only what Tifa needs to decide something.

**Instead.** One target, described by `deploy.front`, `deploy.connect` and `deploy.auto`. Anything else about the workflow is an edit of `tifa-deploy.yml`.

### How long a new release may take to pass its check

**Settled (2026-11-27).** `deploy.start_timeout` in `tifa.yaml`: a Go duration in whole seconds from `1s` to `10m`, `30s` when left out. It is how long the server asks for `/healthz`, about once a second, before a release counts as failed: a deadline, and each request waits at most the time that is left, so a socket that holds the connection cannot stretch it. The check of the release a failed deploy goes back to, and of a `deploy rollback`, takes the same time, since all three run the same check function on the server. It replaced the fixed 30 tries. The same day the idea had been turned down in the Database area (a start that takes longer keeps visitors waiting): the user settled it the other way, with the cost written in the docs.

**Why.** An app whose `OnStart` runs a long migration cannot deploy in 30 seconds, and the only way out was a hand-run statement on the server. Kamal has `deploy_timeout` for the same reason. The name follows `server.read_timeout` and `ssr.wait_timeout`: what is waited for, then `_timeout`. `deploy.deploy_timeout` would say deploy twice, and `health_timeout` names the check, while the person waits for the start. The upper bound of 10 minutes is there because the wait is a stall of the whole site: visitors' requests sit on the systemd socket while the new release starts, so a longer wait is a longer outage, not a slower deploy.

**Cost, as the docs say it.** `tifa deploy` stops the old program and starts the new one behind the socket. While the release starts, `OnStart` and its migrations included, requests wait. A migration that cannot finish in the time fails the deploy: nothing changes and the old release keeps running. The answer is to raise the setting or make the slow work smaller: [A slow start](../build-and-deploy/deploy.md#a-slow-start).

### A health check in every program

**Settled (2026-11-30).** Every program answers `GET` and `HEAD /healthz` with 200, the body `ok` (none for HEAD) and `Cache-Control: no-store`, before `OnRequest`. A route of the app at exactly `/healthz` answers in its place, through `OnRequest`, and so does a file `healthz` of `public/`. A catch-all or a parameter route does not take the path. `tifa new` still writes its own route, which pings the database and answers 200 and `ok` too, or 503. The check of `tifa deploy` (and of `deploy status`) passes on 200 to 299 only: it passed below 500, so that an app without the route passed with its 404.

**Why.** Deploy, a load balancer, a container platform and Kubernetes all need the path, and an app that had no route either failed them or passed `tifa deploy` with a 404, which a proxy that answers 404 to everything also gives. The program listens only once `OnStart` is done and the VMs are loaded, so an answer says it serves. It answers before `OnRequest`, so a guard that sends every visitor to a sign-in page does not send the check there too. Rails (`/up` since 7.1) answers outside the filters of the app the same way. 200 and not 204, because the health checks of Google Cloud, and of AWS by default, pass only 200: the answer must pass every balancer without a setting. A first version the same day answered 204.

**Cost.** A release built before this has no `/healthz` of its own, so for an app without the route it answers 404 and fails the new check, and a rollback to it fails. Left as it is: Tifa has no users yet.

**Reopen when** a balancer people put in front does not pass 200, or reads the body.

### Commands before and after a deploy in tifa.yaml

**Turned down (2026-11-27).** `deploy.before` and `deploy.after`, shell lines that `tifa deploy` runs around a deploy, as Kamal's `.kamal/hooks` do.

**Why not.**
- The same line must run in `sh` and in PowerShell, since `tifa deploy` runs natively on Windows. One string cannot be both.
- It is a second place for build and test scripts, next to CI and the `Makefile` or `package.json`.
- A local deploy and CI have different secrets, so a hook that works on one machine fails on the other.
- An `after` hook that fails after the site went live has no clear meaning: the deploy worked, and the command exits with an error.
- Chaining in the shell, or steps in CI before and after the deploy step, already does it.

**Instead.** [Before and after a deploy](../build-and-deploy/deploy.md#before-and-after-a-deploy).

### When migrations run: at start, or before the switch

**Settled (2026-11-27).** Migrations run in `OnStart` by default (A): `OpenDB` runs them in the new release, after `tifa deploy` stopped the old one, while requests wait on the socket. `deploy.release_command` in `tifa.yaml` is the other way (B): a command of the app, with its arguments, that `tifa deploy` runs once per deploy with the program of the new release, after the upload and before any switch, while the old release serves. `tifa new` writes the command `migrate` in `OnCommand`, which runs the same `migrate` of `db.go` as `OpenDB`, so B is one line, `release_command: migrate`, commented out in the `tifa.yaml` of a new app next to `start_timeout`.

- The command runs as `tifa deploy run` runs one: as `tifa`, in the folder of the service, with its `.env` and the HTTPS variables, with the program of the new release in place of `current`. Its output is part of the deploy's.
- A status other than 0 stops the deploy: no switch, the old release untouched, and the release is written down as `failed-release-command` in `deploys.log`, so a rollback cannot go to it, as with `failed`. The command takes the lock of the deploys of the app.
- It has no time limit of its own. `start_timeout` covers only the start after the switch.
- A rollback, by hand or after a failed check, never runs it.
- It is a step of its own, apart from the steps of the server (upload, switch, health check, rollback), and is defined as "once per deploy, before any switch", not "on each server": a deploy to several servers would run it once.
- The words of the setting are split at spaces and each goes to the program as written. Quotes, a first word that is a flag, and `serve` are refused at load.

**Why both.** A pauses the site for the migration, and no request is lost: right for most migrations, and it needs nothing set. B keeps the old release serving during a long migration, such as an index on a large table, and keeps a failed migration from ever touching the running release. On SQLite B keeps reads going but not writes: a migration holds the write lock, so the old release's writes wait `busy_timeout` and then fail. Both need each release to run on the tables of the next, and neither rolls the database back. B also fits apps that later run several copies on Postgres, where the migration runs once before the copies roll out.

**What Tifa promises.** A short pause per deploy and no lost requests. No pause at all would need the old and the new program serving at the same time, which `tifa deploy` does not do.

**The name.** `release_command` is the name Fly.io (`release_command`) and Heroku (the release phase) use for it, so people and agents who know them read it right away. The command runs with the new release, and a release is what Tifa calls a folder of the server, so the name says what runs and with what. `before_start` was the first choice and was turned down the same day as ambiguous: "start" could mean `OnStart`, the start of the service, or the start of the deploy. `pre_deploy` (Render, Railway) would say deploy twice under `deploy`, as `deploy_timeout` would have.

**Turned down.** Running B by default: A needs no setting and has no write gap on SQLite. Shell lines: see [Commands before and after a deploy in tifa.yaml](#commands-before-and-after-a-deploy-in-tifayaml).

### Tifa downloading programs, wrangler, and a front door of its own

**Turned down (2026-11-20 to 2026-11-22).**

- Downloading `gh` or `cf` by itself. Setup installs them only with a package manager the machine already has, only when `tifa.yaml` needs them, and as a line of the plan the user agrees to.
- wrangler, which `cf` replaces.
- A reverse proxy of Tifa's own for several apps on one server, or in front of several servers. Tifa ships none. A Cloudflare Tunnel or `front: nginx` shares a server: [An nginx of Tifa for several apps on one server](#an-nginx-of-tifa-for-several-apps-on-one-server).
- A local `tifa deploy` that hands over to GitHub Actions by itself, which would change what a command does without a word.
- A GitHub App in place of the `gh` sign-in. Put off as too early.

### An nginx of Tifa for several apps on one server

**Settled (2026-11-26).** `deploy.front: nginx` is a third front, next to `none` and `cloudflare`. Several apps on one server share ports 80 and 443 without Cloudflare.

**Optional, not recommended (2026-11-27).** The template and the first page of the docs do not offer it. It is for one server with several apps and no Cloudflare, such as a solo developer in mainland China. The recommended front is `cloudflare`, which opens no port. If its upkeep becomes too much, it may be dropped, and the way out is `front: external` with a Caddy in front, written in the docs. See [What sits between visitors and the app](#what-sits-between-visitors-and-the-app).

- The nginx is Tifa's. Setup installs it with apt, as a line of the plan the user agrees to, and marks it with `/etc/tifa/nginx`. From then on Tifa writes all of its configuration, one site for each app, and nothing else uses it.
- An nginx that Tifa did not install is never touched. Setup stops, names it and its port, and changes nothing, as it does for any other program on port 80 or 443.
- Certificates come from certbot with its nginx plugin, installed with apt as a line of the plan and renewed by its own timer. An app without a domain is served over plain HTTP on port 80, and only one app of a server can be that.
- Remove takes the site and certificate of an app, and nginx and certbot with the last app, as it does for the tunnel.
- The site sets `X-Forwarded-For` to `$remote_addr`, the address of the visitor, and does not append to what the visitor sent, so an app that reads it behind this nginx gets an address nobody can make up. Tifa itself still does not read the header.

**Why.** Tifa cannot manage a configuration it does not own. A file it writes into an nginx of the user can clash with what is already there, and it cannot know what else changes that nginx later. In an nginx of its own it knows every line, can check each change with `nginx -t` before the reload, and can put the last good file back.

**Turned down.** Plugging into an nginx the user already has (2026-11-26): writing sites into it and reloading it. The same reason, and an app of Tifa would then depend on a server that other people also edit.

**Reopen when** many users ask to run Tifa apps behind an nginx they cannot give up, and a way is found that leaves its configuration to the user.

### Several servers for one app

**Settled (2026-11-27).** One app can run on several servers, behind a load balancer of the user: `deploy.front: external` (named `loadbalancer` until the same day, see [Something of the user's in front](#something-of-the-users-in-front)). The servers are a list in `TIFA_DEPLOY_HOST` (or `--host` given again, or with commas), and one server is the same as before. One process per machine.

- Setup sets up each server in turn, the first first, gives the app one port that is free on all of them, and lets it listen on every address of the server, not only the loopback. GitHub Actions gets every server in one round after them: one key on each, the host keys of each, and the list in the secret `TIFA_DEPLOY_HOST`. `~/.tifa/config.yaml` keeps the list with each server.
- A deploy builds once, uploads to every server, runs `deploy.release_command` once on the first, then switches one server at a time, each once the one before passed its health check. When one fails, it goes back by itself, and the servers before it are moved back, so all of them run one release. `rollback`, `status`, `logs`, `env` and `remove` work on every server, `run` on the first unless `--host` names another.
- Setup prints the targets, the port, `GET /healthz` and the statuses that pass, for the user to enter in the balancer. It opens the port in no firewall, and says to let only the balancer reach it.
- The app's storage is the app's choice. Tifa checks nothing about it, and the docs say what works: a database all servers reach, a session store of their own, and no SQLite, which is one file on one machine.

**Why.** One VPS is where an app starts, not a limit. A load balancer is what every provider sells for this, and the user knows the network between its servers.

**Turned down (2026-11-27).**
- `front: none` on several servers: each server would serve its own HTTPS with its own certificate, with nothing to spread the load.
- Tifa setting up the load balancer, or calling any cloud API: Tifa calls no cloud API, and the user sets up the balancer. Every provider has its own, and they change.
- A balancer node of Tifa's own in front of the servers: a reverse proxy of Tifa's own, turned down above in [Tifa downloading programs, wrangler, and a front door of its own](#tifa-downloading-programs-wrangler-and-a-front-door-of-its-own).
- An nginx entry server for several servers, with `front: nginx`: the network between the servers (their addresses, private networks, firewalls) is the user's and varies too much for deploy to set up safely. **Reopen when** deploy manages a private network between servers.
- Several servers behind a Cloudflare Tunnel, with `front: cloudflare`: a tunnel run on several machines has a replica on each, and Cloudflare sends each request to the replica closest to it, trying another only when that one fails, so the servers do not share the load ([Tunnel availability](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-availability/)). `none`, `nginx` and `cloudflare` with several servers are refused when the command reads its settings, and the error names `external`.

### What sits between visitors and the app

**Settled (2026-11-27).**

- `deploy.front` is named by what is between visitors and the app: `cloudflare`, `none`, `external`, `nginx`. The four values are unchanged, and the docs say what each one is by that.
- It is required and has no default. What `tifa.yaml` writes is what runs, so an old app is never moved to another way in by a default that changed. Setup and every other deploy command stop without it and list the four values, each with when to use it. An app that never wrote it is told that leaving it out used to mean `none`, so `front: none` keeps things as they were. `tifa build` and `tifa dev` do not need it, so a new app builds before it has a `site.url`.
- `tifa new` writes `front: cloudflare` uncommented, with the other three in a comment. Cloudflare Tunnel is the recommended front: no open port, HTTPS, the CDN and DDoS protection from Cloudflare, and several apps on one server by domain.
- No silent fallback. When `front: cloudflare` cannot go on, setup does not use another front by itself. Moving from a Tunnel to `none` turns a server with no open port into one with ports 80 and 443 open to everyone, and asks Let's Encrypt for a certificate, and the user must know before that happens. Setup checks, cheapest first: `site.url` has a domain, cf is installed and logged in (on a terminal setup installs it and opens the login, as before), the domain is in the account cf is logged in to. Each failure says what to do and names the line to write. When one fails, setup prints the plan and stops before changing anything, with `--yes` too (exit 1): applying the other steps would remove nginx and move the app to the loopback with no way in. Setup never edits `tifa.yaml`: it is committed, and the user or an agent changes it where `git diff` shows it. Not having cf, or not wanting Tifa to manage Cloudflare, is not the same as not using Cloudflare: whoever manages DNS and the proxy in the Cloudflare dashboard writes `none` or `external`, and the docs table says which.
- `front: external` takes its address and port from `server.addr`, so `deploy.port` is gone (no alias, there are no users to migrate). A port alone is every address, an address with a port is that address only, with `FreeBind=true` so the socket starts at boot before the address is up. The program needed no change: it takes the one socket systemd passes, whatever its address. The default `127.0.0.1:9527` fails with the reason (only the server reaches it). With several servers only `":port"` is accepted, since an address that fits one server is not the address of the others. Two external apps on one server with one port fail, naming the other. Why: `deploy.port` and `server.addr` said the same thing in two places. `cloudflare`, `nginx` and `none` keep their ports (9527 to 9999 internal, or 80 and 443), do not read `server.addr`, and setup prints one line when `tifa.yaml` sets one that is not the default, and when the `.env` on the server sets `SERVER_ADDR`, which the systemd socket overrides.
- Where vendor options go. A setting of one front goes in a block named after the value, such as a future `deploy.cloudflare.load_balancer`, and never at the top of `deploy:`, which holds only what no vendor owns (`start_timeout`, `release_command`). Adding a value later, such as `cloudfront`, leaves what is written alone.
- Platforms are not a front. Fly, Railway, Render and Kubernetes deploy with their own tools, and Tifa only has to be a proper app in a container, which gets a document of its own. Another CDN than Cloudflare is reached with `none` or `external`, and the docs table says which, with no code of its own until someone asks.
- Only `cloudflare` clears the CDN cache after a deploy. For another CDN the user clears it, because a deploy deletes the old `/assets/` and a cached old page can break for as long as its `s-maxage`.

**Turned down.** A default front for the old apps (the cause of the change: `none` opened ports 80 and 443 to the world for a new app). Falling back to `none` when cf is missing (above). Moving the settings of a vendor to the top of `deploy:`.

**Reopen when** several apps on one server ask for a front that does what `nginx` does without Tifa keeping an nginx, or Cloudflare load balancing is wanted (`deploy.cloudflare.load_balancer`).

### Something of the user's in front

**Settled (2026-11-27).** `deploy.front: external` says that something of the user's stands in front of the servers: a load balancer at the provider, the user's own Cloudflare, or a proxy of their own. Tifa only deploys. The app serves plain HTTP on its port on every address of the server, with no certificate and no redirect to HTTPS, on one server or several. It replaced `loadbalancer` before any release, with no alias.

`deploy.port` (settled the same day, **replaced the same day** by `server.addr`, see [What sits between visitors and the app](#what-sits-between-visitors-and-the-app)) set the port of the app with `front: external` only, from 80 to 65535, and any other front with it failed with the reason. Without it setup picked the first port free from 9527. Setup fails when another app or program holds the port, and a port below 1024 reuses the sysctl of `front: none` (`net.ipv4.ip_unprivileged_port_start = 80`, removed with the last app that has a port below 1024). A port below 80 is refused: the sysctl opens ports from 80. Changing the port is a move in the setup plan: new socket, restart, health check. A deploy alone refuses to run on the old port.

**Why.** The same setting fits every front the user runs, and the old name said load balancer only, so a user with their own Cloudflare in Flexible mode, or their own proxy, would not have found it. Cloudflare proxies only some ports of the origin (HTTP 80, 8080, 8880, 2052, 2082, 2086, 2095, [network ports](https://developers.cloudflare.com/fundamentals/reference/network-ports/)), and none of them is in the range setup picks from.

### Your own Cloudflare in front

**Settled (2026-11-27).**
- The redirect from plain HTTP to HTTPS of an app that serves HTTPS itself stays on, with no setting to turn it off. Caddy, Kamal (kamal-proxy with `ssl: true`) and Rails (`config.force_ssl`, on in production by default) redirect the same way. A user who wants plain HTTP to reach the app, as Cloudflare in Flexible mode sends it, uses `front: external`.
- Flexible mode is `front: external` with `server.addr` set to a port Cloudflare proxies for HTTP, such as `":80"` or `":8080"` (it was `deploy.port` until the same day). Full (strict) is `front: none`, with Let's Encrypt or the user's own certificate. Flexible in front of `front: none` loops on the redirect, and the docs say so.
- `front: cloudflare` keeps the Cloudflare Tunnel.

**Turned down (2026-11-27).**
- A Cloudflare Load Balancer set up by Tifa for several servers. **Reopen when** users ask for balancing that Cloudflare manages.
- Tifa managing the DNS of the user's Cloudflare without the Tunnel, with proxied A records: more to manage (A records, certificates, the firewall of the origin) and no one asked. **Reopen when** users ask for it.

### Your own certificate with front none

**Settled (2026-11-27).** An app with `front: none` and a domain can serve HTTPS with a certificate of the user's, such as a Cloudflare Origin CA certificate. The files are named on the developer's machine by `TIFA_DEPLOY_TLS_CERT` and `TIFA_DEPLOY_TLS_KEY`, read like `TIFA_DEPLOY_HOST` (the environment, else the `.env` of the app), never in `tifa.yaml`. Both or neither, and only with `front: none` and a domain. Setup checks them on the machine first (PEM, the key matches, the certificate covers the host of `site.url`, not expired), uploads them to `/srv/tifa/<app>/shared/tls/` (owned by `tifa`, folder `0700`, files `0600`, each written beside its place and renamed), and the service gets `SERVER_TLS_CERT` and `SERVER_TLS_KEY` in place of `SERVER_TLS_DOMAINS` and `SERVER_TLS_CACHE`. The local files are the truth: other files on the server are replaced in the plan, which shows both, with no restart since the program reloads them. Without the inputs, setup goes back to Let's Encrypt and deletes `shared/tls`. Only setup uploads, never deploy. `server.tls_cert` in `tifa.yaml` stays a runtime setting, for the place the program runs, and setup says when the service overrides it.

**Why.** The certificate belongs to the developer's machine like the host, and a path on the server that Tifa owns is one setup can check, replace and delete. CI runners do not have the files, so a deploy must not need them. Writing the paths into `tifa.yaml` would commit a path of one machine, and reading the server's `.env` would leave setup unable to see or check the certificate.

### HTTPS with nothing to set, and HSTS always on with it

**Settled (2026-11-30).** A program that serves HTTPS itself (`server.tls_domains`, or `server.tls_cert` and `server.tls_key`) listens on `:443` unless a source sets `server.addr`, keeps the certificates of `tls_domains` in `certs` of its working folder unless a source sets `server.tls_cache`, and sends `Strict-Transport-Security: max-age=31536000` on every answer of `server.addr`. The nginx of `front: nginx` sends the same header on its HTTPS server. `server.hsts` is gone, with no alias: a `tifa.yaml` that still sets it fails as any key that is no setting does, and `config` says where the address and the folder come from (`the default with HTTPS`). `127.0.0.1:9527` written out with HTTPS still fails.

**Why.** A program that serves HTTPS on the default loopback address, or that asks Let's Encrypt again on every start, is never what anyone wants, so the program chose for them and stopped with an error. HSTS was off by default, so most apps that served HTTPS never sent it. A year, without `includeSubDomains`, which would bind hosts of the domain the app does not serve, and without `preload`, which is hard to take back. Caddy and Kamal send HSTS with HTTPS by default too.

**Not from the app behind a front.** With `front: cloudflare` or `external`, or any proxy that ends TLS, the program serves plain HTTP and cannot know the visitor's connection is HTTPS: `X-Forwarded-Proto` is what the proxy says, and Tifa does not trust it for a header that browsers keep for a year. HSTS is set at the front, in Cloudflare or the user's proxy, and the docs say where.

**Reopen when** an app needs `includeSubDomains` or `preload`, or Tifa manages a front that ends TLS and can set HSTS there, such as the zone of `front: cloudflare`.

### A secret that passes through the agent

**Turned down (2026-11-23).** Asking for a token in the chat, on stdin of a command the agent runs, or printing one.

**Why not.** Most of the time a coding agent runs `tifa deploy`, so a secret in the chat, on stdin or in the output would be in what the agent reads.

**Instead.** Tifa says what it will do and why, opens the exact page in the browser, the person approves there, and Tifa fetches the result itself. A token that must be typed goes into a local page that works once. Every command also runs without a terminal.

### Watching the servers

**Settled (2026-11-27).** `tifa deploy status --all` is a one-shot look at the servers of `~/.tifa/config.yaml`, with `--json` for scripts and agents: the system, memory, disk and load of each server, and each app's release, service, restarts, health and memory. It exits with an error when a server cannot be reached or a deployed app is not well.

**Turned down (2026-11-27).** A live dashboard, continuous uptime checks and alerts.

**Why not.** They need a service that runs all the time, on a machine that is up all the time, and a single program per app has neither. A probe on the server also dies with the server, so it cannot say the server is down.

**Instead.** An outside probe, such as UptimeRobot or the health checks of Cloudflare, for alerts. `status --all` for a look when you want one.

**Reopen when** apps on several servers need alerts that no outside probe gives, such as the restart count of a service.

### Hardening the server

**Settled (2026-11-27).** `tifa deploy harden` is a command of its own, per server and not per app, that is run once and touches ssh. It makes ssh take keys only, turns on ufw when it is off or not installed, and makes sure security updates install by themselves. It changes Debian and Ubuntu (apt) only, and only after the plan is agreed to.

- ssh: a file `/etc/ssh/sshd_config.d/00-tifa-harden.conf` with `PasswordAuthentication no` and `KbdInteractiveAuthentication no`, and `PermitRootLogin prohibit-password` only when `sshd -T` says `yes`. The name starts with `00` because sshd keeps the first value it reads for a keyword and reads the files of that folder in the order of their names: cloud-init's `50-cloud-init.conf` (`PasswordAuthentication yes` on many VPS images) would win over a later name. After `sshd -t` and the reload, a login from the machine of the developer with a new connection (no `ControlMaster`, no password prompt) must work. The session of the change stays open until that login answers, and undoes the change when it fails or when `tifa` dies.
- ufw: only when it is off or not installed, with the ports of ssh and of the apps of Tifa that serve visitors. A listener on a non-loopback address that is not sshd, a socket of Tifa or the nginx of Tifa stops it, and harden names the program and its port. It does not guess. A ufw that is on is reported and not changed. The ssh port is never closed or limited. The port of an app with `front: external` is no visitor port: only the load balancer of the user should reach it, so it stops ufw like an unknown listener until a rule allows it, one from an address (the long form of ufw) too. Setup marks the socket of such an app with a line `# tifa: front external`, where the read of harden finds it, since on port 80 its socket looks like the one of `front: none`.
- Updates: `unattended-upgrades` installed and on. A reboot that waits is reported and never done.
- Record: `/etc/tifa/harden` holds what harden changed and the state from before. `--undo` puts back exactly that. `tifa deploy remove` does not undo it, since hardening belongs to the server.
- `tifa deploy setup` prints one line when the server accepts ssh passwords, and changes nothing else.

**Turned down.** Running harden as part of `tifa deploy setup` (2026-11-30): the server is not only Tifa's, and its owner may still need password logins or other ports for other uses, so hardening stays a command the owner chooses to run.

**Turned down.** fail2ban: harden only advises it, in one line, when it is absent. With key-only ssh a guessed password gets nobody in, so it only cuts the log noise. Kernel settings (sysctl, BBR), closing the ssh port and the firewall of the provider are not harden's either.

**Why.** Passwords and open ports are what a new VPS is attacked through, and a lockout is the one mistake that cannot be fixed from the server. So the change that could cause it has a way back that works without the developer.

**Reopen when** a way to reach the server that is not ssh with a key (a provider API, say) makes the new-login check wrong.

### Deploy prepares the server itself

**Settled (2026-11-30).** `tifa deploy` on a developer machine (`CI` unset) that finds the server not ready for the app does the server part of `tifa deploy setup` and goes on with the release. "Not ready" is the cases where deploy used to stop and say "run `go tool tifa deploy setup`": no user `tifa`, a server that is not prepared, no port for the app on a server (several servers: on one of them), a port that is not the one of `server.addr` or not the same on each of several servers, and a port 80 that `tifa` may not open yet. It is also the two "visitors: none yet" cases (with `front: nginx` no nginx site for the app, with `front: none` an app on the loopback only), which are now found before the build and not printed after the deploy. The plan, the ask and the apply are the code of setup: `Apply this plan? [y/N]` on a terminal, the plan and an error asking for `--yes` without one. `tifa deploy` has its own `--yes` for it. In CI, `CI` set, nothing changes: deploy stops with the same message.

What deploy runs is the server and app steps of setup, and the nginx steps of `front: nginx`: the user, the folder, port and units of the app, the low-port setting, ufw for the ports of an app that serves visitors itself, nginx with its site and certificate. It runs no step of Cloudflare, GitHub or this machine, and it installs and logs in no cf or gh. Those need a login, a token or a browser, and a release does not wait for them: after the server is ready deploy says that `tifa.yaml` has them and that `go tool tifa deploy setup` does them. Several servers are set up as setup does them, with one port for all, and without the GitHub round.

**Why.** The maintainer's rule is to choose for the user and to assume the docs are not read. A first `tifa deploy` that ends with "run setup" sends the person to a second command that asks the same question and then needs a third run. The server part is what the release cannot go on without, it is the same plan with the same consent, and it touches only the server of this app. CI stays as it was, since nobody is there to agree to a plan, and what it would change is lost.

**Turned down.** Running Cloudflare and GitHub steps from deploy: they need cf, gh or a token, and an interrupted login would stop a deploy that only needed a user. Running `tifa deploy harden` from deploy or setup: see [Hardening the server](#hardening-the-server), the server may be used for other things. A second yes-or-no path of its own for deploy: it uses the ask of setup.

**Reopen when** apps start to need the Cloudflare or GitHub part for the first deploy to work, or the server part grows steps that a release should not trigger.

### Settings that tifa deploy turns on

**Settled (2026-12-02).** `tifa deploy` writes the values it recommends into the app's `.env`, and keeps in the units only what it owns. Setup writes `SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-<app>/debug.sock` and `SSR_MEMO_DISK=/srv/tifa/<app>/memo` into `shared/.env` of a new app, as concrete paths (`.env` has no `%t`), and makes `memo/` with mode `0700` next to `shared/`, which is the app's data. It leaves out a key `tifa.yaml` sets, and the disk tier when `tifa.yaml` leaves the memo no room for its write buffers or `.env` sets `SSR_MEMO_SIZE`. Since 2026-12-04 it also writes `SSR_MEMO_DISK_SIZE`, the smaller of 1 GiB and a fifth of the free disk of the server, in whole MiB, worked out by the shell script of setup (`df -Pk` of the app folder, which the memo folder is in). Below 128 MiB, the least `ssr.memo_disk_size` takes, it writes neither line and says why on stderr. The size follows the same rules as any key: a size `tifa.yaml` or `.env` sets is kept, and then the disk tier is on whatever the disk holds. From then on the lines are the app's: setup never adds one back. The units keep the sockets and, with HTTPS by itself, `SERVER_TLS_DOMAINS` and `SERVER_TLS_CACHE` or `SERVER_TLS_CERT` and `SERVER_TLS_KEY`. `RuntimeDirectory=tifa-<app>` stays, so systemd still makes and removes the folder of the socket. The unit of an app set up before (v0.10.3 to v0.11.1) set `SERVER_DEBUG_SOCKET`: the next setup moves that value, the one the service ran with, into `.env`, in place of a line of `.env` that set it too, since the unit won over that line and over `tifa.yaml`. It adds `SSR_MEMO_DISK` under the rules above. This happens once. `tifa deploy stats` runs `<program> stats` in `shared/`, as `tifa deploy run` does, so the program reads the path itself.

**Why.** A real environment variable beats `.env`, and `tifa deploy env` writes `.env`. A recommendation put in the unit is one the app can neither see in its `.env` nor change or turn off with `tifa deploy env`: `env set SERVER_DEBUG_SOCKET` did nothing, without a word, and so would `SSR_MEMO_DISK`. `GOMEMLIMIT` in `.env` was ignored the same way until 2026-11-28. Each source has one owner: the environment belongs to whoever starts the process (the deploy, for what it built), `.env` to the app on that machine, `tifa.yaml` to the project.

**Turned down.**
- Defaults the program reads from systemd's `CACHE_DIRECTORY` or `RUNTIME_DIRECTORY`: magic that nobody wrote down, and a program that acts differently under tifa deploy, by hand and in a container.
- `deploy.*` switches in `tifa.yaml` for these: two places decide one thing, and turning one off needs a rerun of setup.
- Adding a missing line at every setup: an app that removed a line would get it back.

**Reopen when** tifa deploy recommends a setting whose value only the unit can give, such as one with a systemd specifier.

### A plan-only run of setup with fixed exit codes

**Settled (2026-11-28).** `tifa deploy setup --plan` builds the plan setup builds, prints it and stops. It changes nothing on the server, in Cloudflare, in GitHub, in `~/.tifa` or on this machine, installs and logs in no tool (a missing cf or gh is a step setup cannot do), and asks nothing. It exits with 0 when everything matches `tifa.yaml`, 2 when the plan has something to add, change or remove or a step setup cannot do, and 1 when the plan could not be made. With several servers the worst status wins, and notes (advice such as the ssh password line) do not make it 2. `--plan --json` prints one object with keys that are written in [Set up the server](../build-and-deploy/deploy-setup.md#only-look-at-the-plan) and stay as they are. `--plan` with `--yes` is refused, and `--json` without `--plan` is refused.

**Why.** An AI agent or a CI job cannot tell "changes are pending" from "setup failed" by the exit code of a setup that stopped for lack of a terminal: both are 1. It would have to read the text. The codes are the ones of Terraform's `plan -detailed-exitcode` (0 no changes, 1 error, 2 changes), which agents and CI authors already know. They are fixed and tested, one test for each, because Puppet shows what happens otherwise: in PUP-686 the exit codes of `--noop` and what the run reported disagreed, and a check built on the code could not be trusted.

**Turned down.** Making 2 the exit code of a setup that stops with something left for you: that one keeps exit 1 and its error, since callers rely on it. Only `--plan` returns 2.

**Reopen when** a caller needs a plan that tells apart what Tifa can apply from what only the developer can do, as separate codes.

### Reading the stats of a live program

**Settled (2026-12-01).** The program can open a Unix socket in its run folder, mode `0600`, that answers `tifa.Stats()` to `<program> stats` on the same machine. It is off unless the program is started with a flag. `tifa deploy` passes that flag, and `tifa deploy stats` runs `<program> stats` over its SSH and sums the servers.

**Why this way.**
- Visitors must never see these numbers, so there is no route under the site's address and no port.
- Puma (`pumactl stats` through its control socket) and HAProxy (`stats socket ... mode 660`) read a running server the same way.
- Whoever can read it is whoever can log in as the user of the app, the same people who deploy and read the logs.

**Turned down.**
- A metrics route that Tifa serves: visitors could reach it, and an app that wants one writes it from `tifa.Stats()` ([Monitoring and Prometheus metrics](../build-and-deploy/monitoring.md)).
- A port on localhost: any process on the machine can read it, and ports clash.
- A `stats.json` written every few seconds: stale numbers and a write every few seconds for something rarely read.
- The socket on by default: a program run by hand or in a container opens nothing it was not asked to.
- Commands of the app run through the socket inside the running program (2026-12-01), so that only one process writes a SQLite file. `release_command` runs the program of the new release while the old one serves, and the old one has none of the new migrations. A command would run in the program when one runs and alone when none does, a panic in it would take the site down, and the socket would change what it is for from reading to writing. Two processes writing one SQLite file are left to liustack/sqlite: its driver coordinates them through a channel of its own beside the database file.

**Details (2026-12-01, named 2026-12-02).** The switch is the setting `server.debug_socket`, the path of the socket, empty (off) by default, so it is also `SERVER_DEBUG_SOCKET` and `--server-debug-socket` like every setting: one setting, as containerd's `[debug] address`, Caddy's `admin` and HAProxy's `stats socket` are, since a switch apart from the path would need a default path that works on every machine. `tifa deploy setup` gives the service `RuntimeDirectory=tifa-<app>` and the app's `.env` `SERVER_DEBUG_SOCKET=/run/user/<uid>/tifa-<app>/debug.sock` (in the unit as `%t/tifa-<app>/debug.sock` until 2026-12-02, see [Settings that tifa deploy turns on](#settings-that-tifa-deploy-turns-on)): systemd makes the folder `0700` for that app alone and removes it when the service stops, and a restart runs one process at a time, so two programs never want the same path. The socket speaks HTTP and answers `GET /stats` with the JSON of `tifa.Stats()`. `<program> stats` prints that JSON. `stats` is one of the program's own commands, so an app command cannot take that name. Windows needs no named pipe: Go opens Unix sockets there (Windows 10 and later), and deploying is Linux only.

**What it is for (2026-12-02).** A local window onto what Tifa itself runs in the process, for diagnosis: it answers questions and changes nothing. The people it serves are a developer with one server and no monitoring of their own, and a coding agent that looks after the app, both at the moment something goes wrong, asking which part of Tifa is the cause and which setting to change. So the product is the verdict, and the numbers are how it is reached: `tifa deploy status` adds a short health part read from the socket (memo that almost never hits on some routes and why, requests turned away by the queue, VMs replaced for memory, each with what to change), and `tifa deploy stats` shows all the numbers per server and summed, with `--json` for agents. Teams with Prometheus keep their own scraping and the route of [Monitoring and Prometheus metrics](../build-and-deploy/monitoring.md): the socket gives them nothing and they need nothing from it. `tifa.AddStats` is for the libraries a Tifa app commonly carries (liustack/sqlite), not for business numbers.

**The checks of status (settled 2026-12-02).** Six checks, each counted from the start of the program and silent below its threshold: `memo-data-changes`, a route with at least 20 misses, at least half of them `SamePage`, and fewer hits than misses. `memo-full`, the memo at 90% of `ssr.memo_size` or more, with at least 100 pages dropped and at least a tenth as many as it rendered. `turned-away`, at least 10 renders answered 503 and at least 0.1% of the renders asked of the VMs (`Renders` plus `Rejected`: memo hits never ask, and with the memo off it counts nothing). `vms-replaced`, at least 3 VMs replaced for memory, one every 30 minutes or more often. `renders-failed`, at least 5 failed and at least 1% of the renders. `go-memory-limit`, Go at 90% of `GOMEMLIMIT` or more. All well is one line, an unreadable program is one line that does not fail `status`, and `--json` has them under `checks` with these `kind` names.

**Why the name.** "debug" is what Go programs call the diagnostics of a live process: `/debug/pprof` and `/debug/vars` in the standard library, containerd's `debug.sock` (pprof over HTTP), the debug socket of the Kubernetes API server (pprof and log verbosity), Linkerd's debug endpoints. "admin" (Envoy, Caddy, Ceph, HAProxy's admin level) usually changes the running server. "inspect" is Node's `--inspect`, a debugger that runs any code.

**Turned down for the socket (2026-12-02).** Anything that changes what the app does at run time (routes on or off, maintenance, feature flags): the change is in no file, a restart loses it and servers disagree, as HAProxy's runtime API changes are lost on reload. Running app code in the live process (one-off tasks, migrations, a shell like Elixir's `bin/app remote`): a panic or a stall hits visitors, and the live program is the old release. Editing the app's data: it would go around the app's own checks. A write to Tifa's own state that is right to lose on a restart (clearing the memo, the log level) is settled one at a time when it is needed.

**Reopen when** apps on one machine need the stats of each other, or a host has no Unix sockets.

### Stats an app adds, and the default sections

**Settled (2026-12-01).** An app adds a section to `tifa.Stats()` with one call in OnStart:

```go
tifa.AddStats("sqlite", func(ctx context.Context) (any, error) { return sqlite.Stats(), nil })
```

- Tifa calls the function only when the stats are read (`<program> stats`, `tifa deploy stats`, a route of the app), never per request, with a deadline of about a second. An error, a panic or a missed deadline goes into that section only, and the other sections still come back.
- What OnStart adds belongs to that start: Tifa clears it before OnStart runs and when the server stops.
- A name added again replaces its section, and a nil function removes it (2026-12-02: it panicked before, which broke a test that calls OnStart twice without a server). One of Tifa's own names (`ssr`, `memo`, `runtime`, `process`), a name outside lowercase letters, digits, `-`, `_` and `.` (starting with a letter), and a call after the server listens panic, as `SetHTTPHandler` does.
- A name is a section: one per library, named after it (`sqlite`), and the library gives the whole process in it. An app picks its own names for its own sections (`cache-users`, `cache-orders`).
- The result is grouped by name and written with `encoding/json`. Values are plain Go structs with their Go field names and no json tags, as Tifa's own sections. Units come from the types: a `time.Duration` field (named `...Time` or `...Duration`) is nanoseconds, a byte count is named `...Bytes`, a moment is a `time.Time`. Counters only grow from the start of the process, every other number is its current value, with no mark of which is which. A section that does not encode shows its error, and the others still come back.
- Metrics in the Prometheus format, with its names and units, stay a route the app writes from `tifa.Stats()`.
- Libraries do not import Tifa: they give a function that returns a plain Go value, and the app wires it. liustack/sqlite gives `sqlite.Stats()`, the whole process, with no SQL and no blocking.
- Two default sections join `ssr` and `memo`: `runtime` (goroutines, GOMAXPROCS, live heap and heap goal, total memory, GC count and pauses, GOGC and GOMEMLIMIT, CPU time), read from `runtime/metrics`, and `process` (build info, uptime).
- `tifa deploy stats` sums `ssr` and `memo` over the servers and shows the sections of the app per server.

**Why this way.** Prometheus's `NewDBStatsCollector(db, name)` has the same shape: the app wires a library into the stats, and the library knows nothing of them. Reading on demand keeps the cost at zero between reads. `runtime/metrics` reads in microseconds without stopping the program.

**Turned down.**
- `expvar`: one global map for the whole process, a panic on a name used twice, and its default `memstats` calls `runtime.ReadMemStats`, which stops the program on every read.
- `runtime.ReadMemStats` in the `runtime` section, for the same reason.
- Libraries registering themselves with a metrics package (Micrometer's binders, Phoenix's telemetry events): every library would depend on that package.
- A counter or gauge type for each field: the numbers are read by people and `tifa deploy stats`, and counters only grow, which is enough to tell them apart.
- The resident memory and open files of the process in `process`: Go has no portable way to read them.

**Not now (2026-12-01).** `net/http/pprof` on the debug socket. The socket speaks HTTP, so it would be one more path.

**Reopen when** someone needs a profile of a live program.

### How this machine and CI reach the server over ssh

**Settled (2026-12-02).** Two keys. `deploy.connect` is how the machine that runs `tifa deploy` reaches the server: `direct` (the default, `TIFA_DEPLOY_HOST` as ssh reaches it, so a Tailscale name, an alias or a `ProxyJump` of `~/.ssh/config` counts) or `cloudflare` (through the Cloudflare Tunnel, with a service token of the machine). `deploy.auto.connect`, only valid inside the block `auto`, is how the GitHub Actions runner reaches it: `direct`, `cloudflare` or `tailscale`, and `deploy.connect` when left out. Everything CI needs (the secrets, the token of the repository, the Tailscale identity, the steps of the workflow) follows `auto.connect`. `cloudflare` on either side needs `front: cloudflare`. With `auto.connect` `direct`, a `TIFA_DEPLOY_HOST` that is a Tailscale address (`*.ts.net`, or in `100.64.0.0/10`) is an error that says to write `auto.connect: tailscale`, because the runner is not on the tailnet. `deploy.connect: cloudflare` with `auto.connect` `direct` is an error too: setup moves `TIFA_DEPLOY_HOST` to the ssh host name, which only the tunnel reaches, so CI would have no address of the server to log in to. It says to write `auto.connect: cloudflare` or `connect: direct`.

**Why.** The two callers are in different places. The developer machine already has a way to the server, and ssh config can say any way there is. The runner is a new machine on the internet each time, so Tifa must choose its way and set it up. One key for both made a machine that reached the server well over Tailscale or a jump host go through the tunnel the moment CI needed it.

**Turned down.** Working out the way of the machine from `auto.connect`, and testing whether the server answers on its ssh port to choose: a server whose public ssh is closed and that has no block `auto` needs the tunnel too, and nothing about CI says so.

### A service token for each machine, not a login by email

**Settled (2026-12-02).** With `deploy.connect: cloudflare`, setup makes an Access service token for the machine, `tifa-machine-<ssh host>-<machine>-<random>`, with a policy of its own on the Access application of the ssh host, as the token of the repository has. It does not expire. Its secret goes into `~/.tifa/ssh/<ssh host>.conf` (mode 600, folder 700), a Host block with the `ProxyCommand` of cloudflared and the token flags, and `~/.ssh/config` gets a marked block that only `Include`s that file. A run again makes it again when the file or Cloudflare lost it, and puts its policy back. `tifa deploy remove` deletes the tokens, their policies and the file.

**Why.** A policy that admits an email makes cloudflared open the Access login in a browser and wait for a person, which a coding agent cannot do, and it happens again each time the login runs out. A service token needs nobody, works the same on the machine and in CI, and each machine can be taken away alone. The secret stays out of `~/.ssh/config`, a file people paste and keep in dotfiles repositories. cloudflared reads a token only from flags or environment variables, so the included file holds it in the `ProxyCommand`, and `ssh <ssh host>` still works by hand.

**Turned down.** A one-time PIN by email in the browser: still a person at each login. The secret in `~/.ssh/config` itself: it would travel with the file. An environment variable set by `tifa deploy` only: `ssh` by hand, `scp` and editors that open the server over ssh would stop working. Tokens that run out after a year: deploys would stop on a day nobody remembers, with only a later setup to fix it.

**Reopen when** cloudflared reads a service token from a file, or Cloudflare Access gets a way for a machine to prove itself without a shared secret.

## Coding agents

### Changing behavior when an agent is detected

**Turned down (2026-11-17).** `tifa dev` noticing that a coding agent runs it and going to the background by itself.

**Why not.** A command that acts differently depending on who runs it is hard to predict, for agents and people alike.

**Instead.** An explicit flag: `tifa dev --background`, with `status`, `logs` and `stop` ([Run tifa dev from a script or a coding agent](../build-and-deploy/dev-scripts.md)).

### Agent hooks written by tifa new

**Turned down (2026-11-25).** `tifa new` writing a hook into the settings of a coding agent, such as `.claude/settings.json`, that runs `go tool tifa gen` after every edit of a Go file, so the types of `route.gen` are never old.

**Why not.** How an agent is set up is its user's business. Tifa gives an agent notes and a skill to read, and changes nothing about what the agent runs.

**Instead.** The notes and the skill say to run `go tool tifa gen` once after a batch of Go changes. The `typecheck` script of an app runs it before `tsc`, `go tool tifa check` writes `.tifa/` again before it runs `tsc`, and each `route.gen.ts` names the files it comes from: [`tifa gen`](../build-and-deploy/check.md#tifa-gen).

### What `tifa errors` says about the browser, and `--visit`

**Settled (2026-12-01).** `tifa errors` says whether a browser ran the pages: the dev client tells `tifa dev` once a page loaded, and the last line names the pages that loaded since the last build started, or says `Browser not checked` when none did. `tifa errors --visit /path`, repeatable, asks `tifa dev` for each path as a browser's first request does before it lists the errors. Each error of a kind that a doc section explains ends with `See docs/...`, and `--json` has it as `doc`.

- The name is `--visit`: it says what happens, a request for a page, and takes a path the way the URL bar does. `--check` and `--render` were weighed: the first suggests a check of the browser side too, the second hides that `OnRequest`, `Load` and the whole request run. A positional argument was left out so that `tifa errors` with no argument stays what it was.
- A page counts as checked once it loaded. A page that Vite updated in place does not, since React did not hydrate it again, so the line errs toward "not checked".
- `Browser not checked` changes no exit status: 0 still means no error, and scripts rely on it.
- A visit that answers 500 or more, or does not answer, is an error. A 4xx and a redirect are not (an app may answer them on purpose), and redirects are not followed: the status shows. A failed visit that a request error of the same path explains is not listed twice.
- `tifa dev` makes the requests itself, through its own address, between waiting for the build and reading the errors. A build that starts meanwhile drops the errors, and the visits run again after it.
- `tifa errors` first waits until the files saved before it went into a build, as page requests do. Before, a save followed at once by `tifa errors` read the errors from before the save, during the 100 ms the files must stay quiet.

**Turned down (2026-12-01).** A headless browser in Tifa (chromedp, a bundled Chrome) for `tifa errors --visit` or `tifa dev`, to check hydration from the command line. It needs Chrome on the machine, costs about 1 s and a few hundred MB per check, no framework we looked at builds one in (Next.js points to a separate browser tool), and agents bring their own browser tools. So `--visit` checks the server side only and says the browser side was not checked. Visiting every route on its own: routes with parameters need values only the app knows.

**Reopen when** agents that use Tifa are seen to have no browser tool and to ship hydration mismatches that `Browser not checked` warned about.

### Summaries of the docs in the AGENTS.md of an app

**Turned down (2026-11-25).** The docs index of the `AGENTS.md` that `tifa new` writes holding a line per doc with its whole summary, as it did for a day.

**Why not.** An agent reads the whole file at the start of every session, and the file was 3,780 tokens, of which the index was 1,150. The budget for the whole file is 4,000 tokens, and most sessions need two or three docs.

**Instead.** The index names the files, one line per section folder, and `go tool tifa docs` prints the summary of each doc. An agent runs that command anyway to learn where the folder is. A test keeps the whole file at 12,000 bytes, about 3,250 tokens: when a new note does not fit, another one is shortened or moved to the docs.

**Reopen when** agents that start from `tifa new` are seen to skip the docs they needed because the file names did not tell them.
