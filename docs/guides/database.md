---
summary: 'SQLite in production with Go: migrations with goose, `database is locked`, backups with `db.backup` to R2 or S3, Postgres'
description: 'Run SQLite in production with Go: migrations you can roll back, a fix for database is locked, and backups to R2 or S3, or move to Postgres.'
audience: app
order: 2
read_when:
  - Adding a database to a Tifa app, or growing the one `tifa new` wrote
  - Changing a table of an app that is already running
  - Writing a file in `migrations/`, or the app does not start because of one
  - Choosing whether migrations run when the app starts or before a deploy starts it (deploy.release_command), or running them with several copies of the app
  - Deciding between SQLite and Postgres for a Tifa app, or using a migration library other than goose
  - Writing Go tests for code that reads or writes the database
  - A write fails with `database is locked` or `SQLITE_BUSY`
  - Backing up the database, moving it to a new machine, or undoing a bad deploy by going back to an earlier time
---

# SQLite in production

SQLite is enough for many apps in production, and this guide sets it up that way: migrations you can roll back, a fix for `database is locked`, and a backup to R2 or S3.

Tifa has no database layer. Your app opens a database in `OnStart` and uses it with `database/sql`, like any Go program. This guide takes the SQLite setup that [`tifa new`](../build-and-deploy/create-app.md#tifa-new) writes and adds what a real app needs next: a setting for the file, migrations, a transaction, a backup and tests.

The code is from a scratch app made with `tifa new`, module `example.com/notes`. Where the files go is in [Project structure](../start/structure.md#2-shared-resources-and-other-dependencies).

## The driver

Use [`github.com/liustack/sqlite`](https://github.com/liustack/sqlite). It answers the three usual reasons not to run SQLite on a server:

- **`database is locked`.** SQLite lets one write in at a time. The driver queues the writes of the app in the order they came, so a write waits for the ones ahead of it instead of failing. It fails only when writes keep coming faster than the disk commits them for longer than `busy_timeout`. See [When a write gets `database is locked`](#when-a-write-gets-database-is-locked).
- **Write speed.** With 64 goroutines inserting at once it takes 3.7 µs a row, against 22.8 µs for the cgo driver (linux/amd64, [its benchmarks](https://github.com/liustack/sqlite#benchmarks)). It also reads faster than the cgo driver and the other pure Go drivers in most of the driver's benchmarks.
- **Losing the machine.** It copies every commit to Cloudflare R2 or another S3 store about a second later, from inside the app, and one call brings the database back on a new machine, as it is now or as it was at an earlier time. See [Back it up](#back-it-up).

It runs SQLite as Go code, so the app still builds with `CGO_ENABLED=0` into one file ([Philosophy](../start/philosophy.md#do-things-the-go-way)). The cgo driver `github.com/mattn/go-sqlite3` needs a C compiler and breaks that. It supports Linux, macOS and Windows, on amd64 and arm64. `tifa new` already pins a version in `go.mod`. Each release names the Go versions it was tested with and refuses to build with a newer one, so after upgrading Go, upgrade the driver too.

Two habits differ from other drivers. Parameters in the DSN other than `_pragma` and `_txlock` are an error, so the `_foreign_keys=1` style of other drivers does not work. And double quotes in SQL only name columns and tables, so write string values in single quotes. Do not import another driver named `sqlite` (such as `modernc.org/sqlite`) in the same program, because the two register the same name and the program panics at start.

## Open it in OnStart

`db.go` at the root of the app holds the variable and the function that opens it:

```go
// db.go
package notes

import (
	"context"
	"database/sql"
	"embed"

	"github.com/liustack/sqlite"
)

// DB is the database of the app. OnStart opens it and OnShutdown closes it.
var DB *sql.DB

//go:embed migrations/*.sql
var migrationFiles embed.FS

// OpenDB opens the database at path, after it runs the files of migrations/ that it has not run
// yet (see "Change the tables" below).
func OpenDB(path string) (*sql.DB, error) {
	if err := migrate(context.Background(), path, migrationFiles); err != nil {
		return nil, err
	}
	return open(path)
}

// open opens the database at path, with the pool of connections that sqlite.Open sets up. The
// driver puts the file in WAL mode, so reads go on during a write, and starts every transaction
// with BEGIN IMMEDIATE, so writers wait their turn instead of failing halfway. A write waits up to
// 5s for another one by default (change it with _pragma=busy_timeout(ms)). The pragmas in the name
// run on every connection: NORMAL syncs less than the driver's FULL, and SQLite checks foreign keys
// only when asked to.
func open(path string) (*sql.DB, error) {
	return sqlite.Open("file:" + path + "?_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
}
```

```go
// app/hooks.go
func OnStart(ctx context.Context) error {
	db, err := notes.OpenDB(notes.DBPath)
	if err != nil {
		return err
	}
	notes.DB = db
	return nil
}

func OnShutdown(ctx context.Context) error { return notes.DB.Close() }
```

The parameters after `?` are read by the driver ([its README](https://github.com/liustack/sqlite#readme)). `_pragma=name(value)` runs `PRAGMA name = value` on every new connection. `OnShutdown` runs after the requests in flight have finished, so nothing uses `DB` while it closes.

## Where the file lives

The path is an option of the app, in `options.go` ([Options of the app](../build-and-deploy/config.md#options-of-the-app)):

```go
// options.go
var DBPath = tifa.String("db.path", "app.db", "SQLite database file")
```

- A relative path is resolved against the folder the program runs in. That is the app root under `tifa dev`, and the folder you start the program from on a server.
- On a server, put the file in a folder meant for data and name it with the environment: `DB_PATH=/var/lib/notes/app.db`. [Deploying](../build-and-deploy/deploy-by-hand.md#run-it) says to back that folder up or mount it in a container.
- SQLite in WAL mode keeps two more files next to it, `app.db-wal` and `app.db-shm`. Do not copy the three by hand while the app runs, see the backup below. Keep all three out of git (the `.gitignore` of `tifa new` does).
- One program owns the file. Two copies of the app on the same file work for a short overlap during a deploy, but a second server needs [Postgres](#when-to-use-postgres).

## Change the tables

The tables of an app from `tifa new` are a list of numbered SQL files in `migrations/`, one per change. At every start, before the app listens, `OpenDB` runs the files the database has not run yet, in order, with [goose](https://github.com/pressly/goose), a Go library for migrations. goose records each file it ran in the table `goose_db_version`.

```text
migrations/
  001_init.sql                the tables tifa new made
  002_todo_created_at.sql
  003_jobs.sql
db.go                         OpenDB, which runs them
migrate_test.go               TestSchema, which writes schema.sql, and TestDropsSayWhy
schema.sql                    the tables as the files leave them, for reading
```

### Add a migration

Write the change as the next file. It starts with `-- +goose Up`:

```sql
-- migrations/002_todo_created_at.sql
-- +goose Up
ALTER TABLE todos ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
UPDATE todos SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now');
```

goose cuts a file into statements at each semicolon that ends a line, so a trigger, whose body holds semicolons, goes between `-- +goose StatementBegin` and `-- +goose StatementEnd` ([goose's annotations](https://pressly.github.io/goose/documentation/annotations/)). Leave out `-- +goose Down`: the database never goes back, see [Keep a rollback working](#keep-a-rollback-working).

Then write `schema.sql` again and commit both:

```sh
go test -run TestSchema -update
```

`schema.sql` is the one file that shows every table as it is now. Never edit it: `TestSchema` writes it from the migrations and fails, in `go test` and `go tool tifa check`, when it does not match them. A table changed in `schema.sql` by hand would never reach a database that exists.

A file is SQL only. Data work that needs Go, such as calling a service for every row, goes in the Go code of the app: a [command of the app](commands.md) that you run once, or a [background job](jobs.md).

### What happens at start

`db.go` holds the code. It is short, and yours to change:

```go
// migrate runs the files of the migrations/ folder of files that the database at path has not run
// yet, with goose, each in a transaction of its own. Without db.backup, it first copies the
// database to path.before-migrations.
func migrate(ctx context.Context, path string, files fs.FS) error {
	dir, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	// goose gets a pool of one connection, which Close drops: a file with
	// -- +goose NO TRANSACTION, such as a table rebuild, turns foreign keys off on it.
	db, err := open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	p, err := goose.NewProvider(goose.DialectSQLite3, db, dir)
	if err != nil {
		return err
	}
	current, newest, err := p.GetVersions(ctx)
	if err != nil {
		return err
	}
	if current > newest {
		// A newer release ran more files and was rolled back. goose skips them, and this release
		// runs on those tables.
		slog.Warn("migrations: the database ran files this release does not have", "database_version", current, "newest_file", newest)
	}
	if DBBackup == "" && current > 0 && current < newest {
		// VACUUM INTO writes a consistent copy, and fails when the file exists.
		if err := os.Remove(path + ".before-migrations"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if _, err := db.ExecContext(ctx, "VACUUM INTO ?", path+".before-migrations"); err != nil {
			return err
		}
	}
	ran, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	for _, r := range ran {
		slog.Info("migrations: ran", "file", r.Source.Path)
	}
	return nil
}
```

- **Each file in its own transaction.** goose runs a file and records it in one transaction. A file that fails, or a program stopped halfway through it, leaves nothing of that file, and `OnStart` returns the error, such as `migrations: partial migration error (type:sql,version:4): sqlite: no such table: nope`, so the app does not start. The files before it stay: of three new files where the third fails, the first two are in the database, and the next start goes on from the third. The release a failed deploy goes back to then runs on tables with those two files, which [Keep a rollback working](#keep-a-rollback-working) already asks of every release.
- **Before the first request.** `OnStart` finishes before the app listens, so no request sees a half-changed table.
- **It runs on newer tables.** When the database ran files the program does not have, because a newer release ran them and was rolled back, goose skips them without a word. `OpenDB` then logs one warning, `migrations: the database ran files this release does not have database_version=5 newest_file=4`, and starts.
- **goose has a connection of its own.** It runs on a pool of one connection, which `OpenDB` closes before it opens the pool of the app. goose runs every statement of a file on that connection, so a file that turns foreign keys off, as the [table rebuild](#change-a-column-type-or-a-constraint) does, never leaves them off for the app.
- **It copies the database first, without a backup.** When the option `db.backup` is empty and new files are about to run on a database that ran some before, it first writes a copy next to it, `app.db.before-migrations`, in place of the copy of the start before. With `db.backup` set, the backup already holds every earlier state, see [Undo a bad deploy](#undo-a-bad-deploy).
- **The build does not run migrations.** `tifa build` only reads your code ([Philosophy](../start/philosophy.md#do-things-the-go-way)), so it needs no database.

A file that ran only on your machine may still change, such as the newest one before you deploy it: move your local `app.db` aside, and the next start makes it again from all the files.

### Move over from schema.sql or an earlier runner

An app made before `tifa new` wrote `migrations/` runs `schema.sql` at every start. Put its statements into `migrations/001_init.sql` as they are, with `IF NOT EXISTS`, after a first line `-- +goose Up`. Take `migrate` and `open` of `db.go` and `migrate_test.go` from a new app, and run `go get github.com/pressly/goose/v3`. On a database that exists, `001_init.sql` then changes nothing, and goose records it as run.

An app that took the runner of an earlier version of this guide counts its files in `PRAGMA user_version`. Add `-- +goose Up` at the top of each file, and before its first start with goose, give the database goose's records of the files it ran. These statements do that, and change nothing on a database that has the records. Run them in `migrate`, before `goose.NewProvider`, for as long as a database may still need them:

```go
// The files the runner before goose ran, counted in PRAGMA user_version.
if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS goose_db_version (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  version_id INTEGER NOT NULL,
  is_applied INTEGER NOT NULL,
  tstamp     TIMESTAMP DEFAULT (datetime('now'))
);
INSERT INTO goose_db_version (version_id, is_applied)
  WITH RECURSIVE v(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM v WHERE n < (SELECT user_version FROM pragma_user_version))
  SELECT n, 1 FROM v WHERE NOT EXISTS (SELECT 1 FROM goose_db_version);`); err != nil {
	return err
}
```

### Keep a rollback working

[`tifa deploy rollback`](../build-and-deploy/deploy.md#roll-back), and a deploy that fails its check, start an older release on the same database. The database does not go back: it would lose what visitors wrote since. So an older release must work on the tables of every newer one:

- **Never edit a file that ran anywhere but on your machine.** Write the next file. goose does not look at a file again once it ran, so an edit never reaches the databases that ran it, while new databases get it, and the two drift apart.
- **Each release must run on the tables of the next.** These are safe: add a table, add a column that may be `NULL` or has a default, add an index. These add something and still break older code: a `UNIQUE` index or a `CHECK` that the writes of the older code fail, and an `UPDATE` that changes what values mean, such as `'done'` becoming `'completed'`.
- **Name the columns in every `SELECT` and `INSERT`.** With `SELECT *`, a column added later makes `Scan` fail with `sql: expected 4 destination arguments in Scan, not 3`. `INSERT INTO todos VALUES (...)` fails on the column count.
- **Rename or drop over three releases.** First add the new column and write to both. Then read the new one. Drop the old one in a later release, once no release you could roll back to uses it: rollback reaches the last 5 releases that passed their check, which `go tool tifa deploy status` lists. A file that drops or renames a table or a column has a comment that says why it is safe as its first line after the `-- +goose` lines, and `TestDropsSayWhy` in `migrate_test.go` fails without one.

### Change a column type or a constraint

SQLite's `ALTER TABLE` adds, renames and drops a column, and renames a table. Anything else, such as a column type, `NOT NULL`, a default, a `CHECK` or a foreign key, means building the table again ([SQLite's steps](https://www.sqlite.org/lang_altertable.html#otheralter)). Its `DROP TABLE` deletes the rows of other tables that point at the table with `ON DELETE CASCADE`, unless foreign keys are off. `PRAGMA foreign_keys` does nothing inside a transaction, and goose runs a file in one, so the file turns that off with `-- +goose NO TRANSACTION` and holds its own transaction ([the driver explains it](https://pkg.go.dev/github.com/liustack/sqlite#hdr-Foreign_keys_in_a_migration)). `migrations/004_todo_done_check.sql`:

```sql
-- Builds todos again to add CHECK (done IN (0, 1)), with every column it had.
-- +goose Up
-- +goose NO TRANSACTION
PRAGMA foreign_keys = OFF;
BEGIN IMMEDIATE;
CREATE TABLE new_todos (
  id    INTEGER PRIMARY KEY,
  title TEXT    NOT NULL,
  done  INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1))
);
INSERT INTO new_todos (id, title, done) SELECT id, title, done FROM todos;
DROP TABLE todos;
ALTER TABLE new_todos RENAME TO todos;
-- DROP TABLE removed the indexes and triggers of todos: make them again here.
-- Fails when a row points at a row that is not there, so COMMIT does not run.
CREATE TEMP TABLE foreign_keys_ok (rows_pointing_nowhere INTEGER CHECK (rows_pointing_nowhere = 0));
INSERT INTO foreign_keys_ok SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE foreign_keys_ok;
COMMIT;
PRAGMA foreign_keys = ON;
```

- Keep the order: foreign keys off before `BEGIN`, the check before `COMMIT`. `PRAGMA foreign_key_check` only lists the rows that point nowhere, and the `CHECK` of the temporary table turns any such row into an error. When a statement fails, goose stops there, and `OpenDB` closes goose's connection, which undoes the open transaction: the table is as it was, and the file counts as not run.
- Name the columns in the `INSERT ... SELECT`, so a column cannot land in another one.
- The new table keeps every column, so older releases still work on it, unless the new constraint fails their writes.
- The first line says what the rebuild keeps. `TestDropsSayWhy` asks for it, since the file holds a `DROP TABLE`.

### At start or before the switch

A deploy can run the migrations at one of two moments. Both run the same `migrate` of `db.go`.

- **At start, the default.** `OnStart` of the new release runs them through `OpenDB`. `tifa deploy` has stopped the old program by then, so the site pauses while they run: requests wait on the socket and get their answer once the new release listens, none is lost. A short migration adds little to the pause of the restart itself.
- **Before the switch, with `deploy.release_command: migrate` in `tifa.yaml`.** The deploy runs the command `migrate`, which `tifa new` writes into `db.go` and adds in `OnCommand` of `app/hooks.go`, with the new release once, before it starts it, while the old release keeps serving (see [The release command](../build-and-deploy/deploy.md#the-release-command)). When it fails, nothing is switched. `OnStart` of the new release then finds nothing to run, so the pause is only the restart. On SQLite this keeps reads going during a long migration, but not writes: a migration holds the write lock until its file commits, so the writes of the old release wait `busy_timeout` (5 seconds) and then fail with `database is locked`. Split a long migration into short files, or run it at a quiet time. To change a large table, copy or update its rows a few thousand at a time, each batch in its own transaction, as the driver's [Migrations](https://github.com/liustack/sqlite/blob/main/docs/migrations.md) shows.

The rules are the same for both:

- **Each release runs on the tables of the next.** Before the switch, the old release serves on the new tables while the command runs. At start, a rollback starts an older release on them. Either way, follow [Keep a rollback working](#keep-a-rollback-working).
- **Neither rolls the database back.** A failed deploy or a rollback leaves the files that ran.

Tifa promises a short pause per deploy and no lost request. No pause at all would need the old and the new program to serve at the same time, which `tifa deploy` does not do.

### How long a migration may take

When the migrations run at start, `tifa deploy` waits for a new release to answer its health check for `deploy.start_timeout`, 30 seconds unless you set it, and visitors wait while it starts (see [A slow start](../build-and-deploy/deploy.md#a-slow-start)). The migrations, the copy of the database when `db.backup` is empty, and the rest of `OnStart` must fit in that time. When they do not, the deploy counts the release as failed and starts the one before: the file that was running is undone, the files before it stay, and the next deploy of the same release goes on from there.

Adding a column takes no time, whatever the size of the table. Building an index on a large table, or rebuilding one, can take longer. Raise `deploy.start_timeout` for it, run it before the switch as above, or make it smaller: write such a file so that it can run twice, such as `CREATE INDEX IF NOT EXISTS todos_by_done ON todos (done);`, run that statement by hand on the server at a quiet time, then deploy, and the file finds the index and is done at once. Keep `db.backup` on for a large database, since the copy writes the whole file.

### Postgres

The same `migrate` runs a Postgres app: open the database with pgx (see [When to use Postgres](#when-to-use-postgres)) and pass `goose.DialectPostgres` to `goose.NewProvider`. Leave out the `VACUUM INTO` copy, which is SQLite's, and delete `TestSchema` and `schema.sql`, which read SQLite's tables. The files hold Postgres SQL and follow the same rules. Postgres changes a column type or a constraint with `ALTER TABLE`, in goose's transaction, so it needs no rebuild.

With several copies of the app on one database, such as behind a load balancer, in containers or on Kubernetes, each copy runs `OnStart`. Give goose Postgres's lock, so one copy migrates and the others wait for it ([goose's locking](https://pkg.go.dev/github.com/pressly/goose/v3/lock)):

```go
// import "github.com/pressly/goose/v3/lock"
// A copy waits up to 5 minutes for the lock by default. Here it waits up to 30 (every 5 seconds,
// 360 times), for migrations that may take that long.
locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(5, 360))
if err != nil {
	return err
}
p, err := goose.NewProvider(goose.DialectPostgres, db, dir, goose.WithSessionLocker(locker))
```

Before the switch fits several copies better: run `migrate` once, before the copies roll out, as a Kubernetes Job, a Helm `pre-upgrade` hook, the `release_command` of Fly or the release phase of Heroku. A rolling deploy runs old and new copies at the same time, so the rule that each release runs on the tables of the next holds on every deploy, not only after a rollback.

### Another migration library

Any library works if it does three things `tifa deploy` counts on:

- **It runs in `OnStart`**, before the app listens, and finishes within the start wait above, or in a command that `deploy.release_command` runs.
- **It starts on a database that ran files it does not have.** After a rollback, the older release finds the versions of the newer one. goose skips them. golang-migrate does not: its `Up` stops with `no migration found for version 5` when the database is at a version it has no file for, and with `Dirty database version 5. Fix and force version.` after a file failed halfway. The release a rollback goes back to then does not start, and the site stays down until someone fixes the database by hand.
- **A failed run leaves tables the running release can use**: each file in a transaction, or all of them in one, as on SQLite and Postgres.

## Use it in Load and handlers

A domain imports the root package and uses `DB` directly. Pass the request context so a query stops when the visitor leaves:

```go
// app/todos/todo.go
func GetTodo(ctx context.Context, id int64) (Todo, error) {
	t := Todo{ID: id}
	err := notes.DB.QueryRowContext(ctx, `SELECT title, done FROM todos WHERE id = ?`, id).Scan(&t.Title, &t.Done)
	if errors.Is(err, sql.ErrNoRows) {
		return Todo{}, tifa.ErrNotFound
	}
	return t, err
}
```

```go
// app/todos/todo+/route.go
func Load(c *tifa.Ctx) (todos.Todo, error) {
	id, err := strconv.ParseInt(c.Param("todo"), 10, 64)
	if err != nil {
		return todos.Todo{}, tifa.ErrNotFound
	}
	return todos.GetTodo(c.Context(), id)
}
```

- A missing row becomes `tifa.ErrNotFound`, which answers 404 ([route.go](../pages-and-data/loading-data.md#routego)).
- `Load` only reads. A `Load` can run more than once for one visit (navigation, the page cache), so writes belong in `POST`, `PUT`, `PATCH` and `DELETE` handlers.
- Use `?` placeholders for every value that comes from a request. Never build SQL with string concatenation.
- `QueryRowContext` with `RETURNING` does an insert and reads the new row in one call, as `AddTodo` in the `tifa new` app does.

### Several statements at once

Changes that must stand or fall together go in a transaction. The driver starts a transaction with `BEGIN IMMEDIATE`, so it holds the write lock from its first line and cannot fail halfway with `SQLITE_BUSY`:

```go
tx, err := notes.DB.BeginTx(ctx, nil)
if err != nil {
	return Todo{}, err
}
defer tx.Rollback() // does nothing after Commit
err = tx.QueryRowContext(ctx, `INSERT INTO todos (title, created_at) VALUES (?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now')) RETURNING id`, t.Title).Scan(&t.ID)
if err != nil {
	return Todo{}, err
}
// more statements on tx, such as queuing a job: see the guide on background work
return t, tx.Commit()
```

Keep a transaction short. SQLite lets one writer in at a time, and the others wait up to `busy_timeout`. Do not call another service, or wait on a visitor, while one is open.

### When a write gets `database is locked`

SQLite lets one write in at a time. The driver queues the writes of the app in the order they came, so a write waits for the ones ahead of it instead of failing. What your code does:

- **A write on its own**, a plain `db.ExecContext`, needs nothing more: the driver queues it with the others and may commit several in one go, each with its own result.
- **A transaction that reads and then writes**, such as reading a stock and then taking from it, needs nothing more: the driver starts every transaction with `BEGIN IMMEDIATE`, so it takes the write lock at `BEGIN` and waits its turn there. With SQLite's own `BEGIN`, no lock is taken: the transaction reads, another request writes and commits, and the first write of the transaction fails however long `busy_timeout` is.
- **A transaction that only reads** starts with `db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})`. It takes no write lock and does not wait behind the writes. A plain `db.Begin()` holds the write lock from `BEGIN` even when it only reads, and one that runs longer than `busy_timeout` makes the writers behind it fail with `database is locked`. A query outside a transaction needs neither.

With that, `database is locked` (`SQLITE_BUSY`) means one of these:

- **Writes came faster than the disk can commit them**, for longer than `busy_timeout` (5 seconds by default). That is real overload: answer with an error that says to try again later, or let fewer writes in. A longer timeout only waits longer for the same disk.
- **Another process writes the same file**, such as a script or the `sqlite3` shell. The queue is inside one process, and between processes SQLite's own lock applies. Give the other process a `busy_timeout` too (`.timeout 5000` in the shell).
- **A transaction that only reads was started with a plain `db.Begin()`.** It holds the write lock for as long as it runs. Start it with `sql.TxOptions{ReadOnly: true}`.
- **The database was opened with `_txlock=deferred`.** A transaction that reads before it writes then fails when another request wrote in between. Run the whole transaction again from `BEGIN`, not only the statement that failed, or better, leave `_txlock` out.
- **`busy_timeout` is 0.** A write then fails at once whenever another holds the lock.

Check for it:

```go
var e *sqlite.Error
if errors.As(err, &e) && e.Code() == sqlite.BUSY {
	// overload, or another process
}
```

The driver puts the file in WAL mode: with `_pragma=journal_mode(delete)`, a write cannot commit while another connection reads, so reads can get `database is locked` as well. The driver's [database is locked](https://github.com/liustack/sqlite/blob/main/docs/database-is-locked.md) explains each case in more detail.

### Reject a duplicate

Say two visitors must not book the same slot, and the table has `UNIQUE (doctor_slug, slot)`. Let the database decide in one statement. `ON CONFLICT ... DO NOTHING` inserts no row when the slot is taken, so `RETURNING` returns no row, and `Scan` returns `sql.ErrNoRows`. Read that as "taken". It is atomic, so two requests at once cannot both win:

```go
var id int64
err := notes.DB.QueryRowContext(ctx,
	`INSERT INTO bookings (doctor_slug, slot, name) VALUES (?, ?, ?)
	 ON CONFLICT (doctor_slug, slot) DO NOTHING RETURNING id`, doctor, slot, name).Scan(&id)
if errors.Is(err, sql.ErrNoRows) {
	return tifa.Fields{"slot": "That slot is taken."} // a 422 with a message for the form
}
if err != nil {
	return err
}
```

A failed constraint comes back as a `*sqlite.Error` with the extended code `sqlite.CONSTRAINT_UNIQUE`. Where `ON CONFLICT` does not fit, for example an `UPDATE`, check for it:

```go
var e *sqlite.Error
if errors.As(err, &e) && e.ExtendedCode() == sqlite.CONSTRAINT_UNIQUE {
	return tifa.Fields{"slot": "That slot is taken."}
}
```

Import the driver by name for this, `"github.com/liustack/sqlite"`, instead of with `_`.

## Back it up

An app from `tifa new` copies every commit of its database to Cloudflare R2, AWS S3 or another S3 store about a second later, once you set the option `db.backup`. The copy runs inside the app, with the driver's [`replica`](https://github.com/liustack/sqlite/blob/main/docs/replication.md) package: there is nothing else to install or run. A write never waits for the upload, and a store that is down never makes a write fail.

### Turn it on with Cloudflare R2

1. In the Cloudflare dashboard, open **R2 object storage** and select **Create bucket**. Name it, such as `notes-backup`.
2. On the **Overview** page of R2, select **Manage** next to **API Tokens**, then **Create Account API token**. Give it **Object Read & Write**, limited to that bucket. Copy the **Access Key ID** and the **Secret Access Key**: the secret is shown once. The page also shows the S3 endpoint of your account, `https://<account>.r2.cloudflarestorage.com` ([R2 API tokens](https://developers.cloudflare.com/r2/api/tokens/)).
3. On the server, set the two keys first, then the URL of the bucket. Each command asks for the value and restarts the app (see [Settings and secrets on the server](../build-and-deploy/deploy-operate.md#settings-and-secrets-on-the-server)). The app refuses to start with `DB_BACKUP` and no keys, so the order matters:

   ```sh
   go tool tifa deploy env set AWS_ACCESS_KEY_ID
   go tool tifa deploy env set AWS_SECRET_ACCESS_KEY
   go tool tifa deploy env set DB_BACKUP   # s3://notes-backup/app.db?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto
   ```

   `env set` reads a value from a hidden prompt, a pipe or a page in your browser, never from an argument, so a coding agent can run these commands without seeing the keys.

The path after the bucket, `app.db` above, names the copy in the bucket. One app writes to one path: to try it on your machine, put the three lines in the `.env` of the app with another path, such as `s3://notes-backup/dev.db?...`, and never the path the server uses.

The first start with `DB_BACKUP` uploads the whole database, and from then on only the changes. `go tool tifa deploy logs` shows what goes wrong in the background, as lines `database backup` with the error.

### What the app does with it

`OpenDB` in `db.go` from `tifa new` holds all of it:

- **At start**, `OpenDB` opens the database, starts the copy right away, before anything writes, and only then runs the migrations. On a new machine the file at `db.path` does not exist, so the database is new and empty, and the copy restores the newest state from the bucket into it before `OpenDB` returns. An empty bucket means a first start, and the app goes on with an empty database.
- **While it runs**, each commit is in the bucket about a second later. `replica.Sync(ctx, notes.DB)` waits until everything committed so far is there, for a write that must be safe before you answer.
- **At stop**, `OnShutdown` closes the database, which ends the copy: it tries for up to 10 seconds to upload what is left. What it could not upload stays in the folder `app.db-replica` next to the database and goes up at the next start.
- **Problems in the background**, such as a store that does not answer, go to the log as lines `database backup` with an `event`, such as `upload-failed` with the error, at level ERROR. The copy tries again by itself.
- **Commands and `migrate`** call `OpenDB` too, so they start the copy as well. While the service runs, a command only adds its writes to the file, and the service uploads them with its own. A command run while the service is stopped uploads its writes when it closes the database.

An app made before `tifa new` had this needs three pieces. In `options.go`:

```go
DBBackup           = tifa.String("db.backup", "", "S3 URL to copy the database to, empty for none")
AWSAccessKeyID     = tifa.Secret("aws.access_key_id", "Access key ID of the S3 store of db.backup")
AWSSecretAccessKey = tifa.Secret("aws.secret_access_key", "Secret access key of the S3 store of db.backup")
```

The keys are options of the app, not only environment variables, because Tifa reads `.env` as settings and does not put it into the environment of the process. In `db.go`:

```go
import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/liustack/sqlite/replica"
)

// StartBackup starts copying every commit of db to the S3 URL url. Call it right after the
// open, before anything writes to db: it fails when something did. On a new machine, where db is
// empty, it first restores the newest state from url. db.Close ends the copy.
func StartBackup(ctx context.Context, db *sql.DB, url string) error {
	if AWSAccessKeyID == "" || AWSSecretAccessKey == "" {
		return errors.New("db.backup is set: set AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY too")
	}
	store := replica.Store{
		URL:         url,
		Credentials: replica.StaticCredentials(replica.Credentials{AccessKeyID: AWSAccessKeyID, SecretAccessKey: AWSSecretAccessKey}),
	}
	return replica.Start(ctx, db, store, replica.OnEvent(logBackupEvent))
}

// logBackupEvent logs what the backup does, and as an error what means the copy stopped or falls behind.
func logBackupEvent(e replica.Event) {
	level := slog.LevelInfo
	switch e.Kind {
	case replica.EventUploadFailed, replica.EventStagingFull, replica.EventConflict, replica.EventTakeoverFailed:
		level = slog.LevelError
	}
	slog.Log(context.Background(), level, "database backup", "event", e)
}
```

In `OpenDB`, call it between the open and the migrations. A migration that runs first writes to the database, and the copy can no longer restore into it:

```go
func OpenDB(path string) (*sql.DB, error) {
	db, err := open(path)
	if err != nil {
		return nil, err
	}
	if DBBackup != "" {
		if err := StartBackup(context.Background(), db, DBBackup); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := migrate(context.Background(), path, migrationFiles); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
```

`OnShutdown` needs nothing more than `notes.DB.Close()`. Add `*.db-replica/` to `.gitignore`. Start the copy in every program that opens the database, as `OpenDB` does: a program that writes the file without it, such as the `sqlite3` shell, makes the copy upload the whole database again.

If the app stops with `replica: ... was written before replica.Start`, something wrote to the database before the copy started, a migration or a test that ran first. If it stops with `replica: the replica and the database went apart` (`replica.ErrDiverged`), see [The local database and the bucket went apart](#the-local-database-and-the-bucket-went-apart).

### Move to a new machine

Set up the new server, set the same three values there with `tifa deploy env set`, and deploy as usual (see [Deploying](../build-and-deploy/deploy.md)). The new server has no database file, so the app restores the newest copy at its first start, before it answers a request. You lose at most the last second or so of writes before the old machine went away.

Stop the app on the old machine first if it still runs: it uploads what is left when it closes the database. Two apps that write to the same path in the bucket break the copy: the second one is refused when it notices, but not in every case.

### Undo a bad deploy

Say a deploy at 10:42 UTC deleted the wrong rows. The database only goes forward: no earlier state ever becomes the newest state of the backup again. So you copy the state from a second before the deploy into a file of its own, look at it, and write the rows you want back into the live database as new writes.

You need a small program for the copy. Keep it in the app as `restore/main.go`:

```go
// restore copies the database of db.backup as it was before a time into a new file.
//
//	go run ./restore 2026-11-24T10:41:59Z before.db
package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/liustack/sqlite/replica"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: go run ./restore <time, such as 2026-11-24T10:41:59Z> <new file>")
	}
	t, err := time.Parse(time.RFC3339, os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	// The keys come from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY in the environment.
	store := replica.Store{URL: os.Getenv("DB_BACKUP")}
	if _, err := replica.RestoreFile(context.Background(), os.Args[2], store, replica.At(t)); err != nil {
		log.Fatal(err)
	}
}
```

Then:

1. **Find the time.** `go tool tifa deploy status` names each release by the UTC time of its deploy, such as `20261124T104200Z`. Pick the second before it.
2. **Copy that state into a new file**, on your machine, with the values the server uses. The app keeps running meanwhile:

   ```sh
   export DB_BACKUP='s3://notes-backup/app.db?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto'
   export AWS_ACCESS_KEY_ID=<access key id>
   read -rs AWS_SECRET_ACCESS_KEY && export AWS_SECRET_ACCESS_KEY
   go run ./restore 2026-11-24T10:41:59Z before.db
   ```

   It checks every file it downloads and runs `PRAGMA integrity_check` before it writes `before.db`, and it never writes over a file that exists. Within the last 30 minutes it goes back to about the second. Further back, it usually lands up to a minute before the time you gave, because older changes are kept merged a minute at a time. It goes back a day at least.
3. **Look at it**, without changing it: `sqlite3 -readonly before.db 'SELECT count(*) FROM todos'`. The copy is a plain database file: query it with any SQLite tool.
4. **Put the rows back as new writes**, through the app, so that they reach the backup like any other write. Copy the file to the server, `scp before.db tifa@<server>:/srv/tifa/notes/shared/`, and run a command of the app that reads it with `ATTACH`, here one that puts back the todos the database lacks:

   ```go
   func restoreTodosCmd() *cobra.Command {
   	return &cobra.Command{
   		Use:   "restore-todos <file>",
   		Short: "Put back the todos that a copy of the database has and this one lacks",
   		Args:  cobra.ExactArgs(1),
   		RunE: func(cmd *cobra.Command, args []string) error {
   			ctx := cmd.Context()
   			db, err := notes.OpenDB(notes.DBPath)
   			if err != nil {
   				return err
   			}
   			defer db.Close()
   			// ATTACH holds for one connection, so run every statement on this one.
   			conn, err := db.Conn(ctx)
   			if err != nil {
   				return err
   			}
   			defer conn.Close()
   			if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS before`, args[0]); err != nil {
   				return err
   			}
   			if _, err := conn.ExecContext(ctx, `INSERT INTO todos SELECT * FROM before.todos WHERE id NOT IN (SELECT id FROM todos)`); err != nil {
   				return err
   			}
   			_, err = conn.ExecContext(ctx, `DETACH DATABASE before`)
   			return err
   		},
   	}
   }
   ```

   ```sh
   go tool tifa deploy run restore-todos before.db
   ```

   It runs next to the service, which uploads its writes ([Commands](commands.md)). Write the statements for your own tables: put back deleted rows as above, or `UPDATE` the rows that a bad write changed, from `before.todos`.

The app keeps running all the time, and every write you made since the time you picked stays, the good ones too.

### The local database and the bucket went apart

The app refuses to start with `replica.ErrDiverged` when the database file and the bucket no longer tell the same story. It happens on a new machine where something wrote to the database before the app did, such as a migration run by another program, after a database file was copied in by hand, and when another machine wrote to the same path in the bucket. The bucket holds the data that counts, so the way out is to remove the local database and let the app restore it. Add a command to the app that does it, with `replica.RemoveLocal`:

```go
func removeLocalCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove-local",
		Short: "Remove the local database, so that the next start restores the backup",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store := replica.Store{
				URL:         notes.DBBackup,
				Credentials: replica.StaticCredentials(replica.Credentials{AccessKeyID: notes.AWSAccessKeyID, SecretAccessKey: notes.AWSSecretAccessKey}),
			}
			movedTo, err := replica.RemoveLocal(cmd.Context(), notes.DBPath, store)
			if err != nil {
				return err
			}
			if movedTo != "" {
				fmt.Fprintln(cmd.OutOrStdout(), "the database held more than the backup, moved to", movedTo)
			}
			return nil
		},
	}
}
```

Then:

1. **Stop the app**, so that no program has the database open:

   ```sh
   ssh tifa@<server> systemctl --user stop tifa-notes.socket tifa-notes.service
   ```

2. **Remove the local database**: `go tool tifa deploy run remove-local`. It checks that the backup restores and holds all of the database, and only then removes the database, its `-wal` and its `-shm`. When it does not, it moves them into a folder beside the database, `app.db.removed-<time>`, and prints it: nothing is lost.
3. **Start the app.** It finds no database and restores the newest state of the backup:

   ```sh
   ssh tifa@<server> systemctl --user start tifa-notes.socket tifa-notes.service
   ```

### What it costs on R2

While the app writes, the copy uploads about one file a second, plus a merge each minute and each hour. An idle database uploads nothing. R2 counts each upload as a Class A operation: 1 million a month are free, then $4.50 a million. Storage is free up to 10 GB a month, and downloads are free ([R2 pricing](https://developers.cloudflare.com/r2/pricing/)). A database written to in every second of a 30-day month makes about 2.6 million uploads, about $7 a month. One written to in fewer than about 11 days' worth of seconds a month stays in the free tier. To stay there whatever the load, add `replica.SyncInterval(3 * time.Second)` to the options of `replica.Start` in `StartBackup`: you then lose up to about 3 seconds of writes with the machine instead of 1. The numbers are the driver's ([Replication](https://github.com/liustack/sqlite/blob/main/docs/replication.md#what-it-costs-on-r2)).

### A one-off copy

For a single copy of the database, such as before a risky migration, ask SQLite to write one. Copying `app.db` while the app runs can give a broken copy:

```go
_, err := notes.DB.ExecContext(ctx, `VACUUM INTO ?`, "/var/backups/notes/2026-11-04.db")
```

The file is a complete database, safe to move off the machine. `VACUUM INTO` fails if the target file exists.

## Test on a temporary database

Tests replace the variable ([Project structure](../start/structure.md#2-shared-resources-and-other-dependencies)). Settings keep their defaults in `go test`, so a test opens its own database in a temporary folder. Put the helper in a small package so every domain can use it, and import it from test files only:

```go
// testdb/testdb.go
package testdb

import (
	"path/filepath"
	"testing"

	"example.com/notes"
)

// Use puts a fresh database in a temporary folder into notes.DB for the length of the test. The
// tests that use it must not run in parallel, since notes.DB is shared.
func Use(t *testing.T) {
	t.Helper()
	db, err := notes.OpenDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	old := notes.DB
	notes.DB = db
	t.Cleanup(func() {
		notes.DB = old
		db.Close()
	})
}
```

```go
// app/todos/todo_test.go
func TestGetAndSetDone(t *testing.T) {
	testdb.Use(t)
	added, err := AddTodo(context.Background(), "Water the plants")
	// ...
}
```

The test database runs the real migrations, so a broken migration fails the whole suite. `migrate_test.go` from `tifa new` has two more tests: `TestSchema` checks `schema.sql`, and `TestDropsSayWhy` checks the first line of the files that drop or rename.

The root package cannot import `testdb` in its own tests (the import would loop back), so its tests keep a three-line helper of their own. Route code is tested with `tifatest.NewCtx`, see [Testing Go handlers](../pages-and-data/testing-apps.md#testing-go-handlers).

## When to use Postgres

Stay on SQLite while the app runs as one program on one machine. Move to Postgres when you need a second server, or when your host offers managed backups and you want them. The pure Go driver is [pgx](https://github.com/jackc/pgx) with its `database/sql` adapter:

```go
import _ "github.com/jackc/pgx/v5/stdlib"

func OpenDB(url string) (*sql.DB, error) {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
```

Everything else in this guide keeps its shape: a `DB` variable opened in `OnStart`, an option for the address (`db.url`, now a `tifa.Secret` since it holds the password, see [Sending email](email.md#settings)), queries through `database/sql`. What changes: placeholders are `$1`, `$2`, the pragmas go away, and `migrate` passes goose the Postgres dialect ([Postgres](#postgres)). Tests then need a real Postgres, so give them one through a setting and skip when it is not set.

Sessions can live in the same database: [Sessions](../pages-and-data/sessions.md#where-to-store-sessions).
