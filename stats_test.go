package tifa_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/internal/core"
)

// ServerStats copies core.Stats field by field: a field added there and not here would never
// reach an app. MemoStats is copied too, as it holds a map. SSRStats and MemoRouteStats convert
// as a whole, which the compiler checks.
func TestServerStatsHasTheFieldsOfCore(t *testing.T) {
	names := func(typ reflect.Type) []string {
		var out []string
		for f := range typ.Fields() {
			out = append(out, f.Name)
		}
		return out
	}
	if got, want := names(reflect.TypeFor[tifa.ServerStats]()), names(reflect.TypeFor[core.Stats]()); !slices.Equal(got, want) {
		t.Errorf("tifa.ServerStats has %v, core.Stats has %v", got, want)
	}
	if got, want := names(reflect.TypeFor[tifa.MemoStats]()), names(reflect.TypeFor[core.MemoStats]()); !slices.Equal(got, want) {
		t.Errorf("tifa.MemoStats has %v, core.MemoStats has %v", got, want)
	}
}
