package status

import "github.com/liustack/tifa"

func GET(c *tifa.Ctx) (string, error) { return c.Language(), nil }
