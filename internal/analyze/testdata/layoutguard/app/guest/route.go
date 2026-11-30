package guest

import (
	"github.com/liustack/tifa"

	"example.com/layoutguard/internal/auth"
)

// Layout sends visitors who are signed in on to their account: it turns nobody away who is not.
func Layout(c *tifa.Ctx) (string, error) {
	if tifa.Session[auth.User](c) != nil {
		return "", tifa.Redirect("/account", 303)
	}
	if auth.IsAdmin(c) {
		return "", tifa.Redirect("/admin", 303)
	}
	return "welcome", nil
}
