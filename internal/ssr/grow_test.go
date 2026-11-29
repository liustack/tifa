package ssr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tifa "github.com/liustack/tifa/internal/core"
)

// countLoads counts the VMs loaded after the pool started, and the most that loaded at once.
func countLoads(t *testing.T) (loads, most *atomic.Int32) {
	loads, most = new(atomic.Int32), new(atomic.Int32)
	var now atomic.Int32
	t.Cleanup(swap(&loadVM, func(p *Pool) (*pooledVM, error) {
		if p.started {
			loads.Add(1)
			n := now.Add(1)
			defer now.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(10 * time.Millisecond) // long enough for renders to queue up behind a load
		}
		return openVM(p)
	}))
	return loads, most
}

// A pool starts with startVMs prewarmed VMs, and loads one more at a time while every VM is busy and
// renders wait, up to ssr.vms and never above.
func TestPoolStartsWithFewVMsAndGrowsToTheMost(t *testing.T) {
	t.Cleanup(swap(&startVMs, 2))
	loads, most := countLoads(t)
	p := newTestPool(t, testSource(t), testConfig(5))
	if s := p.Stats(); s.VMs != 2 {
		t.Fatalf("the pool started with %d VMs, want 2", s.VMs)
	}
	acquired, release := holdVMs(p)
	defer release()
	results := make(chan error, 8)
	for i := range 8 {
		go func() {
			_, err := p.Render(context.Background(), input("ok", fmt.Sprint(i)))
			results <- err
		}()
	}
	for range 5 {
		select {
		case <-acquired:
		case <-time.After(5 * time.Second):
			t.Fatalf("the pool did not grow to 5 VMs: %+v", p.stats())
		}
	}
	time.Sleep(50 * time.Millisecond)
	if s := p.stats(); s.created != 5 || s.peak != 5 {
		t.Fatalf("with 8 renders waiting the pool has %+v, want 5 VMs", s)
	}
	if n := loads.Load(); n != 3 {
		t.Fatalf("%d VMs loaded after the start, want 3", n)
	}
	if n := most.Load(); n != 1 {
		t.Fatalf("%d VMs loaded at once, want one at a time", n)
	}
	release()
	for range 8 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if s := p.Stats(); s.VMs != 5 || s.Queued != 0 {
		t.Fatalf("after the renders: %+v", s)
	}
}

// A pool whose ssr.vms is not above startVMs loads them all at the start and never more.
func TestPoolOfFewVMsStartsWithAll(t *testing.T) {
	loads, _ := countLoads(t)
	p := newTestPool(t, testSource(t), testConfig(3))
	acquired, release := holdVMs(p)
	defer release()
	for i := range 6 {
		go func() { _, _ = p.Render(context.Background(), input("ok", fmt.Sprint(i))) }()
	}
	for range 3 {
		<-acquired
	}
	time.Sleep(50 * time.Millisecond)
	if s := p.stats(); s.created != 3 || loads.Load() != 0 {
		t.Fatalf("%+v, %d loads after the start", s, loads.Load())
	}
}

// blockLoads makes each VM loaded after the start wait for the test: loading is closed as a load
// starts, and finish lets them all go on.
func blockLoads(t *testing.T) (loading chan struct{}, finish func()) {
	loading, gate := make(chan struct{}), make(chan struct{})
	var started, open sync.Once
	t.Cleanup(swap(&loadVM, func(p *Pool) (*pooledVM, error) {
		if p.started {
			started.Do(func() { close(loading) })
			select {
			case <-gate:
			case <-p.done: // Close does not wait for the test
			}
		}
		return openVM(p)
	}))
	finish = func() { open.Do(func() { close(gate) }) }
	t.Cleanup(finish)
	return loading, finish
}

// A render that finds every VM busy waits for the VM the pool loads for it, within ssr.wait_timeout,
// rather than failing. It may wait so with ssr.queue_limit 0, as it would have found that VM idle
// had the pool loaded it at the start. Another render that comes while the VM loads is refused, as
// the queue is full.
func TestRenderWaitsForALoadingVM(t *testing.T) {
	for _, limit := range []int{0, 32} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			t.Cleanup(swap(&startVMs, 1))
			loading, finish := blockLoads(t)
			cfg := testConfig(2)
			cfg.QueueLimit = limit
			p := newTestPool(t, testSource(t), cfg)
			acquired, release := holdVMs(p)
			defer release()
			first := make(chan error, 1)
			go func() { _, err := p.Render(context.Background(), input("ok", "first")); first <- err }()
			<-acquired
			second := make(chan string, 1)
			go func() {
				html, err := p.Render(context.Background(), input("ok", "second"))
				if err != nil {
					html = err.Error()
				}
				second <- html
			}()
			awaitSwap(t, loading)
			if limit == 0 {
				if _, err := p.Render(context.Background(), input("ok", "third")); !errors.Is(err, tifa.ErrSSRBusy) {
					t.Fatalf("a render while the VM loads with no queue: %v", err)
				}
			}
			select {
			case html := <-second:
				t.Fatalf("the render did not wait for the VM: %s", html)
			case <-time.After(100 * time.Millisecond):
			}
			finish()
			<-acquired
			release()
			if html := <-second; !strings.Contains(html, ">second</main>") {
				t.Fatalf("the render that waited for the VM: %s", html)
			}
			if err := <-first; err != nil {
				t.Fatal(err)
			}
			if s := p.stats(); s.created != 2 {
				t.Fatalf("%+v, want 2 VMs", s)
			}
		})
	}
}

// A render that waits longer than ssr.wait_timeout for a loading VM fails, and the VM still joins the
// pool when it has loaded.
func TestLoadSlowerThanTheWaitStillGrowsThePool(t *testing.T) {
	t.Cleanup(swap(&startVMs, 1))
	loading, finish := blockLoads(t)
	cfg := testConfig(2)
	cfg.WaitTimeout = 50 * time.Millisecond
	p := newTestPool(t, testSource(t), cfg)
	acquired, release := holdVMs(p)
	defer release()
	first := make(chan error, 1)
	go func() { _, err := p.Render(context.Background(), input("ok", "first")); first <- err }()
	<-acquired
	if _, err := p.Render(context.Background(), input("ok", "late")); !errors.Is(err, tifa.ErrSSRBusy) {
		t.Fatalf("a wait past ssr.wait_timeout: %v", err)
	}
	awaitSwap(t, loading)
	finish()
	waitFor(t, 5*time.Second, "the loaded VM did not join the pool", func() bool { return p.idleCount() == 1 })
	release()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if s := p.stats(); s.created != 2 {
		t.Fatalf("%+v, want 2 VMs", s)
	}
}

// Close stops a VM that loads to grow the pool, and the render that waits for it ends with ErrClosed.
func TestCloseStopsALoadThatGrowsThePool(t *testing.T) {
	t.Cleanup(swap(&startVMs, 1))
	loading, finish := blockLoads(t)
	p, err := NewPool(testSource(t), nil, testConfig(2), false)
	if err != nil {
		t.Fatal(err)
	}
	acquired, release := holdVMs(p)
	defer release()
	first := make(chan error, 1)
	go func() { _, err := p.Render(context.Background(), input("ok", "first")); first <- err }()
	<-acquired
	second := make(chan error, 1)
	go func() { _, err := p.Render(context.Background(), input("ok", "second")); second <- err }()
	awaitSwap(t, loading)
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	if err := <-second; !errors.Is(err, ErrClosed) {
		t.Fatalf("the render waiting for the load: %v", err)
	}
	release()
	finish()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if s := p.stats(); s.created != s.closed {
		t.Fatalf("VMs left open: %+v", s)
	}
}

// The idle VM that came back last renders next, so that a pool with little traffic keeps using the
// same warm VM and the others stay idle and give their memory back.
func TestIdleVMsAreTakenLastInFirstOut(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(3))
	for i := 1; i <= 5; i++ {
		waitFor(t, 5*time.Second, "the VMs did not come back", func() bool { return p.idleCount() == 3 })
		html, err := p.Render(context.Background(), input("ok", ""))
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(`data-renders="%d"`, i); !strings.Contains(html, want) {
			t.Fatalf("render %d did not run in the VM that rendered last: %s", i, html)
		}
	}
}

// A VM that comes back without rendering, as after giving its memory back, keeps its place among
// the idle VMs by the time it went idle, below those that rendered since.
func TestAVMThatDidNotRenderKeepsItsPlace(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(3))
	var vms []*pooledVM
	for range 3 {
		vms = append(vms, p.takeIdle())
	}
	now := time.Now()
	for i, vm := range vms {
		vm.idleSince = now.Add(time.Duration(i) * time.Second)
	}
	// The oldest and the newest go back first, then the one between them.
	p.returnIdle(vms[0])
	p.returnIdle(vms[2])
	p.returnIdle(vms[1])
	for i := 2; i >= 0; i-- {
		if vm := p.takeIdle(); vm != vms[i] {
			t.Fatalf("took the VM idle since %v, want %v", vm.idleSince, vms[i].idleSince)
		}
	}
	for _, vm := range vms {
		p.returnIdle(vm)
	}
}
