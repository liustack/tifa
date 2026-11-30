package ignored

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

func Layout(c *tifa.Ctx) (string, error) {
	u, _ := auth.RequireUser(c)
	if u == nil {
		return "", nil
	}
	return u.Name, nil
}
