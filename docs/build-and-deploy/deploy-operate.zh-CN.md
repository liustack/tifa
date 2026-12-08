---
summary: '管理已部署的应用：`tifa deploy env`、没有终端时设置密钥、`logs`、`status` 和它的检查、`stats`、`run`、`remove`，以及应用在服务器上把文件放在哪里'
description: '设置密钥、看日志、确认在跑哪个版本、是否健康，线上出问题时找到该改的那项设置。'
audience: app
order: 15
translatedFrom: b2752125a712
read_when:
  - '用 tifa deploy env 设置已部署应用 .env 里的密钥或设置'
  - 'agent 运行 tifa deploy env set，或带 --cache-purge-token 的 tifa deploy setup，浏览器里打开了一个页面用来输入密钥'
  - '读取已部署应用的日志、检查哪个版本在运行以及它是否健康，或者用 tifa deploy logs、status 或 remove 把应用从服务器、Cloudflare 和 GitHub 上拿掉'
  - '线上站点出了问题，想用 tifa deploy status 或 stats 知道是 Tifa 的哪一部分造成的、该改哪个设置'
  - '用 tifa deploy run 在服务器上运行应用的命令，比如只改一次数据的命令'
  - '一台服务器上放多个应用，或者找已部署应用的日志、.env 或数据'
---

# 管理已部署的应用 {#run-a-deployed-app}

设置密钥，读日志，查看运行的是哪个版本，运行应用的命令，把应用从服务器上拿掉，以及找到应用在服务器上的文件。

放在几台服务器上的应用，每个命令都作用于每台服务器，只有两个例外：`run` 去第一台，`logs -f` 跟着你用 `--host` 指定的那一台。见[其他命令](deploy-several-servers.zh-CN.md#the-other-commands)。

## 服务器上的设置和 secret {#settings-and-secrets-on-the-server}

```sh
printf %s "$VALUE" | go tool tifa deploy env set API_KEY   # or on a terminal for a hidden prompt, or else a page
go tool tifa deploy env unset API_KEY
go tool tifa deploy env list                               # names only
```

这些命令通过 ssh 以 `tifa` 身份编辑 `/srv/tifa/<app>/shared/.env`，也就是应用从它运行所在文件夹里读的那个文件（见 [.env](config.zh-CN.md#env)）。值在终端里从隐藏的提示读取，否则从标准输入的管道或文件读取（空的输入会把值设为空），从不从参数读取，所以它不会出现在你的 shell 历史和进程列表里。什么也不会打印值。文件保持 600 权限，你的其他行和注释保持原样。改动之后，应用通过它的 socket 重启，并且必须通过部署的健康检查。如果没通过，旧文件会恢复，应用再重启一次，命令会说明这一点，并以 1 退出。这个文件只作为配置被应用读取：它不会放进进程或 systemd 的环境里，所以服务器上的每个应用保留它自己的。

没有终端、管道或文件时，比如编码 agent 通常给的 `/dev/null`，`env set` 会在一个页面上询问（见下）。

要关掉 [setup 写进 `.env`](deploy-setup.zh-CN.md#the-settings-setup-writes-into-env) 的某项设置，删掉那一行就行：`go tool tifa deploy env unset SSR_MEMO_DISK` 关掉渲染缓存的磁盘层，`env unset SERVER_DEBUG_SOCKET` 关掉调试 socket。`tifa.yaml` 也设了同一个键时，要么在那里也删掉，要么在 `.env` 里把它设成空值，`.env` 优先：`printf '' | go tool tifa deploy env set SSR_MEMO_DISK`。

`env set` 会拒绝那台服务器上应用的单元已经设了的名字，因为单元里的变量会盖过 `.env`，写这一行什么也改变不了。它在问值之前先读单元，不做任何改动，并说出该改什么：

- `SERVER_ADDR`：应用监听在哪里，由 `tifa.yaml` 里的 `deploy.front` 决定，`front: external` 时还有 `server.addr`。
- 应用自己做 HTTPS 时（`front: none` 且 `site.url` 里有域名），`SERVER_HTTP_ADDR`，证书来自 Let's Encrypt 时还有 `SERVER_TLS_DOMAINS` 和 `SERVER_TLS_CACHE`，用你自己的证书时还有 `SERVER_TLS_CERT` 和 `SERVER_TLS_KEY`：HTTPS 来自 `site.url`，你自己的证书来自你机器上的 `TIFA_DEPLOY_TLS_CERT` 和 `TIFA_DEPLOY_TLS_KEY`（见[你自己的证书](deploy-setup.zh-CN.md#the-app-serves-visitors-itself)）。
- `SERVER_DEBUG_SOCKET`，旧版 setup 写的服务单元还设着它时：先运行 `go tool tifa deploy setup`，它会把这项设置挪进 `.env`。

改完之后运行 `go tool tifa deploy setup`。这些名字仍然可以 `env unset`，用来清掉以前留下的行。

`tifa.yaml` 和服务器上的 `.env` 设了同一项设置时（比如 `ssr.memo_disk` 和 `SSR_MEMO_DISK`），每次 `tifa deploy` 都会给出警告：服务器上以 `.env` 里的那一行为准。想用 `tifa.yaml` 的值，就用 `env unset` 删掉那一行。部署只读 `.env` 里的名字，从不读值。

## 没有终端时的 secret {#secrets-without-a-terminal}

编码 agent 在没有终端的情况下运行命令，而 secret 不该经过它：不经过它的聊天、它的输入和它的输出。所以 Tifa 在你浏览器里的一个页面上请你输入 secret：

- `tifa deploy env set NAME`，当它的标准输入既不是终端，也不是管道或文件时。
- `tifa deploy setup --cache-purge-token`，加了 `--yes` 也一样。这个参数就是请求：没有它时，没有终端的 setup 会把令牌列在你要做的事里，附上命令，并且从不等待。

Tifa 打开页面并打印它的 URL，`http://127.0.0.1:<port>/<code>`，这样没有浏览器打开时，agent 可以把它转告你。页面说明需要什么，并链接到你去哪里创建它。页面只在这台机器上监听，只在 URL 里那个随机码处回答，只接收一个值，然后关闭。10 分钟内没有人提交时，命令以错误停止：再运行一次，得到新的页面。

## 日志、状态和移除 {#logs-status-and-remove}

```sh
go tool tifa deploy logs        # the last 100 lines of the log, -n 500 for more
go tool tifa deploy logs -f     # and then the new ones, until Ctrl-C
go tool tifa deploy status
go tool tifa deploy status --all   # every server of ~/.tifa/config.yaml, once
go tool tifa deploy status --json  # this app, as JSON
go tool tifa deploy stats          # what the program says about itself, --json for an agent
go tool tifa deploy remove
```

它们通过 ssh 以 `tifa` 身份登录，找服务器的方式和 `tifa deploy` 一样。

`logs` 打印 `tifa-<app>.service` 和 `tifa-<app>.socket` 的 journal：应用打印了什么，以及 systemd 说了它什么，比如一次启动、退出或失败。journald 把 journal 保存在磁盘上时（Ubuntu 和 Debian 的默认做法），这些行保存在用户 `tifa` 的 journal 文件里。journal 只保存在内存里的服务器，会让 `tifa` 看不到任何行。应用记什么日志、格式和级别怎么设、journald 把这些行保留多久，见[用 log/slog 记日志](../guides/logs.zh-CN.md)。

`status` 打印正在运行的发布和它的提交、保留的其他发布和它们各自有没有通过健康检查、服务从什么时候开始运行、`GET /healthz` 现在的回答、程序的内存，以及根据程序对自己的说法做的[检查](#what-the-program-says-about-itself)：

```
shop on vps, port 9527
  release  20261120T120000Z  commit ccc333        passed its health check
  kept     20261120T110000Z  commit bbb222-dirty  failed its health check
           20261120T100000Z  commit aaa111        passed its health check
  service  active since 2026-11-20 12:00:05 UTC, 2h3m ago
  health   GET /healthz answered 200
  memory   38.7 MB
  checks   nothing to change (render memo, render queue, VMs, Go memory)
```

它只在服务运行时才请求 `/healthz`，因为向 socket 发请求会把它启动起来。

`status --all` 不需要应用的检出目录。它对 `~/.tifa/config.yaml` 里的每台服务器看一次，并打印每台的系统、CPU 数、内存、磁盘、运行时长和负载，然后是用户 `tifa` 在这台服务器上的每个应用，从另一台机器设置的应用也算。每个应用显示发布和它的提交、有没有通过健康检查、服务，以及 systemd 自己重启过它几次、`GET /healthz` 现在的回答和程序的内存。没有发布的应用会说它还没部署。

```
vps
  system    Ubuntu 24.04.1 LTS, x86_64, 2 CPUs
  memory    2.1 GB total, 1.0 GB available
  disk      12.3 GB used of 25.0 GB (49%)
  uptime    up 12d 6h, load 0.10 0.20 0.30

  shop
    release   20261120T120000Z  commit ccc333  passed its health check
    service   active since 2026-11-20 12:00:05 UTC, 2h3m ago, 0 restarts
    health    GET /healthz answered 200
    memory    38.7 MB

Only the servers this machine has set up or deployed to, the ones in ~/.tifa/config.yaml, are shown.
```

- 服务器并行询问，按文件里的顺序打印，一台服务器上的应用按名字排序。不回答的服务器会打印它的错误，其他服务器照常打印。现在回答自己是另一台机器的主机，会被报告成这样，它的应用不显示。
- 每台服务器都回答，而且每个已部署的应用都在运行并通过健康检查时，退出状态是 0。否则会先打印全部内容，再以 1 退出，错误信息会说有几台服务器没能检查、有几个应用状态不好。脚本或 agent 可以依赖这一点。
- `--json` 把同样的内容作为一个 JSON 文档打印到 stdout：一个服务器列表。每台服务器有 `name`、`id`、`host`、`reached`、`error`（没连上时）和 `apps`，连上时还有 `facts`：`os`、`arch`、`cpus`、`memoryTotalKiB`、`memoryAvailableKiB`、`diskTotalKiB`、`diskUsedKiB`（`tifa` 的家目录所在的磁盘）、`uptimeSeconds`、`load1`、`load5` 和 `load15`。服务器没说的数字是 0。每个应用有 `name`、`host`、`deployed`、`release`、`commit`、`checkPassed`、`service`、`activeSince`、`restarts`、`health`（`GET /healthz` 的状态码，服务没运行时为空，没有回答时为 `000`）、`memoryKiB`、`ok` 和 `error`。
- 它只看某一个时刻，不是监控：不刷新、不报警、不留历史。它只覆盖那个文件里的服务器，也就是这台机器设置过或部署过的服务器。要报警，请用服务器之外的探测，比如 UptimeRobot 或 Cloudflare 的健康检查，因为服务器上的探测会和服务器一起挂掉。程序自己在做什么，它的渲染和渲染记忆 memo，见[监控和 Prometheus 指标](monitoring.zh-CN.md)。
- `--all` 不接受 `--host` 和 `--dir`。

不带 `--all` 的 `status --json` 为当前文件夹的应用打印一个 JSON 对象，给脚本或 agent 用。它有上面应用的那些字段（`name`、`host`、`deployed`、`release`、`commit`、`checkPassed`、`service`、`activeSince`、`restarts`、`health`、`memoryKiB` 和 `ok`），还有它问的那台服务器 `server`（有 `host`，主机来自 `~/.tifa/config.yaml` 时还有 `name` 和 `id`），`releases`：保留的发布，当前的排第一，其余从新到旧，每个有 `id`、`commit` 和 `checkPassed`，以及 `checks`，见[程序对自己的说法](#what-the-program-says-about-itself)。退出方式和文字版一样：应用不在服务器上或连不上服务器时报错，其余都是 0，服务停了也是 0，所以要看 `ok`。

```json
{
  "name": "shop",
  "host": "vps",
  "deployed": true,
  "release": "20261120T120000Z",
  "commit": "ccc333",
  "checkPassed": true,
  "service": "active",
  "activeSince": "Fri 2026-11-20 12:00:05 UTC",
  "restarts": 0,
  "health": "200",
  "memoryKiB": 39630,
  "ok": true,
  "server": {"name": "vps", "id": "vps-1a2b3c4d", "host": "vps"},
  "releases": [
    {"id": "20261120T120000Z", "commit": "ccc333", "checkPassed": true},
    {"id": "20261120T110000Z", "commit": "bbb222-dirty", "checkPassed": false}
  ],
  "checks": {"read": true, "found": []}
}
```

`remove` 把应用从服务器上拿掉，收回 Tifa 为它做的东西，别的不动：

- 用 `front: nginx` 时：以 root 删除应用在 nginx 里的站点（重新加载之前先 `nginx -t`）、它在 certbot 里的证书，以及最后一个用这个 nginx 的应用被删时，还有 nginx、certbot（setup 安装过的话）、它们的配置、`/etc/tifa/nginx` 和注释为 `tifa nginx front` 的 ufw 规则（见[在 nginx 后面](deploy-proxy.zh-CN.md#behind-nginx)）。站点拿不掉时，证书和 nginx 都留着。其他应用继续回答。
- 在服务器上，以 `tifa` 身份：它停止并禁用 `tifa-<app>.socket`、`tifa-<app>-http.socket` 和 `.service`，删除它们的单元文件和 `/srv/tifa/<app>`，包括它的发布、`shared/.env`、`shared/` 里的数据、`certs/` 里的证书和 `deploys.log`。想保留数据的话，请先复制出来。对自己接待访客的应用，还以 root 删除 `/etc/sysctl.d/60-tifa-ports.conf`，用户能打开的最小端口改回原来的值，有 ufw 时还删掉 setup 加的、带注释 `tifa <app>` 的规则，计划里会列出它们。其他应用、用户 `tifa`、防火墙的其他规则和 sshd 保持原样。
- 用 `front: cloudflare` 时：域名的路由、DNS 记录和规则，用 `connect: cloudflare` 或 `auto.connect: cloudflare` 时，还有 ssh 主机名的 Access 应用、它的路由和 DNS 记录，以及 service token 和它们的策略：每台机器的和仓库的。所有需要 ssh 的事先做（应用、缓存令牌），然后停掉 tunnel，最后才移除 ssh 主机名：先移除路由和记录，再移除应用和它的策略，所以部分失败也绝不会留下一条没有 Access 保护的路由，而且只在前面的步骤成功时才这样做。当应用已经没了时，再运行一次会从 tunnel 的路由里找到 ssh 主机名。当你的 ssh 经由 tunnel 时，服务器上最后一个应用会在 ssh 离开几秒之后才停掉 tunnel，所以命令不会切断它自己的连接。tunnel 和 cloudflared 服务服务器上的每个应用，所以只有服务器上最后一个 Tifa 应用移除时它们才会一起走：那时 remove 以 root 停止 cloudflared，删除 `/etc/tifa`，在 cloudflared 是 setup 装的时候卸载它，并删除 tunnel。
- 服务器上的缓存令牌，`/srv/tifa/.config/tifa`，也服务服务器上的每个应用，随服务器上最后一个 Tifa 应用一起走。remove 在删除时会在那个文件的锁下再找一次应用，所以在 remove 等你回答时刚设置好的应用，会保住它们。Cloudflare 控制台里的令牌 `tifa cache purge <zone>` 请你自己删：Tifa 做不到。
- 在你的机器上：应用在 `~/.ssh/config` 里的块和它引入的文件 `~/.tifa/ssh/<ssh host>.conf`，最后才删，这样中途停下的一次运行仍然能连到服务器。没有 cf 登录、而你是用 ssh 主机名连到服务器时，块和文件会留下，remove 会说明。cloudflared 仍然装着，`.env` 里的 `TIFA_DEPLOY_HOST` 也保持原样。
- 有 `auto` 块时：`authorized_keys` 里仓库的密钥，setup 设置的 secret 和变量（`TIFA_DEPLOY_FINGERPRINT` 和 Tailscale 身份的那两个）。身份本身在你的 Tailscale 控制台里：请在那里删掉它。`.github/workflows/tifa-deploy.yml` 是你仓库里的文件，所以它留下：在你删除它之前，每次 push 都会部署失败。

和 setup 一样，remove 先打印一份方案。在终端里，它接着要你输入应用的名字，加了 `--yes` 也一样。没有终端时，除非你传 `--yes`，否则它什么也不移除。没有 cf 登录、gh 或令牌就移除不了的东西，会列在最后，带上它需要的登录。它移除其余的，并以错误退出：登录后再运行一次。某一步失败不会阻止其他步骤，但 tunnel 会留着，直到再运行一次把其余的移除。一次运行发现什么也没剩下时，会用一行说明。

## 程序对自己的说法 {#what-the-program-says-about-itself}

线上站点出问题时，`status` 和 `stats` 会说出是 Tifa 的哪一部分造成的，以及该改哪个设置。它们通过 ssh 以 `tifa` 身份，在 `shared/` 里运行应用程序自己的 `stats` 命令去问每台服务器上的程序，和服务运行时一样。程序从 `.env` 的 `SERVER_DEBUG_SOCKET`（setup 写在那里）或者从 `tifa.yaml` 读到[调试 socket](monitoring.zh-CN.md#reading-a-running-program-on-its-machine) 的路径。访客永远碰不到这些数。

### status 的检查 {#the-checks-of-status}

`status` 最后是对这些数的检查。它只说数字显示出来的问题，一切正常时只说一行：

```
  checks   nothing to change (render memo, render queue, VMs, Go memory)
```

```
  checks   2 to look at
           - /store/products/{product}: 180 of its 200 renders showed the same page as the last one of their URL, from other data, and 2 requests hit the memo. The data of its Load or Layout changes on every request, such as a time, a random value, a slice built from a map or rows without ORDER BY, so the memo renders it again.
             Find the value: request the page twice under go tool tifa dev, or test it with tifatest.StartPages, which name the fields that differ. Then round or drop it, sort, or add ORDER BY. See docs/reference/memo.md, section Data that changes on every request.
           - 12 requests were turned away with 503 since the start 3h0m ago, of 412 that needed a render: the render queue was full, or the wait for a VM passed ssr.wait_timeout.
             The server renders less than it is asked to. Give it more CPUs and raise ssr.vms, or render less, with the memo checks above. For short bursts, a larger ssr.queue_limit or ssr.wait_timeout lets requests wait instead. See docs/reference/performance.md, section Sizing a machine.
```

计数从程序启动时开始，所以一次部署或重启会让它们从头算起。每项检查，以及它什么时候说话：

| `kind` | 什么时候说 | 该改什么 |
| --- | --- | --- |
| `memo-data-changes` | 某个路由至少有 20 次未命中，其中至少一半是 [`SamePage`](monitoring.zh-CN.md#samepage)，而且命中比未命中少 | 用 `tifa dev` 或 `tifatest.StartPages` 找出那个每次都变的值：[每次请求都变的数据](../reference/memo.zh-CN.md#data-that-changes-on-every-request) |
| `memo-full` | memo 占了 `ssr.memo_size` 的 90% 或更多，丢掉了至少 100 个页面，而且至少是它渲染次数的十分之一 | 调大 `ssr.memo_size` |
| `turned-away` | 至少 10 个请求因为渲染队列满了，或者等 VM 超过了 `ssr.wait_timeout`，被回答了 503，而且至少占需要渲染的请求（渲染次数加上被拒的）的 0.1%。由 memo 直接回答的请求不算在内，因为它们从不等 VM | 更多 CPU 和 `ssr.vms`，或者少渲染一些。短暂的突发流量可以调大 `ssr.queue_limit` 或 `ssr.wait_timeout` |
| `vms-replaced` | 至少 3 个 VM 因为内存被替换，平均每 30 分钟或更短就有一个 | 调大 `ssr.vm_memory`，或者让页面在两次渲染之间少留东西：[内存](../reference/performance.zh-CN.md#memory) |
| `renders-failed` | 至少 5 次渲染失败，而且至少占渲染的 1% | `go tool tifa deploy logs` 里有每一次失败 |
| `go-memory-limit` | Go 占用了 `GOMEMLIMIT` 的 90% 或更多，这会让回收器更频繁地运行 | 更多内存，或者调小 `ssr.vms`、`ssr.vm_memory` 或 `ssr.memo_size` |

如果某个路由的 memo 很少命中，但不是上面这些原因，比如每个商品页只被请求过一次，那是正常的，不会有检查说它。

读不到程序时，检查用一行说明原因，`status` 的退出方式不变：

- `server.debug_socket is empty`：`.env` 和 `tifa.yaml` 都没设它。用旧版 Tifa 配好的应用，运行一次 `go tool tifa deploy setup`，它会把这项设置挪进 `.env`。否则用 `go tool tifa deploy env set SERVER_DEBUG_SOCKET` 设上：这一行会写出该给的路径。
- `the release that runs was built with a Tifa older than v0.10.3`：重新部署一次。运行 `stats` 之前，Tifa 先用 `version` 问程序它的 Tifa 版本（应用的命令不能叫这个名字），版本更旧就什么都不再运行：那时应用可以有一个自己的命令叫 `stats`。
- `the program runs but nothing answers on its debug socket`：程序是在 `.env` 写上路径之前启动的，或者它是用旧版 Tifa 构建的。重新部署一次。
- `the service does not run`，不管它的 `.env` 里写了什么。
- `the app has no release yet`：运行 `go tool tifa deploy`。

`status --json` 把它们放在 `checks` 里：`read` 表示有没有读到程序，`reason` 是没读到时的原因，`found` 在一切正常时为空，每一项有 `kind`、`route`（针对某个路由的检查才有）、`says` 和 `do`。`status --all` 不读程序。

### 所有的数：stats {#all-the-numbers-stats}

`stats` 为每台服务器打印检查所依据的那些数：

```
shop on vps, up 3h0m, commit ccc333aaa111, Tifa v0.10.3, go1.27.2
  renders  400, 12ms each on average, 0 failed, 0 turned away with 503
  vms      2 loaded, 0 busy, 0 renders waiting, 0 replaced for memory, 40.0 MB held
  memo     90% of requests hit (3600 of 4000), 30 pages in 5.0 MiB of 64.0 MiB, 0 dropped to make room
  routes       hits   misses   shared same page  route
               3000      100        0         0  /store
                600      300        0         0  /store/products/{product}
  go       12 goroutines, GOMAXPROCS 2, heap 30.0 MB live and 60.0 MB goal, 120.0 MB mapped of GOMEMLIMIT 900.0 MB
  gc       50 cycles, pauses p50 100µs, p99 400µs, max 1ms, 5% of 1m0s CPU time
  sqlite   CacheBytes 2.0 MB, OpenConns 4, WaitTime 1.5ms
```

- `renders`、`vms` 和 `memo` 是 [`tifa.Stats()`](monitoring.zh-CN.md#what-it-returns) 的 `SSR` 和 `Memo`，`go` 和 `gc` 是它的 `Runtime`。`routes` 列出请求最多的十个路由。
- 开了 [`ssr.memo_disk`](../reference/memo.zh-CN.md#a-folder-on-disk) 时，`memo` 后面多一行 `disk`：`disk     ready, 120 pages in 4.0 MiB, 30 hits, 150 written, 2 dropped, 0 errors`。出错把磁盘关掉后，`ready` 的位置写 `off after an error`。
- 应用用 [`tifa.AddStats`](monitoring.zh-CN.md#adding-the-stats-of-a-library-or-of-your-app) 加的一组统计占一行，字段按名字排列：名字是 `...Time` 或 `...Duration` 的字段显示成时间，名字是 `...Bytes` 的显示成 MB。
- 有多台服务器时，每台服务器打印自己的各行，但不带 `routes`，然后在 `shop on 2 of 2 servers, summed` 下面打印回答了的那些服务器加起来的渲染、VM、memo 和路由。
- `--json` 打印一个对象：`app`，`servers`（每台有和 `status --json` 一样的 `server`，以及 `stats`，即程序写出的 JSON（[它的键](monitoring.zh-CN.md#adding-the-stats-of-a-library-or-of-your-app)），或者 `error`），以及 `total`，即回答了的服务器之和：`servers` 是有几台，`ssr` 和 `memo` 用程序的键。没有服务器回答时 `total` 是 `null`。
- 读不到程序的服务器会打印原因，命令在其他服务器打印完之后以 1 退出。否则以 0 退出。

## 运行应用的命令 {#run-a-command-of-the-app}

```sh
go tool tifa deploy run promote ann@example.com   # a command the app adds in OnCommand
go tool tifa deploy run config                    # the settings of the service, and where each comes from
go tool tifa deploy run --host vps2 seed --count 5
```

`run` 先像 `status` 一样看一眼服务器，再通过 ssh 以 `tifa` 身份带着参数运行当前发布的程序。看服务器时，它找服务器的方式和 `tifa deploy` 一样，如果主机现在回答说自己是另一台机器，而不是 `~/.tifa/config.yaml` 记住的那台，它就停下。程序在服务所在的目录 `/srv/tifa/<app>/shared` 里运行，带着服务有的那些变量，所以它读的 `.env`、设置和数据都和服务一样。它不会启动或停止服务。

- 它自己的参数 `--dir` 和 `--host` 写在命令前面。从命令开始的所有内容都原样交给程序，包括参数、引号、空格和 `$`。`--` 也会结束 `run` 自己的参数：`go tool tifa deploy run -- --help` 打印的是程序的帮助。
- 输出、错误输出和退出状态都是程序的，`run` 在它之后不再加自己的信息。
- 输入和输出都是终端时，ssh 会在服务器上拿到一个终端，所以命令可以提问，Ctrl-C 也能传到它。否则（比如编程 agent 来运行时），ssh 以 BatchMode 运行，没有终端，`run` 的输入就是程序的输入（`go tool tifa deploy run import < rows.csv`）。
- 应用还没有任何发布时，它停下并提示 `run go tool tifa deploy first`。

### 部署之后 {#after-a-deploy}

新发布没通过健康检查时，`tifa deploy` 以 1 退出，所以必须在部署成功后才做的工作可以用 `&&` 接在后面，它跑在刚上线的那个发布上：

```sh
go tool tifa deploy && go tool tifa deploy run notify-team
```

在 [GitHub Actions](deploy-github-actions.zh-CN.md) 里，在 `.github/workflows/tifa-deploy.yml` 的 `Deploy` 这一步后面加一步。先删掉文件开头 Tifa 的那一行，这样 setup 就不会动你改过的文件。一步只在它前面的步骤都通过时才运行，而且和 agent 一样没有终端：

```yaml
      - name: Notify the team
        if: inputs.action != 'rollback'
        env:
          TIFA_DEPLOY_HOST: ${{ secrets.TIFA_DEPLOY_HOST }}
        run: go tool tifa deploy run --host "$TIFA_DEPLOY_HOST" notify-team
```

用 `auto.connect: cloudflare` 时，把 `Deploy` 这一步里那两个 `TUNNEL_SERVICE_TOKEN_` 开头的变量也抄进它的 `env`。

应用能加哪些命令，以及服务运行时它们能依靠什么，见[命令行命令和填充数据](../guides/commands.zh-CN.md)。

## 在服务器上 {#on-the-server}

- 应用的日志：`go tool tifa deploy logs`，或者以 `tifa` 身份（`sudo -iu tifa`）运行 `journalctl --user -u tifa-<app>`。
- 启动、停止或查看它：以 `tifa` 身份运行 `systemctl --user status tifa-<app>.service`。重启服务，永远不要重启 socket。
- 应用在开机时启动，早于第一个访客。
- 多个应用：每个都有自己的文件夹、端口和单元。在一次 `tifa deploy setup` 之后，在每个应用里运行 `tifa deploy`。其中只有一个能自己在 80 和 443 端口上接待访客，其他的放到 Cloudflare Tunnel 或 nginx 后面。

[用 systemd 手动部署](deploy-by-hand.zh-CN.md)讲手动做这些事的方式，以及 `tifa deploy` 在底层做了什么。
