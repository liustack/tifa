package self

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

// Load runs a check of its own.
func Load(c *tifa.Ctx) (int, error) {
	if !auth.IsAdmin(c) {
		return 0, tifa.ErrNotFound
	}
	return 1, nil
}
