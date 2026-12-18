package ssr

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/liustack/beastjs"
	"github.com/liustack/tifa/internal/core"
)

// takeReads is what returns, and forgets, the reads readcheck.js wrote down.
const takeReads = "globalThis.__tifa_reads__()"

// Reads collects, under tifa dev, where the code of the app read the time or a random number in
// the renders of a context that WithReads gives. The place of a read is the first frame of its
// stack in a source of the app: not in node_modules and not in .tifa, so the reads of React,
// TanStack Router and the runtime of tifa are left out, and a read inside a package is named by the
// call of the app that led to it.
type Reads struct {
	mu     sync.Mutex
	places []string
	// warnings are the reads the code of the app made itself, each with what to do, as tifa dev
	// logs them (see warnReads).
	warnings []string
}

type readsKey struct{}

// WithReads returns a context whose renders, on a pool of tifa dev, write their reads into the
// Reads it returns.
func WithReads(ctx context.Context) (context.Context, *Reads) {
	r := &Reads{}
	return context.WithValue(ctx, readsKey{}, r), r
}

// Places lists the reads, each as what was read and where, such as "Date.now() at app/page.tsx:4:9",
// each once, in the order of the first read.
func (r *Reads) Places() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.places...)
}

// Warnings lists the reads the code of the app made itself, not inside a package, each once, with
// what to do: the text tifa dev logs for them, such as "Date.now() at app/page.tsx:4:9 while the
// server renders. The value differs ...".
func (r *Reads) Warnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warnings...)
}

func (r *Reads) add(place string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.places, place) {
		r.places = append(r.places, place)
	}
}

func (r *Reads) warn(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.warnings, text) {
		r.warnings = append(r.warnings, text)
	}
}

// read is a read readcheck.js wrote down: what was read, and the stack of the read.
type read struct {
	Call  string `json:"call"`
	Kind  string `json:"kind"` // clock, random, zone or timer, see readAdvice
	Stack string `json:"stack"`
}

// takeReads takes the reads of the render vm just ran, which leaves the list empty for the next
// one, and adds those of the app to the Reads of ctx, if it has one.
func (p *Pool) takeReads(ctx context.Context, vm *beastjs.VM) error {
	if err := vm.SetTimeout(evalTimeout(p.timeout)); err != nil {
		return err
	}
	value, err := vm.Eval(context.Background(), takeReads)
	if err != nil {
		return err
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("got %T, want a JSON string", value)
	}
	var reads []read
	if err := json.Unmarshal([]byte(text), &reads, fromVM); err != nil {
		return err
	}
	if p.dev {
		p.warnReads(reads)
	}
	sink, _ := ctx.Value(readsKey{}).(*Reads)
	if sink == nil {
		return nil
	}
	for _, r := range reads {
		if place, ok := p.sources.appPlace(r.Stack); ok && r.Kind != "timer" {
			sink.add(r.Call + " at " + place)
		}
		if place, ok := p.directPlace(r.Stack); ok {
			sink.warn(readWarning(r, place))
		}
	}
	return nil
}

// readWarning is what tifa dev says of the read r the code of the app made at place.
func readWarning(r read, place string) string {
	return r.Call + " at " + place + " while the server renders. " + readAdvice[r.Kind]
}

// readWarned holds the reads warnReads logged, by what was read and where. It is for the process,
// so that tifa dev, which loads a new pool after each change of the app, warns once for a place
// until it is stopped.
var readWarned sync.Map

// resetReadWarnings makes warnReads log every place again, for tests.
func resetReadWarnings() { readWarned.Clear() }

// readAdvice says why a read of the clock, a random number or the local time is a problem and what
// to do, by the kind readcheck.js gave it.
var readAdvice = map[string]string{
	"clock": "The value differs between the server render and the browser, so if it reaches the HTML React reports a hydration mismatch. " +
		"Read it in a useEffect, or compute it in Load and pass it to the page as data.",
	"random": "The value differs between the server render and the browser, so if it reaches the HTML React reports a hydration mismatch. " +
		"Create it in a useEffect, compute it in Load and pass it to the page as data, or use React's useId for an id.",
	"zone": "The server's local time is UTC and the browser's is the time zone of its user, so the value differs between the server render and the browser, " +
		"and if it reaches the HTML React reports a hydration mismatch. " +
		"Use the UTC methods, or format with a fixed time zone, as in toLocaleTimeString('en-US', {timeZone: 'Asia/Shanghai'}), compute it in Load and pass it as data, or show it from a useEffect.",
	"timer": "The server render never runs timer callbacks, so this one runs only in the browser. " +
		"Set the timer in a useEffect, or load the component with clientOnly from a .client.tsx file.",
}

// warnReads logs each place of the app that read the time or a random number, once. Only a read the
// code of the app made itself counts: a read inside a package, React or the runtime of tifa, even
// one the app called, is not the app's to change.
func (p *Pool) warnReads(reads []read) {
	for _, r := range reads {
		place, ok := p.directPlace(r.Stack)
		if !ok {
			continue
		}
		if _, seen := readWarned.LoadOrStore(r.Call+" at "+place, true); seen {
			continue
		}
		core.Logger().Warn("tifa: ssr: "+readWarning(r, place), "stack", p.sources.rename(r.Stack))
	}
}

// directPlace returns the place in the sources of the frame that made the read, the first of the
// stack that is not in the host script (.tifa/runtime/host.js), when that frame is code of the app.
// The host script has the crypto of the page, which asks for the bytes on the page's behalf.
func (p *Pool) directPlace(stack string) (string, bool) {
	for frame := range strings.SplitSeq(stack, "\n") {
		name, ok := p.sources.first(frame)
		if !ok || strings.HasPrefix(name, ".tifa/runtime/host.js:") {
			continue
		}
		return p.sources.appPlace(frame)
	}
	return "", false
}

// appPlace returns the place in the sources of the first frame of stack in code of the app, and
// false when no frame is: the bundle has no source map, or only the framework and packages read.
func (s *sources) appPlace(stack string) (string, bool) {
	for _, place := range bundlePlace.FindAllString(stack, maxFrames) {
		line, column := placeOf(place)
		file, sourceLine, sourceColumn, ok := s.source(line, column)
		if !ok || frameworkFile(file) {
			continue
		}
		return fmt.Sprintf("%s:%d:%d", file, sourceLine+1, sourceColumn+1), true
	}
	return "", false
}

// frameworkFile reports whether a source of the bundle is code the app did not write: a package,
// or what tifa build generates and copies into .tifa, the runtime among it.
func frameworkFile(file string) bool {
	return strings.HasPrefix(file, ".tifa/") || strings.HasPrefix(file, "node_modules/") || strings.Contains(file, "/node_modules/")
}
