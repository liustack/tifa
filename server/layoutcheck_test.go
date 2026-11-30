package server

import (
	"strings"
	"testing"

	"github.com/liustack/tifa"
)

// A Layout that turns the visitor away keeps the data of a page from them only when the Load of the
// page passes it to tifa.Use: the Loads of a chain run at the same time, the answer carries each
// result that succeeded, and a data request runs only the Loads it lists. The build refuses a Layout
// that checks the session while a Load below it does not (internal/analyze, checkLayoutGuards). Here
// the page uses the Layout, and no way of asking for it gets its data: the page itself, and the data
// requests of a link click with the Layout's data still in the browser or not, as a script may send.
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
