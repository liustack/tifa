package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/config"
)

type benchNote struct {
	Text string `json:"text"`
}

func (n benchNote) Validate(c *tifa.Ctx) error {
	if n.Text == "" {
		return tifa.Fields{"text": "empty at " + c.Path()}
	}
	return nil
}

type benchQuery struct {
	Page int `json:"page"`
}

func (q benchQuery) Validate(c *tifa.Ctx) error {
	if q.Page < 0 {
		return tifa.Error{Status: 400, Message: "no page"}
	}
	return nil
}

func benchProject(c *tifa.Ctx) (string, error) { return "project " + c.Param("id"), nil }

func benchLoad(c *tifa.Ctx, q benchQuery) (string, error) {
	project, err := tifa.Use(c, benchProject)
	if err != nil {
		return "", err
	}
	c.SetHeader("X-Page", strconv.Itoa(q.Page))
	return project + " page " + strconv.Itoa(q.Page), nil
}

// benchServer serves a method handler with an input and a page whose Load takes its query and
// calls tifa.Use, the paths a request takes through the Ctx.
func benchServer(b *testing.B) *server {
	b.Helper()
	app := App{Routes: []Route{
		{ID: "app/notes/route", Path: "/notes/{id}", POST: InputOutput(func(c *tifa.Ctx, in benchNote) (benchNote, error) {
			return in, nil
		}, (*tifa.Ctx).Bind)},
		{ID: "app/list/list+/route", Path: "/list/{id}", Page: true, SSR: true, Layouts: []string{},
			Load: LoadInput(benchLoad), Query: []string{"page"}},
	}}
	cfg := config.Default()
	cfg.Server.RequestLog = false
	s := newServer(cfg, app.Hooks)
	b.Cleanup(s.close)
	s.register(app.Layouts, app.Routes)
	r := &renders{}
	if err := s.setFront(dist, r.render); err != nil {
		b.Fatal(err)
	}
	return s
}

func serveBench(b *testing.B, s *server, method, target, body string, want int) {
	b.ReportAllocs()
	for b.Loop() {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			b.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body.String())
		}
	}
}

// BenchmarkRequest measures whole requests through the server: allocs/op is the number to watch
// when the Ctx or what wraps it changes.
func BenchmarkRequest(b *testing.B) {
	s := benchServer(b)
	b.Run("handler", func(b *testing.B) {
		serveBench(b, s, "POST", "/notes/7", `{"text":"hi"}`, http.StatusOK)
	})
	b.Run("handler-422", func(b *testing.B) {
		serveBench(b, s, "POST", "/notes/7", `{"text":""}`, http.StatusUnprocessableEntity)
	})
	b.Run("data", func(b *testing.B) {
		serveBench(b, s, "GET", dataURL("/list/p1?page=2", "b1", "1"), "", http.StatusOK)
	})
	b.Run("page", func(b *testing.B) {
		serveBench(b, s, "GET", "/list/p1?page=2", "", http.StatusOK)
	})
}
