package ssr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// devLinkVM loads a dev VM that has only the Go functions of a dev VM and the startRender of the
// test, against a fake runner endpoint that answers each request with answer after delay. stop
// ends the requests in flight, as the close of a pool does.
func devLinkVM(t *testing.T, delay time.Duration, startRender string, stop <-chan struct{}) (*VM, *devServer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("X-Tifa-Epoch", "1:a")
		w.Write([]byte(`{"result":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	ds := &devServer{runner: DevRunner{Addr: srv.Listener.Addr().String()}, client: srv.Client(), modules: &devSources{modules: map[string]*sources{}}, changed: map[int][]string{}}
	vm, err := loadWith(func(_ context.Context, vm *VM) error {
		if _, err := newDevLink(ds, vm, stop); err != nil {
			return err
		}
		_, err := vm.Eval(context.Background(), "globalThis.startRender = "+startRender)
		return err
	}, 64<<20, 4096, 10*time.Second, vmChecks{}, time.Minute, stop)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vm.Close() })
	return vm, ds
}

// The time a render waits for the dev server is not the time of the render: a render whose
// requests take three times its timeout renders, and the code that runs after the answer still
// has the timeout, so a loop there ends the render.
func TestDevRenderDoesNotPayForTheWaitForVite(t *testing.T) {
	vm, _ := devLinkVM(t, 600*time.Millisecond, `() => {
		__tifa_vite('fetchModule', '[1]')
			.then((a) => __tifa_vite('fetchModule', '[2]').then((b) => [a, b]))
			.then(([a, b]) => { globalThis.renderResult = '<p>' + JSON.parse(a).result + JSON.parse(b).result + '</p>' })
	}`, nil)
	start := time.Now()
	html, err := RenderVM(vm, []byte(`{}`), nil, 400*time.Millisecond)
	if err != nil || html != "<p>okok</p>" {
		t.Fatalf("render of two requests of 0.6 s under a timeout of 0.4 s gives %q, %v", html, err)
	}
	if took := time.Since(start); took < 1200*time.Millisecond {
		t.Fatalf("the render took %v, it did not wait for the answers", took)
	}

	vm, _ = devLinkVM(t, 300*time.Millisecond, `() => {
		__tifa_vite('fetchModule', '[1]').then(() => { for (;;) {} })
	}`, nil)
	_, err = RenderVM(vm, []byte(`{}`), nil, 400*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a loop after the answer ends with %v, want a timeout", err)
	}
}

// A render that returns leaves nothing in flight: the requests its code did not wait for have
// been answered by then, so a VM that goes back to the pool has none.
func TestDevRenderLeavesNothingInFlight(t *testing.T) {
	vm, _ := devLinkVM(t, 100*time.Millisecond, `() => {
		globalThis.late = false
		__tifa_vite('fetchModule', '[1]').then(() => { globalThis.renderResult = '<p>x</p>' })
		__tifa_vite('fetchModule', '[2]').then(() => { globalThis.late = true })
	}`, nil)
	if html, err := RenderVM(vm, []byte(`{}`), nil, 5*time.Second); err != nil || html != "<p>x</p>" {
		t.Fatalf("render gives %q, %v", html, err)
	}
	if got, err := vm.Eval(context.Background(), "globalThis.late"); err != nil || got != true {
		t.Fatalf("the second request was %v, %v when the render returned, want answered", got, err)
	}
}

// Closing the pool ends a render that waits for the dev server, and the error says so.
func TestDevRenderStopsWhenThePoolCloses(t *testing.T) {
	stop := make(chan struct{})
	vm, _ := devLinkVM(t, 3*time.Second, `() => {
		__tifa_vite('fetchModule', '[1]').then(() => { globalThis.renderResult = '<p>x</p>' })
	}`, stop)
	time.AfterFunc(100*time.Millisecond, func() { close(stop) })
	start := time.Now()
	_, err := RenderVM(vm, []byte(`{}`), nil, 5*time.Second)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("render ends with %v, want ErrClosed", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the render took %v to stop", took)
	}
}

// A render whose code waits for something nobody settles fails with the error of a render that
// left work unresolved, and a request that fails at the dev server reaches the code as the
// {error} the module runner reads.
func TestDevRequestErrorsReachTheModuleRunner(t *testing.T) {
	vm, ds := devLinkVM(t, 0, `() => {
		__tifa_vite('fetchModule', '[1]').then((a) => { globalThis.renderResult = '<p>' + JSON.parse(a).error.message + '</p>' })
	}`, nil)
	ds.runner.Addr = "127.0.0.1:1"
	html, err := RenderVM(vm, []byte(`{}`), nil, 5*time.Second)
	if err != nil || !strings.HasPrefix(html, "<p>tifa dev: Vite's dev server: ") {
		t.Fatalf("render gives %q, %v", html, err)
	}
}

// The answers of the dev server name the dependencies they come from and the source map of a
// module: a VM that got answers of two epochs may hold modules of two builds, and the map of a
// module is asked for when __tifa_eval compiles it.
func TestDevAnswersAreNotedByTheLink(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tifa-Epoch", []string{"1:a", "1:b"}[n.Add(1)-1])
		w.Header().Set("X-Tifa-Module-Id", "%2Fapp%2Fa.ts")
		w.Header().Set("X-Tifa-Map-Rev", "5")
		w.Write([]byte(`{"result":{"code":"x"}}`))
	}))
	defer srv.Close()
	ds := &devServer{runner: DevRunner{Addr: srv.Listener.Addr().String()}, client: srv.Client(), modules: &devSources{modules: map[string]*sources{}}}
	var link *devLink
	vm, err := loadWith(func(_ context.Context, vm *VM) error {
		var err error
		link, err = newDevLink(ds, vm, nil)
		if err != nil {
			return err
		}
		_, err = vm.Eval(context.Background(), `globalThis.startRender = () => {
			__tifa_vite('fetchModule', '[1]').then(() => {
				globalThis.f = __tifa_eval('globalThis.ran = 1', '/app/a.ts', 'x')
				return __tifa_vite('fetchModule', '[2]')
			}).then(() => { globalThis.renderResult = '<p></p>' })
		}`)
		return err
	}, 64<<20, 4096, 10*time.Second, vmChecks{}, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if _, err := RenderVM(vm, []byte(`{}`), nil, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !link.mixed {
		t.Error("answers of two epochs did not mark the VM as mixed")
	}
	s := ds.modules.modules["/app/a.ts"]
	if s == nil || s.fetch == nil {
		t.Fatalf("the module compiled by __tifa_eval has no source map to ask for: %+v", s)
	}
}

// An import that is rejected leaves nothing behind in the VM: the requests it started and the jobs
// they queue have run by the time the error returns, as after one that succeeds.
func TestDevRejectedImportLeavesNothingInFlight(t *testing.T) {
	vm, _ := devLinkVM(t, 100*time.Millisecond, `() => {}`, nil)
	err := vm.link.await(vm, `globalThis.late = false;
(async () => {
  __tifa_vite('fetchModule', '[1]').then(() => { globalThis.late = true })
  throw new Error('import failed')
})()`)
	if err == nil || !strings.Contains(err.Error(), "import failed") {
		t.Fatalf("got %v, want the rejection", err)
	}
	if late, err := vm.Eval(context.Background(), "globalThis.late"); err != nil || late != true {
		t.Fatalf("the request of the rejected import was left in flight: late = %v, %v", late, err)
	}
}
