package tifa_test

import (
	"net/http/httptest"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

func TestAlternatesAreWhatTheLastLoadSet(t *testing.T) {
	cc := core.New(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), "/", 1<<20)
	c := (*tifa.Ctx)(cc)
	if got, set := core.AlternatesOf(cc); set || got != nil {
		t.Errorf("alternates %v (set %t) before SetAlternates", got, set)
	}
	c.SetAlternates([]tifa.Alternate{{Language: "zh-CN", Path: "/a"}})
	list := []tifa.Alternate{{Language: "zh-CN", Path: "/a"}, {Language: "en-US", Path: "/b"}}
	c.WithContext(c.Context()).SetAlternates(list)
	got, set := core.AlternatesOf(cc)
	if !set || len(got) != 2 || got[0] != core.Alternate(list[0]) || got[1] != core.Alternate(list[1]) {
		t.Errorf("alternates %v (set %t), want the last list %v", got, set, list)
	}
	// The list is copied: changing the slice afterwards changes nothing.
	list[0].Path = "/changed"
	if got, _ := core.AlternatesOf(cc); got[0].Path != "/a" {
		t.Errorf("the list of the page follows the slice of the caller: %v", got)
	}
	// An empty list is a list: the page has one version.
	c.SetAlternates(nil)
	if got, set := core.AlternatesOf(cc); !set || len(got) != 0 {
		t.Errorf("after SetAlternates(nil): %v (set %t)", got, set)
	}
}
