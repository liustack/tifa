---
summary: 'Project structure of a Tifa app: the root package, `app/hooks.go`, domains under `app/`, shared resources, package imports and import cycles'
description: 'Decide where a type, a query or a shared client like the database goes in a Go web app, keep imports flowing one way, and fix an import cycle.'
audience: app
order: 4
read_when:
  - Starting a new Tifa app
  - Deciding where a type, a query, a shared resource or a client such as Redis goes
  - A domain has grown, or two domains need to call each other
  - The go command reports an import cycle between packages of an app
  - The hooks need code of a domain, such as the handler of a background job
---

# Project structure

This page is about project structure: where each file of a Tifa app goes, and how to keep Go packages from importing each other in a circle. Why it is organized this way is in [Philosophy](philosophy.md). Every file and folder name Tifa reads is on one page in [Conventions](../reference/conventions.md). How Tifa itself works inside is in [Architecture](../internals/architecture.md).

An app has three parts, and imports go one way, from the top down:

- **`app/hooks.go`, at the top**, wires the app: it opens what the whole app shares when the program starts, hooks up what the domains offer, and closes everything when the program stops. It may import every package of the app.
- **The domains, in the middle**, are folders under `app/`, next to the pages that show them.
- **The root package, at the bottom**, holds what the whole app shares: the options, the content collections, the database and the other clients. It imports nothing of `app/`, so every domain may import it.

```text
myapp/
  go.mod
  options.go                the options of the app: var DBPath = tifa.String(...)
  content.go                the content collections: var Blog = content.Define[Post](...)
  db.go                     var DB, and OpenDB, which runs the migrations
  sessions.go               the session store, which keeps sessions in DB
  migrations/               the tables of every domain, one numbered goose SQL file per change, run by db.go
  schema.sql                the tables as the migrations leave them, written by a test
  content/                  the Markdown files of the collections
  app/
    hooks.go                OnStart, OnShutdown, OnRequest, OnError, OnCommand
    setup.ts                top-level code of the JavaScript side: i18next formatters and other setup
    route.go  layout.tsx
    projects/
      project.go            Project, GetProject, ListProjects
      project_test.go
      route.go  page.tsx    the project list, if there is one
      project+/
        route.go  layout.tsx  page.tsx
        orders/
          order.go          Order, ListOrders, GetOrder, ShipOrder and their queries
          order_test.go
          route.go  page.tsx
          order+/
            route.go  page.tsx
```

`options.go`, `content.go`, `app/hooks.go` and `app/setup.ts` are names Tifa reads. The other files of the root are written by `tifa new`, and you may add your own beside them.

## 1. A domain is a folder under app/

A domain lives in its folder under `app/`, next to the pages that show it.

- **Where the code goes.** A domain gets a file named after it in its folder: `app/projects/project.go` holds `package projects`. When a domain has a list page and a page per item, its code goes in the list folder (`orders/`), not in the folder of one item (`order+/`). The list folder does not need a page: in [examples/shop](../../examples/shop) the orders are listed on the project page, and `orders/` holds the domain and the `POST` that places an order.
- **Package names.** A literal folder takes its own name (`projects`, `orders`). A parameter folder takes the parameter name (`project+` holds `package project`), as in [app.md](../pages-and-data/routing.md#urls-come-from-folders). `app/` itself is `package app`: it holds the route of the home page and `hooks.go`.
- **Pages use the domain.** A page in the same folder is the same package and calls the domain directly. Pages below import it:

  ```go
  // app/projects/project+/orders/order+/route.go
  package order

  import (
  	"github.com/liustack/tifa"
  	"github.com/liustack/tifa/examples/shop/app/projects/project+"
  	"github.com/liustack/tifa/examples/shop/app/projects/project+/orders"
  )

  func Load(c *tifa.Ctx) (orders.Order, error) {
  	p, err := tifa.Use(c, project.Layout)
  	if err != nil {
  		return orders.Order{}, err
  	}
  	return orders.GetOrder(p.ID, c.Param("order"))
  }
  ```

- **Tests sit next to the code** they test: `order_test.go` next to `order.go`.
- **Components and other front-end files** may live under `app/` too. Only `page.tsx`, `layout.tsx`, `layout_.tsx` and `app/setup.ts` mean something to Tifa, so any other `.tsx` or `.ts` file, such as a shared component, is an ordinary module. Put it next to the pages that use it, and import it with a relative path: examples/shop keeps `product-card.tsx` in `app/store/`. A component that several areas use can sit in a folder beside `app/`, such as `components/` in examples/shop.
- **No domain code in the root package.** The database schema stays at the root: the tables of all domains make up one database, and the migrations run before the app listens. Each domain keeps its own queries.
- Code that belongs to no domain and that several domains use, such as formatting money, goes in its own package named after what it does, such as `money/` at the module root. See below for what it may import.

### Which way imports go

Go's rule: a package cannot depend on itself. If package A imports B, directly or through other packages, then B cannot import A, directly or through other packages. The go command stops with `import cycle not allowed`. Where the packages sit does not matter, only whether an import leads back. In a Tifa app this means:

- **`app/hooks.go` imports anything.** Only the program Tifa generates imports `package app`. So the hooks may import the root package and every domain, and call a domain to hook it up when the program starts.
- **Everything may import the root package.** Domains import it for `DB`, the options and the content collections (`import "example.com/myapp"`, then `myapp.DB`). So the root package imports nothing of `app/`: an import of a domain that imports it would close a cycle, and the build says so. Code that needs a domain goes in `app/hooks.go` or in a domain.
- **Pages import domains**: the order page in `order+/` imports `orders` from the folder above, and the project Layout imports `projects`. A page may also import the package of a Layout above it, for `tifa.Use(c, project.Layout)`.
- **A domain may import another domain that does not depend on it.** In examples/shop, `projects` counts the orders waiting to ship with `orders.CountPending`, so `projects` imports `orders`, and `orders` cannot import `projects`. A folder may import one below it, above it or beside it, as long as nothing leads back.
- **A domain cannot import a page that imports it.** `order+/` imports `orders`, so `orders` cannot import `order+/`. Keep what both need in the domain.
- **Tests in a package count as the package.** A test in `package orders` cannot import `projects`, because `projects` imports `orders` (`import cycle not allowed in test`). A test in `package orders_test` is a package of its own and may import `projects`.
- **A shared package such as `money/` that imports no domain or page can be imported by every domain.** One that imports no package of the app at all can be imported by every package of the app, the root package too. Each import it adds closes a door: once it imports a domain, that domain and every package the domain depends on, such as the root package, cannot import it. Once it imports the root package, the root package cannot import it.

When two domains need each other, move what one needs into the other, or into a new package that both import and that imports neither, so the imports go one way.

### When a domain grows

- Split its code into more files in the same folder, one per topic: `order.go`, `shipping.go`, `refund.go`. It stays one package.
- A part with pages of its own becomes a folder below, holding its code and its pages, such as `order+/refunds/`. Once it imports the domain above it, the domain above cannot import it back.

## 2. Shared resources and other dependencies

A shared resource, such as a database connection, a cache or a mail client, is a file of the root package: a package-level variable, and the functions that open and close it. `app/hooks.go` opens it in `OnStart` and closes it in `OnShutdown`. Code anywhere uses it directly:

```go
// db.go
package myapp

var DB *sql.DB

// OpenDB opens the database at path, after it runs the migrations the database has not run yet.
func OpenDB(path string) (*sql.DB, error) {
	// see the guide on SQLite
}
```

```go
// app/hooks.go
package app

import "example.com/myapp"

func OnStart(ctx context.Context) error {
	db, err := myapp.OpenDB(myapp.DBPath)
	if err != nil {
		return err
	}
	myapp.DB = db
	return nil
}

func OnShutdown(ctx context.Context) error { return myapp.DB.Close() }
```

```go
// app/todos/todo.go
package todos

import "example.com/myapp"

func GetTodo(ctx context.Context, id int64) (Todo, error) {
	t := Todo{ID: id}
	err := myapp.DB.QueryRowContext(ctx, `SELECT title, done FROM todos WHERE id = ?`, id).Scan(&t.Title, &t.Done)
	return t, err
}
```

- **One file per client.** Redis, a queue or a mail client each get a file beside `db.go`, such as `redis.go` or `mail.go`, with its variable and its open and close functions. `OnStart` opens them in the order they need each other, and `OnShutdown` closes them in reverse, so nothing is used after it is closed.
- **A client that grows gets its own package**, at the module root and named after its job: `cache/`, `queue/`, `mail/`. It imports nothing of `app/` either, so every domain may import it, and `app/hooks.go` opens it as it opens the others.
- **No package for everything else.** Put no catch-all package such as `infra/`, `common/` or `middleware/` next to the root. In Go, middleware is a `func(http.Handler) http.Handler`, and the middleware of the routes is `OnRequest` in `app/hooks.go`.
- **Request values**, such as the signed-in user, ride on the standard context: `OnRequest` passes `c.WithContext(context.WithValue(...))` to `next`, and the domain provides a typed getter.
- **Arguments** are fine when only some callers pass a different value. A function that needs a clock, a limit or a client can take it as a parameter.
- **Tests** replace the variable (`myapp.DB = openTestDB(t)`) or pass a fake as an argument. Declare an interface in the package that uses it, and only once there really are two implementations, such as the real one and a fake. Route code is tested with a Ctx from `tifatest.NewCtx`, see [Testing Go handlers](../pages-and-data/testing-apps.md#testing-go-handlers).
- Do not set things up in `init()`, and do not read a resource while package-level variables are initialized. Resources exist only after `OnStart` has run.

## 3. app/hooks.go wires the app

`app/hooks.go` is the one place that sees the whole app, so the wiring goes there:

- **Open and close.** `OnStart` opens the shared resources of the root package in order, and `OnShutdown` closes them in reverse.
- **Hook up what the domains offer.** A domain offers plain functions, such as the handler of a queue of background work, and `OnStart` calls `startBackground()`, which starts a worker for each. See [a job that needs code of a domain](../guides/jobs.md#a-job-that-needs-code-of-a-domain).
- **Start the background work** on a context of its own, and stop it in `OnShutdown` before the resources it uses close. See [Background jobs and cron](../guides/jobs.md).
- **Set up the server**: the log handler, the session store, `net/http` middleware with `tifa.SetHTTPHandler`, and the sitemap. See [Setting up in OnStart](../pages-and-data/hooks.md#setting-up-in-onstart).

The hooks themselves, `OnRequest`, `OnError` and `OnCommand` among them, are in [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md). The JavaScript side of the setup is [`app/setup.ts`](../pages-and-data/hooks.md#setupts).
