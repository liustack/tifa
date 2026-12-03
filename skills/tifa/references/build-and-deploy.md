# Build, configure and deploy

Contents: `tifa dev`, `tifa build`, go.mod and package setup, settings, search engines and language models, `tifa deploy`, building for Linux, running the program, a Dockerfile and Kubernetes manifests, HTTPS, running behind a CDN or proxy, sizing, license notices.

Full docs (in the folder `go tool tifa docs` prints): `docs/build-and-deploy/dev.md`, `docs/build-and-deploy/build.md`, `docs/build-and-deploy/config.md`, `docs/build-and-deploy/kubernetes.md`, `docs/reference/settings.md`, `docs/reference/performance.md`.

## `tifa dev`

```sh
go tool tifa dev [--dir app-root] [--addr 127.0.0.1:9527] [--background] [--ssr runner|bundle]
```

A terminal that cannot stay open, such as yours as an agent, needs `go tool tifa dev --background`. It starts the server detached and returns once the build ended and `GET /` answers, printing the address and PID. Then `go tool tifa dev status` (`--json`, exit 1 when none runs) says where it runs and how the last build went, `go tool tifa dev logs` (`-n 100`, `-f`) prints `.tifa/dev.log`, which holds all output, and `go tool tifa dev stop` stops it, also when none runs. Stop it when you finish. A second `tifa dev` in the same app fails and names the one that runs. The first `tifa dev` or `tifa build` on a machine downloads Go and npm packages and compiles Tifa, which can take a few minutes: give the command time before you decide it hangs.

- The first build compiles beastjs and SQLite, so it takes several seconds up to a minute. Later builds use Go's build cache. A page opened during the first build waits 2 seconds, then shows "building" and reloads on its own.
- What an edit triggers: `.ts`, `.tsx`, `.css`, `.json` update open pages in place through Vite (React Fast Refresh), and the server render imports the changed modules from Vite without a restart. Tests with `tifatest.StartPages` render through the running `tifa dev` then, and need `go tool tifa build` once it stopped. `--ssr=bundle`, or `dev: {ssr: bundle}` in `tifa.yaml`, builds an SSR bundle on every change instead, slower, as `tifa build` does: try it when a library breaks only under `tifa dev`. `.go`, `go.mod` and `go:embed` files rebuild the Go program and reload the page. A new or removed `page.tsx`, `layout.tsx` or `layout_.tsx`, or a changed `tifa.yaml`, runs every step. A changed `.env` only restarts the app.
- A failed build keeps the old version running and shows the original compiler or Vite error as an overlay. Fix it and the overlay goes away.
- If the app exits at start or does not listen within 30 seconds, the overlay says `The app did not start` with the last stderr lines. An `OnStart` error and a panic are there.
- It does not watch `node_modules`, `.git`, `.tifa` or `bin/`. A new file in `migrations/` rebuilds the program, which runs it at start. It serves plain HTTP and ignores the HTTPS settings.
- `go tool tifa errors` prints the errors since the last build: a failed build or an app that did not start, unexpected request errors with their stack in your sources, errors the pages had in the browser and pages whose two renders differ. A file saved just before goes into a build first, and it waits for a build that runs. Browser errors come only from pages that loaded in a browser since the last build: the last line names them, or says `Browser not checked` when none did. `--visit /orders` (repeat it for more paths) asks for the page first as a browser's first request does, so errors of the request and of the server render show without a browser, but hydration stays unchecked for it. Each error of a kind the docs explain ends with `See docs/...`. It exits with 1 when there are errors (a visited path that answered 500 or more counts) and 2 when no `tifa dev` runs, and `--json` prints JSON (see `docs/build-and-deploy/dev-scripts.md#tifa-errors`).
- After you install a different TanStack Router, React or React DOM, restart `tifa dev`.
- Stop it with Ctrl-C or SIGTERM, or with `go tool tifa dev stop` when it runs in the background.

## `tifa build`

```sh
go tool tifa build [--dir app-root] [-o output-path]
```

1. Analyzes `app/`, `app/hooks.go` included, and the root package. A broken convention prints `file:line: reason` and stops.
2. Writes generated code into `.tifa/`.
3. Bundles with the app's own Vite on Node into `.tifa/dist/`. An app without pages builds without Node.
4. `CGO_ENABLED=0 go build` into `bin/<last segment of the module path>` (not counting a major version suffix such as `/v2`, and with `.exe` added when building for Windows), with `.tifa/dist/` embedded and debug info left out (`-ldflags=-w`).

The output is one executable. It needs no Node, no `node_modules` and no files next to it. Keep `build.debug_info: true` in `tifa.yaml` only if you need Delve.

Everything under `.tifa/` is generated. Do not edit it, and keep it out of git (`tifa new` writes a `.gitignore` for it).

### Setting up an existing app

- `go.mod` has `tool github.com/liustack/tifa/cmd/tifa` (`go get -tool github.com/liustack/tifa/cmd/tifa`), so `go tool tifa` uses the version in `go.mod`. `tifa build` does not change `go.mod` or `go.sum`. After upgrading Tifa run `go mod tidy` once.
- `go.mod` also has the line `ignore node_modules`, so `go test ./...` and `go vet ./...` skip Go files inside npm packages (`go mod edit -ignore=node_modules` adds it to an older app).
- `tsconfig.json` extends `./.tifa/tsconfig.json` and sets `paths` for `@/*` and `tifa/*` (`./.tifa/tifa/*`, which holds `tifa/client` and `tifa/i18n`). `vite.config.ts` uses `plugins: [tifa(), react()]` with `tifa` from `./.tifa/vite.js`. Copy both from `tifa new`. Add other Vite plugins after these two.
- `package.json` needs `react`, `react-dom`, `@tanstack/react-router` and, as dev dependencies, `vite`, `@vitejs/plugin-react`, `typescript`, `@types/react`, `@types/react-dom`. React and React DOM must be 19.3.0 or later. `@tanstack/react-router` must be the version `tifa new` writes. The build stops with an error that names the versions otherwise. To move to a newer TanStack Router, upgrade Tifa.
- `tifa new` picks pnpm when it is on PATH. Use pnpm and `pnpm dlx` in new commands if the app has a `pnpm-lock.yaml`.

## Settings

Order of precedence, highest first: command-line flags of the program, environment variables, the `.env` file of the folder the program runs in, a deployment file passed with `-c path.yaml`, the `tifa.yaml` in the app root (its values are built into the program), the defaults. A key `server.body_limit` is the flag `--server-body-limit` and the variable `SERVER_BODY_LIMIT`, with no prefix. `PORT` and `HOST` of hosting platforms set `server.addr` below `SERVER_ADDR`, and `PORT` alone listens on every interface.

```yaml
# tifa.yaml
server:
  addr: 0.0.0.0:9527
  body_limit: 4MiB
ssr:
  timeout: 2s
cache:
  size: 128MiB
```

Common settings (full table in `docs/reference/settings.md`):

| Key | Default | Flag and env | Notes |
| --- | --- | --- | --- |
| `server.addr` | `127.0.0.1:9527` | `--server-addr`, `SERVER_ADDR` | Use `0.0.0.0:9527` in a container |
| `server.body_limit` | `1MiB` | `--server-body-limit`, `SERVER_BODY_LIMIT` | Larger body gets 413. `c.SetBodyLimit` in `OnRequest` overrides it for one request |
| `server.compress` | `true` | `--server-compress=false`, `SERVER_COMPRESS` | Set false when a proxy or CDN compresses |
| `server.shutdown_timeout` | `10s` | `SERVER_SHUTDOWN_TIMEOUT` | Time for in-flight requests after SIGTERM, then for `OnShutdown` |
| `ssr.vms` | one per CPU, as many as the memory holds, at most 32 | `--ssr-vms`, `SSR_VMS` | The most pages that render at once. The program starts with up to 4 VMs and loads more while renders wait. Leave it at the default |
| `ssr.vm_memory` | `128MiB` | `SSR_VM_MEMORY` | Limit per VM |
| `ssr.timeout` | `3s` | `SSR_TIMEOUT` | One render. Over it is an unexpected error |
| `ssr.queue_limit`, `ssr.wait_timeout` | `32`, `3s` | `SSR_QUEUE_LIMIT`, `SSR_WAIT_TIMEOUT` | Renders allowed to wait for a VM. Beyond that, 503 with `Retry-After: 1` |
| `ssr.memo_size` | `64MiB` (`32MiB` below 768 MiB of memory) | `--ssr-memo-size`, `SSR_MEMO_SIZE` | Size of the render memo, 0 turns it off |
| `cache.s_maxage` | `1m` | `--cache-s-maxage`, `CACHE_S_MAXAGE` | The `s-maxage` of a page that writes `const Cache = true`. A duration in `Cache` sets its own time |
| `session.cookie`, `session.max_age`, `session.memory_limit` | `__Host-tifa_session`, `720h`, `64MiB` | `SESSION_COOKIE`, `SESSION_MAX_AGE`, `SESSION_MEMORY_LIMIT` | Name and lifetime of the session cookie, and the memory of the default session store |
| `build.public` | `public` | project file only | Folder of static files that need a fixed name, served from `/` with `no-cache`. Import images and fonts instead (docs/start/app.md, "Static files") |

Sizes are whole numbers with `B`, `KiB`, `MiB` or `GiB`. Durations use Go's format (`500ms`, `3s`). A bad value stops the program before `OnStart`, listing every one. A flag that is no setting stops the program. Variables and keys of the file of `-c` that are no setting are left alone, so a misspelt name there changes nothing. A key in `tifa.yaml` that is no setting of Tifa fails the build, and the options of the app never go in that file. `build.*` keys are read only from `tifa.yaml`. `./bin/app config` prints every setting with its value and its source, as a commented file that is a good start for a deployment file.

The app defines its own options in `options.go` at the root, as package-level variables, and reads them as plain values:

```go
var DBURL = tifa.String("db.url", "app.db", "Database file") // --db-url, DB_URL
```

`tifa.Strings` (comma-separated), `tifa.Int`, `tifa.Bool`, `tifa.Duration` and `tifa.Size` work the same way. They come from the same sources (not `tifa.yaml`), keep their defaults in `go test`, and may only be written there: `tifa build` reports any other place, a key that is no string literal and names that clash. Packages the root package imports get the values from `OnStart`. `./bin/app version` prints versions.

Cache headers: a page with `const Cache = true` or `const Cache = <duration>` in its `route.go` sends `Cache-Control: public, max-age=0, s-maxage=<seconds>, stale-if-error=86400` on its HTML, unless `OnRequest`, a `Load` or a `Layout` made the answer private. Its requests are anonymous and its `Load`s run on every request. Every other answer that goes through routing (pages, 304s, 404 pages, navigation data, method handlers, redirects) is sent with `Cache-Control: private, no-cache` unless your code sets `Cache-Control` itself. JSON errors, the plain error page from Go, the page with an error and the busy 503 are sent with `no-store`. Files under `/assets/` are content-hashed with `Cache-Control: public, max-age=31536000, immutable`. Files from `public/` get `no-cache` and an ETag. The render memo keeps the render inside the process only and does not change the header.

## Search engines and language models

`site.url` in `tifa.yaml` (scheme and host, no path) marks the site as public. With it every page gets a canonical link and an `og:url` meta with the same URL, and the program serves `/sitemap.xml`, a default `/robots.txt` (`Allow: /` and a `Sitemap:` line, unless `public/robots.txt` exists), `/llms.txt`, `/llms-full.txt` and a Markdown version at `<path>.md` of each page that shows a content entry. Without `site.url` there is none of this. A file in `public/` or a route at the same path wins.

The pages without parameters are in the sitemap on their own. Pages with parameters need `tifa.SetSitemap` in `OnStart`, otherwise the program logs one line at start naming the routes it left out:

```go
func OnStart(ctx context.Context) error {
	tifa.SetSitemap(func(c *tifa.Ctx) (tifa.Sitemap, error) {
		sm := tifa.Sitemap{Name: "Acme Blog", Summary: "Notes on Go web apps.", Exclude: []string{"/account", "/login"}}
		for _, p := range myapp.Blog.All() { // Blog is a collection of content.go
			sm.Pages = append(sm.Pages, tifa.SitemapPage{
				Language: p.Language, Path: "/blog/" + p.Slug, Modified: p.Date,
				Title: p.Title, Description: p.Description, Content: p,
			})
		}
		return sm, nil
	})
	return nil
}
```

- The function runs on each request for those files, so keep it fast. `OnRequest` runs for them too.
- `Path` is written like the `Path` of `tifa.Alternate`: escaped, without the language prefix or query. `Exclude` takes route patterns and leaves out the pages below them too. `Content` is an entry read from a collection, and gives the page its `.md` version.
- `Alternates` lists the versions of a page in each language when they differ from the default (same path in every language of its folder).
- A mistake in what the function returns never fails the request: a route with parameters that is neither listed nor excluded (a blog with no posts yet), a `Path` that matches no route or has a language prefix, a language the page does not have, or wrong `Alternates` leave that page out. A page listed twice keeps the first, `Exclude` wins over `Pages`, a stale `Exclude` pattern is ignored and a `Content` that is no collection entry is dropped. The files still answer, and each request logs one `ERROR` line per kind of mistake naming them. Only an error the function itself returns makes the request answer 500 through `OnError`. Test it with `tifatest.Start` and a GET of `/sitemap.xml`, and look at the log.

See `docs/guides/seo.md`.

## `tifa deploy`

Puts the app on a Linux server with systemd over ssh. `deploy.front` says what sits between visitors and the app, and has no default: `tifa new` writes `cloudflare`, a Cloudflare Tunnel with no open port (recommended), and every deploy command stops and lists the four values when it is missing. `tifa.yaml` says what you want, and `tifa deploy setup` makes the server, Cloudflare and GitHub match:

```yaml
# tifa.yaml
site:
  url: https://shop.example.com
deploy:
  front: cloudflare  # cloudflare | none | external | nginx, needed. With cloudflare (recommended), visitors arrive through a Cloudflare Tunnel at the host of site.url (a domain, no port): the server opens no port, and deploy and rollback clear the CDN cache of it. With none, nothing is in front: the app serves visitors itself on port 80, and with a domain in site.url on 443 with HTTPS from Let's Encrypt, one app per server. With external, something of the user in front, such as a load balancer, a proxy, a CDN or their own Cloudflare, ends HTTPS and sends plain HTTP to the app, which listens where server.addr says (':9527' every address, '10.0.0.5:9527' one address, the default loopback is refused, only ':port' with several servers): the only front for several servers (TIFA_DEPLOY_HOST=vps1,vps2), and setup prints the targets and the health check to enter in it. With nginx (optional, not recommended), an nginx that setup installs and owns routes visitors by the host of site.url, so several apps share the server without Cloudflare. docs/build-and-deploy/deploy.md has the table of which front fits which setup
  connect: direct  # direct | cloudflare: how this machine reaches the server over ssh. direct uses TIFA_DEPLOY_HOST as ssh reaches it (a Tailscale name or a ProxyJump counts). cloudflare goes through the tunnel with a service token of this machine (needs front: cloudflare)
  auto:            # the block turns deploys from GitHub Actions on (auto: {} takes the defaults). No block: you deploy by hand only
    branch: main   # the branch that deploys. Left out: the default branch of the repository on GitHub
    needs: ci.yml  # the workflow file in .github/workflows that must pass first, with a name: line. Left out: ci.yml. none: do not wait
    connect: direct  # direct | cloudflare | tailscale: how the GitHub Actions runner reaches the server over ssh. Left out: deploy.connect. tailscale: the runner joins your tailnet, and setup takes the client ID of a Tailscale identity (not secret, `--tailscale-client-id`). direct with a TIFA_DEPLOY_HOST on Tailscale (*.ts.net, 100.64.0.0/10) is an error
```

```sh
go tool tifa deploy setup      # prints a plan (add, change, remove, a count of what is right, and what you must do), asks, applies. --yes skips the question, --all lists what is right. Exits non-zero when something is left for you. Run it again after changing tifa.yaml
go tool tifa deploy setup --plan   # only looks: prints the plan, changes and asks nothing, installs nothing on this machine, works without a terminal. Read the exit code: 0 all matches tifa.yaml, 2 something to do or something for the user, 1 the plan could not be made. --json prints one object (keys in docs/build-and-deploy/deploy-setup.md#only-look-at-the-plan). Not with --yes
go tool tifa deploy            # build for the server, upload, restart, check /healthz, clear the CDN cache
go tool tifa deploy rollback   # back to the release before
go tool tifa deploy logs       # the journal of the app on the server, -n 500 for more lines, -f to follow until Ctrl-C
go tool tifa deploy status     # the release that runs and its commit, the releases kept, since when the service runs, GET /healthz now, memory
go tool tifa deploy run promote ann@example.com   # a command of the app (OnCommand) with the current release, as tifa, in the folder and settings of the service. Output and exit status pass through. The flags of run go before the command, the rest goes to the program
go tool tifa deploy remove     # take the app off the server and take back what tifa made for it in Cloudflare and GitHub. Prints a plan, then asks for the name of the app on a terminal. Without a terminal it needs --yes
go tool tifa deploy harden --host vps   # per server, not per app: ssh keys only, ufw when off, automatic security updates, with fail2ban as advice. Prints a plan and asks. It checks a new ssh login and undoes a change that fails. --undo puts back what it recorded in /etc/tifa/harden. See docs/build-and-deploy/deploy-harden.md
```

- Tifa runs the system `ssh`, so `~/.ssh/config`, a Cloudflare Tunnel `ProxyCommand` and Tailscale names work. The server is not in `tifa.yaml`, which is committed: `--host`, else `TIFA_DEPLOY_HOST` in the environment, else `TIFA_DEPLOY_HOST=<ssh alias or ssh://host[:port]>` in the `.env` of the app (git ignores it), else the servers `tifa deploy setup` and `tifa deploy` remembered in `~/.tifa/config.yaml` (no secrets in it, `TIFA_HOME` moves the folder). The value has no user, unless root cannot log in (AWS, Google Cloud and Azure images): then it is `ubuntu@<host>` with the user the person logs in with, which needs passwordless sudo and runs the steps of root through `sudo -n`, while the other steps still log in as `tifa` (see `docs/build-and-deploy/deploy.md#when-root-cannot-log-in`). With exactly one server there, or with the folder of the app listed under one, deploy uses it and prints one line saying which (an app is its folder, so another checkout of the same name counts as new). The host is checked against the machine ID in the first probe. In GitHub Actions the file is never read. With several and none named it stops and lists them: write the line `TIFA_DEPLOY_HOST=<host>` in the `.env` of the app, or pass `--host`. Setup and every deploy that went live outside CI record the server (and `remove` forgets the app), so a second app on the same machine needs no host, and a server set up from another machine gets its entry on the first deploy. In CI, `TIFA_DEPLOY_HOST` and the host keys are secrets, so a public repository shows nothing about the server. Every input of tifa deploy (`TIFA_DEPLOY_HOST`, `TIFA_DEPLOY_CF_PURGE_TOKEN`, `TIFA_DEPLOY_CF_ZONE_ID`, `TIFA_DEPLOY_GITHUB_TOKEN`, `TIFA_DEPLOY_TLS_CERT`, `TIFA_DEPLOY_TLS_KEY`) is read the same way: the flag if it has one, else the environment, else `.env` at the root of the app. Tifa only reads that file and never writes a token into it.
- Setup makes the user `tifa` (the first time as root, or as the user in front of the host with sudo, whose `authorized_keys` it copies to `tifa`), then `/srv/tifa/<app>/` (`<app>` is the last part of the module path) with an empty `shared/.env` and the data folder `shared/` the app runs in, its port, and the user units `tifa-<app>.socket` and `.service`. On a prepared server, `tifa deploy` makes the app part by itself, as `tifa`. Fill `.env` on the server: deploys never upload it.
- With `deploy.front: none` the app serves visitors itself: with a domain as the host of `site.url`, systemd opens ports 443 and 80 (`tifa-<app>-http.socket`) and the app runs its built-in HTTPS, its certificate from Let's Encrypt kept in `/srv/tifa/<app>/certs`. DNS must point there before the first deploy, or the health check fails and says so. With `TIFA_DEPLOY_TLS_CERT` and `TIFA_DEPLOY_TLS_KEY` (paths on this machine, in `.env`), setup checks and uploads the user's own certificate (such as a Cloudflare Origin CA one) to `/srv/tifa/<app>/shared/tls` and the app serves it instead: only setup uploads, never deploy. Without a domain (no `site.url`, an IP address or `localhost`), plain HTTP on port 80. Setup sets `net.ipv4.ip_unprivileged_port_start = 80` once as root, so the app needs no root. Only one app per server can do this: setup stops before changing anything when another app or a program (nginx, Caddy) listens on 80 or 443, and names it. When ufw is on and blocks those ports, the plan of setup allows them as root (`ufw allow 80/tcp comment 'tifa <app>'`), applied only with the user's consent or `--yes`. Rules of the user, ssh among them, are never touched, and `tifa deploy remove` (or a move to `front: cloudflare`) deletes only the rules with that comment. Tifa never changes the firewall or security groups of the provider: when the deploy says a port did not answer, tell the user to open it there (80 and 443, or 80). An app set up by an older Tifa on the loopback moves at the next setup.
- With `deploy.front: cloudflare` (the domain is the host of `site.url`, no port) and cf (the Cloudflare CLI) logged in (`cf auth login`), setup puts the app behind the Cloudflare Tunnel of the server: tunnel, cloudflared on the server, route, proxied CNAME, and rules for that host name only. Setting another front shows the removal of those in the plan. Setup never falls back to another front when cloudflare cannot go on: it checks the domain in `site.url`, then cf installed and logged in, then the domain being in the account of the cf login, and each failure says what to do, with `front: none` or `external` for whoever does not want Tifa to manage Cloudflare. Setup never edits tifa.yaml. An app that never wrote `front` used to get `none`: write `front: none` to keep that.
- With `deploy.front: nginx`, setup (as root, with the user's consent to the plan) installs nginx with apt and marks it in `/etc/tifa/nginx`, writes one site per app in `/etc/nginx/conf.d/tifa-<app>.conf` (the app runs on a loopback port, as behind the tunnel), and for an app with a domain in `site.url` installs certbot with its nginx plugin and gets a Let's Encrypt certificate, renewed by certbot's timer. An app without a domain is served over plain HTTP on port 80, and only one app per server can be that. Every change goes through `nginx -t` before the reload, and a file nginx refuses is put back. Setup never touches an nginx it did not install: it stops, names it and the port, and changes nothing, as it does for any other program on port 80 or 443. When ufw blocks them, the plan allows ports 80 and 443 in ufw rules marked as Tifa's (their comment names nginx), which remove deletes with the last app. `tifa deploy remove` takes the site and certificate of the app away, and nginx and certbot with the last app. Do not edit the nginx files of Tifa and do not delete `/etc/tifa/nginx`. See `docs/build-and-deploy/deploy-proxy.md#behind-nginx`.
- With the block `deploy.auto` and gh logged in (or, without gh, a fine-grained token limited to the repository with Secrets and Variables set to Read and write, in `TIFA_DEPLOY_GITHUB_TOKEN` of `.env`), setup writes `.github/workflows/tifa-deploy.yml` (on a push to `auto.branch` once the workflow of `auto.needs` passed, `ci.yml` of `tifa new` by default, `needs: none` to wait for nothing. Setup stops with an error when that file is missing, has no `name:` or does not run on a push to the branch. GitHub starts the workflow from the file on the default branch only, so merge it there), makes a key for the repository, and sets the secrets. With `front: cloudflare`, setup asks you to paste a token that can only clear the cache of the zone, from a prefilled Cloudflare form, and keeps it with the zone ID on the server in `/srv/tifa/.config/tifa/cloudflare-purge` (only `tifa` can read it). Every `tifa deploy` and rollback, from CI or any machine, reads it there over ssh and clears the cache. The token is optional: without it a page with `Cache` can stay old on the CDN for up to its `Cache` time after a deploy. Setup asks on the first setup of the domain or of CI, and not again once the server has a token for the zone. `tifa deploy setup --cache-purge-token` adds or replaces it later. Never tell the user to run gh for it. `TIFA_DEPLOY_CF_PURGE_TOKEN` and `TIFA_DEPLOY_CF_ZONE_ID` in the environment or `.env` override the server. Taking the block `deploy.auto` out takes them away. `deploy.auto.connect` is only valid in the block, and `cloudflare` on either `connect` needs `front: cloudflare`. With `auto.connect: tailscale`, the workflow joins the tailnet with a Tailscale identity (workload identity federation) that the user makes in the Tailscale admin console: setup prints the steps and the subject to use, and takes its client ID (not secret) from a question on a terminal or from `go tool tifa deploy setup --yes --tailscale-client-id <ID>`, which an agent may pass. Tailscale must be installed and up on the server, and `TIFA_DEPLOY_HOST` must be an address the runner reaches on the tailnet, such as its MagicDNS name. The user sets Tailscale up: setup installs and changes nothing of it. See `docs/build-and-deploy/deploy-github-actions.md#deploy-from-github-actions`.
- `go tool tifa deploy env set NAME` (value on a terminal's hidden prompt, or piped on stdin by a script, never an argument), `env unset NAME` and `env list` (names only) edit `/srv/tifa/<app>/shared/.env` on the server, restart the app and check it, and put the old file back when the check fails.
- A secret never goes through you. Run `go tool tifa deploy env set NAME` with nothing on its stdin, or `go tool tifa deploy setup --yes --cache-purge-token` when setup lists that token as left to do: tifa opens a page on `http://127.0.0.1:<port>/<code>` in the user's browser and prints that URL on stderr. Give the user the URL and say what to type there, then wait: the command goes on once they send it, or stops after 10 minutes. Never ask for the secret in chat and never pipe it into the command yourself. See `docs/build-and-deploy/deploy-operate.md#secrets-without-a-terminal`.
- A deploy builds on this machine (never on the server), uploads to `releases/<id>/`, switches `current`, restarts through the socket (no request is refused) and asks `GET /healthz` on the server for up to `deploy.start_timeout` (30 seconds by default, 1s to 10m). Visitors wait on the socket while the release starts, so a long start is a stall of the site. 200 to 299 passes. The program answers 200 there before `OnRequest`, and `app/healthz/route.go`, which `tifa new` writes and which pings the database, answers in its place. Otherwise it prints the log of the app, starts the release before again and exits with 1. Then it prints `visitors: <url>`, and with `front: none` whether the ports answered from this machine.
- `deploy.connect: cloudflare` puts your own machine behind the tunnel, so the server needs no open ssh port once CI goes through it too or does not deploy (Tifa never closes the ssh port: the person closes it after a deploy through the tunnel worked). With cf logged in, setup makes an Access service token for this machine (`tifa-machine-<ssh host>-<machine>-<random>`, with its own policy on the Access application of the ssh host name, every machine its own), keeps its secret only in `~/.tifa/ssh/<ssh host>.conf` (mode 600, never printed), installs cloudflared when missing (brew, winget, else it says where to get it, and `--yes` applies it), writes a marked block at the top of `~/.ssh/config` that only has `Include` of that file, checks `ssh tifa@<ssh host>` (no human step, it retries for up to a minute while Cloudflare catches up), and then sets `TIFA_DEPLOY_HOST` in `.env` to the ssh host (when the value came from the environment or `--host`, it only says what to set once the check passed). A run again makes the token again when the file or Cloudflare lost it, and puts its policy back. `tifa deploy remove` deletes the tokens, their policies, the block and the file. See `docs/build-and-deploy/deploy-cloudflare.md#connect-cloudflare`.
- The log of the app: `go tool tifa deploy logs`, which reads it over ssh as `tifa`. Never tell the user to log in to the server for it. Records: `/srv/tifa/<app>/deploys.log`, which `go tool tifa deploy status` reads. The last 5 releases stay.
- `go tool tifa deploy remove` deletes `/srv/tifa/<app>` with `shared/.env` and the data in `shared/`, so ask the user before you run it with `--yes`. It removes only what Tifa made, the tunnel and cloudflared only with the last app of the server, and keeps `.github/workflows/tifa-deploy.yml`, which fails each push until the user deletes it. Without cf or gh logged in it removes the rest, lists what is left and exits non-zero: run it again after the login. See `docs/build-and-deploy/deploy-operate.md#logs-status-and-remove`.

See `docs/build-and-deploy/deploy.md#deploy-with-tifa-deploy`.

## Building for Linux and running it

The server render engine runs on linux and darwin, on amd64 and arm64, and windows on amd64 and arm64. Build on your machine for the server:

```sh
GOOS=linux GOARCH=amd64 $(go tool -n tifa) build -o bin/myapp-linux
scp bin/myapp-linux server:/srv/myapp/myapp
```

`GOOS=linux go tool tifa build` does not work, because `GOOS` then also applies to building the Tifa command itself. Build on your machine or in CI and copy the binary. Do not build on a 1 GB VPS: the build needs more memory than the running app.

On the server:

```sh
SERVER_ADDR=0.0.0.0:9527 ./myapp
```

- Run it from the folder it keeps data in. A relative path such as the `app.db` of the `tifa new` template (or the setting `db.path`, `DB_PATH`) is resolved against the working directory. Back up or mount that folder.
- SIGINT and SIGTERM stop it gracefully: new connections stop, in-flight requests finish within `server.shutdown_timeout`, then `OnShutdown` runs. A systemd unit or a container needs nothing more than the executable, the environment and a writable data folder.
- `FROM scratch` containers work: the program embeds the time zone database.
- Ports below 1024 on Linux need `sudo setcap cap_net_bind_service=+ep ./myapp` after each copy, or `AmbientCapabilities=CAP_NET_BIND_SERVICE` in a systemd unit, or high ports published by the container (`-p 443:8443`).

## HTTPS

Off by default. Leave it off behind a CDN or a proxy that ends TLS. Turn it on when the program faces the internet:

```yaml
server:
  tls_domains: example.com,www.example.com
  tls_email: ops@example.com   # optional
```

- `tls_cache` (`certs` in the working folder unless set) must survive restarts and deployments (mount a volume). Without it every start asks for new certificates and Let's Encrypt limits that to 5 a week per set of names.
- DNS must point at the machine, and port 443 or 80 must be reachable. Port 80 (`server.http_addr`) redirects to HTTPS. Wildcards and IP addresses are not supported.
- Your own certificate instead: `tls_cert` and `tls_key` (PEM, reloaded when they change). Setting both ways fails.
- With HTTPS on, the program listens on `:443` unless `server.addr` is set, and sends `Strict-Transport-Security` (a year, no `includeSubDomains`, no `preload`). HTTP/2 comes with it, which loads pages with many files faster than HTTP/1.1.

## Behind a CDN or proxy

- Leave HTTPS off in the program and let the CDN end TLS. Listen on `0.0.0.0:<port>`.
- Do not rewrite `Host` or `Origin`. CloudFront sends the origin's domain as `Host` unless an origin request policy such as `AllViewer` forwards the viewer's. Cloudflare keeps the host unless an Enterprise Origin Rule overrides it. The cross-site write check compares them, and a rewritten `Host` makes your own POST requests look foreign (403 with `cross-origin request detected`). Modern browsers are judged by `Sec-Fetch-Site`, which proxies pass on.
- Compression: the program compresses text answers with gzip or zstd itself. If the CDN or proxy compresses (brotli, for example), set `server.compress: false`. A proxy leaves an answer that already has a `Content-Encoding` alone.
- Caching: pages and navigation data are `private, no-cache` by default, so a CDN does not store them. Keep it that way, apart from the pages that opt in with `Cache`. The navigation data of a page is the page URL plus the query parameter `_tifa`, so even a cache that keys by URL alone keeps the two apart, and it is always `private, no-cache`. Let the CDN cache `/assets/` (hashed, cached for a year), the files in `public/` and the pages with `Cache`. Do not set `Cache-Control: public` yourself on other pages or on handlers that serve the same URL as a page. `/__tifa/session` answers per visitor and is `private, no-store`: do not cache it either.
- Pages with `Cache`: they are anonymous, so the CDN may keep one answer for all visitors, and the HTML request needs no cookie. Tell the CDN to follow the origin's `Cache-Control`: it takes `s-maxage` (the whole time of the page) and subtracts `Age` (the seconds since Tifa made it), so Tifa and the CDN together keep a page no longer than `Cache`, and Tifa answers a revalidation with a 304 from its own entry. The navigation data of the same path (the request with `?_tifa=`) is different: it needs the session cookie to carry the session of the browser, and it must not be shared. So the cache key must include the query string (at least `_tifa`), or the CDN must bypass the cache for requests with `_tifa`. Drop the cookies only by path for the HTML of the page, never for the same path with `_tifa`. CloudFront: not the managed policy `CachingOptimized` for these pages, since its minimum TTL of 1 second overrides the headers. Make a cache policy with a minimum TTL of 0, no cookies and the query string (at least `_tifa`) in the key. The managed `UseOriginCacheControlHeaders` has a minimum TTL of 0 but puts all cookies in the key. Cloudflare: HTML is not cached by default, so add one Cache Rule "Eligible for cache" for these paths, with Edge TTL set to "Use cache-control header if present, bypass cache if not", never "Ignore cache-control header and use this TTL". Its docs do not say how `s-maxage=N` combines with `max-age=0`, so check that a second request is a hit. Google Cloud CDN: cache mode `USE_ORIGIN_HEADERS` (the default `CACHE_ALL_STATIC` is also safe), not `FORCE_CACHE_ALL`, and no query string list that leaves out `_tifa`. Azure Front Door: caching is off until you turn it on in the route. Use the Rules Engine behavior "Honor origin" (not "Override always"), and the query string behavior "Use Query String". It never caches `private`, `no-cache` or `no-store`, supports `Last-Modified` but not ETag, and caches 1 to 3 days when no `Cache-Control` is sent. `stale-if-error` helps a CDN only when Tifa itself is down, because Tifa serves its own old page when it is up. CloudFront and Cloudflare honor it, Google Cloud CDN's docs say it has no effect. After a deploy, clear the CDN's pages, or a visitor can get an old page whose scripts are gone (see "Pages open while you deploy" in docs/start/app.md).
- Do not make the CDN ignore the origin's cache headers. Use a cache policy that follows them for the HTML. CloudFront: not `CachingOptimized` for pages (its minimum TTL of 1 second overrides `private` and `no-store`), use a policy with a minimum TTL of 0, or no caching for everything except `/assets/*` and the `public/` paths. Cloudflare: no Cache Rule that sets "Ignore cache-control header and use this TTL" for pages, and Browser TTL "Respect origin TTL" in the rule, or the zone's Browser Cache TTL (4 hours by default) makes browsers keep pages with `Cache` and public files that long. Google Cloud CDN: not `FORCE_CACHE_ALL`, use `USE_ORIGIN_HEADERS`. Settings and sources: docs/build-and-deploy/deploy-proxy.md, section "CDN settings".
- A page with per-user data is already safe by default. Do not override `Cache-Control` on it with a public value.
- After a write that changes what pages with `Cache` show, purge those pages in the CDN. Tifa keeps no copy of them, so there is nothing to expire in the program.
- Cross-site writes: `server.trusted_origins` (comma-separated origins such as `https://admin.example.com`) lets chosen sites send POST, PUT, PATCH and DELETE. `server.cross_site_paths` (patterns such as `POST /auth/apple/callback`) skips the check for a provider callback, and that handler must prove the request is real itself.
- Over HTTPS, compression can leak a secret through the length of an answer (BREACH) when an answer repeats something from the request and also carries a secret such as a CSRF token. Set the header `No-Gzip-Compression` on such an answer, or turn `server.compress` off.

## Sizing

- CPU: about 73 page renders a second per physical core for workbench-style pages, about 34 for heavier storefront pages. A cloud vCPU is often one hyperthread, so plan on about 0.63 of that per vCPU. Leave `ssr.vms` at the default (the CPU count, which follows a container's CPU limit). More VMs than CPUs only slows each render.
- Memory: about 45 MiB for the process plus 12 to 16 MiB per VM. Heavier pages need up to about 21 MiB per VM.
- Only a full page load renders. Browser navigation fetches JSON that Go writes without a VM. API routes, render memo hits, and 304 answers do not render either.
- Overload answers 503 with `Retry-After: 1` from Go, without a VM and without calling `OnError`. `errors.Is(err, tifa.ErrSSRBusy)` matches it in `OnRequest`.
- `tifa.Stats()` returns the VMs loaded, rendering and waited for, the renders, failures, render time and 503 refusals, and the hits, misses and entries of the render memo, in total and for each route, with `SamePage`, the renders whose data changed while the page did not, plus `Runtime` (goroutines, heap, GC, CPU from `runtime/metrics`), `Process` (build, uptime) and `App`, the sections added in `OnStart` with `tifa.AddStats("sqlite", func(ctx context.Context) (any, error) { return sqlite.Stats(), nil })`: a plain struct with Go field names and no json tags, durations named `...Time`, byte counts `...Bytes`, called only when the stats are read. With `server.debug_socket` set to a path (tifa deploy setup sets it on the server), the program answers `GET /stats` on that Unix socket, mode 0600, and `./app stats` prints the JSON. On a deployed app, `go tool tifa deploy status` ends with checks of those numbers (memo that never hits because Load data changes, 503s from the render queue, VMs replaced for memory, failed renders, Go memory near GOMEMLIMIT), each with the setting or fix to change, and `go tool tifa deploy stats [--json]` shows every number per server and summed (docs/build-and-deploy/deploy-operate.md, section "What the program says about itself"). Every program answers `GET /healthz` with 200 unless the app has its own route there, as `tifa new` writes one that pings the database (docs/build-and-deploy/deploy-by-hand.md, section "Health check"). Tifa has no metrics route: you write a `GET /metrics` that writes the stats in the Prometheus text format. Code and what to read in the numbers: docs/build-and-deploy/monitoring.md.
- Code that recurses without end can add up to about 26 MB per VM for a moment. On a small machine lower `ssr.vm_stack_depth` (2000 keeps normal pages working).

## Notices to ship with the program

The executable embeds locale and time zone data and other code under licenses that ask for their notices to go with every copy you give to others. For your own server, nothing is needed. When you hand the program out, follow Notices to ship with the program (`docs/build-and-deploy/build.md#notices-to-ship-with-the-program`).
