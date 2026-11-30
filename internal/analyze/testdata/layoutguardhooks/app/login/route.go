package login

import (
	"github.com/liustack/tifa"

	"example.com/layoutguardhooks/internal/auth"
)

func POST(c *tifa.Ctx) error { return tifa.SetSession(c, &auth.User{Name: "ann"}) }
