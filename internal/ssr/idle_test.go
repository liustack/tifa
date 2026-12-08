package ssr

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitFor polls until cond holds or the time is up, then fails the test with what.
func waitFor(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("after %s: %s", limit, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// renderBig renders a page that holds nearly the live size of the VM until it ends, so the VM takes
// new memory from the system and holds it free afterwards. It stays under the threshold, where the
// engine would collect during the render and the pool would give the memory back at once.
func renderBig(t *testing.T, p *Pool) {
	t.Helper()
	var live int64
	idleVM(p, func(vm *pooledVM) { live = vm.live })
	if _, err := p.Render(context.Background(), input("hold", fmt.Sprint(9*live/10/objectSize(t, holdJS)))); err != nil {
		t.Fatal(err)
	}
}

// A VM that waited idle for idleRelease gives back the memory it keeps free: a ReleaseMemory then
// finds no free chunk left to give back.
func TestIdleVMGivesBackFreeMemory(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(1))
	renderBig(t, p)
	waitFor(t, 5*idleRelease, "no idle VM was released", func() bool { return p.stats().trimmed == 1 })
	idleVM(p, func(vm *pooledVM) {
		if left := leftToGive(t, vm.VM.VM); left > maxChunk {
			t.Fatalf("the idle VM kept %d bytes of free chunks that a ReleaseMemory then gave back", left)
		}
	})
	// The VM is clean until it renders again: it is not released twice.
	time.Sleep(idleRelease + idleRelease/2)
	if n := p.stats().trimmed; n != 1 {
		t.Fatalf("an idle VM was released %d times", n)
	}
}

// A VM that renders again before idleRelease has passed keeps its memory: giving it back would make
// the next render take it again.
func TestBusyVMKeepsItsMemory(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(1))
	end := time.Now().Add(2*idleRelease + idleRelease/2)
	for i := 0; time.Now().Before(end); i++ {
		if _, err := p.Render(context.Background(), input("ok", fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idleRelease / 5)
	}
	if n := p.stats().trimmed; n != 0 {
		t.Fatalf("a VM that rendered every %s was released %d times", idleRelease/5, n)
	}
}

// Each VM is released when its own time comes: one that rendered again in between waits another
// idleRelease.
func TestEachIdleVMIsReleasedWhenItsTimeComes(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(2))
	var mu sync.Mutex
	var released []time.Time // when each VM the pool released went idle, in the order of the releases
	p.releasing = func(vm *pooledVM) {
		mu.Lock()
		released = append(released, vm.idleSince)
		mu.Unlock()
	}
	// Both VMs render. Two renders in a row may both get the same VM, as the one that came back last
	// renders next, so the two renders hold their VMs at once.
	acquired, release := holdVMs(p)
	done := make(chan error, 2)
	for i := range 2 {
		go func() {
			_, err := p.Render(context.Background(), input("ok", fmt.Sprint(i)))
			done <- err
		}()
	}
	<-acquired
	<-acquired
	release()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	p.acquired = nil
	time.Sleep(idleRelease / 2)
	// One of them renders again, and starts waiting again.
	before := time.Now()
	if _, err := p.Render(context.Background(), input("ok", "again")); err != nil {
		t.Fatal(err)
	}
	again := time.Now()
	// The other VM is released first. The timer and the release itself can run late on a busy
	// machine, so the test waits for it and then checks only while the VM that rendered again is
	// not due yet.
	waitFor(t, 3*idleRelease, "the VM that did not render again was not released", func() bool { return p.stats().trimmed >= 1 })
	if n := p.stats().trimmed; time.Since(again) < idleRelease && n != 1 {
		t.Fatalf("%d VMs released before the one that rendered again waited idleRelease, want 1", n)
	}
	waitFor(t, 3*idleRelease, "the second VM was not released", func() bool { return p.stats().trimmed == 2 })
	mu.Lock()
	defer mu.Unlock()
	if len(released) != 2 || !released[0].Before(before) || released[1].Before(before) {
		t.Fatalf("released VMs that went idle at %v, want first the one idle before the render at %v, then the one that rendered", released, before)
	}
}

// A VM that comes back from a render while the pool gives memory back arms the timer an idleRelease
// later. A VM that went idle before it, and is due sooner, is still released when it is due, not
// together with the VM that came back.
func TestAVMThatComesBackDoesNotDelayASoonerRelease(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(3))
	dirtyIdle := func() int {
		p.mu.Lock()
		defer p.mu.Unlock()
		n := 0
		for _, vm := range p.idle {
			if vm.dirty {
				n++
			}
		}
		return n
	}
	// Each render waits in the pool, with its VM taken, until the test opens its gate.
	gates, acquired := make(chan chan struct{}, 3), make(chan struct{}, 3)
	p.acquired = func() {
		gate := <-gates
		acquired <- struct{}{}
		<-gate
	}
	first, second, third := make(chan struct{}), make(chan struct{}), make(chan struct{})
	// The third VM comes back when the timer of the first runs, before the first is released.
	var once sync.Once
	p.trimming = func() {
		once.Do(func() {
			close(third)
			for end := time.Now().Add(5 * time.Second); dirtyIdle() < 3; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Error("the third VM did not come back")
					return
				}
			}
		})
	}
	type release struct{ idleSince, at time.Time }
	var mu sync.Mutex
	var released []release
	p.releasing = func(vm *pooledVM) {
		mu.Lock()
		released = append(released, release{vm.idleSince, time.Now()})
		mu.Unlock()
	}
	done := make(chan error, 3)
	for _, gate := range []chan struct{}{first, second, third} {
		gates <- gate
		go func() {
			_, err := p.Render(context.Background(), input("ok", ""))
			done <- err
		}()
		<-acquired
	}
	// The first VM goes idle, and the second a little later: it is due a little after the first,
	// and well before the third.
	close(first)
	waitFor(t, 5*time.Second, "the first VM did not come back", func() bool { return dirtyIdle() == 1 })
	time.Sleep(idleRelease / 5)
	close(second)
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 5*idleRelease, "the VMs were not all released", func() bool { return p.stats().trimmed == 3 })
	mu.Lock()
	defer mu.Unlock()
	if !released[0].idleSince.Before(released[1].idleSince) || !released[1].idleSince.Before(released[2].idleSince) {
		t.Fatalf("the VMs were not released in the order they went idle: %v", released)
	}
	due, thirdDue := released[1].idleSince.Add(idleRelease), released[2].idleSince.Add(idleRelease)
	if !released[1].at.Before(thirdDue) {
		t.Fatalf("the second VM, due at %s, was released at %s, when the third VM was due too (at %s)",
			due.Format(time.StampMilli), released[1].at.Format(time.StampMilli), thirdDue.Format(time.StampMilli))
	}
}

// A render that arrives while the pool gives a VM back waits for it: the pool holds the VM like a
// render does, so the two never use it together. Run with -race.
func TestRenderWaitsForAVMBeingReleased(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(1))
	taken, release := holdReleases(t, p)
	if _, err := p.Render(context.Background(), input("ok", "")); err != nil {
		t.Fatal(err)
	}
	waitTaken(t, taken)
	rendered := make(chan string, 1)
	go func() {
		html, err := p.Render(context.Background(), input("ok", "after"))
		if err != nil {
			html = err.Error()
		}
		rendered <- html
	}()
	select {
	case html := <-rendered:
		t.Fatalf("a render used the VM while it was being released: %s", html)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if html := <-rendered; !strings.Contains(html, ">after</main>") {
		t.Fatalf("the render after the release: %s", html)
	}
	if n := p.stats().trimmed; n != 1 {
		t.Fatalf("%d releases", n)
	}
}

// Close waits for a release in progress and closes the VM after it, and a pool that is closed has
// no timer and no goroutine of the releases left.
func TestCloseWaitsForAReleaseAndStopsTheTimer(t *testing.T) {
	before := runtime.NumGoroutine()
	p, err := NewPool(testSource(t), nil, testConfig(1), false)
	if err != nil {
		t.Fatal(err)
	}
	taken, release := holdReleases(t, p)
	if _, err := p.Render(context.Background(), input("ok", "")); err != nil {
		t.Fatal(err)
	}
	waitTaken(t, taken)
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned during a release: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if s := p.stats(); s.created != 1 || s.closed != 1 {
		t.Fatalf("the VM was not closed once: %+v", s)
	}
	p.mu.Lock()
	armed := p.trimTimer.Stop()
	p.mu.Unlock()
	if armed {
		t.Fatal("the timer of the releases was still running after Close")
	}
	waitFor(t, 5*time.Second, "goroutines left after Close", func() bool { return runtime.NumGoroutine() <= before })
}

// A pool closed before a VM has waited idleRelease never releases it.
func TestCloseBeforeTheTimerNeverReleases(t *testing.T) {
	p, err := NewPool(testSource(t), nil, testConfig(1), false)
	if err != nil {
		t.Fatal(err)
	}
	p.releasing = func(*pooledVM) { t.Error("a VM was released after Close") }
	if _, err := p.Render(context.Background(), input("ok", "")); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(idleRelease + idleRelease/2)
	if n := p.stats().trimmed; n != 0 {
		t.Fatalf("%d releases after Close", n)
	}
}

// holdReleases makes the pool wait in its first release of a VM, with the VM taken: taken is closed
// when it does, and release lets it go on (it is also called when the test ends).
func holdReleases(t *testing.T, p *Pool) (taken chan struct{}, release func()) {
	taken, gate := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	p.releasing = func(*pooledVM) {
		once.Do(func() { close(taken) })
		<-gate
	}
	release = func() { open.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return taken, release
}

// waitTaken waits for the pool to take a VM to give its memory back.
func waitTaken(t *testing.T, taken chan struct{}) {
	t.Helper()
	select {
	case <-taken:
	case <-time.After(5 * idleRelease):
		t.Fatalf("the pool did not give memory back after %s", 5*idleRelease)
	}
}

// onceClose returns a function that closes ch the first time it is called.
func onceClose(ch chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// statsIn returns p.stats(), or fails the test when it takes longer than the limit: the pool is stuck
// on its lock.
func statsIn(t *testing.T, p *Pool, limit time.Duration) poolStats {
	t.Helper()
	got := make(chan poolStats, 1)
	go func() { got <- p.stats() }()
	select {
	case s := <-got:
		return s
	case <-time.After(limit):
		t.Fatalf("the pool did not answer in %s: it is stuck on its lock", limit)
		return poolStats{}
	}
}

// The replacement of a growing VM may look for it while the release of an idle VM holds it. It then
// finds no idle VM and waits, and the release, which hands the VM back, has to wake it to exchange
// the VM, or it waits for the next render. Each step waits for the one before it, with the hooks of
// the pool, so that the order does not depend on timing.
func TestIdleReleaseAndSwapDoNotWaitForEachOther(t *testing.T) {
	sizeRule(t)
	p, err := NewPool(leakSource, nil, testConfig(1), false)
	if err != nil {
		t.Fatal(err)
	}
	// A pool that is stuck cannot be closed: only close the one that is not.
	t.Cleanup(func() {
		if !t.Failed() {
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	loadStarted, loadGo, loaded := make(chan struct{}), make(chan struct{}), make(chan struct{})
	taken, releaseGo := make(chan struct{}), make(chan struct{})
	defer swap(&loadVM, func(p *Pool) (*pooledVM, error) {
		onceClose(loadStarted)()
		<-loadGo
		defer onceClose(loaded)()
		return openVM(p)
	})()
	p.releasing = func(*pooledVM) {
		onceClose(taken)()
		<-releaseGo
	}
	// The VM grows, so the replacement starts and waits for the load of the spare. The VM renders once
	// more, so that it has memory to give back, and the timer of the release runs after a second.
	leakRender(t, p)
	awaitSwap(t, loadStarted)
	if html, err := p.Render(context.Background(), Input{URL: "/ok"}); err != nil || html != "<p>ok</p>" {
		t.Fatalf("render: %s %v", html, err)
	}
	// The release takes the VM.
	awaitSwap(t, taken)
	// The spare loads, and the replacement finds no idle VM.
	close(loadGo)
	awaitSwap(t, loaded)
	time.Sleep(20 * time.Millisecond)
	if s := statsIn(t, p, 5*time.Second); s.replaced != 0 {
		t.Fatalf("exchanged a VM the release held: %+v", s)
	}
	// The release hands the VM back.
	close(releaseGo)
	waitFor(t, 5*time.Second, "the idle VM was not exchanged for the spare", func() bool {
		return statsIn(t, p, 5*time.Second).replaced == 1
	})
	if s := statsIn(t, p, 5*time.Second); s.trimmed != 1 {
		t.Fatalf("%d releases, want 1: %+v", s.trimmed, s)
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.Render(context.Background(), Input{URL: "/ok"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a render did not get a VM")
	}
}

// The release hands the VM back as a VM that came back to the pool: it wakes the replacement, which may
// have looked for the VM while the release held it, and it keeps the time the VM went idle.
func TestIdleReleaseWakesTheSwapAndKeepsIdleSince(t *testing.T) {
	p := newTestPool(t, testSource(t), testConfig(1))
	// Pretend a replacement is running, so that a VM coming back wakes it. Nothing reads the signal.
	p.mu.Lock()
	p.swapping = true
	p.mu.Unlock()
	if _, err := p.Render(context.Background(), input("ok", "")); err != nil {
		t.Fatal(err)
	}
	var since time.Time
	idleVM(p, func(vm *pooledVM) { since = vm.idleSince })
	select {
	case <-p.swapWake:
	default:
	}
	waitFor(t, 5*idleRelease, "the idle VM was not released", func() bool { return statsIn(t, p, time.Second).trimmed == 1 })
	waitFor(t, 5*time.Second, "the replacement was not woken when the release gave the VM back", func() bool { return len(p.swapWake) == 1 })
	idleVM(p, func(vm *pooledVM) {
		if !vm.idleSince.Equal(since) {
			t.Fatalf("the VM went idle at %v and the release made it %v", since, vm.idleSince)
		}
	})
}
