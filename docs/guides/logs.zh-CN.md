---
summary: '在 Tifa 应用里用 log/slog 记日志：日志在哪里、`tifa dev`、格式、级别'
description: '在 tifa dev、服务器或容器里找到应用的日志，用 log/slog 加上自己的日志行，并选好日志格式和级别。'
audience: app
order: 11
translatedFrom: 8b04da66eda6
read_when:
  - '想找应用的日志，在 `tifa dev`、服务器或容器里'
  - '想知道 Tifa 自己记了什么，或者为什么一个请求没留下日志行'
  - '在路由、Load 或任务里记日志，或者选择日志的格式和级别'
  - '记录每个请求的路由、状态和耗时，或者关掉请求行、改请求行'
---

# 用 log/slog 记日志 {#logging-with-logslog}

Tifa 应用里的日志用 `log/slog`：Tifa 用它写自己的消息，你的代码用同一个 logger。在 `OnStart` 里调用一次 `slog.SetDefault`，就能改变所有日志的去向、格式和起始级别。构建出的程序给每个请求记一行，见[请求行](#the-request-line)，Tifa 自己没有日志级别的设置。在 `tifa dev` 下，应用会给每个请求写它自己的一行，见[日志](../build-and-deploy/dev-errors.zh-CN.md#log)。

## Tifa 记了什么 {#what-tifa-logs}

每条消息都以 `tifa:` 开头。字段就是这一行的 `slog` 属性。

- `ERROR` `tifa: request failed`，带 `method`、`path` 和 `err`：路由返回了错误，而应用没有 `OnError`。有 `OnError` 时，Tifa 对这个错误什么都不记，请在 `OnError` 里上报（见[钩子](../pages-and-data/hooks.zh-CN.md)）。
- `ERROR` `tifa: request failed after the response was written`，带 `method`、`path` 和 `err`：错误来得太晚，已经改不了响应。不管有没有 `OnError`，这一条都会记。
- `ERROR` 行：某个页面谁都渲染不出来（`a render failed and no request waits for it`、`the page with the error failed too`），会话写不进响应，以及 `tifa.SetSitemap` 里的错误（`SetSitemap: <kind>`）。
- `WARN` `tifa: refused a cross-site write`，带 `method`、`path`、`reason`、`origin`、`sec_fetch_site` 和 `host`。见[跨站写入](../build-and-deploy/headers-and-origins.zh-CN.md#cross-site-writes)。
- `WARN` `tifa: dropping a session`，带 `why`、`method` 和 `path`：请求里存下来的会话用不了（已过期、已损坏，或和读它的类型对不上），访客因此被退出登录。
- `WARN`，只记一次：登录请求走的是明文 HTTP，浏览器会丢掉 Secure cookie。
- 渲染产生的 `WARN` 和 `ERROR` 行（`tifa: ssr:`）：调用 `Intl` 时没有给 locale，以及你的代码读取了时间或随机数（见[`tifa dev` 里的警告](../pages-and-data/server-render.zh-CN.md#warnings-in-tifa-dev)），以及某个 VM 被替换了（带原因），是 `WARN`。某个 VM 的垃圾回收失败，或者 VM 没能替换，是 `ERROR`。
- 关于 HTTPS 的 `WARN` 和 `INFO` 行：拿到或加载了证书（`domain`、`valid_until`），证书还没有，以及 HTTPS 监听在回环地址上。
- `INFO` `tifa: listening on <address>`。它在 `OnStart` 返回之后才写，所以在 `OnStart` 里设置的 handler 能收到它。在 `tifa dev` 下，应用不打印这一行。
- `INFO` `request`，每个路由请求一行，见[请求行](#the-request-line)。
- 一次性的 `INFO` 提示：会话放在内存里，`sitemap.xml` 只列出没有参数的页面，以及 `content/` 里的某个页面发布了。

关于请求的行使用 `Context` 形式，所以读取请求 context 的 handler 能看到它。

## 在你的代码里记日志 {#logging-from-your-code}

用 `log/slog`，并传入请求的 context，这样读取它的 handler（比如取请求 ID 或 trace）就能拿到：

```go
func POST(c *tifa.Ctx) error {
	// ...
	slog.InfoContext(c.Context(), "order placed", "order", id, "total", total)
	return c.JSON(201, order)
}
```

`slog.WarnContext`、`slog.ErrorContext` 和 `slog.DebugContext` 用法相同。在请求之外，比如在 `OnStart` 或任务里，用 `slog.Info` 等。

## 格式和级别 {#format-and-level}

`OnStart` 里的 `slog.SetDefault` 同时设置 Tifa 和你的代码用的 handler。级别是 handler 的设置。这里它来自应用的一个选项（见[应用的选项](../build-and-deploy/config.zh-CN.md#options-of-the-app)），所以 `LOG_LEVEL=debug` 或 `--log-level debug` 不用重新构建就能改它。

`options.go`：

```go
var LogLevel = tifa.String("log.level", "info", "Log level: debug, info, warn or error")
```

`app/hooks.go` 导入根包，这里叫 `myapp`：

```go
func OnStart(ctx context.Context) error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(myapp.LogLevel)); err != nil {
		return fmt.Errorf("log.level: %w", err)
	}
	opts := &slog.HandlerOptions{Level: level}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, opts)))
	return nil
}
```

`slog.NewTextHandler` 写 `key=value` 的行，适合在终端里看。不调用 `SetDefault` 时，日志以文本形式写到 stderr，级别是 `INFO` 及以上。想在程序运行时改级别，就保留一个 `slog.LevelVar`，把 `&slog.HandlerOptions{Level: &levelVar}` 传给 handler，再在你自己的代码里调用 `levelVar.Set(...)`。

## 请求行 {#the-request-line}

构建出的程序在应用答完之后，给每个路由请求写一行 `INFO` 日志，走默认的 logger，带着请求的 context。它是 `request`，字段如下：

```text
time=2026-11-30T09:14:02.511Z level=INFO msg=request method=GET route=/projects/{projectId} status=200 duration=4.2ms bytes=18344
```

- `method` 是 HTTP 方法。
- `route` 是路由模板，比如 `/projects/{projectId}`，不是 URL，所以同一个页面的行会聚在一起，也不带 ID 和查询参数。没有路由匹配时（404），它是 URL 的路径。
- `status` 是应用写下的状态。连接在应答之前就断了时是 `0`。
- `duration` 是从请求开始到应答结束的时间。
- `bytes` 是应用写出的响应体大小，压缩之前的。

不是路由的请求没有这一行，和 Phoenix、Rails 在生产环境里不记静态文件一样：`/assets/` 下的浏览器包文件、`public` 文件夹里的文件、内置的 `/healthz` 和 `robots.txt`、浏览器自己对会话的检查，以及被 Tifa 用 403 拒绝的跨站写请求（它有自己的 `WARN` 行）。客户端导航用 `_tifa` 查询参数请求它的数据，`.p` 标记预加载。它们各自是一个请求，各有一行，所以行数不等于页面浏览数（见[钩子](../pages-and-data/hooks.zh-CN.md#setting-up-in-onstart)）。流，比如 server-sent events，在结束时才记一行，耗时是整个流的时间（见[流式输出](streaming.zh-CN.md)）。

在 `tifa dev` 下，应用写的是它自己的行，带 URL 和渲染记忆做了什么（见[日志](../build-and-deploy/dev-errors.zh-CN.md#log)）。

### 改这一行 {#changing-the-line}

这一行走 `slog.Default()`，所以在 `OnStart` 里调用 `slog.SetDefault` 就能设它的格式和去向，和 Tifa 的其他消息一样（见[格式和级别](#format-and-level)）。会从请求的 context 里取字段的 handler，比如请求 ID，也会把它加到这一行上。想丢掉或改写这一行，就在你的 handler 里按 `msg == "request"` 过滤。想要别的字段，比如路径或用户，就在 `OnStart` 里用 `tifa.SetHTTPHandler` 给应用包一层（见[钩子](../pages-and-data/hooks.zh-CN.md#setting-up-in-onstart)），在应用答完之后用方法和 `r.Pattern` 自己写一行。

### 关掉它 {#turning-it-off}

请求特别多的应用可能不想给每个请求记一行。在 `tifa.yaml` 里把 `server.request_log` 设为 `false`，或者用 `--server-request-log=false` 或 `SERVER_REQUEST_LOG=false`。这样程序就不记请求行，其他消息照旧。

## 日志去哪了 {#where-the-logs-go}

- **`tifa dev`**：终端。用 `--background` 时，所有输出进 `.tifa/dev.log`：用 `go tool tifa dev logs` 读，加 `-f` 跟随（见[日志](../build-and-deploy/dev-scripts.zh-CN.md#logs)）。
- **用 `tifa deploy` 设置的服务器**：stdout 和 stderr 进 systemd 的 journal。`go tool tifa deploy logs` 打印最后 100 行，`-n 500` 看更多，`-f` 看新的行。在服务器上，以用户 `tifa` 身份运行 `journalctl --user -u tifa-<app>` 效果一样（见[日志、状态和移除](../build-and-deploy/deploy-operate.zh-CN.md#logs-status-and-remove)）。
- **服务器保留多久**：这取决于服务器的 journald 配置，不归 Tifa 管。什么都不改时，journald 在 `/var/log/journal` 存在（比如 Ubuntu）时把日志存在磁盘上，不存在时存在内存里（`Storage=auto`），服务器重启后就没了。两种情况它都会自己设限：管磁盘用量的 `SystemMaxUse` 默认是文件系统的 10%，最多 4 GB，`SystemKeepFree` 默认让文件系统留出 15% 空闲，也最多 4 GB。两者取较小的，满了就删最旧的文件。管保留时间的 `MaxRetentionSec` 默认是关的，所以最旧一行有多旧，取决于应用写得多不多。`journalctl --disk-usage` 显示它现在占了多少。想少留一些，或者按时间留，就加一个文件，比如 `/etc/systemd/journald.conf.d/tifa.conf`，写 `[Journal]` 和 `SystemMaxUse=500M` 或 `MaxRetentionSec=2week`，再运行 `sudo systemctl restart systemd-journald`。`sudo journalctl --vacuum-time=2weeks` 会一次性清掉更早的。journal 属于整台服务器，所以 `tifa deploy` 不动它。
- **容器**：stdout 和 stderr。容器的运行时，比如 Docker 或 Kubernetes，会收集它们。把日志写到 stdout，就像[格式和级别](#format-and-level)的示例那样，不要写进容器里的文件。
