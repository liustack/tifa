---
summary: 'Tifa 应用的项目结构：根包、`app/hooks.go`、`app/` 下的领域、共享资源、包的导入和导入循环'
description: '决定类型、查询和数据库这类共享客户端放在 Go Web 应用的哪里，让导入只朝一个方向走，并解开导入循环。'
audience: app
order: 4
translatedFrom: 9b1b2840e393
read_when:
  - '新建 Tifa 应用'
  - '决定一个类型、一条查询、一个共享资源或 Redis 这样的客户端放在哪里'
  - '一个领域变大了，或者两个领域需要互相调用'
  - 'go 命令报告应用的包之间有导入循环'
  - 'hooks 需要某个领域的代码，比如后台任务的处理函数'
---

# 项目结构 {#project-structure}

这一篇讲项目结构：Tifa 应用里每个文件该放在哪里，以及怎样避免 Go 包互相导入、绕成一个圈。为什么这样组织，见 [理念](philosophy.zh-CN.md)。Tifa 读取的每个文件名和文件夹名，都列在一页里：[约定](../reference/conventions.zh-CN.md)。Tifa 自己内部是怎么工作的，见 [架构](../internals/architecture.md)。

一个应用分三部分，导入只有一个方向，从上往下：

- **最上层是 `app/hooks.go`**，负责把应用接起来：程序启动时打开整个应用共享的东西，接上各个域提供的东西，程序停止时把它们都关掉。它可以导入应用里的每一个包。
- **中间是各个域**，它们是 `app/` 下的文件夹，和显示它们的页面放在一起。
- **最下层是根包**，放整个应用共享的东西：选项、内容集合、数据库和其他客户端。它不导入 `app/` 里的任何东西，所以每个域都可以导入它。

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

`options.go`、`content.go`、`app/hooks.go` 和 `app/setup.ts` 是 Tifa 会读取的名字。根目录里的其他文件是 `tifa new` 写的，你也可以在旁边加自己的文件。

## 1. 域是 app/ 下的一个文件夹 {#1-a-domain-is-a-folder-under-app}

一个域住在 `app/` 下它自己的文件夹里，和显示它的页面放在一起。

- **代码放哪里。** 一个域在它的文件夹里有一个以它命名的文件：`app/projects/project.go` 里是 `package projects`。当一个域有列表页和每项一个页面时，它的代码放在列表文件夹（`orders/`）里，不放在单个条目的文件夹（`order+/`）里。列表文件夹不需要有页面：在 [examples/shop](../../examples/shop) 里，订单列在项目页面上，`orders/` 里有这个域，以及创建订单的 `POST`。
- **包名。** 字面的文件夹用它自己的名字（`projects`、`orders`）。参数文件夹用参数名（`project+` 里是 `package project`），和 [app.md](../pages-and-data/routing.zh-CN.md#urls-come-from-folders) 里一样。`app/` 本身是 `package app`：里面放首页的路由和 `hooks.go`。
- **页面使用域。** 同一个文件夹里的页面是同一个包，直接调用域。下面的页面则导入它：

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

- **测试和它们测的代码放在一起：** `order_test.go` 在 `order.go` 旁边。
- **组件和其他前端文件** 也可以放在 `app/` 下。对 Tifa 有意义的只有 `page.tsx`、`layout.tsx`、`layout_.tsx` 和 `app/setup.ts`，所以其他任何 `.tsx` 或 `.ts` 文件，比如共享组件，都是普通模块。把它放在用它的页面旁边，用相对路径导入：examples/shop 把 `product-card.tsx` 放在 `app/store/` 里。几个区域共用的组件可以放在 `app/` 旁边的文件夹里，比如 examples/shop 里的 `components/`。
- **根包里不放域的代码。** 数据库 schema 留在根目录：所有域的表构成一个数据库，迁移会在应用开始监听之前运行。每个域保留自己的查询。
- 不属于任何域、又被几个域使用的代码，比如格式化金额，放进以它做的事命名的单独的包里，比如模块根目录的 `money/`。它能导入什么，见下文。

### 导入的方向 {#which-way-imports-go}

Go 的规则：包不能依赖它自己。如果包 A 直接或通过别的包导入了 B，那么 B 就不能直接或通过别的包导入 A。go 命令会以 `import cycle not allowed` 停下。包放在哪里无所谓，要看的只是某个导入是否会绕回来。在 Tifa 应用里，这意味着：

- **`app/hooks.go` 什么都能导入。** 只有 Tifa 生成的程序会导入 `package app`。所以 hooks 可以导入根包和每一个域，在程序启动时调用某个域，把它接上。
- **每个包都可以导入根包。** 域为了 `DB`、选项和内容集合导入根包（`import "example.com/myapp"`，然后用 `myapp.DB`）。所以根包不导入 `app/` 里的任何东西：导入一个导入了根包的域，就会形成循环，构建会指出这一点。需要某个域的代码放进 `app/hooks.go` 或某个域里。
- **页面导入域**：`order+/` 里的订单页面导入上一级文件夹的 `orders`，项目布局导入 `projects`。页面也可以导入上层布局所在的包，用于 `tifa.Use(c, project.Layout)`。
- **一个域可以导入另一个不依赖它的域。** 在 examples/shop 里，`projects` 用 `orders.CountPending` 统计等待发货的订单，所以 `projects` 导入 `orders`，而 `orders` 不能导入 `projects`。文件夹可以导入它下面的、上面的或旁边的，只要没有东西绕回来。
- **域不能导入一个导入了它的页面。** `order+/` 导入 `orders`，所以 `orders` 不能导入 `order+/`。把两边都需要的东西留在域里。
- **包里的测试算作这个包。** `package orders` 里的测试不能导入 `projects`，因为 `projects` 导入了 `orders`（`import cycle not allowed in test`）。`package orders_test` 里的测试是一个独立的包，可以导入 `projects`。
- **像 `money/` 这样不导入任何域或页面的共享包，每个域都可以导入。** 完全不导入应用里任何包的共享包，应用里的每个包都可以导入，根包也可以。它每多一个导入，就关上一扇门：一旦它导入了某个域，那个域和这个域依赖的每个包，比如根包，就不能导入它了。一旦它导入了根包，根包就不能导入它。

当两个域互相需要时，把一个需要的东西挪进另一个，或者挪进一个新包，这个新包被两者导入、自己却不导入任何一个，这样导入就只有一个方向。

### 域变大的时候 {#when-a-domain-grows}

- 把它的代码拆成同一文件夹里的更多文件，每个主题一个：`order.go`、`shipping.go`、`refund.go`。它仍然是一个包。
- 有自己页面的部分变成下面的一个文件夹，里面放它的代码和页面，比如 `order+/refunds/`。一旦它导入了上面的域，上面的域就不能反过来导入它。

## 2. 共享资源和其他依赖 {#2-shared-resources-and-other-dependencies}

共享资源，比如数据库连接、缓存或邮件客户端，是根包里的一个文件：一个包级变量，加上打开和关闭它的函数。`app/hooks.go` 在 `OnStart` 里打开它，在 `OnShutdown` 里关闭它。任何地方的代码都直接使用它：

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

- **一个客户端一个文件。** Redis、队列或邮件客户端，各自在 `db.go` 旁边有一个文件，比如 `redis.go` 或 `mail.go`，里面是它的变量和打开、关闭它的函数。`OnStart` 按它们互相依赖的顺序打开，`OnShutdown` 按相反的顺序关闭，这样关掉之后就不会再有人用它。
- **客户端变大了，就给它一个自己的包**，放在模块根目录，用它做的事命名：`cache/`、`queue/`、`mail/`。它同样不导入 `app/` 里的任何东西，所以每个域都可以导入它，`app/hooks.go` 也像打开其他资源一样打开它。
- **不设放杂物的包。** 不要在根目录旁边放 `infra/`、`common/` 或 `middleware/` 这种什么都装的包。在 Go 里，中间件是一个 `func(http.Handler) http.Handler`，而路由的中间件就是 `app/hooks.go` 里的 `OnRequest`。
- **请求里的值**，比如已登录的用户，搭在标准 context 上：`OnRequest` 把 `c.WithContext(context.WithValue(...))` 传给 `next`，域提供一个带类型的 getter。
- **参数** 在只有部分调用者要传不同的值时就可以用。需要时钟、限制或客户端的函数，可以把它作为参数接收。
- **测试** 替换变量（`myapp.DB = openTestDB(t)`），或者把假的实现作为参数传入。接口要声明在使用它的包里，而且只有真的有两个实现时才声明，比如真实的和假的。路由代码用 `tifatest.NewCtx` 造的 Ctx 来测试，见 [测试 Go 处理函数](../pages-and-data/testing-apps.zh-CN.md#testing-go-handlers)。
- 不要在 `init()` 里做设置，也不要在包级变量初始化时读取资源。资源只有在 `OnStart` 运行之后才存在。

## 3. app/hooks.go 把应用接起来 {#3-apphooksgo-wires-the-app}

`app/hooks.go` 是唯一能看到整个应用的地方，所以接线的事都放在这里：

- **打开和关闭。** `OnStart` 按顺序打开根包里的共享资源，`OnShutdown` 按相反的顺序关闭它们。
- **接上各个域提供的东西。** 域提供的是普通函数，比如某个后台工作队列的处理函数，`OnStart` 调用 `startBackground()`，由它为每一个启动一个 worker。见[需要某个域的代码的任务](../guides/jobs.zh-CN.md#a-job-that-needs-code-of-a-domain)。
- **启动后台工作**，用它自己的 context，并且在 `OnShutdown` 里，在它用到的资源关闭之前把它停下。见[后台任务和定时任务（cron）](../guides/jobs.zh-CN.md)。
- **设置服务器**：日志处理器、会话存储、用 `tifa.SetHTTPHandler` 加的 `net/http` 中间件，还有 sitemap。见[在 OnStart 里设置](../pages-and-data/hooks.zh-CN.md#setting-up-in-onstart)。

hooks 本身，包括 `OnRequest`、`OnError` 和 `OnCommand`，见 [中间件、启动和优雅关闭](../pages-and-data/hooks.zh-CN.md)。JavaScript 一侧的设置见 [`app/setup.ts`](../pages-and-data/hooks.zh-CN.md#setupts)。
