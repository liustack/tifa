package core

import (
	"context"
	"fmt"
	"time"
)

// The functions of the sections tifa.AddStats added in the OnStart of the server that runs, by
// name. They sit beside wiring, under its lock, but SaveWiring does not keep them: each start
// begins with none (StartStats).
var sections map[string]func(context.Context) (any, error)

// tifaSections are the names of the sections of tifa.Stats that Tifa fills itself.
var tifaSections = map[string]bool{"ssr": true, "memo": true, "runtime": true, "process": true}

// sectionTimeout is how long ReadSections waits for the functions of the sections.
var sectionTimeout = time.Second

// AddStats adds the section name, read by calling read, to what ReadSections returns. A name added
// again replaces the section, and a nil read removes it. It panics for a name of Tifa's, a name
// that is not lowercase letters, digits, '-', '_' and '.' starting with a letter, and while a
// server listens.
func AddStats(name string, read func(context.Context) (any, error)) {
	if tifaSections[name] {
		panic(fmt.Sprintf("tifa: AddStats: %q is a section of Tifa's own (ssr, memo, runtime, process), pick another name", name))
	}
	if !sectionName(name) {
		panic(fmt.Sprintf("tifa: AddStats: the name %q is not a section name: use lowercase letters, digits, '-', '_' and '.', starting with a letter", name))
	}
	wiring.mu.Lock()
	defer wiring.mu.Unlock()
	if wiring.active > 0 {
		panic("tifa: AddStats must be called in OnStart, before the server listens")
	}
	if read == nil {
		delete(sections, name)
		return
	}
	if sections == nil {
		sections = map[string]func(context.Context) (any, error){}
	}
	sections[name] = read
}

func sectionName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, r := range name {
		if !('a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// StartStats removes the sections added so far, and the function it returns removes those added
// since. A server calls it before OnStart and the function when it stops, so a program or a test
// that starts the app again adds the same names again.
func StartStats() (stop func()) {
	clear := func() {
		wiring.mu.Lock()
		sections = nil
		wiring.mu.Unlock()
	}
	clear()
	return clear
}

// SectionResult is what the function of a section returned: its value, or the error it returned,
// its panic or that it missed the deadline.
type SectionResult struct {
	Value any
	Err   error
}

// ReadSections calls the function of each section at once, with a context that ends after about a
// second, and returns what each gave, nil when there is none. It returns when all have answered or
// at the deadline: a function still running then is left to finish and gets an error.
func ReadSections() map[string]SectionResult {
	wiring.mu.Lock()
	added := make(map[string]func(context.Context) (any, error), len(sections))
	for name, s := range sections {
		added[name] = s
	}
	wiring.mu.Unlock()
	if len(added) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), sectionTimeout)
	defer cancel()
	type answer struct {
		name string
		SectionResult
	}
	answers := make(chan answer, len(added)) // buffered, so a late function does not block
	for name, read := range added {
		go func() { answers <- answer{name, callSection(ctx, read)} }()
	}
	out := make(map[string]SectionResult, len(added))
wait:
	for range added {
		select {
		case a := <-answers:
			out[a.name] = a.SectionResult
		case <-ctx.Done():
			break wait
		}
	}
	for name := range added {
		if _, ok := out[name]; !ok {
			out[name] = SectionResult{Err: fmt.Errorf("did not answer within %v", sectionTimeout)}
		}
	}
	return out
}

func callSection(ctx context.Context, read func(context.Context) (any, error)) (r SectionResult) {
	defer func() {
		if p := recover(); p != nil {
			r = SectionResult{Err: fmt.Errorf("panicked: %v", p)}
		}
	}()
	v, err := read(ctx)
	if err != nil {
		return SectionResult{Err: err}
	}
	return SectionResult{Value: v}
}
