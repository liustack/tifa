package core

import (
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type pageFilter struct {
	Page int    `json:"page"`
	Sort string `json:"sort"`
}

var loadRuns, otherRuns atomic.Int32

func pageLoad(c *Ctx, q pageFilter) (string, error) {
	loadRuns.Add(1)
	return q.Sort + strings.Repeat("!", q.Page), nil
}

func otherLoad(c *Ctx, q pageFilter) (string, error) {
	otherRuns.Add(1)
	return "other", nil
}

func newQueryCtx(target string) *Ctx {
	return New(httptest.NewRecorder(), httptest.NewRequest("GET", target, nil), "/list", 1024)
}

// The wrapper of a Load with a query struct decodes the query string, and runs once per request
// like a Load that goes through Use. Two Loads of one signature are two Loads: the key is the
// function the app wrote, not the wrapper.
func TestLoadInputDecodesAndRunsOncePerRequest(t *testing.T) {
	load, other := loadInput(pageLoad), loadInput(otherLoad)
	loadRuns.Store(0)
	otherRuns.Store(0)
	c := newQueryCtx("/list?page=2&sort=name")
	for range 3 {
		v, err := load(c)
		if err != nil || v != "name!!" {
			t.Fatalf("got %v, %v", v, err)
		}
	}
	if v, err := other(c); err != nil || v != "other" {
		t.Fatalf("the second Load got %v, %v", v, err)
	}
	if loadRuns.Load() != 1 || otherRuns.Load() != 1 {
		t.Errorf("ran %d and %d times, want once each", loadRuns.Load(), otherRuns.Load())
	}
}

func TestLoadInputAnswers400ForAValueThatIsNotValid(t *testing.T) {
	before := loadRuns.Load()
	var e ClientError
	_, err := loadInput(pageLoad)(newQueryCtx("/list?page=two"))
	if !errors.As(err, &e) || e.Status != 400 || e.Message != `invalid query parameter "page"` {
		t.Fatalf("got %v", err)
	}
	if loadRuns.Load() != before {
		t.Error("the Load ran for a query string that does not decode")
	}
}

type checkedFilter struct {
	Page int `json:"page"`
}

func (f checkedFilter) Validate() error {
	if f.Page < 0 {
		return ClientError{Status: 400, Message: "page must be at least 0"}
	}
	return nil
}

type ctxFilter struct {
	Page int `json:"page"`
}

var validateLang atomic.Value

// Validate with a pointer receiver and the Ctx: it sees the request of the Load.
func (f *ctxFilter) Validate(c *Ctx) error {
	validateLang.Store(c.Path())
	if f.Page > 9 {
		return errors.New("too far")
	}
	return nil
}

var checkedRuns atomic.Int32

func checkedLoad(c *Ctx, q checkedFilter) (int, error) { checkedRuns.Add(1); return q.Page, nil }

func ctxLoad(c *Ctx, q ctxFilter) (int, error) { return q.Page, nil }

// A Validate method on the query struct of a Load runs once the query is decoded and before the
// Load, and what it returns is the error of the Load, a tifa.Error as it is.
func TestLoadInputRunsValidate(t *testing.T) {
	checkedRuns.Store(0)
	var e ClientError
	if _, err := loadInput(checkedLoad)(newQueryCtx("/list?page=-1")); !errors.As(err, &e) || e.Status != 400 || e.Message != "page must be at least 0" {
		t.Fatalf("got %v", err)
	}
	if checkedRuns.Load() != 0 {
		t.Error("the Load ran for a query its Validate refused")
	}
	if v, err := loadInput(checkedLoad)(newQueryCtx("/list?page=3")); err != nil || v != 3 || checkedRuns.Load() != 1 {
		t.Fatalf("a valid query: %v, %v, %d runs", v, err, checkedRuns.Load())
	}
	if _, err := loadInput(ctxLoad)(newQueryCtx("/list?page=10")); err == nil || err.Error() != "too far" {
		t.Fatalf("Validate(c) with a pointer receiver: %v", err)
	}
	if v, err := loadInput(ctxLoad)(newQueryCtx("/list?page=2")); err != nil || v != 2 || validateLang.Load() != "/list" {
		t.Fatalf("got %v, %v, Validate saw %v", v, err, validateLang.Load())
	}
}
