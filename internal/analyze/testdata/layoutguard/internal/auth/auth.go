package auth

import "github.com/liustack/tifa"

type User struct {
	Name  string
	Admin bool
}

// RequireUser returns who is signed in, or sends the visitor to the sign-in page.
func RequireUser(c *tifa.Ctx) (*User, error) {
	s := tifa.Session[User](c)
	if s == nil {
		return nil, SignInRedirect("/login")
	}
	return s, nil
}

// SignInRedirect takes no Ctx: the build finds the redirect inside it all the same.
func SignInRedirect(next string) error {
	return tifa.Redirect("/login?next="+next, 302)
}

// IsAdmin answers a question about the session and refuses nothing itself.
func IsAdmin(c *tifa.Ctx) bool {
	s := tifa.Session[User](c)
	return s != nil && s.Admin
}
