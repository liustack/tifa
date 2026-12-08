---
summary: 'Logging with log/slog in a Tifa app: where the logs are, `tifa dev`, format, level'
description: 'Find your app''s logs in tifa dev, on a server or in a container, add your own lines with log/slog, and pick the log format and level.'
audience: app
order: 11
read_when:
  - Looking for the logs of an app, in `tifa dev`, on a server or in a container
  - Wondering what Tifa logs on its own, or why a request leaves no line
  - Logging from a route, a Load or a job, or choosing the format and the level of the log
  - Logging each request with its route, status and time, or turning the request line off or changing it
---

# Logging with log/slog

Logging in a Tifa app uses `log/slog`: Tifa writes its own messages with it, and your code uses the same logger. One call to `slog.SetDefault` in `OnStart` changes where all of it goes, in what format and from which level. A built program logs one line for each request, see [The request line](#the-request-line), and Tifa has no log level setting of its own. Under `tifa dev` the app writes its own line for each request, see [Log](../build-and-deploy/dev-errors.md#log).

## What Tifa logs

Every message starts with `tifa:`. The fields are the `slog` attributes of the line.

- `ERROR` `tifa: request failed`, with `method`, `path` and `err`: a route returned an error and the app has no `OnError`. With an `OnError`, Tifa logs nothing for it. Report the error there (see [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md)).
- `ERROR` `tifa: request failed after the response was written`, with `method`, `path` and `err`: the error came too late to change the answer. This one is logged with or without `OnError`.
- `ERROR` lines for a page that could not be rendered for anyone (`a render failed and no request waits for it`, `the page with the error failed too`), for a session that could not be written to the answer, and for a mistake in `tifa.SetSitemap` (`SetSitemap: <kind>`).
- `WARN` `tifa: refused a cross-site write`, with `method`, `path`, `reason`, `origin`, `sec_fetch_site` and `host`. See [Cross-site writes](../build-and-deploy/headers-and-origins.md#cross-site-writes).
- `WARN` `tifa: dropping a session`, with `why`, `method` and `path`: the stored session of a request could not be used (it expired, is damaged or does not fit the type that reads it), so the visitor is signed out.
- `WARN` once, when a sign-in comes over plain HTTP and the browser will drop the Secure cookie.
- `WARN` and `ERROR` lines from the render (`tifa: ssr:`): `WARN` for a call to `Intl` without a locale and for a read of the time or a random number in your code (see [Warnings in `tifa dev`](../pages-and-data/server-render.md#warnings-in-tifa-dev)) and for a VM that was replaced, with the reason. `ERROR` when the garbage collection of a VM failed, or a VM could not be replaced.
- `WARN` and `INFO` lines about HTTPS: the certificate that was obtained or loaded (`domain`, `valid_until`), a certificate that is not there yet, and HTTPS on a loopback address.
- `INFO` `tifa: listening on <address>`. It comes after `OnStart` returns, so a handler set there gets it. Under `tifa dev` the app does not print it.
- `INFO` `request`, one line for each request of a route, see [The request line](#the-request-line).
- `INFO` one-time notes: sessions are kept in memory, `sitemap.xml` lists only pages without parameters, and a page of `content/` was published.

Lines about a request use the `Context` forms, so a handler that reads the context of the request sees it.

## Logging from your code

Use `log/slog` and pass the context of the request, so that a handler that reads it, for a request ID or a trace, gets it:

```go
func POST(c *tifa.Ctx) error {
	// ...
	slog.InfoContext(c.Context(), "order placed", "order", id, "total", total)
	return c.JSON(201, order)
}
```

`slog.WarnContext`, `slog.ErrorContext` and `slog.DebugContext` work the same. Outside a request, such as in `OnStart` or a job, use `slog.Info` and the others.

## Format and level

`slog.SetDefault` in `OnStart` sets the handler for Tifa and for your code. The level is a setting of the handler. Here it comes from an option of the app (see [App options](../build-and-deploy/config.md#options-of-the-app)), so `LOG_LEVEL=debug` or `--log-level debug` changes it without a build.

`options.go`:

```go
var LogLevel = tifa.String("log.level", "info", "Log level: debug, info, warn or error")
```

`app/hooks.go`, which imports the root package, here `myapp`:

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

`slog.NewTextHandler` writes `key=value` lines for reading in a terminal. Without `SetDefault`, the log goes to stderr as text, at level `INFO` and above. To change the level while the program runs, keep a `slog.LevelVar` and pass `&slog.HandlerOptions{Level: &levelVar}`, then call `levelVar.Set(...)` from your own code.

## The request line

A built program writes one `INFO` line for each request of a route, once the app has answered, through the default logger and with the context of the request. It is `request` with these fields:

```text
time=2026-11-30T09:14:02.511Z level=INFO msg=request method=GET route=/projects/{projectId} status=200 duration=4.2ms bytes=18344
```

- `method` is the HTTP method.
- `route` is the template of the route, such as `/projects/{projectId}`, not the URL, so lines of one page group together and carry no ids or query. When no route matched, it is the path of the URL (a 404).
- `status` is what the app wrote. It is `0` when the connection was cut before an answer.
- `duration` is the time from the start of the request to the end of the answer.
- `bytes` is the size of the body the app wrote, before compression.

A request that is not for a route gets no line, as Phoenix and Rails leave out static files in production: the files of the browser bundle under `/assets/`, the files of the `public` folder, the built-in `/healthz` and `robots.txt`, the browser's own check of the session, and a cross-site write that Tifa refused with 403, which has its `WARN` line instead. A client navigation asks for its data with the `_tifa` query parameter, and `.p` marks a preload. Each is a request with a line of its own, so the number of lines is not the number of page views (see [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md#setting-up-in-onstart)). A stream, such as server-sent events, is logged when it ends, with its whole duration (see [Streaming and server-sent events](streaming.md)).

Under `tifa dev` the app writes its own line instead, with the URL and what the render memo did (see [Log](../build-and-deploy/dev-errors.md#log)).

### Changing the line

The line goes through `slog.Default()`, so `slog.SetDefault` in `OnStart` sets its format and where it goes, as for every message of Tifa (see [Format and level](#format-and-level)). A handler that adds a field from the context of the request, such as a request ID, adds it to this line too. To drop or rewrite the line, filter on `msg == "request"` in your handler. For a line with other fields, such as the path or the user, wrap the app with `tifa.SetHTTPHandler` in `OnStart` (see [Middleware, startup and graceful shutdown](../pages-and-data/hooks.md#setting-up-in-onstart)) and write your own with the method and `r.Pattern` after the app has answered.

### Turning it off

A very busy app may not want a line for each request. Set `server.request_log` to `false` in `tifa.yaml`, or use `--server-request-log=false` or `SERVER_REQUEST_LOG=false`. Then the program logs no request line, and the other messages stay.

## Where the logs go

- **`tifa dev`**: the terminal. With `--background`, all output goes to `.tifa/dev.log`: read it with `go tool tifa dev logs`, and follow it with `-f` (see [Logs](../build-and-deploy/dev-scripts.md#logs)).
- **A server set up with `tifa deploy`**: stdout and stderr go to systemd's journal. `go tool tifa deploy logs` prints the last 100 lines, `-n 500` for more and `-f` for the new ones. On the server, `journalctl --user -u tifa-<app>` as the user `tifa` does the same (see [Logs, status and remove](../build-and-deploy/deploy-operate.md#logs-status-and-remove)).
- **How long the server keeps them**: that is the journald setup of the server, not Tifa. With nothing changed, journald keeps the journal on disk when `/var/log/journal` exists, as on Ubuntu, and in memory when it does not (`Storage=auto`), where it is gone after a restart of the server. It limits itself in both cases: `SystemMaxUse` for the disk it may use defaults to 10% of the file system, at most 4 GB, and `SystemKeepFree` leaves 15% of it free, at most 4 GB. It uses the smaller of the two, and deletes the oldest files when it is full. `MaxRetentionSec` for the age is off by default, so the age of the oldest line depends on how much the app writes. `journalctl --disk-usage` shows what the journal uses now. To keep less, or for a time, add a file such as `/etc/systemd/journald.conf.d/tifa.conf` with `[Journal]` and `SystemMaxUse=500M` or `MaxRetentionSec=2week`, and run `sudo systemctl restart systemd-journald`. `sudo journalctl --vacuum-time=2weeks` cuts the journal once. The journal belongs to the whole server, so `tifa deploy` leaves it alone.
- **A container**: stdout and stderr. The runtime of the container, such as Docker or Kubernetes, collects them. Send the log to stdout, as the example of [Format and level](#format-and-level) does, and keep it out of files in the container.
