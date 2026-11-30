package used

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/app/admin"
)

func Load(c *tifa.Ctx) (int, error) {
	if _, err := tifa.Use(c, admin.Layout); err != nil {
		return 0, err
	}
	return 1, nil
}
