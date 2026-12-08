---
summary: 'Layouts in a Tifa app: layout.tsx and Layout, nesting, tifa.Use, checking access, breadcrumbs and the current page, layout_.tsx, instead of route groups'
description: 'Wrap pages in a shared layout and its data, keep signed-out visitors out, show breadcrumbs, and give one part of the site its own layout without route groups.'
audience: app
order: 2
read_when:
  - Writing a layout.tsx or the `Layout` function of a route.go, or sharing its data with `tifa.Use`
  - Turning visitors away in a Layout, such as those who are not signed in, or the build fails with "Layout turns visitors away by their session"
  - Giving a part of the site its own frame with `layout_.tsx`
  - Looking for route groups, a `(group)` folder or a Layout that adds nothing to the URL
  - Giving some pages of a site a frame that the other pages do not have, such as a landing page beside a console
  - Wondering why the page at `/` always shows inside the root Layout
  - Showing breadcrumbs or the current entry of a menu in a Layout, or `c.Path()` in a `Layout` fails the build
---

# Layouts

A Layout is the shared frame of a folder: a header, a sidebar and the data they show, much like a `layout.tsx` in Next.js. It wraps every page below it, and it is where you keep signed-out visitors out. Tifa has no route groups, and [Instead of route groups](#instead-of-route-groups) says what to write in their place.

## The Layout of a folder

A Layout lives in its folder next to the page of that folder, if there is one: the `Layout` function in `route.go` and `layout.tsx` wrap the page in the same folder and every page below it. `layout.tsx` places child routes with `<Outlet />`. Either may be left out: without `layout.tsx` the child routes render directly, and without a `Layout` function the Layout has no data. A Layout with no page in its folder or below it fails the build.

```go
package project

func Layout(c *tifa.Ctx) (projects.Project, error) {
	return projects.GetProject(c.Param("project"))
}
```

- `Layout` goes in `route.go`, next to `Load`, `SSR`, `Memo`, `Cache` and the method handlers of the same folder. Declaring it in any other file of the package, a `layout.go` for example, fails the build. A `route.go` with only a `Layout` is no API route.
- A Layout that reads the query string takes the parameters as its second parameter, as a `Load` does: `func Layout(c *tifa.Ctx, q Filter) (T, error)` (see [Query parameters](loading-data.md#query-parameters)). A name that a Layout and a page below it declare, or two Layouts of one chain, must have the same type in each, or the build fails and names the two places. A Layout that takes none takes only the Ctx.
- A Layout reads the path parameters of its own folder: `Layout` in `app/projects/project+/route.go` may read `project`, not `order`. A parameter of a folder below it reads as `""`, in `c.Param` and in `c.Request()`, since the data of the Layout stays while the visitor moves between the pages below it. The build fails where it sees such a name as a constant. A page's `Load` reads the parameters of its own path, and the build checks a constant name the same way.
- When you switch between pages under the same Layout, the Layout component is not remounted and keeps its state. When a path parameter of its folder or of a folder above it changes (for example, you move from `/projects/a` to `/projects/b` under `app/projects/projectId+/`), the Layout remounts and its state resets, whether or not its `Layout` function reads the parameter: the path names the thing the page shows, so a draft, an open panel or the values of a form never carry over to another project. Pages work the same way, those without a `Load` too, as in Next.js. Keep what should outlive such a move, such as the scroll position of a list next to the details of an item, in a Layout above the folder of the parameter. When a query parameter changes, even one it reads, the Layout loads its data again and renders it, but is not remounted and keeps its state, as TanStack Router does by default. So a filter keeps the view the visitor chose. State a component set up from the data of `Load`, such as with `useState(data.x)`, is not reset by a new query either. Where it should follow the new data, give the component a `key` from the value, or update the state in an effect. Pages work the same way.
- Pages and Layouts can call `tifa.Use(c, project.Layout)` to get the result of a Layout that wraps them, for the current request: the Layout of the same folder or of an ancestor folder, unless a `layout_.tsx` between drops it. The same `Layout` runs only once per request. Passing any other Layout, or anything but a package-level `Layout` function, such as a closure, fails the build where it sees it. A `Layout` function cannot use its own Layout, directly or through a helper. A Layout with query parameters cannot be passed to `tifa.Use` yet, and the build says so: when other `Load` functions need the result of a Layout, give that Layout no query parameters, and read them in the `Load` of the page.
- On navigation in the browser, the navigation data request runs only the `Load` and `Layout` functions of the listed routes. If an ancestor Layout's data is still in the cache, that Layout is not in the list and its `Layout` does not run this time. So a `Layout` that turns visitors away does not keep them from the pages below it: see [Checking access](#checking-access).
- The root Layout also holds the `documentHead` of the site (see [The document shell and documentHead](head.md#the-document-shell-and-documenthead)).

## Checking access

A `Layout` function that turns visitors away, such as those who are not signed in, does not keep them from the pages below it on its own:

- When a `Layout` runs and refuses, the server sends no data of the routes below it: in the page that shows the error of the Layout and in the answer to a link click, each of them gets the error of the Layout. But their `Load` functions run anyway, at the same time as the `Layout` functions above, so whatever a `Load` does besides returning its data still happens: a header or a cookie it sets, a write, the time it takes. A `Load` only reads, and writes go in handlers (see [Database](../guides/database.md#use-it-in-load-and-handlers)).
- On a link click between pages below the Layout, the browser asks only for the data it does not have yet. It still has the data of the Layout, so its `Layout` function does not run, and nothing turns the visitor away. Anyone can send such a request for the data of one page.

So check where the check runs for every request of the page:

- In `OnRequest`, by the route that matched (`c.Pattern()`). It runs before any `Load`, for page loads and link clicks alike. [The guard](../guides/sign-in.md#the-guard) shows one.
- In the `Load` of each page below, with `tifa.Use(c, admin.Layout)` at the top. The `Layout` function then runs for the page too, still once per request, and its error is the error of the page. Calling the function that checks, such as `auth.RequireUser(c)`, works as well.

```go
// app/admin/users/route.go
func Load(c *tifa.Ctx) ([]users.User, error) {
	if _, err := tifa.Use(c, admin.Layout); err != nil {
		return nil, err
	}
	return users.List(c.Context())
}
```

`tifa build`, `tifa check` and `tifa dev` fail for a `Layout` function that turns visitors away by their session while a `Load` below it does not check, and name each `Load` and `Layout` to change. What they look for:

- A refusal in the `Layout` function, or in a function of the module it passes the Ctx to: `tifa.Redirect`, `tifa.ErrNotFound`, or a `tifa.Error` with a 4xx status, returned on a path that depends on `tifa.Session` and that a visitor who is not signed in can take. A `Layout` that only sends signed-in visitors elsewhere, such as away from a sign-up page, is left alone.
- A `Load` below that calls `tifa.Session` (itself or in a function it passes the Ctx to), or passes that Layout to `tifa.Use`, also through another Layout that does, checks.
- When `OnRequest` reads the session, the build cannot tell which routes it guards, and says nothing. Nor does it for a `Load` that passes the Ctx to code it cannot read, such as an interface method or a function value.

A check it does not see, such as one on a cookie or a header of your own, is yours to keep out of a Layout alone.

## Breadcrumbs and the current page

A Layout often shows something that follows the page below it: breadcrumbs, the current entry of a menu, the name of a section in the header. Read the address for it in `layout.tsx`, not in the `Layout` function. The data of a Layout is not loaded again when the visitor moves between the pages below it, so a path that `Layout` read would stay the one of the first page. For that reason `c.Path()` in a `Layout`, or in a function it calls, fails the build.

The router has the address, and the component renders again when it changes:

```tsx
// app/projects/project+/layout.tsx
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { layout } from './route.gen'

const sections: Record<string, string> = { orders: 'Orders', settings: 'Settings' }

export default function Layout() {
  const project = layout.useLoaderData()
  // /projects/studio/orders/42 is in the section "orders"
  const section = useRouterState({ select: (s) => sections[s.location.pathname.split('/')[3] ?? ''] })

  return (
    <>
      <nav aria-label="Breadcrumb">
        <Link to="/projects">Projects</Link>
        {' / '}
        <Link to="/projects/$project" params={{ project: project.id }}>
          {project.name}
        </Link>
        {section && ` / ${section}`}
      </nav>
      <Outlet />
    </>
  )
}
```

- `select` returns only what the component needs, so it renders again only when that changes.
- Names and titles, such as the name of the project here, still come from data: the data of the Layout, or the data of the page, which the page can show in its own part of the frame.
- A `Link` knows when it points at the current page: its `activeProps` style the current entry of a menu without reading the address yourself.

## A Layout without the Layouts above

Name the component file `layout_.tsx` instead of `layout.tsx`, and the Layout of the folder shows its pages without any Layout above it, the root Layout included. Only the document shell the framework writes stays around them. The storefront of [examples/shop](../../examples/shop) works this way: it draws its own header and footer, and none of the workbench the root Layout draws around the other pages.

```text
app/
  route.go  layout.tsx                the workbench: sidebar, top bar, the list of shops
  projects/
    project+/
      route.go  layout.tsx  page.tsx  inside the workbench
  store/
    layout_.tsx                       the storefront starts here, without the workbench
    _locales/                         zh-CN.json and en-US.json
    route.go  page.tsx                the storefront
    cart/
      route.go  page.tsx              inside the storefront
```

- The pages below it, also those further down, do not render the Layouts above it, and their `Layout` functions do not run for them: not for a page, not for the navigation data request of the browser, not for the 404 of a URL below it that no page has. So their data never reaches these pages.
- The `Layout` in the `route.go` of the same folder gives it data as usual. The folders below it nest as usual: a `layout.tsx` further down shows inside it and its `Layout` runs. A `layout_.tsx` further down drops it in turn, with everything above it.
- What belongs to the document still applies: the root Layout's `documentHead` with its `htmlAttributes`, and `OnRequest`. What belongs to the Layouts above does not: their `head`, and their `ErrorBoundary`. When the `Layout` of a `layout_.tsx` fails, or returns `tifa.ErrNotFound`, no Layout is above it to show the error, so the framework's default page shows. Its own `ErrorBoundary` shows for what fails below it, as with any Layout. To show your own page when that `Layout` fails, put the `layout_.tsx` one folder higher, with an `<Outlet />` and an `ErrorBoundary`.
- In the browser, a move between a page below it and a page outside it swaps the whole frame, and the Layouts of the new page load their data when the router has none of it yet.
- The build fails for a `layout_.tsx` in `app/`, which has no Layout above it, for `layout.tsx` and `layout_.tsx` in the same folder, and for `tifa.Use` of a Layout that a `layout_.tsx` drops, from a page or Layout below it. It also fails for a Layout whose pages are all below a `layout_.tsx`, since it wraps none of them.
- React Router and TanStack Router also end a name with `_` to keep a route out of a Layout, but only out of the Layout of the segment before it: the root route and the Layouts further up still wrap it. Tifa's `layout_.tsx` drops every Layout above it, the root Layout too.

## Instead of route groups

A route group is a folder that gives the pages in it a Layout and adds nothing to the URL: `(shop)` in Next.js, SvelteKit and Nuxt, a `_name` route in TanStack Router, a layout route without a path in React Router. Tifa has no route groups and will not add them. This section says what to write for each thing a route group is used for, and why Tifa leaves them out.

In Tifa every folder below `app/` is one URL segment, and a Layout wraps the pages of its folder and below. The words below use "frame" for what a Layout draws around its pages: a header, a sidebar, a footer.

### One part of the site has a frame of its own

Name the Layout file of that part `layout_.tsx`. Its pages show without any Layout above it, the root Layout too.

The tree and the rules are in [A Layout without the Layouts above](#a-layout-without-the-layouts-above).

### Several pages share a frame and can share a URL prefix

Put them in one folder. The folder is the prefix, and its Layout is the frame.

```text
app/
  layout.tsx                    the frame of the public pages
  page.tsx                      /
  pricing/
    page.tsx                    /pricing
  console/
    route.go  layout_.tsx       the frame of the console and its data
    page.tsx                    /console
    settings/
      route.go  page.tsx        /console/settings
```

Moving between `/console` and `/console/settings` keeps the frame mounted, with its state, and does not load its data again. Use `layout.tsx` in `console/` when the console should show inside the root Layout, and `layout_.tsx` when it should not.

### Several pages share a frame and their URLs stay at the same level

Say `/dashboard` and `/settings` share the frame of the console, next to `/` and `/pricing`, which do not have it, and no prefix is wanted. Give each folder its own Layout that renders the same component with the same data:

```text
app/
  layout.tsx                    the frame of the public pages
  page.tsx                      /
  pricing/
    page.tsx                    /pricing
  dashboard/
    route.go  layout_.tsx  page.tsx
  settings/
    route.go  layout_.tsx  page.tsx
components/
  console-frame.tsx             the frame, an ordinary component
console/
  frame.go                      package console: type Frame, func LoadFrame
```

```go
// app/dashboard/route.go, and the same function in app/settings/route.go
package dashboard

func Layout(c *tifa.Ctx) (console.Frame, error) {
	return console.LoadFrame(c.Context())
}
```

```tsx
// app/dashboard/layout_.tsx, and the same file in app/settings/
import { Outlet } from '@tanstack/react-router'
import { ConsoleFrame } from '@/components/console-frame'
import { layout } from './route.gen'

export default function Layout() {
  return (
    <ConsoleFrame frame={layout.useLoaderData()}>
      <Outlet />
    </ConsoleFrame>
  )
}
```

What this costs: `/dashboard` and `/settings` are two Layouts that look the same. When the visitor moves from one to the other, the frame is mounted again, so state it holds, such as an open menu or how far a list is scrolled, starts over, and its data is loaded again, in the same request as the data of the page. When that matters, give the pages a prefix as above.

### The page at `/`

`app/` cannot hold a `layout_.tsx`, so the page at `/` always shows inside the root Layout. Make the root Layout the frame of the page at `/`, and let the parts with another frame leave it with `layout_.tsx`, as in the trees above. An app whose pages share no frame at all can leave the root `layout.tsx` out.

### Why Tifa has no route groups

- **The path is the URL.** Every folder below `app/` is one URL segment and one Go package, so you read the URL off the path of a file and find the file from the URL. With route groups a folder may or may not count, and two folders can give the same URL.
- **The name would be Tifa's own.** A folder under `app/` is a Go package, and `(shop)` is not a valid Go import path. Tifa would need a spelling that no other framework has.
- **`layout_.tsx` already does the common case.** A part of the site that leaves the frame above it needs no group. Route groups would be a second way to do the same thing.

This is settled, and route groups are not planned. A folder named `(name)` fails `tifa check` and `tifa build` with a line that says so.
