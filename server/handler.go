package server

import (
	"errors"
	"net/http"
	"reflect"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

// The generated routes.go registers a method handler that takes an input or returns a result
// through these adapters. bind is (*tifa.Ctx).Bind for a request body and (*tifa.Ctx).BindQuery
// for the query string of GET and DELETE.

// callAnswer is the body of the answer to a call from the browser (a request with callHeader):
// the result of the handler, and the session when the call changed it. A request without the
// header gets the result alone, or 204, as before.
type callAnswer struct {
	Result  any                  `json:"result"`
	Session *core.BrowserSession `json:"session,omitzero"`
}

// sessionAnswer is the body of the answer to a call that has no result but changed the session.
type sessionAnswer struct {
	Session *core.BrowserSession `json:"session"`
}

// calledSession returns the session of a call from the browser when the call changed it.
func calledSession(c *tifa.Ctx) (*core.BrowserSession, error) {
	if c.Header(callHeader) == "" || !core.SessionChanged(cc(c)) {
		return nil, nil
	}
	v, err := core.BrowserSessionOf(cc(c))
	if err != nil {
		return nil, err
	}
	if err := checkSessionCache(c.Writer().Header()); err != nil {
		return nil, err
	}
	return &v, nil
}

// varyOnCall tells caches that the answer to a call and to the same request without callHeader
// have different shapes.
func varyOnCall(c *tifa.Ctx) { c.Writer().Header().Add("Vary", callHeader) }

// writeResult answers with the result of a handler.
func writeResult(c *tifa.Ctx, out any) error {
	varyOnCall(c)
	if c.Header(callHeader) == "" {
		return c.JSON(http.StatusOK, out)
	}
	session, err := calledSession(c)
	if err != nil {
		return err
	}
	what := "the result of " + c.Request().Method + " " + c.Request().URL.Path
	return core.JSONForPage(cc(c), http.StatusOK, callAnswer{Result: out, Session: session}, what)
}

// Input decodes the input with bind, validates it, calls h and answers 204 when h succeeds. A call
// from the browser that changed the session gets 200 and the session instead.
func Input[In any](h func(*tifa.Ctx, In) error, bind func(*tifa.Ctx, any) error) func(*tifa.Ctx) error {
	return func(c *tifa.Ctx) error {
		var in In
		if err := decode(c, &in, bind); err != nil {
			return err
		}
		if err := h(c, in); err != nil {
			return err
		}
		varyOnCall(c)
		session, err := calledSession(c)
		if err != nil {
			return err
		}
		if session != nil {
			return c.JSON(http.StatusOK, sessionAnswer{Session: session})
		}
		return c.NoContent(http.StatusNoContent)
	}
}

// Output calls h and answers 200 with its result as JSON.
func Output[Out any](h func(*tifa.Ctx) (Out, error)) func(*tifa.Ctx) error {
	return func(c *tifa.Ctx) error {
		out, err := h(c)
		if err != nil {
			return err
		}
		return writeResult(c, out)
	}
}

// InputOutput decodes the input with bind, validates it, calls h and answers 200 with its result
// as JSON.
func InputOutput[In, Out any](h func(*tifa.Ctx, In) (Out, error), bind func(*tifa.Ctx, any) error) func(*tifa.Ctx) error {
	return func(c *tifa.Ctx) error {
		var in In
		if err := decode(c, &in, bind); err != nil {
			return err
		}
		out, err := h(c, in)
		if err != nil {
			return err
		}
		return writeResult(c, out)
	}
}

// decode fills in and runs its Validate method, which tifa build has checked to be
// Validate() error or Validate(c *tifa.Ctx) error when the input type has one. What Validate
// returns is answered like an error of the handler: a tifa.Error or tifa.Fields as is, and any
// other error as an error of the app, whose text the caller never sees.
func decode(c *tifa.Ctx, in any, bind func(*tifa.Ctx, any) error) error {
	if err := bind(c, in); err != nil {
		return err
	}
	return validate(c, in)
}

// validate runs the Validate method of v, the input of a handler or the query struct of a Load,
// when it has one: Validate() error or Validate(c *tifa.Ctx) error.
func validate(c *tifa.Ctx, v any) error {
	switch v := v.(type) {
	case interface{ Validate(*tifa.Ctx) error }:
		return v.Validate(c)
	case interface{ Validate() error }:
		return v.Validate()
	}
	return nil
}

// fieldsOf finds the tifa.Fields in err, held as a value or a pointer, wrapped or not.
func fieldsOf(err error) (tifa.Fields, bool) {
	var fields tifa.Fields
	if errors.As(err, &fields) {
		return fields, true
	}
	var ptr *tifa.Fields
	if errors.As(err, &ptr) && ptr != nil {
		return *ptr, true
	}
	return nil, false
}

func isFields(err error) bool {
	_, ok := fieldsOf(err)
	return ok
}

// BindForm decodes the input of a handler that takes files, *multipart.FileHeader or
// []*multipart.FileHeader fields: the body is a multipart or URL-encoded form, and JSON is
// answered with 415. The generated routes.go passes it in place of (*tifa.Ctx).Bind.
func BindForm(c *tifa.Ctx, v any) error { return core.Public[tifa.Error](core.BindForm(cc(c), v)) }

// carryCalledSession answers a call from the browser to a handler that wrote nothing and changed
// the session, which has no input and no result for the session to ride on: 200, sessionHeader
// and the session as JSON. The function of the page reads it as it reads any answer with a
// session. Handlers with an input or a result already wrote their answer, and one that wrote its
// own response keeps it.
func carryCalledSession(c *tifa.Ctx) error {
	w, ok := c.Writer().(interface{ Committed() bool })
	if c.Header(callHeader) == "" || !ok || w.Committed() {
		return nil
	}
	session, err := calledSession(c)
	if err != nil || session == nil {
		return err
	}
	varyOnCall(c)
	c.SetHeader(sessionHeader, "1")
	return c.JSON(http.StatusOK, sessionAnswer{Session: session})
}

// LoadInput wraps the Load or Layout function of a page that takes its query parameters as a
// second parameter, as the generated app.go does for every such function. Each request decodes
// the query string into the parameter (a value that is not valid answers 400 before the function
// runs) and the function runs once, as a Load that goes through tifa.Use does.
func LoadInput[T, Q any](load func(*tifa.Ctx, Q) (T, error)) func(*tifa.Ctx) (any, error) {
	// The key is the code pointer of the function the app wrote, not of the closure that adapts it.
	f := core.LoadInput(reflect.ValueOf(load).Pointer(),
		func(c *core.Ctx, q Q) (T, error) { return load((*tifa.Ctx)(c), q) },
		func(c *core.Ctx, v any) error { return validate((*tifa.Ctx)(c), v) })
	return func(c *tifa.Ctx) (any, error) {
		v, err := f(cc(c))
		return v, core.Public[tifa.Error](err)
	}
}

// cc is the core view of c.
func cc(c *tifa.Ctx) *core.Ctx { return (*core.Ctx)(c) }
