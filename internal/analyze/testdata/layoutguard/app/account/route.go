package account

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

func Layout(c *tifa.Ctx) (string, error) {
	u, err := auth.RequireUser(c)
	if err != nil {
		return "", err
	}
	return u.Name, nil
}
