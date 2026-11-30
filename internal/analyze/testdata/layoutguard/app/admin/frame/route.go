package frame

import "github.com/liustack/tifa"

// Layout trusts the Layout above it.
func Layout(c *tifa.Ctx) (string, error) { return "frame", nil }
