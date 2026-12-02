package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func okStats(context.Context) (any, error) { return 1, nil }

// AddStats refuses a name added twice in one start, naming both calls, one of Tifa's sections, a
// name outside its alphabet, a nil function, and any call once a server listens.
func TestAddStatsRefusesWhatCannotWork(t *testing.T) {
	defer StartStats()()
	AddStats("sqlite", okStats, "app/hooks.go:10")
	if msg := panicOf(func() { AddStats("sqlite", okStats, "app/hooks.go:11") }); !strings.Contains(msg, "app/hooks.go:10") || !strings.Contains(msg, "app/hooks.go:11") || !strings.Contains(msg, `"sqlite"`) {
		t.Errorf("twice: %q", msg)
	}
	for _, name := range []string{"ssr", "memo", "runtime", "process"} {
		if msg := panicOf(func() { AddStats(name, okStats, "x.go:1") }); !strings.Contains(msg, "Tifa's own") {
			t.Errorf("%s: %q", name, msg)
		}
	}
	for _, name := range []string{"", "Sqlite", "1cache", "-a", "cache users", "cache/users", "é"} {
		if msg := panicOf(func() { AddStats(name, okStats, "x.go:1") }); !strings.Contains(msg, "lowercase letters") {
			t.Errorf("%q: %q", name, msg)
		}
	}
	for _, name := range []string{"a", "cache-users", "cache_orders", "db.main", "s3"} {
		if msg := panicOf(func() { AddStats(name, okStats, "x.go:1") }); msg != "" {
			t.Errorf("%q: %q", name, msg)
		}
	}
	if msg := panicOf(func() { AddStats("nil", nil, "x.go:1") }); !strings.Contains(msg, "nil") {
		t.Errorf("nil function: %q", msg)
	}
	_, release, _ := SealHTTPHandler(http.NotFoundHandler())
	defer release()
	if msg := panicOf(func() { AddStats("late", okStats, "x.go:1") }); !strings.Contains(msg, "before the server listens") {
		t.Errorf("after listen: %q", msg)
	}
}

// What a start added is gone when the next start begins and when it stops, so the same names can
// be added again.
func TestStartStatsClearsTheSections(t *testing.T) {
	stop := StartStats()
	AddStats("a", okStats, "x.go:1")
	if got := ReadSections(); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	stop()
	if got := ReadSections(); got != nil {
		t.Errorf("after the stop: %v", got)
	}
	AddStats("a", okStats, "x.go:1")
	stop = StartStats()
	defer stop()
	if got := ReadSections(); got != nil {
		t.Errorf("at the next start: %v", got)
	}
	AddStats("a", okStats, "x.go:2")
}

// A section that fails, panics or misses the deadline gets its error, and the others their values.
func TestReadSectionsKeepsAFailureInItsSection(t *testing.T) {
	defer StartStats()()
	defer func(d time.Duration) { sectionTimeout = d }(sectionTimeout)
	sectionTimeout = 50 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	AddStats("good", func(ctx context.Context) (any, error) {
		if _, ok := ctx.Deadline(); !ok {
			return nil, errors.New("no deadline")
		}
		return "fine", nil
	}, "x.go:1")
	AddStats("fails", func(context.Context) (any, error) { return nil, errors.New("closed") }, "x.go:2")
	AddStats("panics", func(context.Context) (any, error) { panic("boom") }, "x.go:3")
	AddStats("slow", func(context.Context) (any, error) { <-release; return 1, nil }, "x.go:4")
	start := time.Now()
	got := ReadSections()
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
	if r := got["good"]; r.Err != nil || r.Value != "fine" {
		t.Errorf("good: %+v", r)
	}
	if r := got["fails"]; r.Err == nil || r.Err.Error() != "closed" {
		t.Errorf("fails: %+v", r)
	}
	if r := got["panics"]; r.Err == nil || !strings.Contains(r.Err.Error(), "panicked: boom") {
		t.Errorf("panics: %+v", r)
	}
	if r := got["slow"]; r.Err == nil || !strings.Contains(r.Err.Error(), "did not answer within") {
		t.Errorf("slow: %+v", r)
	}
}
