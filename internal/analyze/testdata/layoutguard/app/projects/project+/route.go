package project

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

var members = map[string][]string{"studio": {"ann"}}

func Layout(c *tifa.Ctx) (string, error) {
	name := c.Param("project")
	s := tifa.Session[auth.User](c)
	if s != nil {
		for _, m := range members[name] {
			if m == s.Name {
				return name, nil
			}
		}
	}
	return "", tifa.ErrNotFound
}
