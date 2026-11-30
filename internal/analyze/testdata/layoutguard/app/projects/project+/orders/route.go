package orders

import "github.com/liustack/tifa"

func Load(c *tifa.Ctx) ([]string, error) { return []string{c.Param("project") + "-1"}, nil }
