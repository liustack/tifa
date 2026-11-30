package admin

import (
	"github.com/liustack/tifa"

	"example.com/layoutguardhooks/internal/auth"
)

func Layout(c *tifa.Ctx) (string, error) {
	if tifa.Session[auth.User](c) == nil {
		return "", tifa.Redirect("/login", 302)
	}
	return "admin", nil
}
