package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liustack/tifa"
)

// A Layout that turns the visitor away keeps the data of a page from them in every request only when
// the Load of the page passes it to tifa.Use: a data request runs only the Loads it lists, and one
// that leaves the Layout out, as a link click does with the Layout's data still in the browser,
// never runs it. The build refuses a Layout that checks the session while a Load below it does not
// (internal/analyze, checkLayoutGuards). Here the page uses the Layout, and no way of asking for it
// gets its data: the page itself, and the data requests of a link click with the Layout's data
// still in the browser or not, as a script may send.
func TestALoadThatUsesItsCheckingLayoutSendsNothingTheLayoutRefuses(t *testing.T) {
	for _, refusal := range []error{tifa.Error{Status: 401, Message: "sign in"}, tifa.Redirect("/login", 303)} {
		app := frontApp()
		check := func(c *tifa.Ctx) (string, error) { return "", refusal }
		app.Layouts = append(app.Layouts, Layout{ID: "app/admin", Path: "/admin", Load: func(c *tifa.Ctx) (any, error) { return tifa.Use(c, check) }})
		app.Routes = append(app.Routes, Route{ID: "app/admin/users", Path: "/admin/users", Page: true, SSR: true, Layouts: []string{"app/layout", "app/admin"},
			Load: func(c *tifa.Ctx) (any, error) {
				if _, err := tifa.Use(c, check); err != nil {
					return nil, err
				}
				return "SECRET", nil
			}})
		s, r := newFrontServer(t, app)
		for _, target := range []string{
			"/admin/users",
			dataURL("/admin/users", "b1", "111"),
			dataURL("/admin/users", "b1", "011"),
			dataURL("/admin/users", "b1", "001"),
		} {
			w := get(s, target)
			if strings.Contains(w.Body.String(), "SECRET") {
				t.Errorf("%v, %s: %d %s", refusal, target, w.Code, w.Body.String())
			}
			if strings.Contains(target, "_tifa") {
				if got := routesOf(t, w)["app/admin/users"]; got.Status == 200 {
					t.Errorf("%v, %s: the page got %+v", refusal, target, got)
				}
			}
		}
		for _, in := range r.inputs {
			if strings.Contains(string(in.Data), "SECRET") || strings.Contains(strings.Join(in.Texts, " "), "SECRET") {
				t.Errorf("%v: the render got %s", refusal, in.Data)
			}
		}
	}
}

// adminApp is frontApp with a Layout at /admin that lets in only the visitor who sends X-User and
// turns the others away with refusal, and three pages below it whose Loads check nothing: one
// with SSR, one without, and one whose own error names what it looked for.
func adminApp(refusal error) App {
	app := frontApp()
	app.Layouts = append(app.Layouts, Layout{ID: "app/admin", Path: "/admin", Load: func(c *tifa.Ctx) (any, error) {
		if c.Header("X-User") == "" {
			return nil, refusal
		}
		return "ADMIN", nil
	}})
	admin := []string{"app/layout", "app/admin"}
	app.Routes = append(app.Routes,
		Route{ID: "app/admin/users", Path: "/admin/users", Page: true, SSR: true, Layouts: admin,
			Load: func(c *tifa.Ctx) (any, error) { return "SECRET", nil }},
		Route{ID: "app/admin/raw", Path: "/admin/raw", Page: true, SSR: false, Layouts: admin,
			Load: func(c *tifa.Ctx) (any, error) { return "SECRET", nil }},
		Route{ID: "app/admin/orders", Path: "/admin/orders", Page: true, SSR: true, Layouts: admin,
			Load: func(c *tifa.Ctx) (any, error) {
				return nil, tifa.Error{Status: 404, Message: "no order SECRET"}
			}},
	)
	return app
}

var refusals = []error{
	tifa.Error{Status: 401, Message: "sign in"},
	tifa.Error{Status: 403, Message: "admins only"},
	tifa.ErrNotFound,
	tifa.Redirect("/login", 303),
}

// noSecret fails when the answer w carries SECRET in its body or in a header.
func noSecret(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(w.Body.String(), "SECRET") {
		t.Errorf("%s: %d %s", what, w.Code, w.Body.String())
	}
	for name, values := range w.Header() {
		if strings.Contains(strings.Join(values, " "), "SECRET") {
			t.Errorf("%s: header %s: %v", what, name, values)
		}
	}
}

// A Layout that refuses keeps the data of every route below it out of the answer, though their
// Loads ran at the same time and succeeded: the page that shows the error, the boot data of a page
// without SSR, and a data request that lists the Layout. Each route below gets the result of the
// Layout, as when its Load passes that Layout to tifa.Use. The Layouts above keep theirs.
func TestARefusingLayoutSendsNoDataOfTheRoutesBelow(t *testing.T) {
	for _, refusal := range refusals {
		s, r := newFrontServer(t, adminApp(refusal))
		for _, page := range []string{"/admin/users", "/admin/raw", "/admin/orders"} {
			id := "app" + page
			w := get(s, page)
			noSecret(t, fmt.Sprintf("%v, %s", refusal, page), w)
			var redirect *tifa.RedirectError
			if errors.As(refusal, &redirect) {
				if w.Code != 303 || w.Header().Get("Location") != "/login" {
					t.Errorf("%v, %s: %d %v", refusal, page, w.Code, w.Header())
				}
			} else if want := statusOf(refusal); w.Code != want {
				t.Errorf("%v, %s: %d, want %d", refusal, page, w.Code, want)
			}
			for _, layers := range []string{"111", "011"} {
				w := get(s, dataURL(page, "b1", layers))
				what := fmt.Sprintf("%v, %s %s", refusal, page, layers)
				noSecret(t, what, w)
				got := routesOf(t, w)
				if got[id] != got["app/admin"] || got[id].Status == 200 {
					t.Errorf("%s: the page got %+v, the Layout %+v", what, got[id], got["app/admin"])
				}
				if layers == "111" && got["app/layout"].Status != 200 {
					t.Errorf("%s: the root Layout got %+v", what, got["app/layout"])
				}
			}
		}
		for _, in := range r.inputs {
			if strings.Contains(string(in.Data), "SECRET") || strings.Contains(strings.Join(in.Texts, " "), "SECRET") {
				t.Errorf("%v: the render got %s %v", refusal, in.Data, in.Texts)
			}
			var data map[string]routeResult
			if err := json.Unmarshal(in.Data, &data); err != nil {
				t.Fatal(err)
			}
			for id, result := range data {
				if strings.HasPrefix(id, "app/admin/") && result != data["app/admin"] {
					t.Errorf("%v: the render got %+v for %s and %+v for the Layout", refusal, result, id, data["app/admin"])
				}
			}
		}
	}
}

func statusOf(err error) int {
	var e tifa.Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 404
}

// The visitor the Layout lets in gets the page as before, and a visitor it turns away afterwards
// never gets that page from the render memo, nor the data of its Load: the key of the memo holds
// the result of the Layout.
func TestARefusedVisitorNeverGetsThePageOfOneLetIn(t *testing.T) {
	for _, refusal := range refusals {
		s, r := newFrontServer(t, adminApp(refusal))
		in := get(s, "/admin/users", "X-User", "alice")
		if in.Code != 200 || !strings.Contains(in.Body.String(), "SECRET") || !strings.Contains(in.Body.String(), "ADMIN") {
			t.Fatalf("%v: signed in: %d %s", refusal, in.Code, in.Body.String())
		}
		got := routesOf(t, get(s, dataURL("/admin/users", "b1", "111"), "X-User", "alice"))
		if got["app/admin/users"].Status != 200 || got["app/admin/users"].Data != "SECRET" || got["app/admin"].Data != "ADMIN" {
			t.Errorf("%v: data request signed in: %+v", refusal, got)
		}
		renders := r.count()
		if w := get(s, "/admin/users", "X-User", "alice"); w.Code != 200 || r.count() != renders || w.Header().Get("X-Tifa-Render") != "memo" {
			t.Errorf("%v: the second visit rendered again: %d %v", refusal, w.Code, w.Header())
		}
		out := get(s, "/admin/users")
		noSecret(t, fmt.Sprintf("%v, after a visitor let in", refusal), out)
		if out.Header().Get("X-Tifa-Render") == "memo" || out.Header().Get("ETag") == in.Header().Get("ETag") {
			t.Errorf("%v: the refused visitor got the page from the memo: %v", refusal, out.Header())
		}
	}
}
