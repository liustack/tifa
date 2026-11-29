# Structuring an app

Contents: where code goes, which way packages may import, shared resources, app/hooks.go.

Full docs (in the folder `go tool tifa docs` prints): `docs/start/structure.md` and `docs/start/philosophy.md`.

## A domain is a folder under app/

Group code by business area, not by kind. A domain's types, queries and rules sit next to its pages, with their tests. There are no shared `models/`, `services/` or `handlers/` packages.

```text
myapp/
  go.mod
  options.go                the options of the app
  db.go                     var DB and OpenDB, opened in OnStart and closed in OnShutdown
  migrations/               the tables of every domain, one numbered goose SQL file per change, run by db.go
  schema.sql                the tables as the migrations leave them, written by a test
  app/
    hooks.go                OnStart, OnShutdown, OnRequest, OnError, OnCommand (package app)
    setup.ts                front-end setup code, run before the first render
    route.go  layout.tsx
    projects/
      project.go            Project, GetProject, ListProjects
      project_test.go
      project+/
        route.go  layout.tsx  page.tsx
        orders/
          order.go          Order, ListOrders, GetOrder, ShipOrder and their queries
          order_test.go
          order+/
            route.go  page.tsx
```

- A domain gets a file named after it in its folder: `app/projects/project.go` holds `package projects`.
- When a domain has a list page and a page per item, its code goes in the list folder (`orders/`), not in the folder of one item (`order+/`). The list folder does not need a page.
- A literal folder takes its own name as package name (`projects`). A parameter folder takes the parameter name (`project+` holds `package project`).
- Pages in the same folder call the domain directly. Pages below import it. The `Load` of the order page calls `orders.GetOrder`.
- Tests sit next to the code.
- The root package is the bottom layer: options, content collections and the clients the whole app shares (`db.go`, `mail.go`), each a package variable with its open and close functions. The database schema stays at the root too. It imports nothing of `app/`. Each domain keeps its own queries.
- A shared client that grows moves to its own package at the module root, named after its job (`cache/`, `queue/`, `mail/`). No catch-all package such as `infra/` or `middleware/`.
- `app/hooks.go` (package `app`) is the top layer: it opens the shared clients in order, registers what domains offer, and closes them in reverse. A `hooks.go` or `setup.ts` at the root fails the build with the place to move it to.
- Code that belongs to no domain and several use, such as formatting money, goes in its own package named after what it does (`money/`).
- Components and styles shared across pages go in the `app/` root, or in `components/` (shadcn/ui puts them there).

When a domain grows, split its code into more files in the same folder (`order.go`, `shipping.go`, `refund.go`). A part with pages of its own becomes a folder below.

## Which way imports go

Go refuses import cycles. In a Tifa app:

- Pages import domains, and may import the package of a Layout above them for `tifa.Use(c, project.Layout)`.
- A domain may import another domain that does not depend on it. If `projects` imports `orders`, then `orders` cannot import `projects`.
- A domain cannot import a page that imports it.
- Tests in `package orders` count as `orders`. Use `package orders_test` to import something that imports `orders`.
- Everything may import the root package (for `DB`, options, content collections), so the root package imports nothing of `app/`. Code that needs a domain goes in `app/hooks.go` or in a domain.
- `app/hooks.go` may import every domain and the root package. Nothing imports package `app`.
- A shared package such as `money/` imports no domain or page. Then every domain can use it.

When two domains need each other, move what one needs into the other, or into a new package that both import and that imports neither.

## Shared resources

A database connection, logger or mail client lives in a root file and is a package-level variable with its open and close functions. `OnStart` in `app/hooks.go` sets it up, `OnShutdown` releases it, and any package uses it.

```go
// db.go
package myapp

var DB *sql.DB

func OpenDB(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_txlock=immediate") // see the guide on SQLite
}
```

```go
// app/hooks.go
package app

import "example.com/myapp"

func OnStart(ctx context.Context) error {
	db, err := myapp.OpenDB("app.db")
	if err != nil {
		return err
	}
	myapp.DB = db
	jobs.Handle("issue-digest", issues.Digest) // register what a domain offers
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

- Request values (the signed-in user) ride on the standard context: `OnRequest` passes `c.WithContext(context.WithValue(...))` to `next`, and the domain provides a typed getter.
- Pass arguments when only some callers use another value (a clock, a limit, a client).
- Tests replace the variable or pass a fake. See [testing.md](testing.md).
- No `init()` for setup, and no reading a resource while package-level variables are initialized. Resources exist only after `OnStart`.
- The SQLite driver `github.com/liustack/sqlite` is pure Go, so `CGO_ENABLED=0` stays. Pick pure Go drivers for any dependency, because the build is `CGO_ENABLED=0`.
