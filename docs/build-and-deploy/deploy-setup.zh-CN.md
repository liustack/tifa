---
summary: '用 `tifa deploy setup` 配好服务器、Cloudflare 和 GitHub：计划、用 --plan 只看计划及其退出码和 JSON、每种 `front` 改了什么、在没有 gh 的机器上运行 setup'
description: '在同意之前看清 tifa deploy setup 会在服务器、Cloudflare 和 GitHub 上改什么，并知道该开放哪些端口。'
audience: app
order: 11
translatedFrom: 8c6ff4a34ed1
read_when:
  - '在没有 gh 的机器上运行 tifa deploy setup 或 remove，用 TIFA_DEPLOY_GITHUB_TOKEN 里的细粒度令牌'
  - '`front: none` 的已部署应用从外面访问不到，setup 因为 80 或 443 端口被占而停下，你想知道每种 front 下应用监听哪里、`server.addr` 怎么用，你想知道要开放哪些端口，或者想知道 setup 和 remove 在 ufw 里改了什么'
---

# 配好服务器 {#set-up-the-server}

`tifa deploy setup` 让服务器、Cloudflare 和 GitHub 和 `tifa.yaml` 一致。它先打印一份计划，你同意之前什么都不改。

在你的机器上，服务器还没为应用准备好时，`tifa deploy` 会自己运行这份计划里属于服务器的那部分，计划和询问的方式都一样（见[服务器还没准备好](deploy.zh-CN.md#a-server-that-is-not-ready)）。Cloudflare、GitHub Actions 和 ssh 主机名要自己运行 setup，想用 `--plan` 看计划也是。

## 按方案设置 {#set-up-with-a-plan}

```sh
go tool tifa deploy setup
```

setup 把 `tifa.yaml` 和服务器、Cloudflare、GitHub 做比较，并打印一份方案。方案只列出将要 `add`、`change` 或 `remove` 的东西。已经正确的东西用一行计数（`--all` 会列出它们）。最后是 setup 没法替你做的事，编成带编号的列表，每项下面写原因：

```
Plan for shop on vps

  add     app: /srv/tifa/shop with SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, SSR_MEMO_DISK=/srv/tifa/shop/memo and SSR_MEMO_DISK_SIZE (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB) in shared/.env, port 9527, the systemd socket and service tifa-shop
  add     cloudflare: the tunnel of the server, tifa-vps-1234
  add     server: install cloudflared when missing and run the tunnel as the service tifa-tunnel, as root
  add     cloudflare: route shop.example.com -> http://127.0.0.1:9527
  add     cloudflare: DNS shop.example.com CNAME the tunnel, proxied
  add     cloudflare: cache rules for shop.example.com
  add     cloudflare: HTML rewriting off for shop.example.com
  add     github: a key for acme/shop that may log in as tifa, kept as the secret TIFA_DEPLOY_SSH_KEY
  add     github: where CI logs in (direct) and the host keys it trusts, the secrets TIFA_DEPLOY_HOST and TIFA_DEPLOY_KNOWN_HOSTS
  add     github: .github/workflows/tifa-deploy.yml, which you commit and push

Already right: server 1 (--all lists them)

You need to do 1 thing that setup cannot:
  1. server: a token that can only clear the cache of example.com, pasted by you and kept in /srv/tifa/.config/tifa/cloudflare-purge, which only tifa can read (optional)
     There is no terminal to paste on.
     go tool tifa deploy setup --yes --cache-purge-token opens a page in your browser for it.
     Without it a deploy still works, but ... (the rest says what going without costs, and to add it later with tifa deploy setup --cache-purge-token)

Apply this plan? [y/N]
```

在终端里，它会询问，而且只在有东西要改时才问。没有终端时，setup 打印方案，并以错误停下，除非你传 `--yes`。得到答复后，它应用方案，并为每一步打印一行。当一切都正确、也没有留给你的事时，setup 打印一行，什么也不问：

```
shop on vps matches tifa.yaml: 9 things checked (--all lists them).
```

**cf 和 gh。** 当 `tifa.yaml` 需要 cf（`front: cloudflare`）或 gh（没有 `TIFA_DEPLOY_GITHUB_TOKEN` 的 `auto` 块），而它缺失或没有登录时，第一份方案会安装并登录它，其余的等它好了再做，因为 setup 要靠它们读取 Cloudflare 和 GitHub：

```
Plan for shop on vps

  add     this machine: install cf with pnpm add --global cf
  add     this machine: log in to cf (opens a browser)

Setup plans the rest, with the Cloudflare part, once cf is ready, and asks again.

Apply this plan? [y/N]
```

你输入的 y 就是同意：setup 不会再就这件事多问。它用 `pnpm add --global cf` 安装 cf，在 macOS 上用 `brew install gh`、在 Windows 上用 `winget install --id GitHub.cli -e` 安装 gh，然后在你的终端里运行 `cf auth login` 和 `gh auth login --web`，每个都会打开浏览器。gh 登录时用 git 协议 https，不动你其他的仓库，只问一个问题：要不要也用 GitHub 登录 git。两个答案对 Tifa 都行。选是的话，git 可以用 gh 的登录来 push，工作流文件也包括在内。setup 用的是包管理器把程序放下的那个位置，即使你终端的 PATH 里还没有那个文件夹。之后它规划其余的部分，再问一次。它只用机器上已有的包管理器来安装，自己从不下载程序。带 `--yes` 时，即使在终端里，或者没有终端时，它什么也不安装、不登录，而是把命令列在你要做的事里：用 `--yes` 运行 setup 的智能体，从不会安装全局包或打开浏览器。没有 pnpm，没有 brew 或 winget，以及在 Linux 上（那里 gh 需要 root 和 [GitHub 的软件包仓库](https://github.com/cli/cli/blob/trunk/docs/install_linux.md)），它同样这么做。安装或登录失败只是一个警告，里面写着怎么手动做（pnpm 在全局安装任何东西之前，需要先运行一次 `pnpm setup`），setup 会继续做不需要那个工具的部分。

当有留给你的事，或者某个可能失败的步骤失败了（比如 Cloudflare 拒绝了三次的缓存清除令牌）时，setup 在做完其余的一切之后，以错误退出。标着 `(optional)` 的事项（比如缓存清除令牌）不会让它失败。脚本可以依赖退出码：照列表做完之后，再运行一次 setup。只想看一眼的话，见[只看计划，不执行](#only-look-at-the-plan)。`tifa.yaml` 每次变化后都再运行它：它只做有差别的事。

setup 只删除 Tifa 自己创建并做了标记的东西（它没法删掉你创建的 Cloudflare 令牌：方案会说明要在控制台里删掉它）：`authorized_keys` 里注释为 `tifa-github <owner>/<repo>` 的行，nginx 站点 `/etc/nginx/conf.d/tifa-<app>.conf` 和 certbot 的证书 `tifa-<app>`，注释为 `tifa <app>` 或 `tifa nginx front` 的 ufw 规则，名字以 `tifa` 开头的 Cloudflare 对象（以及 Access 应用 `tifa deploy ssh <host>`），你的 `~/.ssh/config` 里以 `# tifa <app>:` 开头的那个块，它添加的域名的路由和 DNS 记录，仓库变量 `TIFA_DEPLOY_FINGERPRINT`、`TIFA_DEPLOY_TAILSCALE_ID` 和 `TIFA_DEPLOY_TAILSCALE_AUDIENCE`，以及随它们设置的 secret（`TIFA_DEPLOY_HOST`、`TIFA_DEPLOY_KNOWN_HOSTS` 和其他的），以及以 Tifa 那一行开头的工作流文件。设置 `front: none`，或者把 `auto` 块去掉后，方案会在动手之前列出这些删除。

方案的各层：

| 层 | 内容 | 需要 |
| --- | --- | --- |
| server | 用户 `tifa`，它拥有并运行服务器上的每个应用，可以用 root 的密钥登录，或者用主机前面那个用户的密钥登录（home 是 `/srv/tifa`），以及 linger，让它的 systemd 在开机时运行 | `ssh root@<TIFA_DEPLOY_HOST>`，只在第一次，或者用主机前面那个用户加 sudo（见[root 登录不了时](deploy.zh-CN.md#when-root-cannot-log-in)） |
| app | `/srv/tifa/<app>`、写好 [Tifa 推荐的设置](#the-settings-setup-writes-into-env)的 `shared/.env`、数据文件夹 `shared`、存放渲染缓存落盘页面的文件夹 `memo`（权限 `0700`）、它在 `port` 里的端口（`front: none` 时是 80，有 HTTPS 时是 443，`front: external` 时是 `server.addr` 里的端口，否则是回环地址上从 9527 到 9999 的第一个空闲端口），以及用户单元 `tifa-<app>.socket` 和 `.service`，有 HTTPS 时还有 `tifa-<app>-http.socket`。systemd 专门为这个服务建文件夹 `/run/user/<tifa 的 uid>/tifa-<app>`，程序在里面打开调试 socket。`front: none` 时，每台服务器还要以 root 做一次设置，让 `tifa` 的 systemd 能打开 80 和 443 端口 | 以 `tifa` 身份 ssh，以及一次 root |
| front: cloudflare | Cloudflare Tunnel、服务器上的 cloudflared、`site.url` 主机的路由、被代理的 DNS 记录和缓存规则，以及服务器上清除这些缓存的令牌 | cf |
| front: nginx | 以 root 用 apt 安装的 nginx，有域名的应用还有 certbot 和它的 nginx 插件，用来标记这个 nginx 是 Tifa 的 `/etc/tifa/nginx`，应用在 `/etc/nginx/conf.d/tifa-<app>.conf` 里的站点，它的证书，以及 ufw 里的 80 和 443 端口（见[在 nginx 后面](deploy-proxy.zh-CN.md#behind-nginx)） | `ssh root@<TIFA_DEPLOY_HOST>`，或者用主机前面那个用户加 sudo |
| auto | 仓库的一把密钥、secret（CI 在哪里登录、主机密钥），以及工作流 | gh 或 `TIFA_DEPLOY_GITHUB_TOKEN` |
| connect: cloudflare | tunnel 上的一个 ssh 主机名、一个 Access 应用，以及给你的机器的一个 service token 和它的策略。你的机器上：cloudflared、存着令牌密钥的文件 `~/.tifa/ssh/<ssh host>.conf`，以及 `~/.ssh/config` 里引入它的一个块 | cf |
| auto.connect: cloudflare | 同一个 ssh 主机名和 Access 应用，以及给仓库的一个 service token 和它的策略，它的 ID 和密钥放进仓库的 secret | cf、gh |
| auto.connect: tailscale | runner 用来加入你的 tailnet 的 Tailscale 身份的变量 | 这个身份的 client ID、gh |

`<app>` 是 `go.mod` 里模块路径的最后一段，也就是 `tifa build` 给程序起的名字。用 [`tifa deploy env`](deploy-operate.zh-CN.md#settings-and-secrets-on-the-server) 填好服务器上的 `.env`，或者以 `tifa` 或 root 身份直接改：应用每次启动时都会读它。

### setup 写进 .env 的设置 {#the-settings-setup-writes-into-env}

setup 新建应用时，会往 `shared/.env` 里写这几行：

```sh
SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-<app>/debug.sock
SSR_MEMO_DISK=/srv/tifa/<app>/memo
SSR_MEMO_DISK_SIZE=1024MiB
```

第一行打开[调试 socket](monitoring.zh-CN.md#reading-a-running-program-on-its-machine)，`tifa deploy stats` 和 `tifa deploy status` 的检查都读它。第二行把渲染缓存从内存里丢掉的页面存进[磁盘上的文件夹](../reference/memo.zh-CN.md#a-folder-on-disk)，这个文件夹在 `shared/` 外面，所以不算在你要备份的数据里。第三行是 setup 运行时，1 GiB 和服务器空闲磁盘的五分之一中较小的那个，按整 MiB 算。低于 128 MiB（也就是空闲磁盘不到 640 MiB）时，后两行 setup 都不写，并说明原因。服务器读不出磁盘的空闲空间时也一样，提示的话不同。计划里的 `SSR_MEMO_DISK_SIZE` 不带数字，因为空闲磁盘只有在服务器上才知道。这几行一起写入，所以 setup 中途停下时，`.env` 保持原样。

- **这几行归你。** 用 `tifa deploy env` 改或删，和别的行一样。setup 只写一次，之后不会再加回来。
- **tifa.yaml 优先。** `tifa.yaml` 已经设了的（`server.debug_socket`、`ssr.memo_disk`、`ssr.memo_disk_size`），setup 不写：程序已经有这个值，`.env` 里再写一行反而会盖过它。`tifa.yaml` 把 `ssr.memo_size` 设成 2 MiB 或更小时，磁盘没地方放写缓冲，setup 也不写 `SSR_MEMO_DISK`。`.env` 里已经设了 `SSR_MEMO_SIZE` 时同样不写。`.env` 已经设了 `SSR_MEMO_DISK_SIZE` 时，setup 不写它。应用自己设了大小时，不管磁盘剩多少，磁盘层都照开。
- **单元里只放部署自己管的东西：** socket，以及应用自己做 HTTPS 时的 `SERVER_TLS_DOMAINS` 和 `SERVER_TLS_CACHE`，或者 `SERVER_TLS_CERT` 和 `SERVER_TLS_KEY`。单元里的变量会盖过 `.env`，所以 `tifa deploy env set` 会拒绝这些名字，并说出该改 `tifa.yaml` 里的哪项设置。
- **用 Tifa v0.10.3 到 v0.11.1 配好的应用**，服务单元里写着 `SERVER_DEBUG_SOCKET`。下次 setup 会把它挪进 `.env`，用的是服务实际运行时的值，`.env` 里原来也设了它的那一行会被替换掉（单元的值既盖过了那一行，也盖过了 `tifa.yaml`），再按同样的规则加上 `SSR_MEMO_DISK` 和它的大小，重写不带它的单元，然后重启应用。计划里会写明。这只发生一次：之后你删掉的行不会再回来。

**Cloudflare Tunnel**（`front: cloudflare`）。服务器不开任何端口：服务器上的 cloudflared 主动连出到 Cloudflare，一个 tunnel 服务服务器上的每个应用。setup 用你的 cf 登录。Tifa 用到的 Cloudflare 令牌都留在你的服务器上：tunnel 的令牌只从 cf 到服务器，清除缓存的令牌只从你的粘贴到服务器。

1. 在你的账号里找到这个域名的 zone。
2. 服务器还没有 tunnel 时，创建服务器的 tunnel，名字是 `tifa-<host name>-<start of its machine ID>`，并把它的 ID 保存在 `/etc/tifa/tunnel`。
3. 服务器上没有 cloudflared 时安装它，用 apt 从 [Cloudflare 的软件包仓库](https://pkg.cloudflare.com/)安装：apt 会用 Cloudflare 的签名密钥检查软件包，设置文件 `/etc/apt/apt.conf.d/52tifa-cloudflared` 让 unattended-upgrades 安装新版本。Tifa 自己不下载任何程序：在没有 apt 的服务器上，请先用你系统的软件包安装 cloudflared。把 cloudflared 作为系统服务 `tifa-tunnel` 运行，令牌放在 `/etc/tifa/tunnel-token`（仅 root 可读），作为 systemd credential 交给它，cloudflared 变化时重启它。
4. 往 tunnel 里添加路由 `<domain> -> http://127.0.0.1:<port>`，保留其他应用的路由。
5. 添加一条被代理的 CNAME 记录，把域名指向 `<tunnel ID>.cfargotunnel.com`。TXT、MX、CAA 这类记录可以和它并存，在区域的根域名上也一样。域名上的 A、AAAA 或 CNAME 记录，以及根域名以下的名字上的 NS 记录，决定域名指向哪里，Cloudflare 不允许在它旁边再加 CNAME。setup 不动这样的记录：方案会把它列进你需要做的事，附上删除它的 `cf` 命令。在它删掉之前，setup 什么都不改，加了 `--yes` 也一样，因为后面的步骤，比如移除应用之前用的域名，或者从别的 front 换过来，会让现在正在服务访客的东西停掉。如果这条记录来自某个 Worker 的自定义域名，这一项会改为写出 Worker 的名字：在 Cloudflare 控制台里把域名从这个 Worker 上移除（Workers & Pages，这个 Worker，Settings，Domains & Routes）。然后再运行一次 setup，它会加上这条记录。
6. 添加只对这个主机名生效的规则，如 [CDN 设置](deploy-proxy.zh-CN.md#cdn-settings)所说：一条缓存规则，缓存应用的 `Cache-Control` 允许缓存的内容，没有它的就不缓存，一条缓存规则，永远不缓存 `/__tifa/` 或导航数据（`?_tifa=`），还有一条配置规则，关掉 Rocket Loader、Email Address Obfuscation、Cloudflare Fonts、Zaraz 和 Web Analytics 脚本，它们都会往 HTML 里写东西。整个 zone 的设置不会改动。
7. 请求一个令牌，这是可选的，它只能清除 zone 的缓存，并把它和 zone 的 ID 一起保存在服务器上，每次部署都能在那里找到它（见[清除 CDN 缓存](deploy-cloudflare.zh-CN.md#clearing-the-cdn-cache)）。cf 的登录做不了 API 令牌，所以你要在 Cloudflare 控制台里做，在终端里 setup 会带你走一遍：它打印一个链接，指向 Cloudflare 的表单，已经填好了 Cache Purge 权限和名字 `tifa cache purge <zone>`。把 Zone Resources 设为只包含这个 zone，创建令牌，并在隐藏的提示处粘贴它。setup 通过清除一个不存在的 URL 来检查它，最多重试 3 次，然后通过 ssh 以 `tifa` 身份，用 ssh 的输入把它写到服务器上。输入空行会跳过它，setup 继续并成功。setup 在这个域名第一次设置时询问，在第一次设置 CI 时询问。服务器上已经有这个 zone 的令牌后，setup 每次运行都用同样的方式检查它，只要 Cloudflare 接受就什么也不问：同一台服务器、同一个 zone 上的第二个应用什么也不用做。Cloudflare 拒绝的令牌，比如已过期或已被删除的，会再问一次。没有令牌时，之后带 `auto` 的运行，以及没有终端的第一次运行，都把它列为可选。以后要加这个令牌或替换它，请运行 `go tool tifa deploy setup --cache-purge-token`：即使服务器上已经有一个，它也会问，在终端里用隐藏的提示，没有终端时用浏览器里的一个页面，加了 `--yes` 也一样（见[没有终端时的 secret](deploy-operate.zh-CN.md#secrets-without-a-terminal)）。

应用搬到别的 front 时，没有应用再用这个 tunnel 后，setup 也会同样把它放掉（见[在 nginx 后面](deploy-proxy.zh-CN.md#behind-nginx)）。对服务器上最后一个应用运行 `tifa deploy remove`，也会删掉 tunnel 和缓存令牌（见[日志、状态和移除](deploy-operate.zh-CN.md#logs-status-and-remove)）。要手动移除它们，运行 `systemctl disable --now tifa-tunnel tifa-tunnel-upgrade.path`，并删除服务器上的 `/etc/tifa`、`/etc/systemd/system/tifa-tunnel*` 和 `/srv/tifa/.config/tifa`，然后在 Cloudflare 里删除 tunnel 和令牌 `tifa cache purge <zone>`。cloudflared 仍然是装着的：`apt-get purge cloudflared` 再删除 `/etc/apt/sources.list.d/cloudflared.list`、`/usr/share/keyrings/cloudflare-main.gpg` 和 `/etc/apt/apt.conf.d/52tifa-cloudflared`，也能把它移除。

### 只看计划，不执行 {#only-look-at-the-plan}

```sh
go tool tifa deploy setup --plan
```

`--plan` 生成同样的计划，打印出来，然后停下。它什么都不改：不改服务器，不改 Cloudflare，不改 GitHub，不改 `~/.tifa`，也不改这台机器。它不安装 cf 或 gh，也不登录它们：缺哪个，计划就把它列成一件 setup 做不了的事。它从不提问，没有终端也能运行。它只读取：用 ssh 连服务器做探测，以及 cf 和 gh 的读取调用。`--plan` 和 `--yes`（会执行计划）或 `--cache-purge-token`（会要令牌）一起给，setup 会拒绝。

退出码说明计划发现了什么，一台服务器和多台服务器都一样（取最差的那个）。含义和 `terraform plan -detailed-exitcode` 相同：

| 退出码 | 含义 |
| --- | --- |
| 0 | 一切都和 `tifa.yaml` 一致：没有要添加、改动或删除的，也没有 setup 做不了的事 |
| 2 | 计划里有要做的事，或者有需要你来做的事（setup 做不了的步骤） |
| 1 | setup 没能生成计划：没有 `deploy.front`、连不上服务器、某个设置有误 |

备注（note）是建议，比如 ssh 密码那一行，不会让退出码变成 2。不加 `--plan` 时，因为没有终端而停下的 setup 也以 1 退出，所以只有 `--plan` 能分清「有待执行的改动」和「失败了」。

`--plan --json` 用一个 JSON 对象代替文字，退出码相同。只给 `--json` 不给 `--plan` 会被拒绝。失败时（退出码 1）stdout 保持为空，原因写到 stderr。

```json
{
  "app": "shop",
  "servers": [
    {
      "host": "vps",
      "steps": [
        {"op": "change", "text": "app: write the systemd units of shop again"},
        {"op": "cannot", "text": "domain: shop.example.com through the Cloudflare Tunnel (route, DNS, cache rules)", "why": "cf is not installed: pnpm add --global cf, then cf auth login"}
      ],
      "notes": [
        {"what": "ssh: the server accepts passwords", "why": "go tool tifa deploy harden turns that off"}
      ],
      "matches": false
    }
  ],
  "matches": false
}
```

这些键不会变：

- `app`：应用的名字。
- `servers`：每台服务器一项，顺序和主机列表一致。有多台服务器时，GitHub Actions 的步骤放在第一项里。
  - `host`：计划里这台服务器的名字。
  - `steps`：有差别的部分，按计划的顺序。`op` 是 `add`、`change`、`remove` 或 `cannot`，`text` 是步骤，`why` 只在 `cannot` 时有：缺的是什么。加 `--all` 时，已经正确的步骤也会列出，`op` 为 `ok`。
  - `notes`：建议，每条有 `what` 和 `why`。
  - `matches`：这台服务器的步骤全是 `ok` 时为 `true`。备注不算。
- `matches`：每台服务器都一致时为 `true`。它和退出码 0 是同一件事。

想在服务器和 `tifa.yaml` 不一致时（比如有人手动改过）让定时任务失败，可以在 GitHub Actions 里运行这个计划。任务像部署一样用 ssh 登录，用的是 setup 保存的密钥（见[从 GitHub Actions 部署](deploy-github-actions.zh-CN.md)）。退出码 2 或 1 都会让它失败：

```yaml
name: Server drift
on:
  schedule:
    - cron: "0 6 * * *"
jobs:
  plan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - name: Set up ssh
        env:
          TIFA_DEPLOY_SSH_KEY: ${{ secrets.TIFA_DEPLOY_SSH_KEY }}
          TIFA_DEPLOY_KNOWN_HOSTS: ${{ secrets.TIFA_DEPLOY_KNOWN_HOSTS }}
        run: |
          install -d -m 700 ~/.ssh
          printf '%s\n' "$TIFA_DEPLOY_SSH_KEY" > ~/.ssh/deploy_key
          chmod 600 ~/.ssh/deploy_key
          printf '%s\n' "$TIFA_DEPLOY_KNOWN_HOSTS" > ~/.ssh/known_hosts
          printf 'Host *\n  IdentityFile ~/.ssh/deploy_key\n  IdentitiesOnly yes\n  StrictHostKeyChecking yes\n' > ~/.ssh/config
      - name: Plan
        env:
          TIFA_DEPLOY_HOST: ${{ secrets.TIFA_DEPLOY_HOST }}
        run: go tool tifa deploy setup --plan
```

计划和 setup 一样，用 gh、cf 或令牌读取 GitHub 和 Cloudflare。runner 上没有登录它们，所以带 `auto` 块或 `front: cloudflare` 的计划，会把这些部分列成 setup 做不了的步骤，任务就总是以 2 退出。在 runner 上运行计划，只适合服务器和它的 ssh 访问所覆盖的部分，其余的在你已登录的机器上运行。

### 应用监听哪里 {#where-the-app-listens}

setup 给应用的 systemd socket 定下地址，应用用的是 systemd 交给它的 socket，所以在服务器上起作用的不是程序自己的 `server.addr`：

| front | socket 的地址 | 端口从哪来 |
| --- | --- | --- |
| `cloudflare`、`nginx` | `127.0.0.1:<port>` | setup 从 9527 到 9999 挑第一个空闲端口，记在 `/srv/tifa/<app>/port`，以后一直沿用 |
| `none` | 80，有域名时再加 443 | 固定 |
| `external` | `tifa.yaml` 里 `server.addr` 的地址和端口 | 你来定 |

`front: external` 时，`server.addr: ":9527"` 监听所有地址，`server.addr: "10.0.0.5:9527"` 只监听那一个地址（setup 会加上 `FreeBind=true`，这样开机时地址还没配好，socket 也能启动）。默认值 `127.0.0.1:9527` 只有服务器自己连得上，所以 setup 会停下并说明原因。放在几台服务器上时，只接受 `":port"` 这种写法，因为适合某一台的地址不是其他几台的地址。低于 80 的端口会被拒绝。服务器上另一个 Tifa 应用用了同一个端口时，setup 会停下并指出是哪个应用。

用其他 front 时，如果 `tifa.yaml` 里的 `server.addr` 不是默认值，setup 会打印一行，说明服务器不使用它。应用在服务器上的 `shared/.env` 里写了 `SERVER_ADDR` 时，setup 也会打印一行：systemd 的 socket 优先，这个值不起作用。

### 应用自己接待访客 {#the-app-serves-visitors-itself}

用 `front: none` 时，程序直接面对访客，前面没有 nginx、Caddy 或 certbot：

- **有域名时**，也就是 `site.url` 的主机，比如 `https://shop.example.com`：systemd 为应用打开 443 和 80 端口，应用运行它[内置的 HTTPS](https.zh-CN.md#https)。setup 把 `SERVER_TLS_DOMAINS=<domain>` 和 `SERVER_TLS_CACHE=%h/<app>/certs` 写进服务的环境，这样程序从 Let's Encrypt 获取证书，并保存在 `/srv/tifa/<app>/certs`，每个发布都共用它。80 端口回答 Let's Encrypt 的检查，其他请求都转到 HTTPS。第一次部署之前，DNS 必须把域名指向这台服务器：程序拿到证书之前不回答 HTTPS，部署的健康检查会失败，并说明原因。
- **没有域名时**：没有 `site.url`，或者它的主机是 IP 地址或 `localhost`。应用在 80 端口上提供普通 HTTP。

**你自己的证书。** 想用你手上的证书提供 HTTPS（比如 [Cloudflare Origin CA 证书](deploy-proxy.zh-CN.md#your-own-cloudflare-in-front)），就在应用的 `.env`（git 会忽略它）或环境变量里写出它在你机器上的文件，不要写进 `tifa.yaml`：

```sh
TIFA_DEPLOY_TLS_CERT=certs/origin.pem
TIFA_DEPLOY_TLS_KEY=certs/origin.key
```

不是绝对路径时，从应用的根目录算起。两个都设，或者都不设。它们只用于 `front: none` 并且 `site.url` 里有域名的情况，证书必须覆盖这个域名。setup 在读服务器之前，先在你的机器上检查：两个文件都是 PEM，私钥属于这张证书，证书覆盖 `site.url` 的主机，并且没有过期。有一项不对，就停下并说明原因。

setup 经 ssh 把这两个文件上传到 `/srv/tifa/<app>/shared/tls/`，名为 `cert.pem` 和 `key.pem`，只有用户 `tifa` 能读（目录 `0700`，文件 `0600`），并把带着它们路径的 `SERVER_TLS_CERT` 和 `SERVER_TLS_KEY` 写进服务的环境，替代 `SERVER_TLS_DOMAINS` 和 `SERVER_TLS_CACHE`。私钥从不出现在命令行或输出里。80 端口照样把访客转到 HTTPS。

- **以你机器上的文件为准。** 服务器上的文件不一样时，计划会列出两张证书，各自覆盖的名字和过期日期，你同意后（或带了 `--yes`）就替换。每个文件先写在旁边，再改名盖过去。程序发现文件变了会自己加载，不用重启，新的一对加载不了时，它继续用手上那一对。
- **只有 setup 上传。** 部署从来不需要这两个文件，所以 CI 里没有它们。证书续期后，带着新文件再运行一次 setup。
- **改回 Let's Encrypt。** 不设这两个输入时，setup 会计划改回去：服务重新拿到 `SERVER_TLS_DOMAINS` 并重启，然后删掉 `shared/tls`。
- `tifa.yaml` 里的 `server.tls_cert` 和 `server.tls_key` 是程序运行处的路径，用于手动部署或 Kubernetes。设了这两个输入时，服务的环境优先，setup 会用一行说明。

端口由 systemd 拿着，所以应用以 `tifa` 身份运行，不需要 root，也不需要任何 capability，重启时也不拒绝连接。在 Linux 上，用户的 systemd 只能打开 1024 起的端口，所以 setup 每台服务器以 root 做一次：把 `net.ipv4.ip_unprivileged_port_start = 80` 写到 `/etc/sysctl.d/60-tifa-ports.conf`。之后 80 到 1023 的端口对服务器上的每个用户都开放，不再只有 root 能用。对最后一个用低于 1024 端口的应用运行 `tifa deploy remove`，会删掉这个文件，并改回原来的值。

**一台服务器一个应用。** 一个端口只能有一个程序监听，所以一台服务器上只能有一个应用自己接待访客。setup 在改动任何东西之前，先看应用需要的端口（80，有域名时还有 443）上有谁在监听：`ss -ltnp`，以及 `tifa` 的 systemd 拿着的 socket。端口被 Tifa 的另一个应用占着，或者被 nginx、Caddy、Apache 之类的程序占着时，setup 会停下，说出是谁、哪个端口，什么也不改。请停掉那个程序并让它开机不再启动，或者移除另一个应用，或者给这个应用和另一个应用都用 `front: cloudflare` 或 `front: nginx`，那样多个应用可以共用一台服务器（见[在 nginx 后面](deploy-proxy.zh-CN.md#behind-nginx)）。

**ufw。** 如果 ufw 开着，并且不让访客访问应用需要的端口（80 和 443，没有域名时是 80），setup 的计划会放行它们：

```
  change  firewall: allow ports 80 and 443 (tcp) in ufw, so visitors reach shop, in rules with the comment 'tifa shop', as root
```

你同意之后，或者带了 `--yes`，setup 以 root 为每个端口运行 `ufw allow 80/tcp comment 'tifa <app>'`。以下情况 ufw 里什么都不改：ufw 关着或没装，你自己的规则已经放行了这个端口，或者它的默认策略放行所有连接。你自己拒绝这个端口的规则会保留：setup 会说是哪条，以及怎样删掉它。注释 `tifa <app>` 标明这些规则是 Tifa 加的：`tifa deploy remove` 会删掉它们，应用不再在某个端口上接待访客时（比如改成 `front: cloudflare` 之后），setup 也会删掉。其他规则一概不碰，ssh 的规则也不碰。只有 root 能读 ufw 的规则：root 登录不了时，setup 会告诉你改去服务器上查什么。

setup 不会打开 ufw，也不碰 ssh。服务器接受 ssh 密码登录时，setup 会打印一行话说明。[加固 VPS](deploy-harden.md)用 `go tool tifa deploy harden` 关掉密码登录，在没有别的东西把守服务器时打开 ufw，并让安全更新自己安装。

**服务商的防火墙归你管。** Tifa 不改服务商的防火墙和安全组，也不改服务器上不是 ufw 的防火墙（firewalld，或者不是 ufw 写的 nftables、iptables 规则）。计划会说访客需要哪些端口，setup 结束时也会再说一遍：如果它们挡住了这些端口，请在那里开放。每次部署之后，Tifa 从你的机器访问应用的这些端口，有端口没回答时会告诉你。

用更早版本设置的服务器，应用在回环地址上。下一次 `tifa deploy setup` 会把搬迁列进计划：先以 root 设置端口，再换上新的 socket，之后应用在新 socket 上重启，并且必须通过和部署一样的健康检查。

如果有 CDN，按 [CDN 设置](deploy-proxy.zh-CN.md#cdn-settings)设置它，并按[部署之后](deploy-by-hand.zh-CN.md#after-a-deploy)所说，在每次部署时清除它的缓存。
