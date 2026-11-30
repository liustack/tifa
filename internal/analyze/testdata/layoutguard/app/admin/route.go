package admin

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

func Layout(c *tifa.Ctx) (string, error) {
	s := tifa.Session[auth.User](c)
	if s == nil || !s.Admin {
		return "", tifa.Error{Status: 403, Message: "admins only"}
	}
	return s.Name, nil
}

// Load trusts the Layout.
func Load(c *tifa.Ctx) (int, error) { return 42, nil }
