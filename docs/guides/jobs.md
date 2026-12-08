---
summary: 'Background jobs and cron in a Tifa app: the SQLite queue, publish, retries, dead messages, scheduled work'
description: 'Run background jobs and scheduled tasks in Go with no Redis: retries, jobs that survive restarts and stop cleanly on deploy, queued in your SQLite database.'
audience: app
order: 6
read_when:
  - Sending mail, calling a slow service or doing any work that should not make a visitor wait
  - Work must not be lost on a restart, a failure must be tried again, or a message must exist only if a write is saved
  - Running something every minute, hour or day in a Tifa app
  - Starting a goroutine in a Tifa app and wanting it to stop cleanly on deploy
  - A queue handler needs code of a domain under app/
---

# Background jobs and cron

For background jobs and scheduled tasks (the job of cron) in Go, a Tifa app needs no queue service and no Redis. Slow work leaves the request, survives a restart, is retried when it fails, and runs on a schedule, with the queue kept in the SQLite database of the app.

A Tifa app is one program, so background work is a goroutine of that program, and there is no queue service to run. For work that must survive a restart and be tried again, use the queue of [liustack/sqlite](https://github.com/liustack/sqlite), the database driver `tifa new` already pins. Its messages live in the same database file as the app's data. A request publishes a message, a handler does the work in the background, a failed handler is run again later, and a message that was published before a stop is handled after the next start, unless no worker takes it for 7 days.

The app starts its goroutines in `OnStart` and stops them in `OnShutdown`, like any other shared resource ([Project structure](../start/structure.md#2-shared-resources-and-other-dependencies)). This guide has what is special to a Tifa app. [The queue reference](https://github.com/liustack/sqlite/blob/main/docs/queue.md) has the exact rules. Work that may be lost needs no queue: a goroutine with a ticker is enough (`every` below). The code is from a scratch app made with `tifa new` (module `example.com/notes`) with the database of [SQLite in production](database.md).

## What Tifa does when it stops

On SIGINT or SIGTERM (a deploy, Ctrl-C), in this order ([`server.shutdown_timeout`](../reference/settings.md#settings) is 10 seconds by default):

1. It closes the channel of `tifa.ShuttingDown`, which streams watch to end at once ([Streaming and server-sent events](streaming.md#when-the-program-stops)), stops accepting connections and waits up to `shutdown_timeout` for the requests in flight.
2. If some are still running, it cancels their contexts and waits up to `shutdown_timeout` again.
3. It calls `OnShutdown`, which gets a context with its own `shutdown_timeout`. If a request never returned, `OnShutdown` is skipped. If some were still running after the first wait, the program exits with an error.

Tifa knows nothing of the goroutines you start. Two things follow:

- **Stop them yourself.** Start them with a context of their own and cancel it in `OnShutdown`. The context `OnStart` receives is done as soon as the stop signal comes, while the last requests are still running (see [hooks.go](../pages-and-data/hooks.md#hooksgo)), and one of them may still publish a message.
- **Catch the panics of your own loops.** A panic in your own goroutine ends the whole program, where one in a request becomes a 500. The queue catches a panic in a message handler and counts it as a failure, so only loops you write yourself need `recover`.

## Start the queue in OnStart

A queue is a package-level variable of the root package, like `DB`. `New` creates its tables in the app's database on first use, so no migration is needed:

```go
// queues.go
package notes

import (
	"context"
	"database/sql"

	"github.com/liustack/sqlite/queue"
)

// Mails and Digests are the queues of the app. OnStart opens them, and tests replace them.
var (
	Mails   *queue.Queue
	Digests *queue.Queue
)

// OpenQueues opens the queues on db.
func OpenQueues(ctx context.Context, db *sql.DB) (err error) {
	if Mails, err = queue.New(ctx, db, "mail"); err != nil {
		return err
	}
	Digests, err = queue.New(ctx, db, "digest")
	return err
}
```

One queue for each kind of work keeps each handler small. `app/worker.go` is in `package app` with the hooks, so it may import every domain. `Consume` blocks until its context ends, so each one runs in a goroutine:

```go
// app/worker.go
package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/liustack/sqlite/queue"

	"example.com/notes"
	"example.com/notes/app/todos"
)

var (
	background       sync.WaitGroup     // the goroutines OnStart starts, which OnShutdown waits for
	cancelBackground context.CancelFunc // tells them to stop
)

// startBackground starts the workers and the timer on a context of its own, which
// stopBackground ends.
func startBackground() {
	var ctx context.Context
	ctx, cancelBackground = context.WithCancel(context.Background())
	background.Go(func() { consume(ctx, notes.Mails, notes.MailJob) }) // see the guide on email
	background.Go(func() { consume(ctx, notes.Digests, todos.Digest) })
	background.Go(func() { every(ctx, time.Minute, queueDigest) })
}

// stopBackground tells the goroutines to stop and waits until they have returned.
func stopBackground() {
	cancelBackground()
	background.Wait()
}

// consume handles the messages of q with h until ctx ends. OnError logs each failed run, each
// message that dies and each failure of the database, which Consume tries again by itself.
func consume(ctx context.Context, q *queue.Queue, h func(context.Context, *queue.Message) error) {
	err := q.Consume(ctx, h, queue.OnError(func(err error) { slog.Error("queue", "err", err) }))
	if err != nil && ctx.Err() == nil {
		// the database was closed, or the subscription removed
		slog.Error("queue stopped", "err", err)
	}
}

// every calls fn now and each time d has passed, until ctx ends. A panic is logged, and the next
// round still runs.
func every(ctx context.Context, d time.Duration, fn func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("timer panicked", "panic", r)
				}
			}()
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				slog.Error("timer failed", "err", err)
			}
		}()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
```

In `app/hooks.go`, `OnStart` opens the queues after the database, and `OnShutdown` stops the workers before the database closes:

```go
// OnStart, after notes.DB = db
if err := notes.OpenQueues(ctx, db); err != nil {
	return err
}
startBackground() // last, so an error above leaves nothing running

// OnShutdown, first, so no worker meets a closed database
stopBackground()
```

When the context ends, `Consume` stops taking messages and waits up to 8 seconds for running handlers to return. Then it cancels their contexts, waits one second more, waits for its own writes to the database and returns. That wait comes after the wait for requests, so a platform that kills the program after 10 seconds, as Docker does by default, may cut it short. A message cut off that way comes again once its hold ends, 30 seconds at most.

A handler that ignores its context can outlive `Consume`, and may then reach a database that `OnShutdown` has closed. So every handler passes its context to every call it makes and returns when it ends, and `stopBackground` runs before `DB.Close`.

`Consume` does not give up while the program runs. When the database fails, it tries again by itself, up to 5 seconds apart, and goes on once the database works, and `OnError` gets at most one error of each kind of statement every 5 seconds. It returns `ctx.Err()` when its context ends, which `consume` does not log. Before that, it returns only when the database was closed or its subscription removed, or at once when its options are wrong or its subscription does not exist.

## Publish from a request

`Publish` returns when the message is committed, so the route can answer at once:

```go
// app/digest/route.go
func POST(c *tifa.Ctx) error {
	return notes.Digests.Publish(c.Context(), []byte("requested by a visitor"))
}
```

A message is bytes, at most 1 MiB: JSON for a few fields, a row id for anything large.

### In the same transaction as a write

`PublishTx` publishes inside your transaction. The message exists only if the transaction commits ([a transaction](database.md#several-statements-at-once)):

```go
// from a function of a domain: the todo and its mail, both or neither
tx, err := notes.DB.BeginTx(ctx, nil)
if err != nil {
	return err
}
defer tx.Rollback() // does nothing after Commit
if _, err := tx.ExecContext(ctx, `INSERT INTO todos (title) VALUES (?)`, title); err != nil {
	return err
}
if err := notes.Mails.PublishTx(ctx, tx, body); err != nil {
	return err
}
return tx.Commit()
```

**Inside a transaction use `PublishTx`, never `Publish`.** `Publish` writes on another connection and waits for the transaction to end, while the transaction waits for it, until the busy timeout (5 seconds) fails it. [Sending email](email.md#queue-a-mail-from-a-handler) has this in a full handler.

Publish from `POST`, `PUT`, `PATCH` and `DELETE` handlers, not from `Load`, which may run more than once for a visit.

## Handle a message

A handler is a function of the app. `nil` means it is done and the message is deleted. An error or a panic means try again later:

```go
// app/todos/digest.go
package todos

import (
	"context"
	"log/slog"

	"github.com/liustack/sqlite/queue"

	"example.com/notes"
)

// Digest is the handler of the queue notes.Digests. It runs after OnStart, so it may use notes.DB.
func Digest(ctx context.Context, m *queue.Message) error {
	var open int
	if err := notes.DB.QueryRowContext(ctx, `SELECT count(*) FROM todos WHERE NOT done`).Scan(&open); err != nil {
		return err // again later
	}
	slog.InfoContext(ctx, "open todos", "count", open, "day", string(m.Body))
	return nil
}
```

### A job that needs code of a domain

A domain offers its handler as a plain exported function, and `startBackground` starts a `consume` for it: `app/worker.go` sits above the domains, so it may import them ([Project structure](../start/structure.md#3-apphooksgo-wires-the-app)). Do not start a worker in an `init` of the domain: the program links a package only when something imports it, so a domain that no page imports would have no handler.

## Retries and dead messages

What the handler returns decides what happens to the message:

| The handler | The message |
| --- | --- |
| returns `nil` | is done and deleted |
| returns an error, or panics | comes again after a wait of about n⁴ seconds (plus or minus 10%) after take n: around a second after the first, 16 seconds after the second, 10 minutes after the fifth, at most 24 hours |
| returns `queue.RetryIn(d)` | comes again after `d`, and the take does not count. Use it when a service asks you to wait. After `MaxRun` (30 minutes), `RetryIn` counts as a failure |
| returns `queue.NoRetry(err)` | is dead now. Use it for a message that can never work, such as one that does not parse |

After 20 takes that do not succeed, a message is dead too. Every take counts, also one where the program died before the handler returned. A message that came due and was not taken for 7 days is dead as well, for example when no worker runs. The queue keeps a dead message with its error for 30 days, but only the newest 10,000 of each subscription, so they can go sooner. Nothing hands a dead message out again until you requeue it, and `Consume(ctx, h, queue.Dead())` hands them to a handler of yours, for example to report them. Nothing tells you that a message died unless you look: `OnError` gets a `*queue.MessageError` with `Dead` set for each message that dies while a `Consume` runs, which `consume` logs, but a message that dies of the 7 days because no worker took it in time reaches no `OnError`, and the `sqlite` section of `go tool tifa deploy stats`, which the template adds, has the numbers of each queue.

A message may be handled twice: the program can die after the handler did its work and before the queue wrote that down. Write handlers that are safe to repeat. Within one subscription `m.ID` stays the same each time the message comes, so use it as the key of what the handler writes, or as the idempotency key of the service it calls.

Once the bug is fixed, put the dead messages back. `q.Dead(ctx, n)` lists them with their `Error`, and `q.Requeue(ctx, ids...)` gives them another go. Put this in a [command of the app](commands.md), which opens the database itself (`OpenDB(DBPath)`, then `queue.New` with the name of the queue) and runs beside the app on the same file:

```go
for after := int64(0); ; {
	dead, err := q.Dead(ctx, 100, queue.After(after))
	if err != nil || len(dead) == 0 {
		return err
	}
	ids := make([]int64, len(dead))
	for i, m := range dead {
		ids[i] = m.ID
		fmt.Println(m.ID, m.Error)
	}
	if _, err := q.Requeue(ctx, ids...); err != nil {
		return err
	}
	after = dead[len(dead)-1].ID
}
```

## Scheduled work

The queue has no schedule of its own. Use a timer in `OnStart` and publish a message each time it is due, with `Dedup` so only one message exists for each period, across timer ticks, restarts and servers that use the same database file. `queueDigest` runs every minute (see `every` above) and publishes today's digest once it is past 08:00 UTC:

```go
// app/worker.go
func queueDigest(ctx context.Context) error {
	now := time.Now().UTC()
	if now.Hour() < 8 {
		return nil
	}
	day := now.Format("2006-01-02")
	return notes.Digests.Publish(ctx, []byte(day), queue.Dedup("digest "+day))
}
```

A `Publish` with a key the queue already has does nothing and returns nil, and the queue keeps a key until 24 hours after its message was handled. So a restart at any minute still publishes today's digest if it was not, and never twice. The hour is UTC.

For one task later, such as a reminder a day after an order, publish with `queue.Delay(24*time.Hour)` (or `queue.At(t)`), and add a `Dedup` key when the request may come twice.

## What not to do in a request

A `Load` or a method handler holds a visitor waiting. Keep these out of it:

- **Slow calls to other services.** A mail server can take seconds. A render gets `ssr.timeout` (3 seconds) and an answer about 10 seconds to be written. Publish a message and answer at once.
- **`go func() { ... }()` with `c.Context()`.** That context ends when the request ends, so the goroutine is canceled as soon as the answer is sent. Work that matters belongs in a message: a bare goroutine dies with the program on every deploy, and a panic in it ends the program.
- **`Publish` inside a transaction.** Use `PublishTx`.
- **Waiting for the result.** If the visitor needs it, show a "working" state and let the page ask again.

## Limits

- **One server.** The queue is in the SQLite file, so only programs on that machine reach it. Servers that each have their own SQLite file have separate queues, and `Dedup` does not work between them. An app on several servers with a database server needs another queue ([Several servers](../build-and-deploy/deploy-several-servers.md)).
- **Order is close, not exact.** A `Consume` handles 10 messages at once, so two can finish in either order. `queue.Workers(1)` makes that one `Consume` handle one at a time. It does not limit another `Consume` on the queue.
- **Power cuts.** A crash or a deploy never loses a published message. `tifa new` opens the database with `synchronous(NORMAL)`, so a power cut can lose the last commits of the database, the messages with them.

## Test it

Test a handler as a function, with a `*queue.Message` of your own. Test the code that publishes by counting with `notes.Mails.Stats(ctx)` while no worker runs ([the mail guide](email.md#test-without-sending) does). Add `notes.OpenQueues` to the `testdb.Use` of the [database guide](database.md#test-on-a-temporary-database), after it sets `notes.DB`, and put the old queues back in its cleanup. One test per queue runs the real `Consume`, and waits for it before the database closes:

```go
func TestAPublishedDigestIsHandled(t *testing.T) {
	testdb.Use(t)
	ctx, cancel := context.WithCancel(context.Background())
	got, done := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(done)
		notes.Digests.Consume(ctx, func(_ context.Context, m *queue.Message) error {
			got <- string(m.Body)
			return nil
		})
	}()
	defer func() { cancel(); <-done }()
	if err := notes.Digests.Publish(ctx, []byte("2026-12-01")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the message was not handled")
	}
}
```

A retry waits about a second (0.9 to 1.1 seconds) at least, so a test that needs one has the handler return `queue.RetryIn(10 * time.Millisecond)` the first time. Test the hooks together: `OnStart` with a temporary `DBPath`, then `OnShutdown`, which must return without error.

## Check it on the real program

`tifa build`, start the program, and publish a message from a route. The log has the line of the handler. Then make the handler fail on purpose, for example with `SMTP_HOST` pointing at a port with nothing on it, publish again and read a line whose message is `queue` and whose `err` has `handler failed, the message comes again at` and a time. Stop the program with SIGTERM while that message waits: it exits at once. Start it again and the message is handled when its time comes.

```sh
go tool tifa deploy stats    # the sqlite section: for each queue, waiting, delayed, held, dead, oldest wait, and for each Consume its stuck workers and the last error of the database
```

A growing oldest wait means no worker keeps up: raise `queue.Workers`, or look at what the handler waits for. `StuckWorkers` above 0 means handlers that ignore their context, and an `Errors` that keeps growing means the database keeps failing, with the last error in `LastError`. Subscriptions and `Prefetch` are in the [queue reference](https://github.com/liustack/sqlite/blob/main/docs/queue.md).
