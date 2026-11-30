package opaque

import "github.com/liustack/tifa"

var check = func(c *tifa.Ctx) error { return nil }

// Load hands the Ctx to a function value, which the build cannot read.
func Load(c *tifa.Ctx) (int, error) {
	if err := check(c); err != nil {
		return 0, err
	}
	return 1, nil
}
