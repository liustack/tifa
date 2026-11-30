package slug

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

type Head struct {
	Shop string
	User string
}

func Layout(c *tifa.Ctx) (Head, error) {
	slug := c.Param("slug")
	if slug == "old" {
		return Head{}, tifa.Redirect("/shop/new", 301)
	}
	h := Head{Shop: slug}
	if s := tifa.Session[auth.User](c); s != nil {
		h.User = s.Name
	}
	return h, nil
}
