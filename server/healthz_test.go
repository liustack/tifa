package server

import (
	"errors"
	"net/http"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/config"
)

// The program answers GET and HEAD /healthz with 200 and "ok" once it serves, before OnRequest, so a guard
// that turns every request away does not turn the check away. Other methods are left to the routes.
func TestHealthzAnswersOnceServing(t *testing.T) {
	s := newServer(config.Default(), Hooks{OnRequest: func(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
		return tifa.Redirect("/login", http.StatusFound)
	}})
	// A catch-all page does not take the check.
	s.handle("GET", "/{rest...}", func(c *tifa.Ctx) error { return c.JSON(200, "page") })
	for _, method := range []string{"GET", "HEAD"} {
		w := do(s, method, "/healthz")
		body := "ok"
		if method == "HEAD" {
			body = ""
		}
		if w.Code != http.StatusOK || w.Body.String() != body || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s /healthz: %d %q %v", method, w.Code, w.Body.String(), w.Header())
		}
	}
	if w := do(s, "POST", "/healthz"); w.Code == http.StatusOK {
		t.Errorf("POST /healthz: %d, want it left to the routes", w.Code)
	}
	if w := do(s, "GET", "/healthz/"); w.Code == http.StatusOK {
		t.Errorf("GET /healthz/: %d, want it left to the routes", w.Code)
	}
}

// A route of the app at /healthz answers in place of the one of Tifa, with OnRequest as any route.
func TestHealthzOfTheAppWins(t *testing.T) {
	ran := false
	s := newServer(config.Default(), Hooks{OnRequest: func(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
		ran = true
		return next(c)
	}})
	s.handle("GET", "/healthz", func(c *tifa.Ctx) error { return errors.New("database down") })
	if w := do(s, "GET", "/healthz"); w.Code != http.StatusInternalServerError || !ran {
		t.Errorf("GET /healthz of the app: %d, OnRequest ran %v", w.Code, ran)
	}
}
