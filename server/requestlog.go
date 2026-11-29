package server

import (
	"net/http"
	"time"

	"github.com/liustack/tifa/internal/core"
)

// logRequest writes the line of a built program for a request of a route, once the app has
// answered: one INFO line through the default logger, with the context of the request, so a handler
// that slog.SetDefault set in OnStart sees it. route is the template of the route, and the path
// when no route matched, so lines of one page group together and carry no ids and no query. The
// bytes are those the app wrote, before compression. Files of the bundle and of public/, the built-in
// health check and robots.txt are answered before a route is, and get no line, as Phoenix and Rails
// leave out static files in production. Under tifa dev logDevRequest writes its own line. A status
// of 0 means the connection was cut before an answer.
func (s *server) logRequest(w *writer, r *http.Request, pattern string, start time.Time) {
	route := pattern
	if route == "" {
		route = r.URL.Path
	}
	core.Logger().InfoContext(r.Context(), "request",
		"method", r.Method, "route", route, "status", w.status, "duration", time.Since(start), "bytes", w.bytes)
}
