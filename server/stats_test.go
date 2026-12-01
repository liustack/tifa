package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

// Stats counts the hits, misses and shared renders of the render memo, and the entries and bytes it
// keeps.
func TestStatsCountTheMemo(t *testing.T) {
	e := newSharedEnv(t)
	get(e.s, "/news")
	get(e.s, "/news")
	get(e.s, "/stats")
	get(e.s, "/stats")
	s := e.s.Stats()
	want := core.MemoStats{Entries: 2, Hits: 2, Misses: 2, Routes: map[string]core.MemoRouteStats{"/news": {Hits: 1, Misses: 1}, "/stats": {Hits: 1, Misses: 1}}}
	if !reflect.DeepEqual(s.Memo, want) {
		t.Errorf("render memo %+v", s.Memo)
	}
	if s.MemoBytes <= 0 || s.MemoSize != e.s.memo.size || s.SSR != (core.SSRStats{}) {
		t.Errorf("%+v", s)
	}
}

// tifa.Stats reaches the server of the program from OnStart on, and nothing once it stopped.
func TestStatsReachTheRunningServer(t *testing.T) {
	var during tifa.ServerStats
	app := App{Hooks: Hooks{OnStart: func(context.Context) error {
		during = tifa.Stats()
		return errStop
	}}}
	if _, _, err := runApp(t, context.Background(), app, nil, "--server-addr", "127.0.0.1:0", "--ssr-memo-size", "1MiB"); !errors.Is(err, errStop) {
		t.Fatalf("serve: %v", err)
	}
	if during.MemoSize != 1<<20 {
		t.Errorf("during OnStart: %+v", during)
	}
	if after := tifa.Stats(); !reflect.DeepEqual(after.SSR, tifa.SSRStats{}) || !reflect.DeepEqual(after.Memo, tifa.MemoStats{}) || after.MemoSize != 0 || after.App != nil {
		t.Errorf("after the stop: %+v", after)
	}
}

// What OnStart adds with tifa.AddStats is in tifa.Stats while the server runs, and gone once it
// stopped, so the next start adds the same name again.
func TestAddStatsLastsOneStart(t *testing.T) {
	var during tifa.ServerStats
	app := App{Hooks: Hooks{OnStart: func(context.Context) error {
		tifa.AddStats("cache-users", func(context.Context) (any, error) { return struct{ Entries int }{3}, nil })
		during = tifa.Stats()
		return errStop
	}}}
	for range 2 {
		if _, _, err := runApp(t, context.Background(), app, nil, "--server-addr", "127.0.0.1:0"); !errors.Is(err, errStop) {
			t.Fatalf("serve: %v", err)
		}
		if got := during.App["cache-users"]; got != (struct{ Entries int }{3}) {
			t.Errorf("during OnStart: %+v", during.App)
		}
		if after := tifa.Stats().App; after != nil {
			t.Errorf("after the stop: %+v", after)
		}
	}
}

// A server of a test starts with no section and removes those of its OnStart when it stops.
func TestAddStatsLastsOneTestServer(t *testing.T) {
	tifa.AddStats("left-over", func(context.Context) (any, error) { return 1, nil })
	app := App{Hooks: Hooks{OnStart: func(context.Context) error {
		tifa.AddStats("cache-users", func(context.Context) (any, error) { return 3, nil })
		return nil
	}}}
	srv := httptest.NewUnstartedServer(nil)
	stop, err := StartTest(context.Background(), app, srv.Config, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	if got := tifa.Stats().App; !reflect.DeepEqual(got, map[string]any{"cache-users": 3}) {
		t.Errorf("while it runs: %v", got)
	}
	if err := stop(srv.Close); err != nil {
		t.Fatal(err)
	}
	if got := tifa.Stats().App; got != nil {
		t.Errorf("after the stop: %v", got)
	}
}
