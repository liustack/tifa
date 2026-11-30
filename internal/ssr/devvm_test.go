package ssr

import (
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liustack/beastjs"
)

// The VMs of an SSR bundle, those of tifa build and of tifa dev with an SSR bundle alike, have no
// way to reach a dev server: only the dev VMs of NewDevPool have the functions that do I/O.
func TestBundleVMsHaveNoDevServer(t *testing.T) {
	for _, dev := range []bool{false, true} {
		source := "globalThis.startRender = () => ''\n" +
			"globalThis.found = [typeof __tifa_vite, typeof __tifa_eval, typeof __tifa_dev].join(' ')\n" +
			"export {}\n"
		bytecode, err := Compile(source, 64<<20, 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		vm, err := Load(bytecode, 64<<20, 4096, 10*time.Second, dev)
		if err != nil {
			t.Fatal(err)
		}
		got, err := vm.Eval(`globalThis.found`, beastjs.EvalGlobal)
		if err != nil {
			t.Fatal(err)
		}
		if got != "undefined undefined undefined" || vm.link != nil {
			t.Errorf("dev %v: a VM of a bundle finds %v, link %v", dev, got, vm.link)
		}
		if _, ok := devLinks.Load(vm.VM); ok {
			t.Errorf("dev %v: a VM of a bundle has a devLink", dev)
		}
		if err := vm.Close(); err != nil {
			t.Fatal(err)
		}
		bytecode.Close()
	}
}

// A dev VM drops the modules that changed since its update and imports the entry again, and is
// replaced when the dependencies were optimized again since it loaded, when it may hold modules of
// two runs of the optimizer, or when it is further behind than the pool remembers.
func TestDevPlan(t *testing.T) {
	ds := &devServer{changed: map[int][]string{}}
	ds.update(DevUpdate{Epoch: "0:a", Generation: 1})
	ds.update(DevUpdate{Epoch: "0:a", Generation: 2, Changed: []string{"/app/x.ts"}})
	ds.update(DevUpdate{Epoch: "0:a", Generation: 3, Changed: []string{"/app/y.ts"}})
	cases := []struct {
		name    string
		link    devLink
		changed []string
		fresh   bool
	}{
		{"up to date", devLink{generation: 3}, nil, false},
		{"one behind", devLink{generation: 2}, []string{"/app/y.ts"}, false},
		{"two behind", devLink{generation: 1}, []string{"/app/x.ts", "/app/y.ts"}, false},
		{"mixed", devLink{generation: 3, mixed: true}, nil, true},
	}
	for _, tc := range cases {
		changed, fresh := ds.plan(&tc.link, ds.current())
		if fresh != tc.fresh || len(changed) != len(tc.changed) {
			t.Errorf("%s: plan gives %q, fresh %v, want %q, fresh %v", tc.name, changed, fresh, tc.changed, tc.fresh)
			continue
		}
		for i := range changed {
			if changed[i] != tc.changed[i] {
				t.Errorf("%s: plan gives %q, want %q", tc.name, changed, tc.changed)
			}
		}
	}

	ds.update(DevUpdate{Epoch: "0:b", Generation: 4})
	if _, fresh := ds.plan(&devLink{generation: 3}, ds.current()); !fresh {
		t.Error("a VM loaded before the dependencies were optimized again is kept")
	}
	if _, fresh := ds.plan(&devLink{generation: 4}, ds.current()); fresh {
		t.Error("a VM loaded after the dependencies were optimized again is replaced")
	}
	for g := 5; g <= 5+devHistory; g++ {
		ds.update(DevUpdate{Epoch: "0:b", Generation: g})
	}
	if _, fresh := ds.plan(&devLink{generation: 4}, ds.current()); !fresh {
		t.Error("a VM further behind than the pool remembers is kept")
	}
}

// An update a VM could not bring its modules to stays out of the renders: they keep the update
// before, as the front end served does. The VM that failed drops the modules it could not update
// again with the next one.
func TestDevPlanAfterAFailedUpdate(t *testing.T) {
	ds := &devServer{changed: map[int][]string{}}
	ds.update(DevUpdate{Epoch: "0:a", Generation: 1})
	failed := DevUpdate{Epoch: "0:a", Generation: 2, Changed: []string{"/app/x.ts"}}
	ds.record(failed)
	if got := ds.current().Generation; got != 1 {
		t.Fatalf("after an update that was only recorded the renders bring VMs to %d, want 1", got)
	}
	if changed, fresh := ds.plan(&devLink{generation: 1}, ds.current()); fresh || len(changed) != 0 {
		t.Errorf("a VM of the update before plans %q, fresh %v, want nothing", changed, fresh)
	}
	link := &devLink{generation: 1, pending: []string{"/app/x.ts"}}
	if changed, fresh := ds.plan(link, ds.current()); fresh || !slices.Equal(changed, []string{"/app/x.ts"}) {
		t.Errorf("the VM that failed plans %q, fresh %v, want its pending modules", changed, fresh)
	}
	next := DevUpdate{Epoch: "0:a", Generation: 3, Changed: []string{"/app/y.ts"}}
	ds.record(next)
	if changed, fresh := ds.plan(link, next); fresh || !slices.Equal(changed, []string{"/app/x.ts", "/app/x.ts", "/app/y.ts"}) {
		t.Errorf("the VM that failed plans %q, fresh %v for the next update, want x.ts and y.ts", changed, fresh)
	}
	// An update whose dependencies were optimized again replaces the VMs before it is the latest.
	if _, fresh := ds.plan(&devLink{generation: 1}, DevUpdate{Epoch: "0:b", Generation: 4}); !fresh {
		t.Error("a VM is kept for an update of other dependencies")
	}
}

// The module runner script replaces the one export line at the end of vite/module-runner, and
// refuses a module that does not end with one.
func TestRunnerScript(t *testing.T) {
	script, err := runnerScript("const a = 1\nexport { a, b };\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "const a = 1\n\n" + devRunnerEnd; script[len(script)-len(want):] != want {
		t.Errorf("script ends with %q", script[max(0, len(script)-200):])
	}
	if _, err := runnerScript("const a = 1\nexport { a };\nconst b = 2\n"); err == nil {
		t.Error("a module that goes on after its export line is taken")
	}
}

// A place in a module whose path has a space, as a home folder may, is still named in its source.
func TestDevSourcesPathWithSpace(t *testing.T) {
	for _, root := range []string{"/Users/John Smith/my shop", "C:/Users/John Smith/my shop"} {
		d := &devSources{root: root, modules: map[string]*sources{}}
		name := root + "/app/page/x.ts"
		sourceMap := base64.StdEncoding.EncodeToString([]byte(`{"version":3,"sources":["` + name + `"],"names":[],"mappings":";AAAA"}`))
		d.set(name, "(async function () {\"use strict\";\nfoo()\n})", func() string { return sourceMap })
		frame := "    at page (" + name + ":2:1)"
		stack := "Error: x\n" + frame + "\n    at <anonymous> (" + root + "/node_modules/react/x.js:1:1)\n"
		want := "Error: x\n    at page (app/page/x.ts:1:1)\n    at <anonymous> (" + root + "/node_modules/react/x.js:1:1)\n"
		if got := d.rename(stack); got != want {
			t.Errorf("rename gives %q, want %q", got, want)
		}
		if got, ok := d.appPlace(stack); !ok || got != "app/page/x.ts:1:1" {
			t.Errorf("appPlace gives %q %v, want app/page/x.ts:1:1", got, ok)
		}
		if got, ok := d.first(frame); !ok || got != "app/page/x.ts:1:1" {
			t.Errorf("first gives %q %v, want app/page/x.ts:1:1", got, ok)
		}
	}
}

// Every load of a dev VM has the time limit of a first load and stops when the pool closes: the
// modules change with each edit, so a load after the first may never end as well.
func TestDevLoadsHaveALimit(t *testing.T) {
	p := &Pool{done: make(chan struct{}), devServer: &devServer{}}
	for _, started := range []bool{false, true} {
		p.started = started
		if limit, stop := loadLimits(p); limit != startTimeout || stop != (<-chan struct{})(p.done) {
			t.Errorf("started %v: a dev load has the limit %v and stop %v, want %v and the pool's done", started, limit, stop, startTimeout)
		}
	}
	p.devServer = nil
	if limit, stop := loadLimits(p); limit != 0 || stop == nil {
		t.Errorf("a bundle VM that replaces one has the limit %v and stop %v, want none and the pool's done", limit, stop)
	}
}

// A runner address that answers for another tifa dev (another token), or where nothing listens,
// is a tifa dev of this app that is not running, and the error says so and names the address.
func TestDevServerOfAnotherApp(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":{"message":"tifa dev: wrong token"}}`))
	}))
	defer other.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, addr := range []string{strings.TrimPrefix(other.URL, "http://"), strings.TrimPrefix(gone.URL, "http://")} {
		_, err := openDevServer(DevRunner{Addr: addr, Token: "stale"})
		if err == nil || !strings.Contains(err.Error(), "the tifa dev of this app is not running") || !strings.Contains(err.Error(), addr) {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

// The answer to a module names its source map in headers and does not carry it, and the map is asked
// for by the number when a place of the module is named: the code goes through the VM without megabytes
// of base64 it never reads.
func TestDevSourceMapIsAskedForLazily(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/invoke":
			w.Header().Set("X-Tifa-Module-Id", "%2Froot%2Fapp%2Fa%20b.ts")
			w.Header().Set("X-Tifa-Map-Rev", "7")
			w.Write([]byte(`{"result":{"code":"x"}}`))
		case r.URL.Path == "/sourcemap":
			asked++
			if r.URL.Query().Get("id") != "/root/app/a b.ts" || r.URL.Query().Get("rev") != "7" {
				http.Error(w, "no", http.StatusNotFound)
				return
			}
			w.Write([]byte("bWFw"))
		}
	}))
	defer srv.Close()
	ds := &devServer{runner: DevRunner{Addr: srv.Listener.Addr().String()}, client: srv.Client()}
	answer, err := ds.ask(t.Context(), http.MethodPost, "/invoke", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(answer.text) != `{"result":{"code":"x"}}` || answer.moduleID != "/root/app/a b.ts" || answer.mapRev != "7" {
		t.Fatalf("answer %q of module %q with map %q", answer.text, answer.moduleID, answer.mapRev)
	}
	if asked != 0 {
		t.Fatalf("the map was asked for %d times before a place was named", asked)
	}
	if got := ds.sourceMap(answer.moduleID, answer.mapRev); got != "bWFw" {
		t.Errorf("source map %q, want bWFw", got)
	}
	if got := ds.sourceMap(answer.moduleID, "6"); got != "" {
		t.Errorf("a map that is gone gives %q, want none", got)
	}
}

// The VM that loads takes the answers the endpoint kept: each entry is the request, the JSON, the module
// ID and the number of its map, with the length of each in 4 bytes.
func TestDevPreloadReadsTheFrame(t *testing.T) {
	var frame []byte
	for _, f := range []string{`["/a.ts",null,{"startOffset":1}]`, `{"result":{"code":"a"}}`, "/root/a.ts", "3", `["fs",null,{}]`, `{"result":{"externalize":"fs"}}`, "", "0"} {
		frame = binary.BigEndian.AppendUint32(frame, uint32(len(f)))
		frame = append(frame, f...)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tifa-Epoch", "1:abc")
		w.Write(frame)
	}))
	defer srv.Close()
	ds := &devServer{runner: DevRunner{Addr: srv.Listener.Addr().String()}, client: srv.Client()}
	got := ds.preload(t.Context())
	if len(got) != 2 {
		t.Fatalf("%d entries, want 2: %v", len(got), got)
	}
	a := got[`["/a.ts",null,{"startOffset":1}]`]
	if a.text != `{"result":{"code":"a"}}` || a.moduleID != "/root/a.ts" || a.mapRev != "3" || a.epoch != "1:abc" {
		t.Errorf("entry %+v", a)
	}
	if fs := got[`["fs",null,{}]`]; fs.mapRev != "" || fs.moduleID != "" {
		t.Errorf("a module without a map has %+v", fs)
	}
	// A frame that stops inside an entry gives none, so the VM asks for every module.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(frame[:len(frame)-3]) }))
	defer srv2.Close()
	ds.runner.Addr, ds.client = srv2.Listener.Addr().String(), srv2.Client()
	if got := ds.preload(t.Context()); got != nil {
		t.Errorf("a cut frame gives %v, want none", got)
	}
}
