package core

import (
	"strings"
	"testing"
)

func TestErrorTextsStartWithTifa(t *testing.T) {
	for _, err := range []error{ErrNotFound, ErrSSRBusy} {
		if got := err.Error(); !strings.HasPrefix(got, "tifa: ") {
			t.Errorf("%q does not start with %q", got, "tifa: ")
		}
	}
}
