package tifa

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/liustack/tifa/internal/core"
)

// Error is a failure that is safe to show to the client. Returned from Load, a method handler or OnRequest,
// it is answered with its own status and message without calling OnError. OnError also returns it.
// Bind, BindQuery and the decoding of an input or a query struct return one for a mistake of the
// client, such as a body that is not JSON.
type Error struct {
	Status  int
	Message string
}

func (e Error) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Message) }

// Fields is a message per input field, by its json name. Returned from Validate or a handler, it is
// answered with 422 and the messages as "fields" in the JSON, without calling OnError. It is a
// separate type so that Error stays comparable.
type Fields map[string]string

// Err returns f, or nil when f has no entries. An empty Fields is still a non-nil error, so a
// validator that fills a Fields ends with it:
//
//	return fields.Err()
func (f Fields) Err() error {
	if len(f) == 0 {
		return nil
	}
	return f
}

func (f Fields) Error() string {
	names := slices.Sorted(maps.Keys(f))
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name + ": " + f[name]
	}
	return "tifa: invalid fields: " + strings.Join(parts, ", ")
}

// RedirectError is what Redirect returns. OnRequest and tests can match it with errors.As.
type RedirectError struct {
	URL    string
	Status int
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("tifa: redirect %d to %s", e.Status, e.URL)
}

// Redirect returns an error that makes the server redirect to url with status, such as
// http.StatusSeeOther. Return it from Load, a method handler or OnRequest. A status that is not 3xx
// gives an ordinary error that says so instead, which the server answers with 500.
func Redirect(url string, status int) error {
	if status < 300 || status > 399 {
		return fmt.Errorf("tifa: Redirect to %s with non-3xx status %d", url, status)
	}
	return &RedirectError{URL: url, Status: status}
}

// ErrNotFound makes the server answer 404 without calling OnError.
var ErrNotFound = core.ErrNotFound

// ErrSSRBusy means SSR was rejected because its queue was full or its wait expired.
// OnRequest can match it with errors.Is. The default response is 503 with Retry-After.
var ErrSSRBusy = core.ErrSSRBusy
