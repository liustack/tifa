---
summary: '在生产环境用 Go 跑 SQLite：用 goose 做迁移、`database is locked`、用 `db.backup` 备份到 R2 或 S3、Postgres'
description: '在生产环境里用 Go 跑 SQLite：迁移可以回滚，解决 database is locked，备份到 R2 或 S3，或者换成 Postgres。'
audience: app
order: 2
translatedFrom: 77ebf8d1cb93
read_when:
  - '给 Tifa 应用加数据库，或者扩充 `tifa new` 写出的那个'
  - '修改一个已经在运行的应用的表'
  - '在 `migrations/` 里写文件，或者应用因为其中一个文件启动不了'
  - '决定迁移在应用启动时运行，还是在部署启动新发布之前运行（deploy.release_command），或者在应用有多份副本时运行迁移'
  - '为 Tifa 应用在 SQLite 和 Postgres 之间做选择，或者用 goose 以外的迁移库'
  - '为读写数据库的代码写 Go 测试'
  - '写入时报 `database is locked` 或 `SQLITE_BUSY`'
  - '备份数据库、把它搬到新机器，或者回到更早的时间来撤销一次错误的部署'
---

# 生产环境里的 SQLite {#sqlite-in-production}

SQLite 对很多应用来说在生产环境里够用，这篇指南就按这个目标来配置：能回滚的迁移，`database is locked` 的解决办法，以及备份到 R2 或 S3。

Tifa 没有数据库层。你的应用在 `OnStart` 里打开一个数据库，像任何 Go 程序一样用 `database/sql` 使用它。这篇指南从 [`tifa new`](../build-and-deploy/create-app.zh-CN.md#tifa-new) 写出的 SQLite 配置出发，加上真实应用接下来需要的东西：文件路径的设置、迁移、事务、备份和测试。

代码来自一个用 `tifa new` 建的临时应用，模块是 `example.com/notes`。文件放在哪里，见 [项目结构](../start/structure.zh-CN.md#2-shared-resources-and-other-dependencies)。

## 驱动 {#the-driver}

用 [`github.com/liustack/sqlite`](https://github.com/liustack/sqlite)。在服务器上不用 SQLite 的三个常见理由，它都有答案：

- **`database is locked`。** SQLite 一次只让一个写入进来。驱动把应用的写入按到达顺序排队，所以一个写入会等它前面的写入，而不是失败。只有当写入比磁盘提交得更快的情况持续超过 `busy_timeout` 时，它才会失败。见[写入报 `database is locked` 时](#when-a-write-gets-database-is-locked)。
- **写入速度。** 64 个 goroutine 同时插入时，它每行用 3.7 µs，cgo 驱动用 22.8 µs（linux/amd64，[它的基准测试](https://github.com/liustack/sqlite#benchmarks)）。在驱动的大多数基准测试里，它读取也比 cgo 驱动和其他纯 Go 驱动快。
- **丢掉机器。** 它在应用内部把每次提交在大约一秒后复制到 Cloudflare R2 或其他 S3 存储，一次调用就能在新机器上把数据库找回来，可以是现在的样子，也可以是更早某个时间的样子。见[备份](#back-it-up)。

它把 SQLite 作为 Go 代码来运行，所以应用仍然可以用 `CGO_ENABLED=0` 构建成一个文件（[理念](../start/philosophy.zh-CN.md#do-things-the-go-way)）。cgo 驱动 `github.com/mattn/go-sqlite3` 需要 C 编译器，会破坏这一点。它支持 amd64 和 arm64 上的 Linux、macOS 和 Windows。`tifa new` 已经在 `go.mod` 里固定了一个版本。每个发布版本都写明它测试过的 Go 版本，并且拒绝用更新的版本构建，所以升级 Go 之后，驱动也要升级。

有两个习惯和其他驱动不同。DSN 里除了 `_pragma` 和 `_txlock` 以外的参数都是错误，所以其他驱动那种 `_foreign_keys=1` 的写法不起作用。另外 SQL 里的双引号只用来命名列和表，所以字符串值要写在单引号里。不要在同一个程序里导入另一个叫 `sqlite` 的驱动（比如 `modernc.org/sqlite`），因为两者注册同一个名字，程序启动时会 panic。

## 在 OnStart 里打开它 {#open-it-in-onstart}

应用根目录的 `db.go` 放变量和打开它的函数：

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

`?` 之后的参数由驱动读取（[它的 README](https://github.com/liustack/sqlite#readme)）。`_pragma=name(value)` 在每个新连接上运行 `PRAGMA name = value`。`OnShutdown` 在正在处理的请求都完成之后运行，所以关闭 `DB` 时没有任何东西在用它。

## 文件放在哪里 {#where-the-file-lives}

路径是应用的一个选项，写在 `options.go` 里（[应用的选项](../build-and-deploy/config.zh-CN.md#options-of-the-app)）：

```go
// options.go
var DBPath = tifa.String("db.path", "app.db", "SQLite database file")
```

- 相对路径相对于程序运行所在的文件夹解析。在 `tifa dev` 下那是应用根目录，在服务器上是你启动程序的文件夹。
- 在服务器上，把文件放进专门放数据的文件夹，并用环境变量来指定：`DB_PATH=/var/lib/notes/app.db`。[部署](../build-and-deploy/deploy-by-hand.zh-CN.md#run-it) 说明要备份这个文件夹，或者在容器里把它挂载出来。
- WAL 模式下的 SQLite 会在它旁边再保存两个文件，`app.db-wal` 和 `app.db-shm`。应用运行时不要手动复制这三个文件，见下面的备份。让这三个文件都不进 git（`tifa new` 的 `.gitignore` 就是这样）。
- 一个程序拥有这个文件。部署时短暂重叠的两份应用共用同一个文件是可以的，但第二台服务器需要 [Postgres](#when-to-use-postgres)。

## 改表 {#change-the-tables}

`tifa new` 建的应用把表写成 `migrations/` 里一串带编号的 SQL 文件，每次改动一个文件。每次启动时，在应用开始监听之前，`OpenDB` 用 [goose](https://github.com/pressly/goose)（一个做迁移的 Go 库）按顺序运行数据库还没运行过的文件。goose 把它运行过的每个文件记在表 `goose_db_version` 里。

```text
migrations/
  001_init.sql                the tables tifa new made
  002_todo_created_at.sql
  003_jobs.sql
db.go                         OpenDB, which runs them
migrate_test.go               TestSchema, which writes schema.sql, and TestDropsSayWhy
schema.sql                    the tables as the files leave them, for reading
```

### 加一个迁移 {#add-a-migration}

把改动写成下一个文件。文件以 `-- +goose Up` 开头：

```sql
-- migrations/002_todo_created_at.sql
-- +goose Up
ALTER TABLE todos ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
UPDATE todos SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now');
```

goose 在每个位于行尾的分号处把文件切成语句，所以触发器（它的主体里有分号）要放在 `-- +goose StatementBegin` 和 `-- +goose StatementEnd` 之间（[goose 的注解](https://pressly.github.io/goose/documentation/annotations/)）。不用写 `-- +goose Down`：数据库永远不会退回去，见[让回滚一直能用](#keep-a-rollback-working)。

然后重新写出 `schema.sql`，把两者一起提交：

```sh
go test -run TestSchema -update
```

`schema.sql` 是唯一一个能看到每张表当前样子的文件。不要编辑它：`TestSchema` 从迁移文件写出它，它和迁移文件对不上时，`go test` 和 `go tool tifa check` 都会失败。在 `schema.sql` 里手改的表，永远到不了已经存在的数据库。

迁移文件只写 SQL。需要 Go 的数据处理，比如对每一行调用一个服务，放进应用的 Go 代码里：一个只运行一次的[命令行命令和填充数据](commands.zh-CN.md)，或者一个[后台任务和定时任务（cron）](jobs.zh-CN.md)。

### 启动时发生什么 {#what-happens-at-start}

代码在 `db.go` 里。它很短，是你自己的代码，可以改：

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

- **每个文件一个事务。** goose 在同一个事务里运行一个文件并记下它。文件失败了，或者程序在它中途停下，这个文件什么都不会留下，`OnStart` 返回错误，比如 `migrations: partial migration error (type:sql,version:4): sqlite: no such table: nope`，应用不会启动。它之前的文件会留下：三个新文件里第三个失败时，前两个已经在数据库里了，下次启动从第三个接着运行。这时部署失败后退回的那个发布，就要在带着这两个文件改动的表上运行，而[让回滚一直能用](#keep-a-rollback-working)本来就要求每个发布都能这样。
- **在第一个请求之前。** `OnStart` 在应用开始监听之前就完成了，所以没有请求会看到改了一半的表。
- **它能在更新的表上运行。** 数据库运行过程序没有的文件时（更新的发布运行了它们，然后被回滚），goose 不声不响地跳过它们。这时 `OpenDB` 记一条警告 `migrations: the database ran files this release does not have database_version=5 newest_file=4`，然后照常启动。
- **goose 用自己的连接。** 它在一个只有一个连接的连接池上运行，`OpenDB` 在打开应用的连接池之前就把它关掉。goose 在这个连接上运行文件的每条语句，所以一个关掉外键的文件（[重建表](#change-a-column-type-or-a-constraint)就会这样做）永远不会让应用在外键关着的情况下运行。
- **没有备份时，它先复制数据库。** 选项 `db.backup` 为空，并且有新文件要在一个之前运行过文件的数据库上运行时，它先在旁边写一份副本 `app.db.before-migrations`，替换上一次启动留下的副本。设置了 `db.backup` 时，备份里已经有之前的每个状态，见[撤销一次错误的部署](#undo-a-bad-deploy)。
- **构建不运行迁移。** `tifa build` 只读你的代码（[理念](../start/philosophy.zh-CN.md#do-things-the-go-way)），所以它不需要数据库。

只在你自己机器上运行过的文件还可以改，比如部署之前的最新那个：把本地的 `app.db` 挪开，下次启动会用所有文件重新建出它。

### 从 schema.sql 或更早的运行器换过来 {#move-over-from-schemasql-or-an-earlier-runner}

在 `tifa new` 开始写 `migrations/` 之前建的应用，每次启动都运行 `schema.sql`。把它的语句原样放进 `migrations/001_init.sql`，保留 `IF NOT EXISTS`，放在第一行 `-- +goose Up` 后面。从一个新应用里拿来 `db.go` 的 `migrate` 和 `open`，以及 `migrate_test.go`，再运行 `go get github.com/pressly/goose/v3`。在已经存在的数据库上，`001_init.sql` 什么也不改，goose 把它记为已运行。

用了这篇指南早先版本里那个运行器的应用，用 `PRAGMA user_version` 数它运行过的文件。在每个文件开头加上 `-- +goose Up`，并在第一次用 goose 启动之前，把它运行过的文件按 goose 的方式记进数据库。下面这些语句就做这件事，在已经有这些记录的数据库上它们什么也不改。只要还有数据库可能需要它们，就在 `migrate` 里 `goose.NewProvider` 之前运行它们：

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

### 让回滚一直能用 {#keep-a-rollback-working}

[`tifa deploy rollback`](../build-and-deploy/deploy.zh-CN.md#roll-back)，以及没通过检查的部署，都会在同一个数据库上启动更旧的发布。数据库不会退回去：那样会丢掉访客在这之后写的东西。所以更旧的发布必须能在每个更新发布的表上运行：

- **不要编辑在你自己机器以外的任何地方运行过的文件。** 写下一个文件。一个文件运行过之后，goose 就不再看它，所以修改永远到不了运行过它的数据库，而新数据库会拿到修改，两者就这样分开了。
- **每个发布都必须能在下一个发布的表上运行。** 这些是安全的：加表，加一个允许 `NULL` 或带默认值的列，加索引。这些虽然是在加东西，但还是会弄坏旧代码：旧代码的写入通不过的 `UNIQUE` 索引或 `CHECK`，以及改变值的含义的 `UPDATE`，比如把 `'done'` 改成 `'completed'`。
- **每个 `SELECT` 和 `INSERT` 都写明列名。** 用 `SELECT *` 时，之后加一列会让 `Scan` 报 `sql: expected 4 destination arguments in Scan, not 3`。`INSERT INTO todos VALUES (...)` 会因为列数不对而失败。
- **改名或删除分三个发布做。** 先加新列，两边都写。然后改为读新列。等你能回滚到的发布都不再用旧列之后，在更晚的一个发布里删掉它：回滚能到达最近 5 个通过了检查的发布，`go tool tifa deploy status` 会列出它们。删除或改名表、列的文件，在 `-- +goose` 那几行之后的第一行写一句注释，说明为什么这样做是安全的，没有这句注释，`migrate_test.go` 里的 `TestDropsSayWhy` 会失败。

### 改列的类型或约束 {#change-a-column-type-or-a-constraint}

SQLite 的 `ALTER TABLE` 能加列、给列改名、删列，以及给表改名。其他改动，比如列的类型、`NOT NULL`、默认值、`CHECK` 或外键，都要把表重建一遍（[SQLite 的步骤](https://www.sqlite.org/lang_altertable.html#otheralter)）。重建里的 `DROP TABLE` 会删掉其他表里用 `ON DELETE CASCADE` 指向这张表的行，除非外键是关着的。`PRAGMA foreign_keys` 在事务里不起作用，而 goose 在事务里运行文件，所以文件用 `-- +goose NO TRANSACTION` 关掉 goose 的事务，自己开一个（[驱动对此的说明](https://pkg.go.dev/github.com/liustack/sqlite#hdr-Foreign_keys_in_a_migration)）。`migrations/004_todo_done_check.sql`：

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

- 保持这个顺序：在 `BEGIN` 之前关掉外键，在 `COMMIT` 之前检查。`PRAGMA foreign_key_check` 只列出指向不存在的行的那些行，临时表上的 `CHECK` 把任何一行这样的行变成错误。一条语句失败时，goose 就停在那里，`OpenDB` 关掉 goose 的连接，这会撤销还没结束的事务：表保持原样，这个文件算作没运行。
- 在 `INSERT ... SELECT` 里写明列名，这样一列的数据不会落进另一列。
- 新表保留了每一列，所以更旧的发布还能在它上面运行，除非新约束让它们的写入失败。
- 第一行说明这次重建保留了什么。因为文件里有 `DROP TABLE`，`TestDropsSayWhy` 会要求这一行。

### 启动时还是切换前 {#at-start-or-before-the-switch}

部署可以在两个时间点之一运行迁移。两种方式运行的都是 `db.go` 里同一个 `migrate`。

- **启动时，这是默认方式。** 新发布的 `OnStart` 通过 `OpenDB` 运行迁移。这时 `tifa deploy` 已经停掉了旧程序，所以迁移运行期间站点会停顿：请求在 socket 上等着，新发布开始监听后得到回答，一个都不会丢。一个短迁移只给重启本身的停顿多加一点点时间。
- **切换前，在 `tifa.yaml` 里写 `deploy.release_command: migrate`。** 部署用新发布运行一次 `migrate` 命令（`tifa new` 把它写在 `db.go` 里，并在 `app/hooks.go` 的 `OnCommand` 里加上），在启动新发布之前，这时旧发布继续服务（见[发布命令](../build-and-deploy/deploy.zh-CN.md#the-release-command)）。命令失败时，什么都不切换。之后新发布的 `OnStart` 找不到要运行的迁移，所以停顿只剩重启。在 SQLite 上，这样做能让长迁移期间的读照常进行，但写不行：迁移在它的文件提交之前一直占着写锁，所以旧发布的写入会等 `busy_timeout`（5 秒），然后以 `database is locked` 失败。把长迁移拆成短文件，或者在空闲的时候运行。要改一张大表，就每次复制或更新几千行，每批用一个单独的事务，做法见驱动的[迁移](https://github.com/liustack/sqlite/blob/main/docs/migrations.md)。

两种方式的规则相同：

- **每个发布都能在下一个发布的表上运行。** 切换前的方式里，命令运行期间旧发布在新表上服务。启动时的方式里，回滚会让更旧的发布在新表上启动。不管哪种，都要遵守[让回滚一直能用](#keep-a-rollback-working)。
- **两种方式都不会让数据库退回去。** 部署失败或回滚时，已经运行的文件都留着。

Tifa 承诺的是：每次部署只有短暂的停顿，不丢请求。完全不停顿就需要旧程序和新程序同时服务，`tifa deploy` 不这样做。

### 迁移能花多长时间 {#how-long-a-migration-may-take}

迁移在启动时运行时，`tifa deploy` 等新发布回答健康检查的时间是 `deploy.start_timeout`，没设置时是 30 秒，而新发布启动期间访客都在等（见[慢启动](../build-and-deploy/deploy.zh-CN.md#a-slow-start)）。迁移、`db.backup` 为空时的数据库副本，以及 `OnStart` 的其余部分，都必须在这段时间里完成。做不完时，部署就把这个发布算作失败，启动之前那个：正在运行的文件被撤销，它之前的文件留下，下次部署同一个发布时从那里接着运行。

加一列不花时间，不管表有多大。在大表上建索引或重建表，可能会更久。为它调大 `deploy.start_timeout`，像上面那样在切换前运行它，或者把它变小：这样的文件要写成能运行两次的样子，比如 `CREATE INDEX IF NOT EXISTS todos_by_done ON todos (done);`，找个空闲的时候在服务器上手动运行这条语句，然后再部署，文件运行时发现索引已经在了，马上就完成。数据库很大时保持 `db.backup` 开着，因为副本会把整个文件写一遍。

### Postgres {#postgres}

同一个 `migrate` 也能给 Postgres 应用用：用 pgx 打开数据库（见[什么时候用 Postgres](#when-to-use-postgres)），给 `goose.NewProvider` 传 `goose.DialectPostgres`。去掉 `VACUUM INTO` 副本，它是 SQLite 专用的，再删掉 `TestSchema` 和 `schema.sql`，它们读的是 SQLite 的表。文件里写 Postgres 的 SQL，规则相同。Postgres 用 `ALTER TABLE` 改列的类型或约束，在 goose 的事务里就能做，所以不需要重建表。

多份应用副本共用一个数据库时，比如在负载均衡后面、在容器里或者在 Kubernetes 上，每份副本都会运行 `OnStart`。给 goose 用上 Postgres 的锁，这样只有一份副本做迁移，其他副本等它做完（[goose 的锁](https://pkg.go.dev/github.com/pressly/goose/v3/lock)）：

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

切换前的方式更适合多份副本：在副本开始滚动更新之前运行一次 `migrate`，做法可以是 Kubernetes Job、Helm 的 `pre-upgrade` hook、Fly 的 `release_command` 或 Heroku 的 release phase。滚动部署时新旧副本会同时运行，所以「每个发布都能在下一个发布的表上运行」这条规则在每次部署时都要成立，不只是回滚之后。

### 别的迁移库 {#another-migration-library}

任何库都能用，只要它做到 `tifa deploy` 依赖的三件事：

- **它在 `OnStart` 里运行**，在应用开始监听之前，并在上面说的启动等待时间里完成，或者在 `deploy.release_command` 运行的命令里运行。
- **它能在运行过它没有的文件的数据库上启动。** 回滚之后，更旧的发布会看到更新发布的版本。goose 跳过它们。golang-migrate 不行：数据库处在一个它没有文件的版本时，它的 `Up` 报 `no migration found for version 5` 停下，一个文件中途失败之后，它报 `Dirty database version 5. Fix and force version.` 停下。这样回滚退回的那个发布就启动不了，网站一直停着，直到有人手动修好数据库。
- **运行失败后，留下的表正在运行的发布还能用**：每个文件一个事务，或者所有文件一个事务，SQLite 和 Postgres 上都是这样。

## 在 Load 和处理函数里使用 {#use-it-in-load-and-handlers}

域导入根包，直接使用 `DB`。传入请求的 context，这样访客离开时查询就会停止：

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

- 缺失的行变成 `tifa.ErrNotFound`，响应 404（[route.go](../pages-and-data/loading-data.zh-CN.md#routego)）。
- `Load` 只读。一次访问里 `Load` 可能运行不止一次（导航、页面缓存），所以写入要放在 `POST`、`PUT`、`PATCH` 和 `DELETE` 处理函数里。
- 来自请求的每个值都用 `?` 占位符。永远不要用字符串拼接来构建 SQL。
- 带 `RETURNING` 的 `QueryRowContext` 一次调用就能插入并读回新行，`tifa new` 应用里的 `AddTodo` 就是这样做的。

### 一次执行多条语句 {#several-statements-at-once}

必须一起成功或一起失败的改动，放进事务里。驱动用 `BEGIN IMMEDIATE` 开始事务，所以事务从第一行起就持有写锁，不会因为 `SQLITE_BUSY` 在中途失败：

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

事务要保持很短。SQLite 同一时间只让一个写入者进入，其他的等待，最多等 `busy_timeout`。事务开着的时候，不要调用别的服务，也不要等访客。

### 写入报 `database is locked` 时 {#when-a-write-gets-database-is-locked}

SQLite 同一时间只让一个写入进来。驱动把应用里的写入按到达顺序排队，所以一个写入会等前面的写入做完，而不是直接失败。你的代码要做的：

- **单独一次写入**，也就是直接 `db.ExecContext`，什么都不用多做：驱动把它和别的写入一起排队，可能把几个合成一次提交，每个照样拿到自己的结果。
- **先读后写的事务**，比如先读库存再扣减，什么都不用多做：驱动用 `BEGIN IMMEDIATE` 开始每个事务，所以每个事务在 `BEGIN` 时就拿写锁，在那里排队等。用 SQLite 自己的 `BEGIN` 的话，`BEGIN` 不拿任何锁：事务先读，另一个请求写入并提交，这个事务接下来的第一次写入就会失败，`busy_timeout` 设多长都一样。
- **只读的事务**用 `db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})` 开始。它不拿写锁，也不会排在写入后面等。直接用 `db.Begin()` 的话，即使事务只读，从 `BEGIN` 起也拿着写锁，它跑得比 `busy_timeout` 还久，排在它后面的写入就会报 `database is locked`。不在事务里的查询两样都不需要。

做到这些之后，`database is locked`（`SQLITE_BUSY`）只代表下面几种情况之一：

- **写入来得比磁盘提交得还快**，而且持续超过 `busy_timeout`（默认 5 秒）。这是真的过载：返回一个让对方稍后再试的错误，或者少放一些写入进来。调大这个时间只是对着同一块磁盘等得更久。
- **另一个进程在写同一个文件**，比如脚本或者 `sqlite3` 命令行。排队只发生在一个进程内部，进程之间用的是 SQLite 自己的锁。给那个进程也设上 `busy_timeout`（命令行里是 `.timeout 5000`）。
- **一个只读的事务用了直接的 `db.Begin()`。** 它在运行期间一直拿着写锁。改用 `sql.TxOptions{ReadOnly: true}` 开始它。
- **数据库用 `_txlock=deferred` 打开。** 先读后写的事务，在中间有别的请求写入时就会失败。从 `BEGIN` 起把整个事务重跑一遍，而不是只重跑失败的那条语句，更好的办法是不写 `_txlock`。
- **`busy_timeout` 是 0。** 这时只要别人拿着锁，写入就立刻失败。

这样判断：

```go
var e *sqlite.Error
if errors.As(err, &e) && e.Code() == sqlite.BUSY {
	// overload, or another process
}
```

驱动会把文件设成 WAL 模式：用 `_pragma=journal_mode(delete)` 的话，别的连接在读的时候写入没法提交，所以读也可能报 `database is locked`。驱动的 [database is locked](https://github.com/liustack/sqlite/blob/main/docs/database-is-locked.zh-CN.md) 对每种情况讲得更细。

### 拒绝重复 {#reject-a-duplicate}

比如两个访客不能预约同一个时段，表上有 `UNIQUE (doctor_slug, slot)`。让数据库用一条语句来决定。时段被占用时，`ON CONFLICT ... DO NOTHING` 不插入任何行，所以 `RETURNING` 不返回行，`Scan` 返回 `sql.ErrNoRows`。把它理解为「已被占用」。这是原子的，所以两个同时到达的请求不可能都成功：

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

约束失败时返回的是一个 `*sqlite.Error`，扩展结果码是 `sqlite.CONSTRAINT_UNIQUE`。在 `ON CONFLICT` 不适用的地方，比如 `UPDATE`，这样判断：

```go
var e *sqlite.Error
if errors.As(err, &e) && e.ExtendedCode() == sqlite.CONSTRAINT_UNIQUE {
	return tifa.Fields{"slot": "That slot is taken."}
}
```

为此要按名字导入驱动，写 `"github.com/liustack/sqlite"`，而不是用 `_`。

## 备份 {#back-it-up}

`tifa new` 建的应用，在你设置了选项 `db.backup` 之后，会把数据库的每次提交在大约一秒后复制到 Cloudflare R2、AWS S3 或其他 S3 存储。复制在应用内部进行，用的是驱动的 [`replica`](https://github.com/liustack/sqlite/blob/main/docs/replication.md) 包：不用另外安装或运行任何东西。写入从不等待上传，存储宕机也从不让写入失败。

### 用 Cloudflare R2 打开它 {#turn-it-on-with-cloudflare-r2}

1. 在 Cloudflare 控制台打开 **R2 object storage**，选择 **Create bucket**。给它起个名字，比如 `notes-backup`。
2. 在 R2 的 **Overview** 页面，选择 **API Tokens** 旁边的 **Manage**，然后选 **Create Account API token**。给它 **Object Read & Write** 权限，并限定在这个 bucket 上。复制 **Access Key ID** 和 **Secret Access Key**：secret 只显示一次。这个页面也会显示你账号的 S3 端点 `https://<account>.r2.cloudflarestorage.com`（[R2 API tokens](https://developers.cloudflare.com/r2/api/tokens/)）。
3. 在服务器上，先设置两个密钥，再设置 bucket 的 URL。每条命令都会询问值，然后重启应用（见[服务器上的设置和 secret](../build-and-deploy/deploy-operate.zh-CN.md#settings-and-secrets-on-the-server)）。设置了 `DB_BACKUP` 却没有密钥时，应用拒绝启动，所以顺序很重要：

   ```sh
   go tool tifa deploy env set AWS_ACCESS_KEY_ID
   go tool tifa deploy env set AWS_SECRET_ACCESS_KEY
   go tool tifa deploy env set DB_BACKUP   # s3://notes-backup/app.db?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto
   ```

   `env set` 从隐藏的提示、管道或者浏览器里的一个页面读取值，从不从参数读取，所以编程 agent 可以运行这些命令而看不到密钥。

bucket 后面的路径（上面的 `app.db`）是这份副本在 bucket 里的名字。一个应用写一个路径：想在自己的机器上试一试，就把这三行放进应用的 `.env`，用另一个路径，比如 `s3://notes-backup/dev.db?...`，永远不要用服务器用的那个路径。

设置了 `DB_BACKUP` 之后的第一次启动会上传整个数据库，从那以后只上传改动。后台出的问题，`go tool tifa deploy logs` 会显示出来，是带着错误的 `database backup` 行。

### 应用拿它做什么 {#what-the-app-does-with-it}

全部都在 `tifa new` 写出的 `db.go` 里的 `OpenDB`：

- **启动时**，`OpenDB` 打开数据库，马上开始复制，这时还没有任何写入，然后才运行迁移。新机器上 `db.path` 指向的文件不存在，数据库是新的、空的，复制会在 `OpenDB` 返回之前，把 bucket 里最新的状态恢复到它里面。bucket 是空的，说明这是第一次启动，应用就用一个空数据库继续。
- **运行时**，每次提交大约一秒后就在 bucket 里了。`replica.Sync(ctx, notes.DB)` 会等到目前为止提交的所有内容都到了那里，用在回答请求之前必须保存好的写入上。
- **停止时**，`OnShutdown` 关闭数据库，复制随之结束：它会花最多 10 秒上传剩下的内容。没能上传的，留在数据库旁边的文件夹 `app.db-replica` 里，下次启动时再上传。
- **后台的问题**，比如存储没有回应，会写进日志，是带着 `event` 的 `database backup` 行，比如带着错误的 `upload-failed`，级别是 ERROR。复制会自己再试。
- **命令和 `migrate`** 也调用 `OpenDB`，所以它们同样会开始复制。服务运行时，命令只是把自己的写入加进文件，由服务连同它自己的写入一起上传。服务停着时运行的命令，会在关闭数据库时上传自己的写入。

在 `tifa new` 有这些代码之前建的应用，需要加三处。在 `options.go` 里：

```go
DBBackup           = tifa.String("db.backup", "", "S3 URL to copy the database to, empty for none")
AWSAccessKeyID     = tifa.Secret("aws.access_key_id", "Access key ID of the S3 store of db.backup")
AWSSecretAccessKey = tifa.Secret("aws.secret_access_key", "Secret access key of the S3 store of db.backup")
```

密钥是应用的选项，而不只是环境变量，因为 Tifa 把 `.env` 当作设置来读，不会把它放进进程的环境。在 `db.go` 里：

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

在 `OpenDB` 里，在打开和迁移之间调用它。先跑的迁移会写数据库，复制就没法再往里恢复了：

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

`OnShutdown` 只需要 `notes.DB.Close()`。把 `*.db-replica/` 加进 `.gitignore`。在每个打开数据库的程序里都开始复制，就像 `OpenDB` 做的那样：一个不经过它就写这个文件的程序，比如 `sqlite3` shell，会让复制重新上传整个数据库。

如果应用报 `replica: ... was written before replica.Start` 后停止，说明在复制开始之前有东西写过数据库，比如先跑的迁移或测试。如果它报 `replica: the replica and the database went apart`（`replica.ErrDiverged`）后停止，见[本地数据库和 bucket 对不上](#the-local-database-and-the-bucket-went-apart)。

### 搬到新机器 {#move-to-a-new-machine}

配置好新服务器，在那里用 `tifa deploy env set` 设置同样的三个值，然后照常部署（见[部署](../build-and-deploy/deploy.zh-CN.md)）。新服务器上没有数据库文件，所以应用在第一次启动时、回答任何请求之前，恢复最新的副本。你最多丢掉旧机器消失前最后一秒左右的写入。

如果旧机器上的应用还在运行，先停掉它：它在关闭数据库时会把剩下的内容上传。两个应用写 bucket 里的同一个路径，会弄坏这份副本：第二个在被发现时会被拒绝，但不是每次都能发现。

### 撤销一次错误的部署 {#undo-a-bad-deploy}

假设一次在 UTC 10:42 的部署删错了行。数据库只会往前走：更早的状态不会再变成备份的最新状态。所以你把部署前一秒的状态复制到一个单独的文件，看一看，再把想要的行作为新的写入，写回正在运行的数据库。

复制要用一个小程序。把它放在应用里，作为 `restore/main.go`：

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

然后：

1. **找到时间。** `go tool tifa deploy status` 用每次部署的 UTC 时间给发布命名，比如 `20261124T104200Z`。选它的前一秒。
2. **把那个状态复制到一个新文件**，在你自己的机器上，用服务器用的那些值。这期间应用照常运行：

   ```sh
   export DB_BACKUP='s3://notes-backup/app.db?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto'
   export AWS_ACCESS_KEY_ID=<access key id>
   read -rs AWS_SECRET_ACCESS_KEY && export AWS_SECRET_ACCESS_KEY
   go run ./restore 2026-11-24T10:41:59Z before.db
   ```

   它会检查下载的每个文件，并在写出 `before.db` 之前运行 `PRAGMA integrity_check`，也从不写到一个已存在的文件上。在最近 30 分钟以内，它能精确到大约一秒。再往前，它通常落在你给的时间之前最多一分钟的状态上，因为更早的改动是按每分钟合并保存的。它至少能回到一天前。
3. **看一看它**，不改动它：`sqlite3 -readonly before.db 'SELECT count(*) FROM todos'`。这份副本是普通的数据库文件，任何 SQLite 工具都能查它。
4. **把行作为新的写入放回去**，经过应用，这样它们和其他写入一样会进入备份。把文件拷到服务器：`scp before.db tifa@<server>:/srv/tifa/notes/shared/`，再运行应用里一个用 `ATTACH` 读它的命令，下面这个会把数据库里缺少的待办放回去：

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

   它和服务并排运行，由服务上传它的写入（见[命令](commands.zh-CN.md)）。按你自己的表写这些语句：像上面那样放回被删的行，或者用 `before.todos` 里的值，用 `UPDATE` 改回被错误写入改掉的行。

应用一直在运行，你选的时间之后的所有写入都还在，好的写入也一样。

### 本地数据库和 bucket 对不上 {#the-local-database-and-the-bucket-went-apart}

数据库文件和 bucket 讲的不再是同一个故事时，应用会拒绝启动，报 `replica.ErrDiverged`。这会发生在：新机器上有东西先于应用写了数据库（比如另一个程序跑的迁移）、手动拷进来一个数据库文件、另一台机器往 bucket 里同一个路径写过。bucket 里的才算数，所以办法是删掉本地数据库，让应用恢复它。在应用里加一个命令，用 `replica.RemoveLocal` 来做：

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

然后：

1. **停掉应用**，这样就没有程序打开着数据库：

   ```sh
   ssh tifa@<server> systemctl --user stop tifa-notes.socket tifa-notes.service
   ```

2. **删掉本地数据库**：`go tool tifa deploy run remove-local`。它先检查备份能恢复、并且包含数据库的全部内容，然后才删掉数据库和它的 `-wal`、`-shm`。做不到时，它把它们挪进数据库旁边的一个文件夹 `app.db.removed-<time>` 并打印出来：什么都不会丢。
3. **启动应用。** 它找不到数据库，就恢复备份的最新状态：

   ```sh
   ssh tifa@<server> systemctl --user start tifa-notes.socket tifa-notes.service
   ```

### 在 R2 上花多少钱 {#what-it-costs-on-r2}

应用写入时，复制大约每秒上传一个文件，另外每分钟和每小时各合并一次。空闲的数据库什么都不上传。R2 把每次上传算作一次 Class A 操作：每月 100 万次免费，之后每 100 万次 4.50 美元。存储每月 10 GB 以内免费，下载免费（[R2 价格](https://developers.cloudflare.com/r2/pricing/)）。一个在 30 天的一个月里每一秒都有写入的数据库，大约上传 260 万次，每月约 7 美元。一个月里有写入的秒数加起来少于大约 11 天的数据库，留在免费额度内。想不管负载多大都留在免费额度内，就在 `StartBackup` 里给 `replica.Start` 的选项加上 `replica.SyncInterval(3 * time.Second)`：这样机器丢掉时，你最多丢大约 3 秒的写入，而不是 1 秒。这些数字来自驱动（[Replication](https://github.com/liustack/sqlite/blob/main/docs/replication.md#what-it-costs-on-r2)）。

### 一次性副本 {#a-one-off-copy}

想要数据库的一份单独副本时，比如在一次有风险的迁移之前，让 SQLite 来写一份。应用运行时复制 `app.db` 可能得到一份损坏的副本：

```go
_, err := notes.DB.ExecContext(ctx, `VACUUM INTO ?`, "/var/backups/notes/2026-11-04.db")
```

这个文件是一个完整的数据库，可以放心地搬出这台机器。目标文件已存在时，`VACUUM INTO` 会失败。

## 在临时数据库上测试 {#test-on-a-temporary-database}

测试替换这个变量（[项目结构](../start/structure.zh-CN.md#2-shared-resources-and-other-dependencies)）。`go test` 里设置保持默认值，所以测试在临时文件夹里打开它自己的数据库。把这个辅助函数放进一个小包里，让每个域都能用，并且只从测试文件里导入它：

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

测试数据库运行真实的迁移，所以一个有问题的迁移会让整个测试套件失败。`tifa new` 写的 `migrate_test.go` 还有两个测试：`TestSchema` 检查 `schema.sql`，`TestDropsSayWhy` 检查删除或改名的文件的第一行。

根包在它自己的测试里不能导入 `testdb`（这个导入会绕回来），所以它的测试自己带一个三行的辅助函数。路由代码用 `tifatest.NewCtx` 测试，见 [测试 Go 处理函数](../pages-and-data/testing-apps.zh-CN.md#testing-go-handlers)。

## 什么时候用 Postgres {#when-to-use-postgres}

只要应用是在一台机器上作为一个程序运行，就留在 SQLite 上。需要第二台服务器，或者你的主机提供托管备份而你想要它们时，就换到 Postgres。纯 Go 的驱动是 [pgx](https://github.com/jackc/pgx) 和它的 `database/sql` 适配器：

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

这篇指南里其他一切都保持原来的形状：一个在 `OnStart` 里打开的 `DB` 变量，一个放地址的选项（`db.url`，现在因为它含有密码，是一个 `tifa.Secret`，见 [发送邮件](email.zh-CN.md#settings)），通过 `database/sql` 做查询。变化的是：占位符是 `$1`、`$2`，pragma 没有了，`migrate` 给 goose 传 Postgres 的方言（[Postgres](#postgres)）。这时测试需要一个真正的 Postgres，所以通过一个设置给它们一个，没设置时就跳过。

会话可以保存在同一个数据库里：[会话](../pages-and-data/sessions.zh-CN.md#where-to-store-sessions)。
