package users

import "github.com/liustack/tifa"

func Load(c *tifa.Ctx) ([]string, error) { return []string{"ann", "bob"}, nil }
