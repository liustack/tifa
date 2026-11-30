# Routing and data

Contents: URLs from folders, `route.go`, `Load`, Layouts and `tifa.Use`, method handlers, `Ctx`, what `Load` may do with `Ctx`, the page side (`route.gen`), JSON rules, `app/hooks.go` and commands of the app, sessions.

Full docs (in the folder `go tool tifa docs` prints): `docs/start/app.md`, `docs/pages-and-data/routing.md`, `docs/pages-and-data/layouts.md`, `docs/pages-and-data/loading-data.md`, `docs/pages-and-data/handlers.md`, `docs/pages-and-data/navigation.md`, `docs/pages-and-data/head.md`, `docs/reference/ctx.md`, `docs/reference/json.md`, `docs/pages-and-data/hooks.md`.

## URLs come from folders

Every folder under `app/` is one URL segment. `app/` itself is `/`.

| Folder | URL segment |
| --- | --- |
| `orders` | the literal `orders` |
| `order+` | the parameter `{order}`, read with `c.Param("order")` |
| `path++` | the rest of the path, last folder only, may be empty. Read with `c.Param("path")` in Go, `_splat` in TypeScript |

- A literal folder name uses only ASCII letters, digits and `- . _ ~`. Folders starting with `.` or `_` and folders named `testdata` are skipped by Go, and a convention file inside one fails the build. Other files there are fine.
- Name the Go package after the parameter: `project+` holds `package project`, and others import it as `project`.
- A folder has at most one parameter folder. Two routes whose URLs overlap fail the build, as in `http.ServeMux`. A literal beats a parameter, so `items/new` next to `items/id+` is fine.
- A folder with a Layout but no page shows a 404 inside that Layout for its own URL. Add the page, or leave it.
- Run `go tool tifa routes` to see what the build understood. Its last table, BUILT IN, lists the addresses Tifa answers that are not a folder, such as `/healthz`, `/sitemap.xml`, `/robots.txt` and `/__tifa/session`, and when each one is there.

## route.go

All Go names of a folder live in its `route.go`. Declaring one in another file of the package fails the build. Helpers and types may go in any file.

```go
package order

import (
	"github.com/liustack/tifa"
	"example.com/shop/app/projects/project+"
	"example.com/shop/app/projects/project+/orders"
)

func Load(c *tifa.Ctx) (orders.Order, error) {
	p, err := tifa.Use(c, project.Layout)
	if err != nil {
		return orders.Order{}, err
	}
	return orders.GetOrder(p.ID, c.Param("order"))
}

type ShipInput struct {
	Carrier string `json:"carrier"`
}

func POST(c *tifa.Ctx, in ShipInput) (orders.Shipment, error) {
	return orders.ShipOrder(c.Param("project"), c.Param("order"), in.Carrier)
}
```

- `Load` returns the page data. It is allowed only next to a `page.tsx`.
- A folder with `page.tsx` is a page, and the framework answers its GET, so it cannot declare `GET`. A page with no data and no other method can be a `page.tsx` alone, without `route.go`.
- A folder with `route.go`, a method handler and no `page.tsx` is an API route. It cannot have `Load`.
- A `route.go` with only `Layout` is no API route. It gives the pages below it their Layout data.
- Everything is package-level functions and constants. Reach shared resources through package-level variables, not injection.

## Layouts

A Layout is the `Layout` function in `route.go` (the data) plus `layout.tsx` (the component), in the folder of the pages it wraps. Either may be missing. A Layout with no page in or below its folder fails the build.

```go
// app/projects/project+/route.go
func Layout(c *tifa.Ctx) (projects.Project, error) {
	return projects.GetProject(c.Param("project"))
}
```

```tsx
// app/projects/project+/layout.tsx
import { Outlet } from '@tanstack/react-router'
import { layout } from './route.gen'

export default function ProjectLayout() {
  const project = layout.useLoaderData()
  return (
    <section>
      <h1>{project.name}</h1>
      <Outlet />
    </section>
  )
}
```

- `c.Param` in a `Layout` may read only the parameters of its own folder path. `Load` is held to its own path the same way.
- Moving between pages under one Layout keeps the Layout mounted and its state. When a path parameter of its folder or a folder above changes, it remounts, whatever its `Layout` reads, and so does a page: keep state that should outlive another value of the parameter (the scroll of a list beside the details) in a Layout above that folder. A query parameter only loads the data again: state set from `Load` data needs a `key` or an effect to follow it.
- `tifa.Use(c, project.Layout)` gives a `Load` or `Layout` the result of a Layout above it (same folder or an ancestor), for the current request. It runs once per request however many callers ask. The argument must be a package-level `Layout` function of a Layout that wraps the caller. Anything else fails the build.
- On browser navigation only the `Load` and `Layout` of routes not already loaded run. A Layout whose data is cached does not run. Never rely on a Layout alone for a permission check: a link click below it leaves it out, and the `Load` functions below run at the same time even when it refuses (the server drops their data then, but not what they did). Put it in `OnRequest`, or make the page's `Load` call `tifa.Use` on the checking Layout so the check runs on every request. The build refuses a Layout that turns visitors away by their session while a `Load` below it does not check (`docs/pages-and-data/layouts.md#checking-access`).
- Name the file `layout_.tsx` to show a section without any Layout above it, for example a storefront inside a site that has an admin shell. Details in `docs/pages-and-data/layouts.md#a-layout-without-the-layouts-above`.

## Method handlers with input and result

```go
func POST(c *tifa.Ctx) error                       // writes its own response
func POST(c *tifa.Ctx, in ShipInput) error         // 204 on success
func POST(c *tifa.Ctx) (Shipment, error)           // 200 with the result as JSON
func POST(c *tifa.Ctx, in ShipInput) (Shipment, error)
```

- The input is a struct (not a pointer). POST, PUT and PATCH decode it from the body: JSON, or a URL-encoded or multipart form. GET and DELETE decode it from the query string, so only strings, numbers, bools and slices of them, with no `MarshalText` or `UnmarshalText` on a field type or its element (a form never calls them).
- Fields are named by their `json` tags. A `form` tag that names a field otherwise than its `json` tag fails the build (`json:"email" form:"email"` is fine), also in a struct passed to `c.Bind` or `c.BindQuery`, which name fields the same way.
- If the input type has `Validate() error` or `Validate(c *tifa.Ctx) error` (the Ctx gives `c.Language()` for a message in the visitor's language, and may only read the request), it runs before the handler. Return `tifa.Fields{"carrier": "pick a carrier"}` for a message per field (422). Collect into a `tifa.Fields{}` and end with `return fields.Err()`, which is nil when empty. Any other error answers 500 and its text stays in the log, as from a handler: return `tifa.Error{Status: 400, Message: "..."}` for a message the user should see.
- A field of type `*multipart.FileHeader` or `[]*multipart.FileHeader` in a POST, PUT or PATCH input holds uploaded files (`Blob | null` and `Blob[]` in TypeScript). The generated function then sends a multipart form, and a JSON body gets 415. The other fields of that input follow the GET rules. Files only go in fields of the input itself: anywhere else fails the build. Check the bytes, not the name or Content-Type, and copy the file before the handler returns. Guide: uploads (`docs/guides/uploads.md`).
- `c.SetBodyLimit(20 << 20)` and `c.SetReadTimeout(5 * time.Minute)` in `OnRequest`, before anything reads the body, replace `server.body_limit` and `server.read_timeout` for that request. Match `c.Pattern()` and the method (not the GET of a page). `BodyLimit` and `ReadTimeout` constants in `route.go` fail the build. They are going away in the next minor version: write `c.SetBodyLimit(20 << 20)` and `c.SetReadTimeout(5 * time.Minute)` in `OnRequest` instead, for the route's `c.Pattern()` and the POST method (`c.Request().Method == http.MethodPost`), before anything reads the body, and return the error of either call. Either may be a var, such as a `tifa.Size` setting. 408 when the body is too slow.
- A body that does not decode answers 400 (413 over the body limit, 415 for another content type, 408 when it does not arrive in time). The handler does not run.
- A handler that writes its own response reads input with `c.Bind(&in)` or `c.BindQuery(&in)`, and answers with `c.JSON`, `c.Text` or `c.NoContent`. A handler with an input parameter has its response written by the framework.
- A POST, PUT, PATCH or DELETE sent by a browser from another site gets 403 before your code runs. See [build-and-deploy.md](build-and-deploy.md) for letting chosen origins through.

## Ctx

| Method | What it does |
| --- | --- |
| `c.Param(name)` | Path parameter. In a `Layout`, `""` for a parameter of a folder below it |
| `c.Query(name)`, `c.QueryValues(name)` | First query value (`""` when absent), every value of a repeated query key. Method handlers, `Validate` and `OnRequest` only. `Load` and `Layout` take query parameters as a second parameter |
| `c.Header(name)`, `c.Cookie(name)` | Request header, request cookie |
| `c.Context()`, `c.WithContext(ctx)` | Request context, and a copy of `c` that carries another one (`c` does not change) |
| `c.Pattern()` | The matched route, such as `/projects/{project}` |
| `c.IsDataRequest()` | True for the browser router's navigation data request |
| `c.Path()` | Path of the page as in the address bar: escaped, language prefix included, no query. Same for a page load and a navigation data request. A handler gets its own path. Not in `Layout` |
| `c.SetHeader(k, v)`, `c.SetCookie(cookie)` | Response header and cookie. Allowed in `Load` too |
| `c.JSON(code, v)`, `c.Text(code, s)`, `c.NoContent(code)` | Write the response. Not allowed in `Load` or `Layout` |
| `c.Bind(&v)`, `c.BindQuery(&v)` | Decode body or query into a struct, for a handler that writes its own response. Not in `Load` or `Layout` |
| `c.Request()`, `c.Writer()` | Raw request and writer. In `Load` and `Layout` the request is a copy with only the declared query parameters and no body, and writing the response breaks the page |

Request-scoped values (the signed-in user) ride on the standard context: `OnRequest` passes `c.WithContext(context.WithValue(...))` to `next` and a domain package offers a typed getter. Domain code takes `context.Context`, not `*tifa.Ctx`.

## What Load and Layout may do with Ctx

A `Load` or `Layout` takes its query parameters as a second parameter, a struct with a field for each one, and Tifa reads the names from it:

```go
type Filter struct {
	Tab  string   `json:"tab"`
	Tags []string `json:"tag"`
	Page int      `json:"page"`
}

func Load(c *tifa.Ctx, q Filter) (Page, error) { return page(c, q.Tab, q.Page) }
```

- Fields are strings, bools, whole numbers, `float64` (a `float32` fails the build, declare it `float64`) and slices of them, named by the `json` tag or the Go name, with no embedded fields. A `Validate() error` or `Validate(c *tifa.Ctx) error` method of the struct runs before `Load`, as for a handler input, and its error is the error of `Load`: return `tifa.Error{Status: 400, Message: "..."}` for a value that is not allowed.
- A number may be written as a person types it: `?page=007`, `?page=1.0` and `?price=.5` are accepted, the server renders for the shortest text and the address bar is rewritten to it after the page loads. A whole number takes no fraction but zeros and no exponent. `?page=2.5`, `?page=1e3`, `?on=1` (a `bool` takes `true` or `false`), a text that is no number for a number field, and a scalar name given twice answer 400 before `Load` runs. `?page=` counts as not passed: the server renders without it and the address bar drops it. A parameter no field names is ignored.
- A name that a Layout and a page below it both declare has one type in both.
- A test calls `Load(c, Filter{Tab: "a"})`.
- `c.Query` and `c.QueryValues` in `Load`, `Layout` or a function they call fail the build.

At build time Tifa also reads `Load`, `Layout` and the module functions they pass the Ctx to, and fails on the mistakes it sees there, with the file and line:

- `c.Query`, `c.QueryValues`, `c.Bind`, `c.BindQuery`, `c.JSON`, `c.Text`, `c.NoContent`, `tifa.SetSession` and `tifa.ClearSession`.
- A constant `c.Param` name that the path of the folder does not have, also in a method handler. A `Layout` reads only the parameters of its own folder: one of a folder below it is `""`.
- `c.Path()` in a `Layout`, whose data stays while the visitor moves between the pages below it. Read the address in `layout.tsx` with `useRouterState({ select: (s) => s.location.pathname })`.
- `tifa.Use` with anything but a package-level `Layout` that wraps the caller.

Otherwise the Ctx goes where an `*http.Request` goes in a handler: a library, an interface, a goroutine, an `errgroup`. Where the build cannot follow it, it says nothing, and the rules of `net/http` hold: do not keep `c` after the function returns, and wait for your goroutines before returning.

In `Load` and `Layout`, `c.Request()` is a copy: only the declared query parameters, no body, and in a `Layout` only the path parameters of its own folder. `c.Writer()` is the real response, and writing to it breaks the page. Logging and anything that needs the whole request go in `OnRequest`.

Full rules: `docs/pages-and-data/loading-data.md#how-load-may-use-ctx`.

## The page side

```tsx
// app/projects/project+/orders/order+/page.tsx
import { Link } from '@tanstack/react-router'
import { page, layout, POST, type PageData } from './route.gen'

export default function OrderPage() {
  const order = page.useLoaderData()        // typed from the Go return value of Load
  const params = page.useParams()
  return <Link to="/projects/$project" params={{ project: params.project }}>{order.id}</Link>
}

export const head = ({ loaderData }: { loaderData?: PageData }) => ({
  meta: loaderData ? [{ title: loaderData.id }] : [],
})
```

- `./route.gen` is generated for each folder with a page, Layout or method handler. It exports `page` and `layout` (only when the folder has them), `PageData`, `LayoutData`, `PageSearch`, `LayoutSearch`, `Params`, `POSTInput`/`POSTOutput` style types, one function per method handler, and each Go struct the data uses, under its Go name (`type Item struct` is `Item`, so write `import { type Item } from './route.gen'` instead of `PageData['items'][number]`). A struct that shares its name with another package's gets the package name in front (`CartOrder`), and one named like a `route.gen` export gets `Go` in front (`GoParams`). To read a Layout above you, import `layout` from that folder's `route.gen`, such as `'../../route.gen'`. `go tool tifa build` or `tifa dev` writes them, and `tsc` needs them, so run one first. They are written from `route.go`, `page.tsx` and `layout.tsx` and are old after a change there, so after a batch of Go changes (a return or input type, a page or Layout added or removed) run `go tool tifa gen` once, then write the TypeScript that uses the types. Do not run it after every file. While `tifa dev` runs it rewrites them after each saved change, and `gen` then leaves them alone. `pnpm typecheck` and `go tool tifa check` run it first.
- Links are typed from the folders: `<Link to="/todos/$todo" params={{ todo: '1' }}>` from `@tanstack/react-router`.
- The query parameters of the struct of a `Load` or `Layout` are typed on `Link`, `navigate` and `useSearch`: every key is optional and has the type of its field: `number` for whole numbers and floats, `boolean`, `string`, and an array of them for a slice. Pass and read them with those types (`page: 2`, `stock: true`, `search.page`), with no `String(n)` or `Number(search.page)`. A key the address does not pass, an empty `?page=` too, is `undefined`. Another spelling of the same number (`?page=02`) is that number. A value Go would refuse (`?page=abc`) throws in the browser too, and the `ErrorBoundary` gets a `TifaError` with status 400: it is a wrong address, so let the `ErrorBoundary` say so, and do not declare the field a `string` to get around it. A `search` function that builds on `prev` needs `from` on the `Link` or `useNavigate` to type `prev`. Spreading `prev`, or `search` alone, also keeps the parameters no `Load` reads, such as `utm_source`, which the server render does not see, so on such an address the `href` differs from the server's: name the keys the link keeps when that matters. Other keys are `unknown`, so a misspelled key is not caught.
- Pages are UI only. Data comes from `Load`.
- Exports of `page.tsx`: the default component, `head`, `ErrorBoundary`. See [errors-and-404.md](errors-and-404.md) and [rendering.md](rendering.md).
- Each `page.tsx` and non-root `layout.tsx` is its own chunk in the browser. Its top-level code runs when its route first loads, not at app start. Put setup every page needs (an i18n instance, say) in the root Layout or a module it imports.

### Calling handlers from the browser

```tsx
import { POST } from './route.gen'
import { TifaError } from 'tifa/client'

async function ship() {
  try {
    const shipment = await POST({ params: { project, order }, input: { carrier: 'SF' } })
  } catch (e) {
    if (e instanceof TifaError) setErrors(e.fields) // e.status, e.message, e.fields
  }
}
```

- The function takes one object: `params` (left out when the folder has none, `_splat` for a `name++` folder), `input` (left out when the handler takes none), and `signal`.
- GET and DELETE send the input in the query string, the others as a JSON body, or as a multipart form when the input holds files.
- A call never reloads page data. After a write, call `router.invalidate()` (`await router.invalidate({ sync: true })` to wait until the page shows the new data). Revisiting a page shows its cached data and loads it again in the background, the router's default.
- An error answer throws `TifaError` with `status`, `message` and `fields` (the `tifa.Fields` messages, empty otherwise).
- When the handler (or `OnRequest`) returns `tifa.Redirect(...)`, the browser follows it, and the promise resolves to `undefined`. So the result type of a handler with a result includes `undefined`: check it before use.
- A handler that writes its own response (`func POST(c) error`) gives back the `Response`, also for 4xx and 5xx. Check `response.ok`.
- Call these from event handlers or effects. Calling one during the server render throws.

To go to the page of what a handler created, redirect from Go:

```go
func POST(c *tifa.Ctx, in AddInput) error {
	todo, err := AddTodo(in.Title)
	if err != nil {
		return err
	}
	return tifa.Redirect("/todos/"+todo.ID, http.StatusSeeOther)
}
```

## JSON rules

What `Load`, `Layout` and handlers return or take travels as JSON, and Tifa writes TypeScript types from the Go types. Only these types are accepted:

| Go | TypeScript |
| --- | --- |
| `bool` | `boolean` |
| integers, floats, `json.Number` | `number` |
| `string`, `time.Time` | `string` |
| pointer | `T \| null` |
| slice | `T[]`, `[]` when nil (`[]byte` and `[N]byte` become a base64 `string`) |
| array | `T[]` |
| map | `Record<string, V>`, `{}` when nil |
| struct | object of its exported fields |

- No interfaces anywhere (fields, elements, map keys), no chan, func, complex numbers or `unsafe.Pointer`.
- A type with a method or field named `MarshalJSON`, `MarshalJSONTo`, `AppendText` or `AppendJSON` is rejected (except `time.Time` and `json.Number`). Rename it or return another type.
- `MarshalText() ([]byte, error)` on the value or pointer receiver makes a type a string. `time.Duration` is not accepted: return an integer such as milliseconds. A handler input with `MarshalText` also needs `UnmarshalText`.
- Embedded exported structs without a json name are flattened. Unexported embedded fields are not accepted.
- Tags: `omitempty`, `omitzero` and `string` are the only options. `omitempty` or `omitzero` make the field optional in TypeScript. `omitempty` leaves out only `null`, `""`, `[]` and `{}`, so use `omitzero` for `false` and `0`. `string` works on number fields only.
- Two fields of one struct may not share a JSON name, and an unexported field may not have a json tag.
- Tifa writes JSON with `encoding/json/v2`: map keys sorted, `<` `>` `&` not escaped (Tifa escapes them where data goes into the page). Input is read strictly: exact names, also in case, no duplicate names, valid UTF-8.

If the build rejects a type, the error names the file and line. Convert to a plain struct in the route package rather than adding methods.

## hooks.go

`app/hooks.go` is in package `app`, and imports the root package and any domain it needs. All five functions are optional:

```go
func OnStart(ctx context.Context) error         // before listening: open the database, etc.
func OnShutdown(ctx context.Context) error      // after a stop signal, once requests finish
func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error // the only middleware, call next(c) to continue
func OnError(c *tifa.Ctx, err error) tifa.Error // report unexpected errors, pick what users see
func OnCommand(root *cobra.Command)             // add commands to the program, next to serve, config and version
```

- `OnRequest` runs for pages, navigation data requests, API routes and unmatched URLs. Not for static files. A cross-site write is refused before it. On a page with `Cache` it sees an anonymous request: no cookie, `Authorization` or session, and only a short list of headers. Redirect by login state in `OnRequest` on routes without `Cache`.
- `tifa.SetHTTPHandler(wrap)` in `OnStart` wraps the whole program in `net/http` middleware (metrics, tracing, `/debug/pprof/`). It runs outside `OnRequest`, `OnError`, the cross-site check and the anonymous request of a `Cache` page, so do not recognize visitors there. It panics once the server listens.
- `OnError` gets errors that are not `ErrNotFound`, `tifa.Error`, `tifa.Fields` or a redirect, and panics. Writing one replaces the default (log and 500). Return a message that is safe for users.
- Auth example, with the session below (see [Sessions](#sessions)):

```go
func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
	if strings.HasPrefix(c.Pattern(), "/admin") && tifa.Session[auth.Session](c) == nil {
		return tifa.Redirect("/login", http.StatusFound)
	}
	return next(c)
}
```

- `next(c)` returns the outermost `Load` error. Return it unchanged (or wrapped once with `%w`) to let the framework handle it. Returning another error makes the middleware win.
- Use `OnStart` for background goroutines too (jobs, mail queues) and stop them in `OnShutdown`. Register what a domain offers there too, such as `jobs.Handle("issue-digest", issues.Digest)`. Do not use `init()`.
- One-off work (seed data, make a user an admin, fix rows) is a command: `OnCommand` adds plain `*cobra.Command` values with `root.AddCommand`, each made inside the function (not in a package-level variable). A command gets the flags and settings of `serve`, so options such as `DBPath` have their values, and `cmd.Context()` ends on Ctrl-C. `OnStart` and `OnShutdown` do not run: open what the command needs, such as `db, err := myapp.OpenDB(myapp.DBPath)` with `defer db.Close()`. Return errors (printed once, exit 1), and write with `fmt.Fprintln(cmd.OutOrStdout(), ...)`. `serve`, `config`, `version`, `help`, `completion` and flags of the settings are taken. Run it as `./bin/<app> seed` after `go tool tifa build`, in a test with `tifatest.Command(t, tifaapp.App, "seed", "--count", "3")`, and on the server with `go tool tifa deploy run seed` (arguments and flags after the command go to it). See `docs/guides/commands.md`.

## Sessions

A session is who is signed in, kept on the server and found by a cookie. Tifa keeps the record, the token, the cookie and the expiry. Your code checks the password and says when someone signs in or out. It needs no setup:

```go
// auth/session.go: one session type for the whole app
type Session struct {
	UserID int64  `json:"userId"`
	Name   string `json:"name"`
}

// Exposed goes to the browser: page HTML and localStorage. No secrets, no credentials (optional)
func (s Session) Exposed() Me { return Me{Name: s.Name} }

// app/login/route.go: a method handler
func POST(c *tifa.Ctx, in Login) error {
	u, err := users.CheckPassword(c.Context(), in.Email, in.Password) // your own check
	if err != nil {
		return tifa.Error{Status: 401, Message: "Wrong email or password"}
	}
	if err := tifa.SetSession(c, &auth.Session{UserID: u.ID, Name: u.Name}); err != nil {
		return err
	}
	return tifa.Redirect("/", 303)
}

// app/logout/route.go
func POST(c *tifa.Ctx) error { return tifa.ClearSession(c) }

// app/hooks.go: keep visitors out of a part of the site
func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
	if strings.HasPrefix(c.Request().URL.Path, "/admin") && tifa.Session[auth.Session](c) == nil {
		return tifa.Redirect("/login?next="+url.QueryEscape(c.Request().URL.RequestURI()), 302)
	}
	return next(c)
}
```

- `tifa.Session[S](c)` returns the session or nil, in `OnRequest`, `Load`, `Layout` and handlers. Treat it as read-only, and use one type `S` for the whole app. `SetSession` and `ClearSession` work in `OnRequest` before `next` and in method handlers, and return an error in `Load` and `Layout` (the build also rejects them there). Sign in and out with a POST, never a GET.
- Without a store, sessions live in the memory of the process (up to `session.memory_limit`) and a restart signs everyone out. To keep them in Redis or SQL, call `tifa.SetSessionStore(store)` in `OnStart`, with a type that has `Get`, `Put` and `Delete` (`tifa.SessionStore`). `tifatest.TestSessionStore(t, store)` checks it.
- The cookie is `__Host-tifa_session`, `HttpOnly`, `Secure`, `SameSite=Lax`, for 30 days (`session.cookie` and `session.max_age` change it). Under `tifa dev` it is `tifa_session` without `Secure`. Keep the record under 4 KiB: an ID and a few display fields.
- In the browser, `useSession()` from `tifa/client` returns `{ signedIn, data, ready }`, where `data` is what `Exposed()` returned (type `SessionData` from `tifa/client`). `<SignedIn>` and `<SignedOut>` each wrap one element and show it only for a signed-in or signed-out visitor. The child must pass its props on to its DOM element. The server writes `<html data-session="in">`, so the first paint is right before any script runs. The copy only decides what to show, so check access in Go.
- A call to a handler that signs in or out brings the new session, also for one with no input and no result such as the logout above, and the page and its Layouts load again. A redirect from the handler goes through the router.
- Writing `Cache-Control` on an answer that carries the session: only `no-store`, or `private, no-cache`. Anything else fails the request.
- On a page with `Cache`, `tifa.Session` is nil whoever asks, `SetSession` and `ClearSession` fail (sign-in and OAuth callbacks belong on routes without `Cache`), and the HTML carries no session. The browser gets it after the page has loaded: `useSession`, `<SignedIn>` and `<SignedOut>` follow the copy in `localStorage`, and the navigation data of the page carries the session of that browser. Known limits: the render memo keys a page by its data and the visitor's session, so it never serves one visitor's page to another. Another tab shows the old state until its next answer. A fetch of your own that changes the session needs `router.invalidate()`.
- `docs/guides/sign-in.md` is a worked example (a demo account, `OnRequest` sending visitors to `/login?next=...`, the header with `SignedIn` and `SignedOut`).

Full docs (in the folder `go tool tifa docs` prints): Sessions (`docs/pages-and-data/sessions.md`).
