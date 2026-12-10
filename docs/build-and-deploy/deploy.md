---
summary: 'Deploy a Tifa app to a VPS with `tifa deploy`: the `deploy` block of tifa.yaml, naming the server, deploy, roll back, more developers'
description: 'Deploy a Go app to your own Linux VPS with tifa deploy, restart it without refusing requests, and roll back on its own when a release fails its check.'
audience: app
order: 10
read_when:
  - Putting a Tifa app on a VPS or in a container for the first time
  - Running tifa deploy, tifa deploy setup or tifa deploy rollback, or a deploy failed its health check and went back
  - Naming the server of tifa deploy with TIFA_DEPLOY_HOST, or finding out which server it uses when you named none (~/.tifa/config.yaml, TIFA_HOME), or choosing deploy.front, deploy.connect or deploy.auto in tifa.yaml
  - Choosing deploy.front, or a deploy command stopped because deploy.front is not set or front: cloudflare cannot go on
  - Giving a slow start more time with deploy.start_timeout, or running tests before a deploy and a message after it
  - Running migrations or another command of the app with the new release before it starts, with deploy.release_command
  - A deploy stops to ask `Apply this plan?`, or says to run it again with `--yes`, because the server is not ready
  - Giving a second developer machine access to deploy
---

# Deploy to a VPS

To deploy a Go web app to a VPS, run `tifa deploy`: it puts the app on your own Linux server over ssh, restarts it without refusing a request, and rolls back by itself when the new release fails its health check.

A Tifa app is one executable. The server needs that file, the settings in its environment, and a folder it may write data to. It needs no Node, no process manager and no Redis. Tifa keeps sessions in memory unless the app sets a store, and an app made by `tifa new` keeps them in its SQLite database, so a restart signs nobody out. Several copies of the program on one machine can share that database file. Copies on more than one machine need a [store they share](../pages-and-data/sessions.md#where-to-store-sessions), such as Redis or a database server.

`tifa deploy` puts a Tifa app on your own server, and one command sets up the whole CI/CD path from push to live.

`go tool tifa deploy` puts the app on a Linux server with systemd over ssh: it builds on your machine for the server, uploads the program, restarts the app without refusing a request, checks it on the server and goes back to the release before when the check fails. Visitors reach the app through a Cloudflare Tunnel (the way `tifa new` sets up), directly with the app's own HTTPS, through something of yours such as a load balancer, or through an nginx that Tifa installs. The server needs no Docker, no Node and no deploy program of its own.

`tifa.yaml` says what you want. `go tool tifa deploy setup` makes the server, Cloudflare and GitHub match it. `tifa.yaml` is committed, so neither a secret nor the place of the server goes in it.

```yaml
site:
  url: https://shop.example.com   # the domain is the host of this URL
deploy:
  front: cloudflare  # what sits between visitors and the app: cloudflare | none | external | nginx. Needed, no default
  connect: direct  # how this machine reaches the server over ssh: direct | cloudflare
  release_command: migrate  # a command of the app that each deploy runs once with the new release before it starts it. Left out: none
  start_timeout: 30s  # how long a new release may take to start and answer /healthz: 1s to 10m
  auto:            # deploy by itself from GitHub Actions. No block: you deploy by hand only
    branch: main   # the branch that deploys. Left out: the default branch of the repository on GitHub
    needs: ci.yml  # the workflow file in .github/workflows that must pass first. Left out: ci.yml. none: do not wait
    connect: direct  # how the runner reaches the server over ssh: direct | cloudflare | tailscale. Left out: deploy.connect
```

- Where the server is does not go in `tifa.yaml`, because a public repository would show it. Name it on your machine, first match wins:
  1. the flag `--host`
  2. the environment variable `TIFA_DEPLOY_HOST`
  3. `TIFA_DEPLOY_HOST` in the file `.env` at the root of the app, which git ignores (see [.env](config.md#env). The program itself takes no notice of that name)
  4. the servers `tifa deploy setup` and `tifa deploy` remembered in `~/.tifa/config.yaml` (see [The servers Tifa remembers](#the-servers-tifa-remembers))

  ```sh
  # .env
  TIFA_DEPLOY_HOST=ssh://203.0.113.7:2222
  ```

  The value is what `ssh` takes as a destination: a Host of `~/.ssh/config` (an alias such as `vps`, so `~/.ssh/config` supplies the address, the port, the keys and a `ProxyJump`), a host name, or an `ssh://host[:port]` URL. Tifa picks the user itself, root for the steps that change the system and `tifa` for the rest, so leave the user out unless root cannot log in (see [When root cannot log in](#when-root-cannot-log-in)). A path, a query or another scheme is refused. With none of the four set, every `tifa deploy` command stops and says so.
- `front` is what sits between visitors and the app: `cloudflare`, `none`, `external` or `nginx`. It has no default and `tifa deploy` stops without it. See [Choose a front](#choose-a-front).
- `connect` is how your machine reaches the server over ssh. With `direct`, the default, ssh uses `TIFA_DEPLOY_HOST` as it is, with what your `~/.ssh/config` says for it: a public address, a name on your Tailscale tailnet or a `ProxyJump` all count as direct. With `cloudflare`, your machine goes through the Cloudflare Tunnel with an Access service token of its own, so the server needs no open ssh port (see [`connect: cloudflare`](deploy-cloudflare.md#connect-cloudflare)). It needs `front: cloudflare`, because the ssh host name is made from the domain.
- `release_command` is a command of the app with its arguments, such as `migrate` or `migrate --verbose`, that each deploy runs once on the server with the program of the new release, before it starts that release, while the old one still serves. The words are split at spaces and each goes to the program as it is: no quotes, no shell. Left out, nothing runs. See [The release command](#the-release-command).
- `start_timeout` is how long a new release may take to start and pass its health check, written as a Go duration such as `45s` or `2m`. It is whole seconds from `1s` to `10m`, and `30s` when left out. The check of the release that a failed deploy goes back to, and of the release `deploy rollback` starts, gets the same time. See [A slow start](#a-slow-start).
- `auto` turns the deploys from GitHub Actions on, by being there. Without the block you deploy by hand only. `auto: {}` takes the defaults, and `auto:` with nothing after it is an error. It has three keys, and no others:
  - `branch` is the branch that deploys: a push to it, once the workflow in `needs` passed. Left out, it is the default branch of the repository on GitHub.
  - `needs` is the file in `.github/workflows` that must pass first, written as a file name such as `ci.yml` (no folder). Left out, it is `ci.yml`, which `tifa new` writes. `none` waits for nothing: the deploy runs on every push to the branch. See [Deploy from GitHub Actions](deploy-github-actions.md#deploy-from-github-actions).
  - `connect` is how the GitHub Actions runner reaches the server over ssh: `direct`, `cloudflare` or `tailscale`. Left out, it is the `connect` of your machine. The runner is a new machine on the internet each time, so it needs a way that works from anywhere: an open ssh port (`direct`), the Cloudflare Tunnel (`cloudflare`, which needs `front: cloudflare`), or your tailnet, which it joins (`tailscale`, see [`connect: tailscale`](deploy-github-actions.md#connect-tailscale)). A `TIFA_DEPLOY_HOST` that is a Tailscale address (a name under `ts.net` or an address in `100.64.0.0/10`) with `direct` here is refused, since the runner cannot reach it: write `connect: tailscale` under `auto`. So is `direct` here with `connect: cloudflare` for your machine, since setup then moves `TIFA_DEPLOY_HOST` to the ssh host name, which only the tunnel reaches: write `connect: cloudflare` under `auto`, or `connect: direct` for your machine.
- Only GitHub is supported.

**Inputs.** The values that belong to you and not to the repository are read the same way every time: the flag when the input has one, else the environment variable, else the line in the file `.env` at the root of the app. Tifa reads that file. Setup never writes a token into it and never prints one. The only line it ever writes there is `TIFA_DEPLOY_HOST`, which `connect: cloudflare` moves to the ssh host name once ssh through the tunnel works (see [`connect: cloudflare`](deploy-cloudflare.md#connect-cloudflare)), and only when the value is already in `.env`.

| Input | Flag | What it is | Comes from |
| --- | --- | --- | --- |
| `TIFA_DEPLOY_HOST` | `--host` | Where the server is | flag, environment, `.env`, then `~/.tifa` |
| `TIFA_DEPLOY_CF_PURGE_TOKEN` | none | A Cloudflare token that can only clear the cache of one zone. Overrides the one setup keeps on the server (see [Clearing the CDN cache](deploy-cloudflare.md#clearing-the-cdn-cache)) | environment, `.env` |
| `TIFA_DEPLOY_CF_ZONE_ID` | none | The ID of that zone, needed with the token above | environment, `.env` |
| `TIFA_DEPLOY_GITHUB_TOKEN` | none | A fine-grained GitHub token, for setup and remove when gh is not there | environment, `.env` |

A `TIFA_DEPLOY_` name in `.env` that tifa deploy does not read stops the command too, and the error names the closest one.

What you need: a Linux server with systemd, on x86_64 or aarch64, that you can reach with `ssh root@<TIFA_DEPLOY_HOST>` once, or as a user with passwordless sudo (tested on Ubuntu 24.04). On your machine, what `tifa build` needs (Go, and Node for an app with pages) and `ssh`. For `front: cloudflare` and `connect: cloudflare`, [cf](https://developers.cloudflare.com/cf/get-started/), the Cloudflare CLI, version 1.0 or later, installed (`pnpm add --global cf`) and logged in (`cf auth login`). Setup and remove tell the two apart: without cf on the PATH they say to install it, with cf installed they ask for the login. For `connect: cloudflare`, also [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) on your machine: setup installs it with `brew install cloudflared` on macOS or `winget install --id Cloudflare.cloudflared -e` on Windows, and on Linux, or without brew or winget, it tells you where to get it. For `front: nginx`, a server with apt (Debian or Ubuntu), which setup installs nginx and certbot with as root. For `auto`, [gh](https://cli.github.com/) logged in (`gh auth login`), or without gh a fine-grained token in `TIFA_DEPLOY_GITHUB_TOKEN` (see [Deploy from GitHub Actions](deploy-github-actions.md#deploy-from-github-actions)). For `auto.connect: tailscale`, a server that is on your tailnet (Tailscale installed and logged in there), and a Tailscale credential that you make in the Tailscale console (see [`connect: tailscale`](deploy-github-actions.md#connect-tailscale)). On a terminal, setup installs and logs in cf and gh for you (see [Set up with a plan](deploy-setup.md#set-up-with-a-plan)).

The first time, run `go tool tifa deploy`: on your machine it prepares the server first (see [A server that is not ready](#a-server-that-is-not-ready)). `go tool tifa deploy setup` does that and also Cloudflare and GitHub, see [Set up the server](deploy-setup.md). After that you only deploy and, when a release is bad, roll back.

Without a terminal, as when an agent or a script runs the command, ssh asks nothing: a server whose host key is not in your `known_hosts` yet stops the command, and the error gives the command that accepts the key. A server that ssh reaches directly gets 15 seconds to answer, unless your ssh configuration sets its own `ConnectTimeout`. One reached through a `ProxyCommand` or `ProxyJump` waits as long as that takes.

## Choose a front

`deploy.front` says what sits between visitors and the app. It has no default, so what `tifa.yaml` says is what runs. `tifa deploy setup` and every other `tifa deploy` command stop when it is missing and list the four values, each with when to use it. `tifa build` and `tifa dev` do not need it. `tifa new` writes `front: cloudflare`.

An app that never wrote it ran with `none` before it was needed. To keep things as they were, write `front: none`.

| Value | What sits between | HTTPS | Ports open to the world | What Tifa manages | Apps on one server | Servers |
| --- | --- | --- | --- | --- | --- | --- |
| `cloudflare` (recommended) | Cloudflare, through a Tunnel | Cloudflare | none | The Tunnel, DNS, cache rules, clearing the cache after a deploy | Several, told apart by domain | One |
| `none` | Nothing: the app faces visitors | The app, with Let's Encrypt or your own certificate | 80 and 443 with a domain, 80 with only an IP address | The ports, the certificate, ufw | One | One |
| `external` | Something of yours: a load balancer, a CDN, a proxy, a private network | What is in front, or nothing on a private network | The port of `server.addr`, which you restrict yourself | The deploy only. It prints the targets for the balancer and opens no firewall | Several, one port each | One or several |
| `nginx` (optional, not recommended) | An nginx that Tifa installs | nginx with certbot | 80 and 443 | nginx, one site per app, the certificates | Several, sharing 443 | One |

- **`cloudflare`.** The server opens no port: cloudflared on the server connects out to Cloudflare, which does HTTPS, the CDN and DDoS protection. Needs a domain in Cloudflare and cf logged in (see [Set up the server](deploy-setup.md#set-up-with-a-plan)).
- **`none`.** Visitors reach ports 80 and 443 by default, so the ports follow `site.url` and never `server.addr`. With a domain, 443 serves HTTPS and 80 answers Let's Encrypt and redirects everything else to HTTPS. With only an IP address there is no certificate, and only plain HTTP on 80 opens. To serve HTTPS on another port, use `cloudflare` or `nginx`.
- **`external`.** Whatever is in front connects to the address and port of `server.addr` (see [Behind your load balancer](deploy-proxy.md#behind-your-load-balancer)). Tifa opens no firewall for it, and [harden](deploy-harden.md) does not open that port either: let only what is in front reach it.
- **`nginx`.** For one server that holds several apps when you do not use Cloudflare, for example in mainland China. See [Behind nginx](deploy-proxy.md#behind-nginx).

### Which front for your setup

| What is in front of your server | Write |
| --- | --- |
| Cloudflare, managed by Tifa | `cloudflare` |
| Your own Cloudflare, SSL mode Full (strict) | `none`, with a certificate from Let's Encrypt or an uploaded Origin CA certificate |
| Your own Cloudflare, SSL mode Flexible | `external`, with `server.addr: ":80"` |
| CloudFront with an ordinary origin | `none` or `external` |
| CloudFront VPC origins (the origin is in a private subnet) | `external`, with the private address in `server.addr` |
| A load balancer of your cloud provider, or a proxy of your own | `external` |
| A CDN in mainland China | `none` or `external` |
| Several apps on one server, no Cloudflare | `nginx` |
| An IP address and no domain | `none` (plain HTTP on port 80) |

Only `cloudflare` clears the CDN cache after a deploy. With another CDN, clear it yourself after each deploy: a deploy deletes the old `/assets/` files, so a cached old page can break for as long as its `s-maxage`. See [After a deploy](deploy-by-hand.md#after-a-deploy).

An app on several servers uses `external`. `connect: cloudflare`, of your machine or of `auto`, goes only with `front: cloudflare`.

### When cloudflare cannot go on

Setup never falls back to another front, and it does not go on without Cloudflare either: when a check fails it prints the plan, so you see what it would do, and stops before changing anything, with `--yes` too. It exits with status 1. Going from a Tunnel to `none` would turn a server with no open port into one with ports 80 and 443 open to everyone, and you should decide that. Setup checks, cheapest first, and stops at the first failure with what to do:

1. **`site.url` has a domain.** A Tunnel routes a domain, so an IP address, `localhost` or a missing `site.url` stops setup. Set `site.url`. With only an IP address, write `front: none` (plain HTTP on port 80) or `front: external`.
2. **cf is installed and logged in.** On a terminal, setup installs it and opens the login. Without a terminal it stops and lists the steps, and you only click in the browser.
3. **The domain is in the account cf is logged in to.** Add the domain to that account (change the name servers of the domain to the ones Cloudflare gives you), or log cf in to the account that has it.

Not having cf, or not wanting Tifa to manage Cloudflare, is not the same as not using Cloudflare. If you would rather not have Tifa manage Cloudflare through cf, for example because you manage DNS and the proxy yourself in the Cloudflare dashboard, write `front: none` or `front: external`, and pick the one from the table above. Setup never edits `tifa.yaml`: it names the line to add or change.

## When root cannot log in

Many cloud images, such as those of AWS, Google Cloud and Azure, let no one log in as root. Put the user you log in with in front of the host: `ubuntu@203.0.113.7`, or `ssh://ubuntu@203.0.113.7:2222`. That user needs passwordless sudo. Tifa logs in as it for the steps that need root (the first setup, the ports, ufw, nginx, the tunnel) and runs them with `sudo -n`. Deploys, logs and the other steps still log in as `tifa`. Without passwordless sudo, setup stops at its first look at the server, before it changes anything there, and says what to add. With no user, or with `root@`, Tifa logs in as root.

Setup gives `tifa` the keys in the `~/.ssh/authorized_keys` of that user, so the key you log in with works for deploys too. The user stays with the host: `~/.tifa/config.yaml` keeps it, and so does `TIFA_DEPLOY_HOST` when [`connect: cloudflare`](deploy-cloudflare.md#connect-cloudflare) moves it to the ssh host name.

When the provider gave you a key file, such as the `.pem` of an AWS key pair, name it in `~/.ssh/config`, since Tifa runs the system `ssh`:

```
Host myserver
    HostName 203.0.113.7
    IdentityFile ~/.ssh/aws-key.pem
```

Then set `TIFA_DEPLOY_HOST=ubuntu@myserver` in `.env`, or pass `--host ubuntu@myserver`. On AWS the user is `ubuntu` on Ubuntu and `ec2-user` on Amazon Linux. ssh refuses a key file that others can read, so run `chmod 600 ~/.ssh/aws-key.pem` first.

## Deploy

```sh
go tool tifa deploy
```

1. Asks the server for its system and builds the app for it on your machine, as [Building for another system](build.md#building-for-another-system) does. Nothing is built on the server. On a server that setup prepared but that has no folder for this app yet, it makes the folder, port and units first, as `tifa` and without root. A server that is not ready, such as one without the user `tifa`, gets its setup first, see [A server that is not ready](#a-server-that-is-not-ready).
2. Uploads the program, gzipped, into `/srv/tifa/<app>/releases/<id>/`, where `<id>` is the time of the deploy in UTC, and checks its SHA-256 there.
3. With `release_command`, runs that command with the new program while the old release keeps serving (see [The release command](#the-release-command)). When it fails, the deploy stops here.
4. Points `/srv/tifa/<app>/current` at it and restarts the service. The socket stays open, so requests that come meanwhile wait and get answered (see [Restart without dropping requests](deploy-by-hand.md#restart-without-dropping-requests)).
5. Checks the new program on the server: `GET /healthz` once a second, for up to `start_timeout` (30 seconds unless you set it), until it answers with a status from 200 to 299. It asks on the loopback, and an app with its own HTTPS over HTTPS for its domain, as a visitor would. The program answers 200 there once it serves, and the route `tifa new` writes in its place also pings the database ([Health check](deploy-by-hand.md#health-check)). `OnStart`, migrations included, must finish within that time (see [A slow start](#a-slow-start) and [How long a migration may take](../guides/database.md#how-long-a-migration-may-take)).
6. When the check passes, writes the deploy down and keeps the last 5 releases. When it fails, it prints the last lines of the log of the app, starts the release that ran before again, and exits with 1. If there is no release that ever passed, it stops the app.
7. With `front: cloudflare`, clears the CDN cache of that host name (see [Clearing the CDN cache](deploy-cloudflare.md#clearing-the-cdn-cache)).
8. Says where visitors reach the app: `visitors: https://shop.example.com`, or `http://<address of the server>` without a domain. With `front: none` or `front: nginx` it then asks the app on its ports from your machine, and when one does not answer it says that the firewall or a security group of your provider may block it, which Tifa does not change. With `front: external` it lists the targets and the health check for the balancer instead, and says when the port of the app answers from your machine (see [Behind your load balancer](deploy-proxy.md#behind-your-load-balancer)).

### A server that is not ready

On your machine, `tifa deploy` that finds the server not ready for the app does the server part of `tifa deploy setup` itself, and goes on with the release. It does this when:

- the server has no user `tifa` yet, or its systemd does not run at boot
- the app has no port on the server, or its port is not the one `server.addr` says, or not the same on each of several servers
- the app serves visitors itself and `tifa` may not open port 80 yet
- visitors cannot reach the app: with `front: nginx` the server has no nginx site for it, and with `front: none` the app listens on the loopback only (an app of an older setup)

It prints the same plan as `tifa deploy setup`, with a line that says what was missing, and asks the same way: `Apply this plan? [y/N]` on a terminal. Without a terminal it prints the plan and stops until you run `tifa deploy --yes`, which applies it. Nothing changes before you agree.

Only the server part runs: the user, the folder, port and units of the app, ufw for the ports of an app that serves visitors itself, and the nginx and certificate of `front: nginx`. Cloudflare, GitHub Actions and the ssh host name of `connect: cloudflare` are left to `go tool tifa deploy setup`, which needs cf, gh or a token. When `tifa.yaml` has them, the deploy says so after the server is ready. `tifa deploy harden` never runs by itself: the server may serve other things, so you run it when you choose to (see [Harden a VPS](deploy-harden.md)).

In CI, `tifa deploy` changes no server: it stops and says to run `go tool tifa deploy setup`, as before.

Every deploy and rollback is a line of `/srv/tifa/<app>/deploys.log`: the time, the release, the git commit (with `-dirty` when the app had changes not committed), `deploy` or `rollback`, and `ok`, `failed` (the health check) or `failed-release-command`. The upload never includes `.env`. One deploy of an app runs at a time.

## A slow start

`tifa deploy` stops the old program and starts the new one behind the systemd socket, so the site is never refused. But while the new release starts, `OnStart` and its migrations included, the requests of visitors wait on the socket. A longer `start_timeout` allows a slower start, and a slow start is a stall of the whole site for that long: with `start_timeout: 5m`, a migration that takes four minutes holds every visitor for four minutes.

A release that does not answer `/healthz` within `start_timeout` counts as failed. The old release then runs again. When the work that did not finish was a migration, the file that was running is undone (each file runs in a transaction of its own), and the files before it stay. Either raise the setting to fit the work, or make the slow work smaller: split a migration, or run a long index build by hand at a quiet time (see [How long a migration may take](../guides/database.md#how-long-a-migration-may-take)). Or run the migrations before the start, while the old release serves: [The release command](#the-release-command).

```yaml
deploy:
  start_timeout: 2m
```

## The release command

By default the migrations run in `OnStart`, so the site pauses while they run (see [A slow start](#a-slow-start)). For a migration that takes longer than a pause you want, such as an index on a large table, run it before the start instead:

```yaml
deploy:
  release_command: migrate
```

`migrate` is the command that `tifa new` writes into `db.go` and adds in `OnCommand` of `app/hooks.go`. It runs the same migrations as `OpenDB`, and does nothing when the database file is not there yet, since the service makes it, or restores it with `db.backup`, at its first start. Any [command of the app](../guides/commands.md) works, with its arguments.

Once per deploy, after the upload and before `current` points at the new release:

- The command runs with the program of the new release, as `tifa deploy run` runs one: as the user `tifa`, in `/srv/tifa/<app>/shared`, with the `.env` and settings of the service. Its output and error output are part of the output of the deploy.
- The old release keeps serving visitors meanwhile.
- It has no time limit of its own. `start_timeout` covers only the start that follows. Ctrl-C, or a lost connection, stops it, and the deploy with it.
- When it exits with a status other than 0, the deploy stops: `current` and the running program stay as they were, the release is written down as `failed-release-command`, a rollback cannot go to it, and `tifa deploy` exits with 1. A migration file that failed is undone, and the files before it stay, as at a start.
- When it passes and the start then fails its check, the deploy goes back to the release before, as always. The database keeps what the command did.
- A rollback, by hand or after a failed check, never runs it: the release it starts ran its command when it was deployed.

After the command, `OnStart` of the new release finds no migration left to run, so the start is as quick as any other. On your machine, in tests and with `tifa dev`, `OnStart` still migrates as before.

What it does not change: both ways need each release to run on the tables of the next (see [Keep a rollback working](../guides/database.md#keep-a-rollback-working)), since the old release serves on the new tables while the command runs, and on SQLite a long migration holds the write lock, so writes of the old release wait and then fail. The trade-offs are in [At start or before the switch](../guides/database.md#at-start-or-before-the-switch).

## Before and after a deploy

`tifa.yaml` has no place for commands to run before or after a deploy. Chain them where you already run commands.

On your machine, in a shell. `tifa deploy` exits with 1 when the release failed its check, so the step after it can tell. In `sh`:

```sh
go test ./... &&
  go tool tifa deploy &&
  curl -fsS -X POST -d 'shop deployed' "$NOTIFY_URL"
```

In PowerShell, check the exit status after each command, since Windows PowerShell 5.1 has no `&&` (PowerShell 7 has it, so the `sh` form works there):

```powershell
go test ./...
if ($LASTEXITCODE -ne 0) { exit 1 }
go tool tifa deploy
if ($LASTEXITCODE -ne 0) { exit 1 }
Invoke-RestMethod -Method Post -Uri $env:NOTIFY_URL -Body 'shop deployed'
```

In GitHub Actions, the two workflows that `tifa new` and `tifa deploy setup` write (see [Deploy from GitHub Actions](deploy-github-actions.md#deploy-from-github-actions)) are the two places. What must pass before a deploy goes in `.github/workflows/ci.yml`: the deploy waits for the workflow named by `auto.needs`, so a step that fails there stops the deploy.

```yaml
      - run: go tool tifa check
      - run: go test ./...
```

What runs after goes in `.github/workflows/tifa-deploy.yml`, after the step `Deploy`. Delete the first line of that file (the comment that starts `# Written by go tool tifa deploy setup.`) before you edit it, or setup writes the file again. A failed `Deploy` step skips the steps after it unless they say `if: always()`:

```yaml
      - name: Deploy
        # ... as setup wrote it
      - name: Tell the team
        if: always()
        env:
          NOTIFY_URL: ${{ secrets.NOTIFY_URL }}
          RESULT: ${{ job.status }}
        run: curl -fsS -X POST -d "shop deploy $RESULT" "$NOTIFY_URL"
```

Add `NOTIFY_URL` under Settings, Secrets and variables, Actions of the repository. The secrets of your machine and of CI are separate, so each one gets its own.

## Roll back

```sh
go tool tifa deploy rollback
```

It starts the newest earlier release that passed its check, checks it the same way, and clears the CDN cache. Run it again to go back further. The next `tifa deploy` makes a new release from your code.

To go to a release you pick, give its ID as `tifa deploy status` lists it:

```sh
go tool tifa deploy rollback 20261120T110000Z
```

That release can be older or newer than the one that runs. It must still be on the server and have passed its health check when it was deployed. If it is not, nothing changes and the error lists the releases it can go to. If it is the one that runs already, nothing changes and the command says so.

The database stays where it is. A rollback starts the older release on the tables the newer one left, with everything visitors wrote since, and the older release logs a warning with the newest migration the database ran. That works when each release runs on the tables of the next, as [Keep a rollback working](../guides/database.md#keep-a-rollback-working) describes. To undo data too, go back to an earlier time with the backup: [Undo a bad deploy](../guides/database.md#undo-a-bad-deploy).

## The servers Tifa remembers

After a setup or a deploy that worked, Tifa writes the server in `~/.tifa/config.yaml` (`%USERPROFILE%\.tifa\config.yaml` on Windows), so the next app on this machine needs no `TIFA_DEPLOY_HOST`. A server set up from another machine, or before the file was there, gets its entry on the first deploy from this machine. A deploy in GitHub Actions writes nothing. The file holds no secret, only the servers this machine has set up or deployed to:

```yaml
# Servers this machine has set up or deployed to with tifa deploy. tifa deploy uses the only one when an app names none.
# No secrets are kept here. To forget a server, delete its entry.
servers:
  - id: vultr-1a2b3c4d
    host: ssh://203.0.113.7:22
    apps:
      - {name: shop, path: /Users/me/shop, host: 'ssh://203.0.113.7:22'}
      - {name: blog, path: /Users/me/blog, host: 'ssh://203.0.113.7:22'}
```

- `id` is the host name of the server and the start of its machine ID, which setup and deploy read from it. A server keeps its entry when the way to reach it changes. `host` is the one a new app uses: the one that worked last.
- An app is the folder of its checkout on this machine (`path`), and `name` is only for messages. Another checkout of an app with the same name counts as a new app. Each app keeps the host that worked for it: with `connect: cloudflare` that is the ssh host name of the app's domain, once the check through the tunnel passed, else the address you gave. `remove` moves the `host` of the server to an app that stays when it was the host of the app that went.
- When an app names no server (flag, environment and `.env` come first), Tifa uses the only server in the file and prints one line that says which one, and what to put in `.env` to name another. An app whose folder is listed under one server goes to that server, even when there are several. With several servers and an app that is on none, the command stops, lists them and says to set `TIFA_DEPLOY_HOST=<host>` in `.env` or pass `--host`. The plan of `setup` and `remove` shows the file as the source of the server.
- A host taken from the file is checked in the first thing the command asks the server: if the machine there is not the one in the entry (an alias or an address that now points elsewhere), the command stops and names both IDs and the host. `tifa deploy logs` asks nothing first, so it does not check.
- `tifa deploy remove` takes the app off its entry, and the entry goes with its last app. It does so only when remove finished with nothing left for you, so a retry finds the same server.
- `TIFA_HOME` moves the folder. The file is mode 0600 in a folder of mode 0700, written through a temporary file and a rename, and a lock file next to it keeps two Tifa commands from losing each other's entry. A comment you add stays. A server listed twice (same `id`) is an error that names the file.
- To forget a server by hand, delete its entry, or the whole file. Nothing else depends on it. CI never reads it: in GitHub Actions a missing `TIFA_DEPLOY_HOST` is an error about the secret, and the workflow gets its server from that secret.

## More developers

Every machine that deploys needs its own access to the server, and setup does not carry it over. From a machine that can log in, add the public key of the new machine to the user `tifa` (with `connect: cloudflare`, use the ssh host name, which goes through the tunnel):

```sh
ssh-copy-id -i ~/.ssh/id_ed25519.pub tifa@vps
```

With `connect: cloudflare`, the new person also runs `go tool tifa deploy setup` with their own cf login, with `TIFA_DEPLOY_HOST=<ssh host>` in their `.env`: setup makes an Access service token for their machine, installs cloudflared and writes the block of their `~/.ssh/config`, and checks that ssh gets through, with nothing for them to click. The ssh host name is the one in the `.env` of the first person, or the one the plan of their setup printed. The new machine also needs to know where the server is: put `TIFA_DEPLOY_HOST=` in the `.env` of its checkout (or pass `--host` once, since a deploy that works remembers the server in `~/.tifa`), and `TIFA_DEPLOY_GITHUB_TOKEN=` there too when it runs setup without gh, and when the value is an alias, the same alias in its `~/.ssh/config`. Nothing else is stored on a machine, apart from the file with the secret of its own token under `connect: cloudflare`, which setup writes: `tifa.yaml` is in the repository and the rest lives on the server, in Cloudflare and in GitHub.
