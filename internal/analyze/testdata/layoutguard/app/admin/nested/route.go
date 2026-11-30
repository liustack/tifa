package nested

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/app/admin"
)

func Layout(c *tifa.Ctx) (string, error) { return tifa.Use(c, admin.Layout) }
