package core

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"runtime/debug"
	"time"
)

// loadCall is one run of a Load or Layout function for a request, which the Ctx the function runs
// with points to.
type loadCall struct {
	done  chan struct{}
	value any
	err   error
	key   uintptr   // the code pointer of the function
	view  *LoadView // what it sees of the request, nil for the whole query
	// from is the request the last copy of Request was made from, and copy that copy. The lock of
	// the request guards both.
	from, copy *http.Request
}

// Use returns the result of load for this request, running it at most once. key names the
// function: tifa.Use passes the code pointer of the function the app wrote, since load is a
// closure that adapts it. A caller that arrives while load is running waits for that run.
func Use[T any](c *Ctx, key uintptr, load func(*Ctx) (T, error)) (T, error) {
	return useKeyed(c, key, load)
}

// LoadInput wraps a Load or Layout function that takes its query parameters as a second parameter:
// the returned function decodes the query string into a Q (see decodePageQuery, a value that is not valid
// answers 400 and the Load does not run), runs validate on it, and runs load once per request, in
// the same table as the Loads that go through Use. key is the code pointer of the function the app
// wrote, so two Loads never share one through the wrapper. validate runs the Validate method of the
// query struct: server.LoadInput gives it, since the method takes a *tifa.Ctx, a type this package
// cannot name.
func LoadInput[T, Q any](key uintptr, load func(*Ctx, Q) (T, error), validate func(*Ctx, any) error) func(*Ctx) (any, error) {
	return func(c *Ctx) (any, error) {
		return useKeyed(c, key, func(c *Ctx) (T, error) {
			var q Q
			if err := decodePageQuery(c, &q); err != nil {
				var zero T
				return zero, err
			}
			if err := validate(c, &q); err != nil {
				var zero T
				return zero, err
			}
			return load(c, q)
		})
	}
}

// useKeyed is Use for the Load that key names.
func useKeyed[T any](c *Ctx, key uintptr, load func(*Ctx) (T, error)) (T, error) {
	var zero T
	if c.run != nil && key == c.run.key {
		return zero, errors.New("tifa: a Load cannot Use itself")
	}
	c.req.mu.Lock()
	call, running := c.req.loads[key]
	if !running {
		// A function the server made no view for, such as one that is not a Load or a Layout,
		// sees what the function that asked for it sees.
		call = &loadCall{done: make(chan struct{}), key: key, view: c.req.views[key]}
		if call.view == nil && c.run != nil {
			call.view = c.run.view
		}
		c.req.loads[key] = call
		c.req.startLoad()
	}
	c.req.mu.Unlock()
	if running {
		<-call.done
	} else {
		lc := *c
		lc.run = call
		call.value, call.err = run(&lc, load)
		close(call.done)
	}
	if call.err != nil {
		return zero, call.err
	}
	value, _ := call.value.(T) // a nil interface result stays the zero value
	return value, nil
}

// LoadAgain runs run with every Load and Layout of the request forgotten, so that each one run
// asks for through Use runs once more, for tifatest.StartPages, which runs the Loads of a page twice
// to compare their data. Once run returns, the request has the results of the first runs again, and
// the response headers and versions in other languages it had before: what the second runs set
// is dropped. The caller makes sure no Load of the request runs at the time.
func LoadAgain(c *Ctx, run func()) {
	c.req.mu.Lock()
	loads, alternates, altSet := c.req.loads, c.req.alternates, c.req.altSet
	c.req.loads = map[uintptr]*loadCall{}
	c.req.mu.Unlock()
	header := c.w.Header()
	kept := header.Clone()
	defer func() {
		clear(header)
		maps.Copy(header, kept)
		c.req.mu.Lock()
		c.req.loads, c.req.alternates, c.req.altSet = loads, alternates, altSet
		c.req.mu.Unlock()
	}()
	run()
}

// startLoad notes that a Load of the request starts now, unless one started before. The caller
// holds r.mu.
func (r *request) startLoad() {
	if r.loadsStart.IsZero() {
		r.loadsStart = time.Now()
	}
}

// StartLoads notes that the Loads of a page start now and returns when the first Load of the
// request started: now, or earlier for a Load that OnRequest ran through Use. The data of the page
// is no older than that.
func StartLoads(c *Ctx) time.Time {
	c.req.mu.Lock()
	defer c.req.mu.Unlock()
	c.req.startLoad()
	return c.req.loadsStart
}

func run[T any](c *Ctx, load func(*Ctx) (T, error)) (value any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("tifa: panic in Load: %v\n%s", p, debug.Stack())
		}
	}()
	return load(c)
}
