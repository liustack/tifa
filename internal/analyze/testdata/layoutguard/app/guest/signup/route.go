package signup

import "github.com/liustack/tifa"

func Load(c *tifa.Ctx) ([]string, error) { return []string{"email", "github"}, nil }
