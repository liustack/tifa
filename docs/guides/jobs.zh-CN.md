---
summary: 'Tifa 应用里的后台任务和 cron：SQLite 队列、发布、重试、死信、定时任务'
description: '在 Go 里运行后台任务和定时任务，不用 Redis：失败会重试，重启后任务还在，部署时干净地停下，队列放在你的 SQLite 数据库里。'
audience: app
order: 6
translatedFrom: 7036e2517da4
read_when:
  - '发邮件、调用慢的服务，或者做任何不该让访客等待的工作'
  - '重启时工作不能丢，失败要重试，或者消息必须在写入保存之后才存在'
  - '在 Tifa 应用里每分钟、每小时或每天运行某件事'
  - '在 Tifa 应用里启动 goroutine，并希望它在部署时干净地停下'
  - '队列的处理函数需要 app/ 下某个领域的代码'
---

# 后台任务和定时任务（cron） {#background-jobs-and-cron}

在 Go 里做后台任务和定时任务（cron 做的事），Tifa 应用不需要队列服务，也不需要 Redis。慢的工作离开请求，重启后还在，失败了会重试，也可以按时间表运行，队列放在应用的 SQLite 数据库里。

Tifa 应用就是一个程序，所以后台工作就是这个程序里的一个 goroutine，不需要另外运行队列服务。工作必须在重启后还在、失败后还要重试时，用 [liustack/sqlite](https://github.com/liustack/sqlite) 的队列，它就是 `tifa new` 已经锁定版本的数据库驱动。消息和应用的数据放在同一个数据库文件里。请求发布一条消息，后台的处理函数去做这件事，处理函数失败了，队列稍后再运行它。程序停止前发布的消息，下次启动后会被处理，除非 7 天都没有 worker 取走它。

应用在 `OnStart` 里启动自己的 goroutine，在 `OnShutdown` 里停掉它们，和其他任何共享资源一样（[应用的结构](../start/structure.zh-CN.md#2-shared-resources-and-other-dependencies)）。本文只写 Tifa 应用特有的部分，确切的规则见[队列的参考文档](https://github.com/liustack/sqlite/blob/main/docs/queue.md)。丢了也无妨的工作不需要队列，一个 goroutine 加一个 ticker 就够了（见下面的 `every`）。代码来自用 `tifa new` 创建的一个临时应用（模块是 `example.com/notes`），数据库用法和[用 SQLite 保存数据](database.zh-CN.md)一样。

## Tifa 停止时做什么 {#what-tifa-does-when-it-stops}

收到 SIGINT 或 SIGTERM（部署，Ctrl-C）时，按这个顺序做（[`server.shutdown_timeout`](../reference/settings.zh-CN.md#settings) 默认 10 秒）：

1. 关闭 `tifa.ShuttingDown` 的 channel，让流式输出马上结束（[流式输出](streaming.zh-CN.md#when-the-program-stops)），不再接受连接，并最多等 `shutdown_timeout` 让正在处理的请求完成。
2. 如果还有请求在运行，取消它们的 context，再最多等一个 `shutdown_timeout`。
3. 调用 `OnShutdown`，它拿到的 context 有自己的 `shutdown_timeout`。如果有请求一直没有返回，`OnShutdown` 会被跳过。如果第一次等待之后还有请求在运行，程序会带着错误退出。

Tifa 不知道你启动的 goroutine。由此有两件事：

- **自己停掉它们。** 用它们自己的 context 启动，在 `OnShutdown` 里取消。`OnStart` 收到的 context 在停止信号一到就结束，此时最后的请求还在运行（见 [hooks.go](../pages-and-data/hooks.zh-CN.md#hooksgo)），其中一个还可能发布消息。
- **接住你自己的循环里的 panic。** 请求里的 panic 会变成 500，而你自己的 goroutine 里的 panic 会让整个程序结束。队列会接住消息处理函数里的 panic，并算作一次失败，所以只有你自己写的循环需要 `recover`。

## 在 OnStart 里启动队列 {#start-the-queue-in-onstart}

队列是根包里的包级变量，和 `DB` 一样。`New` 在第一次使用时在应用的数据库里建表，所以不需要迁移：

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

每一类工作一个队列，每个处理函数都保持小巧。`app/worker.go` 和 hook 一样在 `package app` 里，所以它可以导入每个业务域。`Consume` 会一直阻塞到它的 context 结束，所以每个都在自己的 goroutine 里运行：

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

在 `app/hooks.go` 里，`OnStart` 在数据库之后打开队列，`OnShutdown` 在数据库关闭之前停掉 worker：

```go
// OnStart, after notes.DB = db
if err := notes.OpenQueues(ctx, db); err != nil {
	return err
}
startBackground() // last, so an error above leaves nothing running

// OnShutdown, first, so no worker meets a closed database
stopBackground()
```

context 结束时，`Consume` 不再取新消息，最多等 8 秒让正在运行的处理函数返回。然后它取消这些处理函数的 context，再等 1 秒，再等它自己对数据库的写入完成，然后返回。这段等待排在等请求之后，所以像 Docker 默认那样 10 秒后杀掉程序的平台，可能会先动手。被这样截断的消息，在它被占用的时间结束后会再次出现，最多 30 秒。

不理会自己 context 的处理函数，可能比 `Consume` 活得更久，到那时它碰到的可能是 `OnShutdown` 已经关掉的数据库。所以每个处理函数都要把 context 传给它调用的每一个函数，并在 context 结束时返回，`stopBackground` 也要在 `DB.Close` 之前运行。

程序运行期间 `Consume` 不会放弃。数据库出错时它自己重试，间隔最长 5 秒，数据库恢复后接着干，每种语句的错误 `OnError` 每 5 秒最多收到一条。上下文结束时它返回 `ctx.Err()`，`consume` 不记这个。在那之前，它只在数据库被关闭或订阅被删除时返回，参数不对或订阅不存在时则立刻返回。

## 从请求里发布 {#publish-from-a-request}

`Publish` 在消息提交之后才返回，所以路由可以马上回应：

```go
// app/digest/route.go
func POST(c *tifa.Ctx) error {
	return notes.Digests.Publish(c.Context(), []byte("requested by a visitor"))
}
```

消息是字节，最大 1 MiB：几个字段用 JSON，大的数据放进自己的表里，消息里只放行 id。

### 和写入放在同一个事务里 {#in-the-same-transaction-as-a-write}

`PublishTx` 在你的事务里发布。只有事务提交了，消息才存在（[事务](database.zh-CN.md#several-statements-at-once)）：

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

**事务里用 `PublishTx`，绝不要用 `Publish`。** `Publish` 在另一个连接上写，要等事务结束，而事务又在等它，直到忙等待超时（5 秒）才失败。[发送邮件](email.zh-CN.md#queue-a-mail-from-a-handler)里有一个完整的处理函数。

要从 `POST`、`PUT`、`PATCH` 和 `DELETE` 处理函数里发布，不要在 `Load` 里发布，一次访问里 `Load` 可能运行不止一次。

## 处理消息 {#handle-a-message}

处理函数就是应用里的一个函数。返回 `nil` 表示做完了，消息被删除。返回错误或者 panic 表示稍后再试：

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

### 需要业务域代码的任务 {#a-job-that-needs-code-of-a-domain}

业务域把它的处理函数作为一个普通的导出函数提供，由 `startBackground` 为它启动一个 `consume`：`app/worker.go` 在各个业务域之上，所以它可以导入它们（[应用的结构](../start/structure.zh-CN.md#3-apphooksgo-wires-the-app)）。不要在业务域的 `init` 里启动 worker：程序只有在有东西导入一个包时才会链接它，所以一个没有任何页面导入的业务域会没有处理函数。

## 重试和死信 {#retries-and-dead-messages}

处理函数的返回值决定消息接下来怎样：

| 处理函数 | 消息 |
| --- | --- |
| 返回 `nil` | 完成并被删除 |
| 返回错误，或者 panic | 等一会儿再来，第 n 次取走后约等 n⁴ 秒（上下浮动 10%）：第一次后约 1 秒，第二次后 16 秒，第五次后 10 分钟，最长 24 小时 |
| 返回 `queue.RetryIn(d)` | `d` 之后再来，这次取走不计数。服务要求你等一等时用它。如果是在 `MaxRun`（30 分钟）之后才返回，`RetryIn` 算作失败 |
| 返回 `queue.NoRetry(err)` | 立即成为死信。永远不可能成功的消息用它，比如解析不了的 |

取走 20 次都没成功，消息也会成为死信。每次取走都计数，程序在处理函数返回之前死掉的那一次也算。到期后 7 天都没有被取走的消息同样会成为死信，比如没有 worker 在运行时。队列把死信连同它的错误保存 30 天，但每个订阅只保留最新的 10,000 条，所以可能更早被删。在你重新排入之前不会再有人处理死信，而 `Consume(ctx, h, queue.Dead())` 可以把它们交给你自己的处理函数，比如用来上报。除非你去看，否则没有任何东西会告诉你有消息死了：`Consume` 运行期间死掉的每条消息，`OnError` 都会收到一个设了 `Dead` 的 `*queue.MessageError`，`consume` 会把它记进日志，但因为 7 天内没有 worker 及时取走而死的消息不会到达任何 `OnError`，模板加上的 `go tool tifa deploy stats` 的 `sqlite` 部分里有每个队列的数字。

一条消息可能被处理两次：程序可能在处理函数做完事之后、队列记下这件事之前死掉。要把处理函数写成重复执行也没问题。在同一个订阅里，`m.ID` 在消息每次出现时都不变，所以可以把它当作处理函数写入的键，或者当作它调用的服务的幂等键。

bug 修好之后，把死信放回去。`q.Dead(ctx, n)` 列出它们和它们的 `Error`，`q.Requeue(ctx, ids...)` 让它们再试一次。把这段放进[命令行命令和填充数据](commands.zh-CN.md)里，命令自己打开数据库（`OpenDB(DBPath)`，然后用队列的名字 `queue.New`），和应用在同一个文件上并行运行：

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

## 定时任务 {#scheduled-work}

队列自己没有定时功能。在 `OnStart` 里用一个定时器，每次到点就发布一条消息，并用 `Dedup`，这样每个时间段只存在一条消息，不论定时器触发多少次、重启多少次、有多少台服务器在用同一个数据库文件。`queueDigest` 每分钟运行一次（见上面的 `every`），过了 UTC 08:00 就发布当天的摘要：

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

用队列里已有的键 `Publish` 什么也不做并返回 nil，队列会把键保存到它的消息被处理之后 24 小时。所以任何一分钟重启，如果今天的摘要还没发布，程序仍会发布，而且绝不会发布两次。这里的钟点是 UTC。

稍后的一件事，比如下单一天后的提醒，用 `queue.Delay(24*time.Hour)`（或者 `queue.At(t)`）发布，请求可能来两次时再加一个 `Dedup` 键。

## 不要在请求里做什么 {#what-not-to-do-in-a-request}

`Load` 或者方法处理函数会让访客一直等着。这些事不要放进去：

- **调用其他服务的慢调用。** 邮件服务器可能要几秒。一次渲染有 `ssr.timeout`（3 秒），回应大约有 10 秒来写完。发布一条消息，马上回应。
- **带着 `c.Context()` 的 `go func() { ... }()`。** 那个 context 在请求结束时结束，所以回应一发出，goroutine 就被取消了。重要的工作要放进消息里：裸 goroutine 在每次部署时都随程序一起死掉，里面的 panic 会让程序结束。
- **在事务里 `Publish`。** 用 `PublishTx`。
- **等结果。** 访客需要结果时，显示一个「处理中」的状态，让页面再去问。

## 限制 {#limits}

- **一台服务器。** 队列在 SQLite 文件里，所以只有那台机器上的程序够得着它。各自有自己 SQLite 文件的服务器，队列是分开的，`Dedup` 在它们之间不起作用。有多台服务器、用数据库服务器的应用需要别的队列（[多台服务器](../build-and-deploy/deploy-several-servers.zh-CN.md)）。
- **顺序接近，不精确。** 一个 `Consume` 同时处理 10 条消息，所以两条可能以任意顺序完成。`queue.Workers(1)` 让这一个 `Consume` 一次处理一条，它限制不了这个队列上的其他 `Consume`。
- **断电。** 崩溃或部署绝不会丢掉已经发布的消息。`tifa new` 用 `synchronous(NORMAL)` 打开数据库，所以断电可能丢掉数据库最后的提交，消息也在其中。

## 测试 {#test-it}

把处理函数当作函数来测，自己造一个 `*queue.Message`。测发布消息的代码，在没有 worker 运行时用 `notes.Mails.Stats(ctx)` 数一数（[邮件](email.zh-CN.md#test-without-sending)就是这么做的）。把 `notes.OpenQueues` 加进[数据库指南](database.zh-CN.md#test-on-a-temporary-database)里的 `testdb.Use`，放在它设置 `notes.DB` 之后，并在清理时放回旧的队列。每个队列一个测试运行真正的 `Consume`，并在数据库关闭之前等它返回：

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

重试至少要等约一秒（0.9 到 1.1 秒），所以需要重试的测试，让处理函数第一次返回 `queue.RetryIn(10 * time.Millisecond)`。把 hook 放在一起测：用临时的 `DBPath` 运行 `OnStart`，再运行 `OnShutdown`，它必须不带错误返回。

## 在真实程序上检查 {#check-it-on-the-real-program}

`tifa build`，启动程序，从一个路由发布一条消息。日志里有处理函数的那一行。然后故意让处理函数失败，比如让 `SMTP_HOST` 指向一个没有任何服务的端口，再发布一次，读到一行消息是 `queue` 的日志，它的 `err` 里有 `handler failed, the message comes again at` 和一个时间。在那条消息等待时用 SIGTERM 停掉程序：它马上退出。再启动，消息会在到点时被处理。

```sh
go tool tifa deploy stats    # the sqlite section: for each queue, waiting, delayed, held, dead, oldest wait, and for each Consume its stuck workers and the last error of the database
```

最久等待时间一直增长，说明没有 worker 跟得上：调高 `queue.Workers`，或者看看处理函数在等什么。`StuckWorkers` 大于 0 说明有处理函数不理会自己的上下文，`Errors` 一直增长说明数据库一直出错，最后一个错误在 `LastError` 里。订阅（subscription）和 `Prefetch` 见[队列参考文档](https://github.com/liustack/sqlite/blob/main/docs/queue.md)。
