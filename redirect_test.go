package tifa_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/liustack/tifa"
)

// App code and its tests must be able to name the error that Redirect returns.
func TestRedirectErrorMatchesWithErrorsAs(t *testing.T) {
	err := tifa.Redirect("/login", http.StatusSeeOther)
	var redirect *tifa.RedirectError
	if !errors.As(err, &redirect) {
		t.Fatalf("errors.As did not find a *tifa.RedirectError in %v", err)
	}
	if redirect.URL != "/login" || redirect.Status != http.StatusSeeOther {
		t.Fatalf("got %q %d", redirect.URL, redirect.Status)
	}
	wrapped := fmt.Errorf("check: %w", err)
	if !errors.As(wrapped, &redirect) {
		t.Fatalf("errors.As did not find the redirect in %v", wrapped)
	}
}

// A status that is not 3xx gives an ordinary error that says so, which the server answers with
// 500 and logs, and no redirect.
func TestRedirectWithANon3xxStatusIsAnError(t *testing.T) {
	for _, status := range []int{0, 200, 299, 400, 500} {
		err := tifa.Redirect("/login", status)
		var redirect *tifa.RedirectError
		if err == nil || errors.As(err, &redirect) {
			t.Errorf("status %d: %#v, want an error that is no redirect", status, err)
			continue
		}
		if msg := err.Error(); !strings.Contains(msg, "Redirect") || !strings.Contains(msg, fmt.Sprint(status)) {
			t.Errorf("status %d: %q", status, msg)
		}
	}
}
