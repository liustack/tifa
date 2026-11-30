package app

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

// The root Layout reads the session for the header and turns nobody away.
func Layout(c *tifa.Ctx) (string, error) {
	if s := tifa.Session[auth.User](c); s != nil {
		return s.Name, nil
	}
	return "", nil
}
