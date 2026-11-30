package ssr

import (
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
		_, changed, fresh := ds.plan(&tc.link)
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
	if _, _, fresh := ds.plan(&devLink{generation: 3}); !fresh {
		t.Error("a VM loaded before the dependencies were optimized again is kept")
	}
	if _, _, fresh := ds.plan(&devLink{generation: 4}); fresh {
		t.Error("a VM loaded after the dependencies were optimized again is replaced")
	}
	for g := 5; g <= 5+devHistory; g++ {
		ds.update(DevUpdate{Epoch: "0:b", Generation: g})
	}
	if _, _, fresh := ds.plan(&devLink{generation: 4}); !fresh {
		t.Error("a VM further behind than the pool remembers is kept")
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
