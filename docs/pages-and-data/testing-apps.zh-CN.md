---
summary: '用 go test 测试 Go 处理函数和整个请求：tifatest.NewCtx、tifatest.Start、tifatest.Command、Load、OnRequest、渲染时钟'
description: '用普通的 go test 测试一个 Go 处理函数、一个 Load 函数，或带重定向的整个登录过程，不用手动启动服务器。'
audience: app
order: 14
translatedFrom: 7feb18e50cee
read_when:
  - '为 Load、布局函数、方法处理函数或 OnRequest 写 Go 测试'
  - '在 go test 里用 tifatest.Start 或 tifatest.StartPages 测试一次完整的请求，比如登录后跟随重定向'
  - '用 tifatest.Command 测试应用在 OnCommand 里加的命令'
  - '`tifatest.Start` 失败，报错提到 `.tifa/tifaapp` 或 `.tifa/dist`'
  - '`tifatest.StartPages` 失败，因为页面读了时间，或者它的数据变了而页面没变'
  - '测试需要在渲染里使用固定的时间，用 `tifa.WithRenderClock`'
---

# 测试 Go 处理函数 {#testing-go-handlers}

Go 处理函数、`Load` 函数和整个请求，都用普通的 `go test` 来测，测试和代码放在一起，有两种方式。测试单个函数时，用 `tifatest.NewCtx` 造一个 `Ctx`，去调用 `Load`、方法处理函数或 `OnRequest`。测试整个请求时，用 `tifatest.Start` 启动应用，再给它发 HTTP 请求，这样就能登录、提交表单、跟着重定向走并读取页面。页面的组件和浏览器里的页面见[测试 React 页面](testing-pages.zh-CN.md)。

## 测试一个函数 {#testing-a-function}

`Load`、`Layout`、方法处理函数和 `OnRequest` 都是普通的 Go 函数。`tifatest.NewCtx(t, r)` 把一个 `httptest` 请求变成函数需要的 `*tifa.Ctx`，并返回记录函数写出内容的 recorder：

```go
// app/projects/project+/orders/order+/route_test.go
func TestLoad(t *testing.T) {
	r := httptest.NewRequest("GET", "/projects/studio/orders/SH-1041", nil)
	r.Pattern = "/projects/{project}/orders/{order}"
	r.SetPathValue("project", "studio")
	r.SetPathValue("order", "SH-1041")
	c, _ := tifatest.NewCtx(t, r)
	o, err := tifa.Use(c, Load)
	// check o and err
}
```

这测的是函数本身，不是 HTTP 响应。检查函数的返回值：值和错误。只有服务器会解码输入、运行 `Validate`、把结果变成 JSON 或 204、把错误变成 404、422、重定向或对 `OnError` 的调用，并响应导航数据请求。返回的值或错误不会写进 recorder：函数自己什么都没写时，recorder 保持为空的 200。要检查 HTTP 响应，请 [测试整个请求](#testing-a-whole-request)。

- 路径参数就是 `c.Param` 读到的内容：用 `r.SetPathValue` 设置解码后的值。`c.Pattern()` 是调用 `NewCtx` 时的 `r.Pattern`，`c.Path()` 是请求 URL 转义后的路径，所以要测试语言前缀，就把它写进请求的路径里（`/en-US/store`）。在 `tifatest.Start` 下，Ctx 由服务器构建，`c.Path()` 和真实请求里一样。
- 只接收 Ctx 的 `Load` 或 `Layout`，用 `tifa.Use(c, Load)` 运行。它按服务器的规则运行它们：每个请求一次，写响应体会失败。在 `Load` 里对某个布局调用 `tifa.Use`，会为同一个请求运行那个布局。只有函数用 `tifa.Use` 要求的布局才会运行。
- 接收查询参数的 `Load`，`func Load(c *tifa.Ctx, q Filter) (T, error)`，直接用结构体调用：`Load(c, Filter{Sort: "price", Page: 2})`。结构体就是你传进去的值，所以不会解码任何东西，也不会读查询字符串。不合法的值会不会得到 400，要用整个请求的测试来看，比如 `GET /products?page=abc`。
- 直接调用方法处理函数：`POST(c)`，或带类型输入的 `POST(c, in)`。输入就是你传的那个值，所以要单独测试 `Validate`，如果 `Validate` 会改动输入，就传改动之后的输入。
- 要重定向的函数会返回 `tifa.Redirect` 的错误。用 `errors.As` 来测：`var r *tifa.RedirectError; if !errors.As(err, &r) || r.URL != "/login" || r.Status != http.StatusSeeOther { t.Fatalf("got %v", err) }`。`tifatest` 没有为此提供辅助函数，因为这就是普通的 Go。
- 直接调用 `OnRequest`，给 `next` 传一个闭包：`OnRequest(c, func(c *tifa.Ctx) error { got = c.Context(); return nil })`。闭包代替路由，所以它既不会恢复 panic，也不会写结果。
- 请求体上限是默认的 `server.body_limit`，1 MiB，除非 `c.SetBodyLimit` 改了它。`c.SetReadTimeout` 什么都不做，因为测试没有连接。测试结束时会删除请求的 multipart 文件。
- `tifatest.File(t, "sea.png", data)` 给出一个上传文件的 `*multipart.FileHeader`，用于传给处理函数的输入，或用 `Validate` 检查。它的 `Content-Type` 跟随名字的扩展名。它的临时文件在测试结束时删除。
- 等函数返回之后再读 recorder，并且每个请求都新建一个 `NewCtx`：`rec.Result()` 会保留它第一次被调用时看到的头。
- `tifa build` 不读 `_test.go` 文件，所以测试可以放在 `app/` 下的任何文件夹里。

## 测试整个请求 {#testing-a-whole-request}

`tifatest.Start(t, tifaapp.App)` 在测试里运行应用，并返回一个 `*httptest.Server`。`tifaapp` 是 `.tifa/tifaapp` 这个包，由 `tifa check`、`tifa build` 和 `tifa dev` 生成：应用的路由、布局、hooks 和选项，和程序实际提供服务时一样。它导入每个路由包，所以要从一个独立的包里导入它，包名是文件夹名加 `_test`（`package login_test`）。下面取自 shop 的 `app/login/request_test.go`：

```go
package login_test

import (
	"strings"
	"testing"

	"github.com/liustack/tifa/examples/shop"
	"github.com/liustack/tifa/examples/shop/.tifa/tifaapp"
	"github.com/liustack/tifa/tifatest"
)

func TestSignInLeadsBackToTheWorkbench(t *testing.T) {
	srv := tifatest.Start(t, tifaapp.App)
	client := srv.Client()

	res, _ := client.Get(srv.URL + "/projects/studio/stats")
	// 302 to /login?next=%2Fprojects%2Fstudio%2Fstats

	body := `{"email":"` + shop.DemoEmail + `","password":"` + shop.DemoPassword + `","next":"/projects/studio/stats"}`
	res, _ = client.Post(srv.URL+"/login", "application/json", strings.NewReader(body))
	// 303 to /projects/studio/stats, and the client keeps the session cookie

	res, _ = client.Get(srv.URL + "/projects/studio/stats")
	// 200, with the data of the page
}
```

- 程序运行的一切都参与其中：带着测试 context 的 `OnStart`、`OnRequest`、解码输入、`Validate` 和它的 422、会话、重定向和 `OnError`。测试结束时，服务器会等正在处理的请求完成，并运行 `OnShutdown`。
- `srv.Client()` 信任服务器的证书，保留服务器设置的 cookie，并且不跟随重定向，所以测试能看到每个 3xx 和它的 `Location`。
- 服务器在本机上监听 HTTPS。Tifa 的设置就是程序的设置，来自默认值和 `tifa.yaml`，只有地址和 HTTPS 例外。应用的选项保持默认值，因为命令行参数和环境变量到不了测试里：测试需要别的值时，在 `Start` 之前设置变量。
- 应用在这个测试的一个空文件夹（`t.TempDir()`）里运行，测试结束之前它就是当前目录。像默认的 `app.db` 这样的相对路径，每个测试都是一个新文件，永远不会落在包的文件夹里。测试自己要用的、相对于包的路径，比如 `testdata/` 或 `package.json` 所在的文件夹，要在 `Start` 之前用 `filepath.Abs` 取得。
- 没有前端时，页面把它的 `Load` 和 `Layout` 函数的结果按路由 ID 用 JSON 作为响应：`{"app/layout": …, "app/projects/project+/stats/route": …}`。方法处理函数的响应和在程序里一样。
- 大于 2^53 的数字只在页面读取它的地方才会被拒绝（见 [Go 到 TypeScript 的类型](../reference/json.zh-CN.md)）。用 `Start` 时，`Load` 的响应按页面的规则检查，而处理函数只有在请求设置了 `X-Tifa-Call: 1` 头时才检查，页面生成的函数就是这样做的。要确认一个结果完整地到达浏览器，就带着这个头向处理函数 POST，期望得到 200 和那个字符串。用 `StartPages` 的测试会得到针对页面的检查。
- 每次 `Start` 都新建一个服务器，带着它自己的会话，除非 `OnStart` 设置了存储。每个测试二进制同一时间只有一个应用，因为会话存储、`SetHTTPHandler` 和内容都属于进程，所以调用 `Start` 的测试不能调用 `t.Parallel`。
- 当 `.tifa/tifaapp` 是用和现在代码不同的路由生成的，`Start` 会让测试失败。请再运行一次 `go tool tifa check`，或者让 `tifa dev` 一直运行。在全新的检出里 `.tifa` 不存在，在 `tifa check` 写出它之前，`go vet`、`go test` 和 `go mod tidy` 都会因为这个导入而失败。`tifa check` 在运行 `go vet` 和 `go test` 之前先生成，所以它不需要先做任何事。

`tifatest.StartPages(t, tifaapp.App)` 还会把页面渲染成 HTML，用的是 `tifa build` 或 `tifa dev` 写到 `.tifa/dist` 的前端，并提供它的脚本、样式表和公开文件。`tifa check` 不打包，所以在这类测试之前要运行 `tifa build`，或者让 `tifa dev` 一直运行。`tifa dev` 默认不写 SSR 包（见 [runner 还是 bundle](../build-and-deploy/dev.zh-CN.md#runner-or-bundle)）：这时页面通过运行中的 `tifa dev` 渲染，测试期间它要一直运行，它停了之后 `StartPages` 会失败并提示运行 `tifa build`。用 `dev.ssr: bundle` 时，它写出的包在它停了之后仍然可用。`.tifa/dist` 不存在时，以及前端所用的某个文件在构建之后又改过时，`StartPages` 都会让测试失败：它会指出这些文件，比如页面、组件、样式表、`package.json`、锁文件或 Vite 配置。不管 `ssr.vms` 设成多少，页面都在两个 VM 上渲染，测试二进制里永远不会有更多。第一个 `StartPages` 会启动它们，这要花一点时间。之后构建相同的测试直接使用它们，构建不同的则关掉它们，再启动两个新的。

`tifatest.Command(t, tifaapp.App, "seed", "--count", "3")` 运行应用在 `OnCommand` 里加的一个命令，方式和程序一样，只是不跑 `OnStart`，并返回它写出的内容和它的错误：见[测试](../guides/commands.zh-CN.md#test-it)。

### StartPages 检查什么 {#what-startpages-checks}

对[复用渲染好的页面（渲染记忆 memo）](../reference/memo.zh-CN.md) 会保存的每个页面（状态 200，没有 `Memo = false`，也没有渲染时钟），`StartPages` 做两项和 `tifa dev` 类似的检查，其中一项发现问题时用 `t.Errorf` 让测试失败，每个路由一次：

- **HTML 里的时间和随机数。** 它把页面再渲染一次，时钟拨快 36 小时。两次结果不同，说明某个组件在服务器渲染时读了时间或随机数：memo 会把这个值给后来的访客，浏览器也会水合出另一个页面。失败信息给出两次渲染分开的位置，以及你代码里读时间或随机数的位置。读了但 HTML 没变的不算失败：测试用 `t.Logf` 记下它们，`go test -v` 会打印出来。
- **每次请求都变的数据。** 它把这次请求的 `Load` 和 `Layout` 函数再运行一次，用两份结果各渲染一次。数据不同而页面显示得一样时，失败信息列出不同的字段和它们前后的值。改法见[每次请求都变的数据](../reference/memo.zh-CN.md#data-that-changes-on-every-request)。

所以在 `StartPages` 下，这类页面的 `Load` 和 `Layout` 函数每个请求运行两次。它们必须只读，在程序里一个 `Load` 也可能为一次访问运行不止一次：一个写数据、给访问计数或从队列里取东西的 `Load` 会做两次。请求接着用第一次运行的响应头和 cookie。第二次运行失败的 `Load` 会让测试失败。

## 渲染时钟 {#render-clock}

在 `OnRequest` 里通过 context 设置时钟，或者在测试里给 `httptest` 请求同样的 context：

```go
at := time.Date(2026, 10, 22, 12, 0, 0, 123456789, time.UTC)
ctx := tifa.WithRenderClock(c.Context(), func() time.Time { return at })
return next(c.WithContext(ctx))
```

Date 和 Intl 向下取整到毫秒，Temporal 保留纳秒。这个时钟覆盖整个渲染，包括 promise 和 queueMicrotask，并在 VM 复用或替换之前清除。传 nil 可以恢复实时时钟。回调不能阻塞，并且在多次渲染共用它时必须能安全地被并发调用。它不改变 Go 的 time.Now、超时或浏览器的时钟。

没有 `WithRenderClock` 时，时钟保持实时。如果渲染还用了随机数或外部数据，固定时钟也不能让渲染可重复。

模块的顶层代码在 VM 预热时运行，那是在请求之前，用的是实时时钟。在那里取到的时间值不会重新计算。在模块加载时保存下来的 Date.now 函数、Temporal.Now 方法或 Intl formatter，在渲染期间被调用时，读的是当前这次渲染的时钟。

时钟不是缓存键，所以带时钟的请求会跳过渲染记忆 memo 和共享渲染，也没有 ETag：它总是用自己的时钟渲染。要显示的时间请从 `Load` 返回，这样 SSR、缓存和浏览器水合用的是同样的数据。`tifatest.NewCtx` 保留请求的 context，但自己不运行 SSR。要测试传递这个 context 的中间件，就用闭包作为 `next` 来调用 `OnRequest`，要检查完整渲染出来的 HTML，就用 `tifatest.StartPages`。
