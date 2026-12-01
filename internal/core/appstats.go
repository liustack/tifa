package core

import (
	"context"
	"fmt"
	"time"
)

// The sections tifa.AddStats added in the OnStart of the server that runs, by name, with the place
// of the call. They sit beside wiring, under its lock, but SaveWiring does not keep them: each
// start begins with none (StartStats).
var sections map[string]section

type section struct {
	read func(context.Context) (any, error)
	at   string // file:line of the call to tifa.AddStats
}

// tifaSections are the names of the sections of tifa.Stats that Tifa fills itself.
var tifaSections = map[string]bool{"ssr": true, "memo": true, "runtime": true, "process": true}

// sectionTimeout is how long ReadSections waits for the functions of the sections.
var sectionTimeout = time.Second

// AddStats adds the section name, read by calling read, to what ReadSections returns. at is where
// the app called tifa.AddStats. It panics for a name added twice since the last StartStats, a name
// of Tifa's, a name that is not lowercase letters, digits, '-', '_' and '.' starting with a
// letter, a nil function, and while a server listens.
func AddStats(name string, read func(context.Context) (any, error), at string) {
	if tifaSections[name] {
		panic(fmt.Sprintf("tifa: AddStats: %q is a section of Tifa's own (ssr, memo, runtime, process), pick another name", name))
	}
	if !sectionName(name) {
		panic(fmt.Sprintf("tifa: AddStats: the name %q is not a section name: use lowercase letters, digits, '-', '_' and '.', starting with a letter", name))
	}
	if read == nil {
		panic(fmt.Sprintf("tifa: AddStats: the function of %q is nil", name))
	}
	wiring.mu.Lock()
	defer wiring.mu.Unlock()
	if wiring.active > 0 {
		panic("tifa: AddStats must be called in OnStart, before the server listens")
	}
	if s, ok := sections[name]; ok {
		panic(fmt.Sprintf("tifa: AddStats: the section %q is added twice, at %s and at %s", name, s.at, at))
	}
	if sections == nil {
		sections = map[string]section{}
	}
	sections[name] = section{read: read, at: at}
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
	added := make(map[string]section, len(sections))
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
	for name, s := range added {
		go func() { answers <- answer{name, callSection(ctx, s.read)} }()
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
