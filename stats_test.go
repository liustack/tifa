package tifa_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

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
	// The fields of core come first, then the sections Stats reads itself.
	if got, want := names(reflect.TypeFor[tifa.ServerStats]()), append(names(reflect.TypeFor[core.Stats]()), "Runtime", "Process", "App"); !slices.Equal(got, want) {
		t.Errorf("tifa.ServerStats has %v, want %v", got, want)
	}
	if got, want := names(reflect.TypeFor[tifa.MemoStats]()), names(reflect.TypeFor[core.MemoStats]()); !slices.Equal(got, want) {
		t.Errorf("tifa.MemoStats has %v, core.MemoStats has %v", got, want)
	}
}

// The runtime section reads the Go runtime of the process, and process its build and start, with
// or without a server.
func TestStatsReadTheRuntimeAndTheProcess(t *testing.T) {
	runtime.GC() // the live heap and the CPU times are those of the last collection
	s := tifa.Stats()
	r := s.Runtime
	if r.Goroutines < 1 || r.GOMAXPROCS != runtime.GOMAXPROCS(0) || r.LiveHeapBytes == 0 || r.HeapGoalBytes == 0 || r.TotalMemoryBytes < r.LiveHeapBytes {
		t.Errorf("runtime %+v", r)
	}
	if r.GOGC != debug.SetGCPercent(-1) {
		t.Errorf("GOGC %d", r.GOGC)
	}
	debug.SetGCPercent(r.GOGC)
	if want := debug.SetMemoryLimit(-1); r.GOMEMLIMITBytes != want {
		t.Errorf("GOMEMLIMITBytes %d, want %d", r.GOMEMLIMITBytes, want)
	}
	runtime.GC()
	after := tifa.Stats().Runtime
	if after.GCCycles <= r.GCCycles || after.GCPauses <= r.GCPauses || after.GCPauseMaxTime <= 0 || after.GCPauseP50Time > after.GCPauseP99Time || after.GCPauseP99Time > after.GCPauseMaxTime {
		t.Errorf("after a GC %+v", after)
	}
	// The GC share can be 0: the runtime times its work with the clock of the system, and on Windows
	// a collection of this small heap can end within one tick of it.
	if after.CPUTime <= 0 || after.GCCPUTime < 0 || after.GCCPUTime > after.CPUTime {
		t.Errorf("CPU %v, GC %v", after.CPUTime, after.GCCPUTime)
	}
	p := s.Process
	if p.PID != os.Getpid() || p.Started.IsZero() || time.Since(p.Started) < p.UpTime || p.UpTime <= 0 || p.GoVersion != runtime.Version() || p.Module == "" {
		t.Errorf("process %+v", p)
	}
}

// The JSON of the stats is grouped by section: ssr, memo with the bytes of the memo, runtime,
// process, then the sections of the app by name. A section whose value does not encode shows its
// error.
func TestStatsJSONGroupsTheSections(t *testing.T) {
	s := tifa.ServerStats{
		SSR:       tifa.SSRStats{VMs: 2, RenderTime: time.Second},
		Memo:      tifa.MemoStats{Hits: 3, Routes: map[string]tifa.MemoRouteStats{"/a": {Hits: 3}}},
		MemoBytes: 10, MemoSize: 20,
		App: map[string]any{
			"zeta":    struct{ OpenConns int }{4},
			"alpha":   tifa.StatsError{Error: "closed"},
			"badjson": map[string]any{"f": func() {}},
		},
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.Token()
	for dec.More() {
		key, _ := dec.Token()
		order = append(order, key.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"ssr", "memo", "runtime", "process", "alpha", "badjson", "zeta"}; !slices.Equal(order, want) {
		t.Errorf("sections %v, want %v", order, want)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["ssr"]["VMs"] != 2.0 || got["ssr"]["RenderTime"] != 1e9 {
		t.Errorf("ssr %v", got["ssr"])
	}
	if got["memo"]["Hits"] != 3.0 || got["memo"]["MemoBytes"] != 10.0 || got["memo"]["MemoSize"] != 20.0 || got["memo"]["Routes"] == nil {
		t.Errorf("memo %v", got["memo"])
	}
	if got["zeta"]["OpenConns"] != 4.0 || got["alpha"]["Error"] != "closed" {
		t.Errorf("app %v %v", got["zeta"], got["alpha"])
	}
	if e, _ := got["badjson"]["Error"].(string); !strings.Contains(e, "unsupported type") {
		t.Errorf("badjson %v", got["badjson"])
	}
	if _, ok := got["runtime"]["GOMAXPROCS"]; !ok {
		t.Errorf("runtime %v", got["runtime"])
	}
}
