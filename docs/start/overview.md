---
summary: 'What Tifa is, who it is for, a first look at a page and its Load, how these docs are organized and where to start'
description: 'Tifa is a full-stack Go web framework with React pages. See what it does, who it is for and how the docs are organized, then pick where to start.'
audience: app
order: 1
read_when:
  - Meeting Tifa for the first time and wondering what it is and whether it fits
  - Looking for a Go framework that renders React pages on the server without Node in production
  - Not sure which doc to read first, or where to find a topic
---

# Tifa docs

Write the backend in Go and the pages in React. Tifa renders React inside the Go process and compiles the whole site into one executable, which you copy to one server and run, or put there with `tifa deploy`. No Node in production, no process manager, no reverse proxy, no Redis.

It is for Go developers whose business logic and data already live in Go, and for indie hackers and startup teams who want a real React app without running a stack beside it.

Tifa is very early. APIs will change, and many compiler optimizations are not done yet.

## A first look

One folder per page. Go loads the data, React shows it:

```go
// app/projects/project+/orders/order+/route.go  →  /projects/{project}/orders/{order}
func Load(c *tifa.Ctx) (orders.Order, error) {
	return orders.GetOrder(c.Param("project"), c.Param("order"))
}
```

```tsx
// app/projects/project+/orders/order+/page.tsx
import { page, type PageData } from './route.gen'

export default function OrderPage() {
  const order = page.useLoaderData() // typed from the Go return value
  return <h2>{order.id}</h2>
}

// title and meta tags are written into the HTML on the server
export const head = ({ loaderData }: { loaderData?: PageData }) => ({
  meta: [{ title: `Order ${loaderData?.id}` }],
})
```

Go runs the page's `Load` and every Layout function first, then renders React to complete HTML inside the process with beastjs, a pure Go JavaScript engine. Search engines and link previews see the content, title and meta tags. In the browser, TanStack Router takes over, so each navigation is one request for data.

## How the docs are organized

- [Start](tutorial.md): build a first app step by step, then read how to write an app, the ideas Tifa follows and how an app is laid out.
- [Pages and data](../pages-and-data/routing.md): routes, pages and the data they load, styles, content, sessions, hooks, rendering on the server and how to test an app.
- [Guides](../guides/forms.md): step by step guides for the things most apps need, such as forms, a database, sign-in, uploads, email, jobs and languages.
- [Build and deploy](../build-and-deploy/create-app.md): creating an app, running it while you write it, checking and building it, and putting it on a server.
- [Reference](../reference/conventions.md): the conventions of an app on one page, how the render memo works, how fast Tifa is, what it works with and every setting.

## What you should know first

- **Go.** Your routes, data loading and business logic are Go. You need Go 1.27.
- **React and TypeScript.** Pages are React 19.3 or later, written in TypeScript. `tifa new` installs React for you.
- **Node and pnpm, to build.** `tifa dev` and `tifa build` run your app's own Vite on Node, 20.19 or 22.12 and later, with pnpm 10.16 or later. Node only builds the front end: the program you deploy never needs it.
- **Windows too.** `tifa new`, `tifa dev`, `tifa check` and `tifa build` run on Windows (10 1809 and later).

## Next steps

- [Tutorial: build a todo app](tutorial.md): from `tifa new` to one executable, in 30 to 45 minutes.
- [Folders, routes and static files](app.md): where each file of an app goes.
- [Philosophy](philosophy.md): why a Tifa app is organized the way it is.
- [AGENTS.md and coding agents](agents.md): working on an app with Claude Code, Codex, Cursor or another coding agent.

To try it right now:

```sh
go run github.com/liustack/tifa/cmd/tifa@latest new myapp
cd myapp
go tool tifa dev     # http://127.0.0.1:9527
```
