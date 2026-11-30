package reports

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

type Range struct {
	From string `json:"from"`
}

func Layout(c *tifa.Ctx, q Range) (string, error) {
	if !auth.IsAdmin(c) {
		return "", tifa.Error{Status: 401, Message: "sign in"}
	}
	return q.From, nil
}
