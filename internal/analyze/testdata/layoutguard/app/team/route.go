package team

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

// Layout shows an empty frame to visitors who are not signed in, and refuses only some who are.
func Layout(c *tifa.Ctx) (string, error) {
	s := tifa.Session[auth.User](c)
	if s == nil {
		return "", nil
	}
	if s.Name == "mallory" {
		return "", tifa.Error{Status: 403, Message: "not you"}
	}
	return s.Name, nil
}
