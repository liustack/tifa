package server

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

type numberInput struct {
	N int `json:"n"`
}

func numberLoad(c *tifa.Ctx, q numberInput) (int, error) { return q.N, nil }

// Each exported function of internal/core that may return a ClientError (see
// TestClientErrorLeavesOnlyThroughKnownExits there) reaches the app as a tifa.Error, which an app
// matches with errors.As and the server answers with its status.
func TestServerConvertsEveryClientError(t *testing.T) {
	ctx := func(method, target, contentType, body string) *tifa.Ctx {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		return (*tifa.Ctx)(core.New(httptest.NewRecorder(), r, "/n", 1<<20))
	}
	var in numberInput
	exits := map[string]error{
		"Bind":      ctx("POST", "/n", "application/json", `{"n":`).Bind(&in),
		"BindQuery": ctx("GET", "/n?n=x", "", "").BindQuery(&in),
		"BindForm":  BindForm(ctx("POST", "/n", "application/x-www-form-urlencoded", "n=x"), &in),
	}
	_, exits["LoadInput"] = LoadInput(numberLoad)(ctx("GET", "/n?n=x", "", ""))
	for name, err := range exits {
		var e tifa.Error
		if !errors.As(err, &e) || e.Status != 400 {
			t.Errorf("%s: %T %v, want a tifa.Error with status 400", name, err, err)
		}
		var internal core.ClientError
		if errors.As(err, &internal) {
			t.Errorf("%s: a core.ClientError reached the app", name)
		}
	}
}
