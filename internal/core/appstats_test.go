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

// A name added again replaces the section, as when a test calls OnStart twice without a server.
func TestAddStatsReplacesANameAddedAgain(t *testing.T) {
	defer StartStats()()
	AddStats("sqlite", okStats)
	AddStats("sqlite", func(context.Context) (any, error) { return 2, nil })
	if got := ReadSections()["sqlite"]; got.Err != nil || got.Value != 2 {
		t.Fatalf("sqlite after a second AddStats: %+v, want the value 2 of the second", got)
	}
}

// A nil function removes the section.
func TestAddStatsWithNilRemovesTheSection(t *testing.T) {
	defer StartStats()()
	AddStats("sqlite", okStats)
	AddStats("cache", okStats)
	AddStats("sqlite", nil)
	AddStats("never-added", nil)
	if got := ReadSections(); len(got) != 1 || got["cache"].Value != 1 {
		t.Fatalf("sections: %+v, want only cache", got)
	}
}

// AddStats refuses one of Tifa's sections, a name outside its alphabet, and any call once a server
// listens.
func TestAddStatsRefusesWhatCannotWork(t *testing.T) {
	defer StartStats()()
	for _, name := range []string{"ssr", "memo", "runtime", "process"} {
		if msg := panicOf(func() { AddStats(name, okStats) }); !strings.Contains(msg, "Tifa's own") {
			t.Errorf("%s: %q", name, msg)
		}
	}
	for _, name := range []string{"", "Sqlite", "1cache", "-a", "cache users", "cache/users", "é"} {
		if msg := panicOf(func() { AddStats(name, okStats) }); !strings.Contains(msg, "lowercase letters") {
			t.Errorf("%q: %q", name, msg)
		}
	}
	for _, name := range []string{"a", "cache-users", "cache_orders", "db.main", "s3"} {
		if msg := panicOf(func() { AddStats(name, okStats) }); msg != "" {
			t.Errorf("%q: %q", name, msg)
		}
	}
	_, release, _ := SealHTTPHandler(http.NotFoundHandler())
	defer release()
	if msg := panicOf(func() { AddStats("late", okStats) }); !strings.Contains(msg, "before the server listens") {
		t.Errorf("after listen: %q", msg)
	}
}

// What a start added is gone when the next start begins and when it stops, so the same names can
// be added again.
func TestStartStatsClearsTheSections(t *testing.T) {
	stop := StartStats()
	AddStats("a", okStats)
	if got := ReadSections(); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	stop()
	if got := ReadSections(); got != nil {
		t.Errorf("after the stop: %v", got)
	}
	AddStats("a", okStats)
	stop = StartStats()
	defer stop()
	if got := ReadSections(); got != nil {
		t.Errorf("at the next start: %v", got)
	}
	AddStats("a", okStats)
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
	})
	AddStats("fails", func(context.Context) (any, error) { return nil, errors.New("closed") })
	AddStats("panics", func(context.Context) (any, error) { panic("boom") })
	AddStats("slow", func(context.Context) (any, error) { <-release; return 1, nil })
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
