package app

import (
	"github.com/liustack/tifa"

	"example.com/layoutguardhooks/internal/auth"
)

// OnRequest reads the session, so it may well be where the app checks access, for any route.
func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
	if c.Pattern() != "/login" && tifa.Session[auth.User](c) == nil {
		return c.Text(401, "sign in")
	}
	return next(c)
}
