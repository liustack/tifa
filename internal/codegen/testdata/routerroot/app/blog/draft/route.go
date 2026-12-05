package draft

import "github.com/liustack/tifa"

func POST(c *tifa.Ctx) (string, error) { return c.Language(), nil }
