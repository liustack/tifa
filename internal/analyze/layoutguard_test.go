package analyze

import (
	"errors"
	"strings"
	"testing"
)

// A Layout that turns visitors away by their session guards nothing below it: the Loads below run
// without it on a link click and send their data even when it refuses. The build reports each such
// Layout once, with the Loads below that run no check of their own, and says what to write.
func TestLayoutGuardWithoutTheLoadsBelow(t *testing.T) {
	_, err := analyzeApp(t, "layoutguard")
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("Analyze: %v", err)
	}
	want := [][]string{
		// The check is in the body of the Layout. Not reported: app/admin/used and app/admin/nested
		// (tifa.Use of it, also through another Layout), app/admin/self (a check of its own),
		// app/admin/static and app/admin/frame/inner (no Load), app/admin/opaque (a function value
		// the build cannot read).
		{"app/admin/route.go:9:6:", "Layout turns visitors away by their session", "tifa.Use(c, admin.Layout)",
			"app/admin/route.go (Load), app/admin/frame/route.go (Layout), app/admin/users/route.go (Load). Or check the session in OnRequest instead. See", "OnRequest", "layouts.md#checking-access"},
		// The check is in a helper of another package, whose redirect is in a function without the Ctx.
		{"app/account/route.go:9:6:", "auth.RequireUser(c) or tifa.Use(c, account.Layout)", "app/account/orders/route.go (Load)."},
		// A member check that answers 404, written as an early return of the good case.
		{"app/projects/project+/route.go:11:6:", "tifa.Use(c, project.Layout)", "app/projects/project+/orders/route.go (Load)."},
		// A Layout with query parameters cannot be passed to tifa.Use.
		{"app/reports/route.go:13:6:", "app/reports/sales/route.go (Load).", "check the session in each of them"},
	}
	if len(errs) != len(want) {
		t.Errorf("got %d errors, want %d:\n%v", len(errs), len(want), err)
	}
	for _, parts := range want {
		if !containsError(errs, parts) {
			t.Errorf("no error contains all of %q in:\n%v", parts, err)
		}
	}
	// Not reported: app/shop/slug+ redirects for a reason that is not the session, app/guest and
	// app/team turn away only visitors who are signed in, app/ignored drops
	// the error of the check, and the root Layout reads the session without turning anyone away.
	for _, e := range errs {
		for _, quiet := range []string{"app/shop", "app/ignored", "app/guest", "app/team", "app/route.go"} {
			if strings.HasPrefix(e.Pos.Filename, quiet) {
				t.Errorf("reported %v", e)
			}
		}
	}
}

// An OnRequest that reads the session may be where the app checks access, for routes the build
// cannot list, so nothing is reported.
func TestLayoutGuardWithOnRequestThatReadsTheSession(t *testing.T) {
	if _, err := analyzeApp(t, "layoutguardhooks"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
}
