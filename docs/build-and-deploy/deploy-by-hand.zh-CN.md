---
summary: '不用 `tifa deploy`，用 systemd 手动部署：为服务器构建、运行程序、重启时不丢请求、健康检查和指标'
description: '用自己的 systemd 服务或容器手动部署 Go 程序，重启时没有被拒绝的连接、被退出登录的访客，也没有缺脚本的页面。'
audience: app
order: 16
translatedFrom: a603a34e38a1
read_when:
  - '部署之后页面显示旧内容或缺少脚本'
  - '决定 Tifa 应用的 systemd 单元或 Dockerfile 需要什么'
  - '每次部署时访客的连接被拒绝，或者被登出'
  - '访客在你部署时一直开着一个页面，想知道浏览器会怎么做，或者出现带 `X-Tifa-Build` 的 409'
  - '给负载均衡、容器或 Kubernetes 加健康检查'
---

# 用 systemd 手动部署 {#deploy-manually-with-systemd}

用 systemd 手动部署 Tifa 程序的办法，不论放在容器里还是你自己的进程管理器下，也是 `tifa deploy` 在底层做的事。

## 为服务器构建 {#build-for-the-server}

服务端渲染引擎能在 linux 和 darwin 上运行（amd64 和 arm64），也能在 amd64 和 arm64 的 windows 上运行。在你的机器上或 CI 里设好目标再构建，然后把文件复制过去。不要在 1 GB VPS 这样的小服务器上构建：构建需要的内存比运行中的应用多，可能会内存不足。

```sh
GOOS=linux GOARCH=amd64 $(go tool -n tifa) build -o bin/myapp-linux
scp bin/myapp-linux server:/srv/myapp/myapp
```

`GOOS=linux go tool tifa build` 不行，原因见[为另一个系统构建](build.zh-CN.md#building-for-another-system)。程序里带有几种许可证下的代码，所以交给别人时，要把声明一起带上（见[随程序一起发布的声明](build.zh-CN.md#notices-to-ship-with-the-program)）。

## 运行它 {#run-it}

```sh
SERVER_ADDR=0.0.0.0:9527 ./myapp
```

- 每项设置都有一个参数和一个环境变量，程序还会读它工作文件夹里的 `.env` 文件和用 `-c` 指定的文件。[配置](config.zh-CN.md)说明哪个来源优先，[设置](../reference/settings.zh-CN.md)里有完整的列表。`./myapp config` 会打印每项设置的值和它的来源，`./myapp version` 打印版本。
- 通过 `PORT` 告诉程序端口的平台，比如 Cloud Run 或 Fly，不需要更多设置就能用（见 [PORT 和 HOST](config.zh-CN.md#port-and-host)）。
- 从它保存数据的文件夹里运行它。相对路径，比如 `tifa new` 模板的 `app.db`（设置 `db.path`），是相对工作目录解析的。请备份那个文件夹，或者在容器里把它挂载出来。
- SIGINT 和 SIGTERM 会让它优雅地停止：新连接停止，正在处理的请求有 `server.shutdown_timeout` 的时间来完成，然后 `OnShutdown` 运行。自己没有终点的流，比如 server-sent events，在监视 `tifa.ShuttingDown` 时会立刻返回（见[流式传输](../guides/streaming.zh-CN.md#when-the-program-stops)）。systemd 单元或容器只需要可执行文件、环境和一个可写的数据文件夹。
- `FROM scratch` 的容器能用。程序里带着它的渲染需要的时区数据。Kubernetes 用的 Dockerfile 和清单见[部署到 Kubernetes](kubernetes.zh-CN.md)。
- 用[性能](../reference/performance.zh-CN.md#sizing-a-machine)来给机器定规格。程序按它能用的 CPU 和内存来定 `ssr.vms`、`GOMEMLIMIT` 和 `GOMAXPROCS`，容器或 systemd 单元（`MemoryMax`）的限制也算在内。一台服务器上的两个应用，各自都按整台服务器来定：请给每个应用设 `GOMEMLIMIT` 和 `ssr.vms`（见 [Go 运行时的内存和 CPU](../reference/settings.zh-CN.md#memory-and-cpus-of-the-go-runtime)）。

## 重启而不丢请求 {#restart-without-dropping-requests}

重启会让程序停下，下一个程序在监听之前先预热最先的几个 VM，最多 4 个。在这期间到来的连接会被拒绝，除非 systemd 持有 socket：用 socket 激活时，systemd 监听端口，把 socket 交给程序，程序重启期间也保持它打开。系统接下来收下这期间到来的连接，由下一个程序回答它们。访客只是多等一会儿：在 M4 Mac 上，示例 shop 的程序启动时加载 10 个 VM 的话，启动后 0.42 秒回答了第一个页面，用 `ssr.vms: 1` 是 0.27 秒。现在启动时最多加载 4 个，在 4 核的 Linux 服务器上设 `ssr.vms: 32`，启动后 0.45 秒就回答了，而一开始就加载全部 32 个要 1.7 秒。构建之后的第一次启动，文件还不在系统缓存里，用了 0.79 秒。在装着 systemd 261 的 Linux 机器上，`systemctl restart` 运行期间，一个小应用每 10 毫秒收到的 300 个请求全部以 200 回答，最慢的用了 0.14 秒。

只有当会话保存在程序之外时，用户才会在重启之后保持登录。默认的存储在内存里，所以每次重启都会让所有人退出登录（见[会话存放在哪里](../pages-and-data/sessions.zh-CN.md#where-to-store-sessions)）。从 `tifa new` 得到的应用把它们放在自己的 SQLite 数据库里（`sessions.go`）。

两个单元，用于代理后面的应用，或者通过普通 HTTP 提供服务的应用：

```ini
# /etc/systemd/system/shop.socket
[Unit]
Description=Shop socket

[Socket]
ListenStream=0.0.0.0:9527

[Install]
WantedBy=sockets.target
```

```ini
# /etc/systemd/system/shop.service
[Unit]
Description=Shop
StartLimitIntervalSec=0
Requires=shop.socket
After=shop.socket

[Service]
User=shop
WorkingDirectory=/var/lib/shop
RuntimeDirectory=shop
RuntimeDirectoryMode=0700
Environment=SERVER_DEBUG_SOCKET=/run/shop/debug.sock
ExecStart=/srv/shop/shop
Restart=on-failure
RestartSec=2s

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now shop.socket shop.service
# each deploy: copy the new program, then
sudo systemctl restart shop.service
```

- 重启服务，不要重启 socket。重启或停止 `shop.socket` 会关掉端口。
- `StartLimitIntervalSec=0` 让 systemd 在程序一直失败时也不停地重启它。没有它，systemd 会在 10 秒内启动 5 次之后停手，把服务留在 failed 状态，于是一个能让程序反复崩溃的请求就能把站打停。`tifa deploy` 写的单元就是这样的。
- `shop.service` 也是启用的，所以程序在开机时就启动并预热，而不是等第一个访客。
- `RuntimeDirectory=shop` 为服务建 `/run/shop`，权限 `0700`，属于 `shop`，服务停止时删掉它。程序在那里打开它的[调试 socket](monitoring.zh-CN.md#reading-a-running-program-on-its-machine)：`sudo -u shop /srv/shop/shop stats --server-debug-socket /run/shop/debug.sock` 打印它的统计。不想打开就去掉这三行。
- 程序从 systemd 设置的 `LISTEN_PID`、`LISTEN_FDS` 和 `LISTEN_FDNAMES` 读取 socket，并把它们从自己的环境里去掉，所以它启动的程序看不到它们。这时不会监听 `server.addr`。日志行里写的是 `socket=systemd`。没有这些变量时，程序像以前一样自己监听。
- systemd 以 root 身份打开端口，所以 1024 以下的端口不需要 `setcap` 或 `AmbientCapabilities`。
- 用默认的 `server.shutdown_timeout`，一次停止最多需要大约 30 秒：10 秒给请求，再 10 秒给取消后仍在运行的请求，再 10 秒给 `OnShutdown`。systemd 等 90 秒（`TimeoutStopSec`）才杀掉程序。

开启 HTTPS 时，程序服务两个地址，每个 socket 用它的名字说明是哪一个。一个 socket 单元会给它所有的 socket 同一个名字，所以每个地址用一个单元：

```ini
# /etc/systemd/system/shop-https.socket
[Socket]
ListenStream=443
FileDescriptorName=server.addr
Service=shop.service

[Install]
WantedBy=sockets.target
```

```ini
# /etc/systemd/system/shop-http.socket
[Socket]
ListenStream=80
FileDescriptorName=server.http_addr
Service=shop.service

[Install]
WantedBy=sockets.target
```

在 `shop.service` 里，`Requires=` 和 `After=` 写出两个单元，`[Service]` 里加上 `Sockets=shop-https.socket shop-http.socket`。`server.addr` 可以不设：只有程序自己监听地址时，[HTTPS](https.zh-CN.md#https) 才要求设置它。名为 `server.addr` 或 `server.http_addr` 的 socket 服务那项设置，名字是别的或者没有名字的单个 socket 服务 `server.addr`。有多个时，必须分别命名为 `server.addr` 和 `server.http_addr`，没有开 HTTPS 却有给 `server.http_addr` 的 socket，会让程序报错停止。systemd 没有传入 socket 的地址，程序自己监听。

## 端口和 HTTPS {#ports-and-https}

- 程序可以自己从 Let's Encrypt 获取证书，也可以用你的：[HTTPS](https.zh-CN.md#https)。
- 80 和 443 端口在 Linux 上需要一项权限，或者用一个从高端口发布它们的容器：[1024 以下的端口](https.zh-CN.md#ports-below-1024)。
- 在终结 TLS 的 CDN 或代理后面，保持 HTTPS 关闭，并监听 `0.0.0.0:<port>`。

## 部署之后 {#after-a-deploy}

- 打开着页面的访客可以继续使用：下一次点击或处理函数调用会看到新构建，浏览器会把页面重新加载一次。见[部署期间打开的页面](#pages-open-while-you-deploy)。
- 如果你的 `OnRequest` 或 CDN 规则让 CDN 保存了带 `Cache` 的页面之外的页面，请在每次部署时清除它们。否则访客可能拿到脚本已经没了的旧页面。
- 保存带 `Cache` 页面的 CDN，在 `s-maxage` 到期之前会发出旧的 HTML，而那个 HTML 里写的脚本可能已经没了。用 `front: cloudflare` 时，只要有令牌或 cf 登录，`tifa deploy` 会替你清除这个主机名（见[清除 CDN 缓存](deploy-cloudflare.zh-CN.md#clearing-the-cdn-cache)）。没有它们时，旧页面会留到 `s-maxage` 到期，这是用 CDN 公认的代价。在别的 CDN 上，请在部署时清除这些页面。直接向程序请求的浏览器会立刻得到新页面。
- 程序的渲染记忆 memo 放在内存里，重启后从空的开始。

## 部署期间打开的页面 {#pages-open-while-you-deploy}

访客可以在你部署新版本时一直开着一个页面，这时页面来自旧构建，而服务器是新的。页面会把它渲染时用的构建，随它的数据请求（放在 `_tifa` 查询参数里）和处理函数调用（`X-Tifa-Build`）一起发送，服务器对别的构建回答 409。访客看到的是：

- 点击链接：浏览器重新加载当前页面，由新构建显示它。不管有多少个请求得到 409，都只重新加载一次。
- 调用处理函数：调用以状态 409 的 `TifaError` 失败，浏览器重新加载页面。调用在处理函数运行之前就被拒绝，也不会再次发送，因为新页面可能对它的输入有别的含义。访客在新页面上重新做一次。你自己的处理函数返回的 409 没有 `X-Tifa-Build` 头，什么也不会重新加载。没有这个头的调用（来自 curl 或别的程序）不会被检查。
- 加载代码：懒加载的路由或 `import()` 请求了新构建里已经没有的分块，浏览器重新加载页面（这是 Vite 的 `vite:preloadError`）。

每个构建只重新加载一次。当它带回来的页面仍然和服务器对不上时（缓存又把旧页面发出来就会这样），它不会重新加载第二次。数据请求带着 409 失败，由路由的 `ErrorBoundary` 显示它，调用把它抛出来，失败的 import 则交给路由的 `ErrorBoundary` 或导入它的代码。标签页把重新加载记在 `sessionStorage` 里，页面只有在写下标记并读回来之后才会重新加载。浏览器屏蔽存储，或者不保留写进去的内容时，页面不会重新加载：上面的失败照原样显示，带着 "the application was updated, reload the page" 这条消息，访客手动重新加载。无法被记住的重新加载，在构建一直对不上的期间可能会重复下去。

HTML 是旧的、而入口脚本已经没了的页面，页面自己没法修复：没有任何代码在运行。Tifa 发送页面时带 `Cache-Control: private, no-cache`，所以 CDN 不会保存它们，这种情况只会发生在你的 `OnRequest` 让 CDN 缓存页面的时候。那么请在部署时清除 CDN 里的这些页面。

## 健康检查和指标 {#health-checks-and-metrics}

每个程序都在 `/healthz` 回答健康检查。Tifa 没有指标路由：把你需要的作为 API 路由加上。

### 健康检查 {#health-check}

程序对 `GET` 和 `HEAD /healthz` 回答 200 和文本 `ok`。它只有在 `OnStart` 完成、VM 都加载好之后才监听，所以这个回答就说明它能提供服务。这个回答在 `OnRequest` 之前，所以把每个访客都送去登录页的守卫不会挡住检查。

应用在 `app/healthz/route.go` 的路由会代替它回答，和其他路由一样经过 `OnRequest`。想检查应用离了就没法工作的东西，比如[数据库指南](../guides/database.zh-CN.md)里的数据库，就写一个这样的路由，它挂了就回答 503。`tifa new` 会写好这个路由，默认应用和 `--empty` 都有：

```go
// app/healthz/route.go
package healthz

func GET(c *tifa.Ctx) error {
	if err := notes.DB.PingContext(c.Context()); err != nil {
		return tifa.Error{Status: 503, Message: "database unreachable"}
	}
	return c.Text(200, "ok")
}
```

- `tifa deploy` 在每次部署之后请求 `/healthz`，如果它在 `deploy.start_timeout`（不设置就是 30 秒）内没有以 200 到 299 之间的状态回答，就回滚（见[部署](deploy.zh-CN.md#deploy)）。
- 把负载均衡器、容器的 `HEALTHCHECK` 或 Kubernetes 探针指向 `/healthz`。第一个 200 就表示程序能渲染。被告知停止时，新连接会失败，检查就变红。
- 这个路由什么也不渲染，所以满了的渲染队列不会让它失败，繁忙的程序也不会因为忙而被重启。要看这一点，请看[指标](monitoring.zh-CN.md)里的 `Rejected`。

### 指标 {#metrics}

`tifa.Stats()` 返回 VM 池和渲染记忆 memo 的状态。每个计数是什么意思、哪个不对劲时该做什么，以及把它们写给 Prometheus 的路由，见[监控和 Prometheus 指标](monitoring.zh-CN.md)。
