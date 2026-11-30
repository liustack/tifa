package deep

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/app/admin/nested"
)

// Load uses a Layout that uses the checking one.
func Load(c *tifa.Ctx) (string, error) { return tifa.Use(c, nested.Layout) }
