// Package ssr renders pages to HTML in a pool of prewarmed QuickJS VMs.
//
// A bundle defines globalThis.startRender(json, ...texts). It receives the JSON of Input and, as
// the arguments after it, the strings of Input.Texts. It leaves globalThis.renderResult as a
// string: the HTML, which starts with <, on success, or the JSON of {"redirect": {location,
// status}} or {"error": ...}. Work may continue in microtasks, the host drains them before reading
// the result. Nothing else crosses the boundary.
package ssr

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/liustack/beastjs"
	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/core"
)

// Input is the page data passed to JavaScript. Pool.Render takes the clock
// separately from its context. Cacheable HTML must depend only on Input.
type Input struct {
	BuildID string `json:"buildId"`
	// Language is the language of the page, empty on a site without languages. The page hands it to
	// the browser and to useLanguage.
	Language string `json:"language,omitempty"`
	// Alternates is the versions of the page in other languages as JSON (alternatesOf in the
	// server package), unset for a page with one version. The page writes its hreflang links from
	// it and hands it to the browser.
	Alternates jsontext.Value `json:"alternates,omitzero"`
	URL        string         `json:"url"`
	Data       jsontext.Value `json:"data"` // the results of the Loads, already JSON, without the data of the successful ones
	// Texts are the JSON texts of the data of the successful Loads, which Data refers to by
	// their number. Each goes to startRender as an argument of its own, as it is, so that neither
	// Go escapes it into the JSON of the input nor the VM parses it out of that JSON. The VM
	// reads each text once, with JSON.parse, and the page carries the same text to the browser.
	Texts []string `json:"-"`
	// PageTexts, when not nil, are what the page carries in place of Texts, text for text: a text
	// that holds tifa.HTML values has a marker in place of each, since the page holds them in its
	// markup. The VM reads Texts.
	PageTexts []string `json:"-"`
	// Preload is the module preloads of the matched Layouts and route, which the document
	// carries after the tags of the browser entry.
	Preload string `json:"preload,omitempty"`
	// Session is the session of the request as the browser gets it, {"signedIn": bool, "data"?}. It
	// is set when the app has sessions, and the page carries it to the browser. SessionKey is where
	// the browser keeps its copy, and SessionHead the script and the style that hide what the copy
	// says to hide, which the document carries at the start of its head.
	Session     jsontext.Value `json:"session,omitzero"`
	SessionKey  string         `json:"sessionKey,omitempty"`
	SessionHead string         `json:"sessionHead,omitempty"`
	// CSP has the bundle mark the scripts and styles it writes, whose hashes RenderPage returns
	// (see csp.go).
	CSP bool `json:"csp,omitempty"`
	// Nonce is drawn by Render for each render, and Render ignores one a caller sets. The bundle
	// writes a slot that holds it in place of each long text of a Load's data in the hydration script,
	// and Render fills the slots once the VM is free (see slots.go). A bundle that does not know
	// slots writes the texts itself and never repeats the nonce.
	Nonce string `json:"nonce,omitempty"`
	// Error, when set, renders the page with this error shown at a level of its route tree in
	// place of what failed there, as the server does once a render of the page failed.
	Error *PlacedError `json:"error,omitzero"`
	// Deadline, when set, ends the render at that time if ssr.timeout would end it later. A
	// render whose deadline has passed fails as timed out without taking a VM.
	Deadline time.Time `json:"-"`
}

// PlacedError is an error the bundle shows at a level of the route tree: Level 0 is the level
// that shows what the URL matched (the page, or the Layout of a URL that matches no page), each
// level above it one Layout further out.
type PlacedError struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
	Level   int    `json:"level"`
}

// ErrClosed is returned by Render after Close has started.
var ErrClosed = errors.New("ssr: pool closed")

// Pool holds up to cfg.VMs prewarmed VMs. It starts with startVMs of them, and loads one more at a
// time while every VM is busy and renders wait (see grow). A VM serves only once it has loaded. A
// VM runs one render at a time and stays in the pool for the next one, and the idle VM that came
// back last renders next (see give). A VM whose render fails for any reason (a JS
// exception, the time budget, the memory limit, a Go panic) leaves the pool, and a
// background goroutine replaces it with a fresh VM loaded from the same bytecode.
// The garbage renders leave is collected between renders, after the answer, by a
// young GC after each render and a full GC now and then (see release). A VM that
// waits idle for idleRelease gives the memory it keeps free back to the system (see
// trimIdle). VMs whose live size grows too far are replaced after loading a spare,
// without taking capacity away from renders.
type Pool struct {
	bytecode    *beastjs.SharedBytecode // nil for the dev VMs of tifa dev, see devServer
	sources     places
	memory      uintptr
	stack       uintptr // stack slots of each VM, see Load
	timeout     time.Duration
	waitTimeout time.Duration
	queueLimit  int
	most        int           // ssr.vms, the most VMs the pool grows to
	dev         bool          // the checks of tifa dev, see warnIntl
	reads       bool          // the reads of the time and of random numbers of tifatest.StartPages, see NewTestPool
	done        chan struct{} // closed when Close starts
	// devServer is where the dev VMs of tifa dev import the server modules from, nil for a pool
	// of an SSR bundle. See NewDevPool.
	devServer *devServer

	mu sync.Mutex
	// idle holds the idle VMs in the order they went idle, the one that came back last at the end,
	// which renders next. queue holds the renders that wait for a VM, in the order they came: a VM
	// that comes back goes to the first of them (see give).
	idle  []*pooledVM
	queue []chan *pooledVM
	// size counts the VMs of the pool: those that are idle, render, collect or are being replaced
	// after a failure, and the one that loads to grow the pool, while growing is set. A spare loaded
	// to replace a grown VM is not counted.
	size     int
	growing  bool
	closing  bool
	failure  error // errors from closing VMs, returned by Close
	counts   poolStats
	warned   map[string]bool // the Intl warnings logged
	swapping bool            // one load-first replacement, including retries and closing the old VM
	started  bool            // the first VMs have loaded, set before NewPool returns
	swapWake chan struct{}
	// refitAfter is when the pool may replace a grown VM again, after a VM loaded to replace one
	// grew past growthBound too (see refitRenders), and refitPause how long it waited last. misfit
	// is set once that was logged.
	refitAfter time.Time
	refitPause time.Duration
	misfit     bool

	// What Stats reports. Every render counts, so these are atomic and take no lock: busy is the
	// renders in a VM now, rendered and failed count the renders that ended and those that retired
	// their VM, renderTime is their time in nanoseconds, and rejected counts ErrSSRBusy.
	busy, rendered, failed, renderTime, rejected atomic.Int64
	// held is the sum of the live sizes of the loaded VMs, for Stats. A live size is written by the
	// goroutine that owns the VM, so held follows it: openVM adds the size after Load, runGC the
	// change of a full GC, closeVM takes the size out.
	held atomic.Int64

	renders   sync.WaitGroup
	refills   sync.WaitGroup
	closeOnce sync.Once

	waiting    func(*time.Timer) // test hook, runs before the wait select
	acquired   func()            // test hook, runs after a render takes a VM
	collecting func(*pooledVM)   // test hook, runs before a GC between renders
	releasing  func(*pooledVM)   // test hook, runs with a VM held, before its free memory goes back (see trimIdle)
	trimming   func()            // test hook, runs in trimIdle before it takes a VM
	closingVM  func(*pooledVM)   // test hook, runs in closeVM before the VM closes

	// trimTimer runs trimIdle once a VM may have waited idleRelease. It is made on first use and
	// armed under mu, and trimAt is when it runs while trimArmed is set.
	trimTimer *time.Timer
	trimArmed bool
	trimAt    time.Time
}

// pooledVM is a VM of the pool with what its GC threshold is made of (see gcThreshold).
type pooledVM struct {
	*VM
	// live is the live size, what the VM held after its last full GC between renders, or after Load.
	live int64
	// young counts the renders since that GC.
	young int
	// baseline is the live size after Load, never raised by renders.
	baseline int64
	// renders counts the renders the VM ran, and replacement is set when it was loaded to replace a
	// grown VM (see refitRenders).
	renders     int
	replacement bool
	// need is the threshold the engine set when it last collected during a render, at most four
	// times the live size, or 0 before. A render that collects keeps it at least where it was, and
	// each render that does not takes 1/needDecay of what it is above twice the live size off it.
	need int64
	// threshold is the GC threshold the pool set last. The engine sets another when it collects.
	threshold int64
	// dirty is set when the VM rendered since its free memory last went back to the system, and
	// idleSince is when it last came back to the pool. Only the goroutine that holds the VM, or
	// trimIdle under mu while it is idle, reads or writes them.
	dirty     bool
	idleSince time.Time
}

// needDecay sets how slowly need comes down after a big render. At 1/1024 a render, half of what
// need is above twice the live size goes in about 700 renders: a VM that ran one big page gets its
// usual threshold back, and a page that needs need collects during a render about once in 1000.
const needDecay = 1024

// setThreshold sets the GC threshold of vm from its live size and need under the limit memory.
func (vm *pooledVM) setThreshold(memory uintptr) error {
	vm.threshold = gcThreshold(vm.live, vm.need, int64(memory))
	return vm.SetGCThreshold(vm.threshold)
}

// renderGCs counts renders with an engine GC, youngGCs collections between renders that ran only
// a young GC, idleGCs those that ran a full GC, and replaced successful proactive swaps (failure
// refills only affect created and closed), and trimmed the times an idle VM gave its free memory
// back to the system (see idleRelease).
type poolStats struct{ created, closed, peak, renderGCs, youngGCs, idleGCs, replaced, trimmed int }

// idleRelease is how long a VM waits idle before the pool gives the memory it keeps free back to
// the system. A render takes that memory again, and the pages come back zeroed one fault at a
// time, about 0.9 ms for each MiB on a GCP virtual machine, so a VM that renders more often
// than this keeps it. At the shortest wait that costs one such refill a second for a VM, about
// 0.3% of its time, and an idle one holds a quarter less. A second is also the delay mimalloc
// waits before it gives pages back.
const idleRelease = time.Second

// fullGCEvery is how many renders a VM runs at most between two full GCs. A young GC keeps what
// the old objects hold, such as the cycles of objects that went old before a render let go of
// them, and with no full GC that waits for 1.5 times the live size. A full GC every 256 renders
// is under 0.4% of renders. On the example shop, every 64 renders raised the P99 of renders by
// 1.5% to 4%, and every 1024 gave the same P99 and memory as 256.
const fullGCEvery = 256

// Replaced by tests.
var (
	// startVMs is how many VMs a pool loads before it serves, or ssr.vms when that is fewer. The
	// others load when renders need them (see grow). Four is what ssr.vms was at most by default
	// before it was sized from the machine, so a server of up to 4 CPUs starts as it did, and it
	// keeps the start and the memory of an idle program small on a machine with many CPUs: a VM of
	// the example shop takes about 45 ms of a CPU to load and holds 9 MB after loading, up to 39 MB
	// once it has rendered many pages.
	startVMs = 4

	retryDelay = time.Second
	loadVM     = openVM
	// growthBound is the live size past which the pool replaces a VM, see grown.
	growthBound = (*pooledVM).hardBound
)

const maxRetryDelay = 30 * time.Second

// NewPool compiles the bundle source once and prewarms startVMs VMs from the bytecode, at most
// cfg.VMs.
// It fails if the bundle does not compile as an ES module, which is strict mode code, or its top
// level code fails in any VM. sourceMap is the source map of the bundle (ssr.js.map), nil without
// one: the errors of the bundle's code, a compile error included, give the places of their stack
// traces in the sources with it, in the bundle without it.
// dev, set under tifa dev, logs each place where the bundle calls Intl or a toLocale* method
// without a locale or, for a date, a timeZone, see warnIntl.
func NewPool(source string, sourceMap []byte, cfg config.SSR, dev bool) (*Pool, error) {
	return newBundlePool(source, sourceMap, cfg, dev, false)
}

func newBundlePool(source string, sourceMap []byte, cfg config.SSR, dev, reads bool) (*Pool, error) {
	p, err := newPool(cfg, dev)
	if err != nil {
		return nil, err
	}
	p.reads = reads
	p.sources = &sources{code: source, raw: sourceMap}
	if p.bytecode, err = Compile(source, p.memory, startTimeout); err != nil {
		return nil, fmt.Errorf("ssr: compile bundle: %w", p.tooBig(p.sources.explain(err, true)))
	}
	start := min(cfg.VMs, startVMs)
	if dev {
		// tifa dev starts the app again after each edit of its Go code, and each VM takes about
		// 20 ms of the restart. A page edit renders one page at a time, and a render that finds no
		// idle VM loads one (see grow), as the dev pool of the module runner does.
		start = 1
	}
	if err := p.prewarm(start); err != nil {
		return nil, errors.Join(fmt.Errorf("ssr: prewarm VM: %w", p.tooBig(err)), p.Close())
	}
	return p, nil
}

// NewTestPool is NewPool for the pages of tifatest.StartPages: no check of tifa dev, but its VMs
// write down where the code of the app reads the time or a random number, for the render whose
// context WithReads gave. Nothing is logged.
func NewTestPool(source string, sourceMap []byte, cfg config.SSR) (*Pool, error) {
	return newBundlePool(source, sourceMap, cfg, false, true)
}

// newPool checks cfg and makes a pool with no VM.
func newPool(cfg config.SSR, dev bool) (*Pool, error) {
	switch {
	case cfg.VMs < 1:
		return nil, fmt.Errorf("ssr: ssr.vms must be at least 1, got %d", cfg.VMs)
	case cfg.VMMemory <= 0:
		return nil, fmt.Errorf("ssr: ssr.vm_memory must be positive, got %d", cfg.VMMemory)
	case cfg.VMStackDepth < 1 || cfg.VMStackDepth > config.MaxVMStackDepth:
		return nil, fmt.Errorf("ssr: ssr.vm_stack_depth must be from 1 to %d, got %d", config.MaxVMStackDepth, cfg.VMStackDepth)
	case cfg.Timeout <= 0:
		return nil, fmt.Errorf("ssr: ssr.timeout must be positive, got %s", cfg.Timeout)
	case cfg.QueueLimit < 0:
		return nil, fmt.Errorf("ssr: ssr.queue_limit must not be negative, got %d", cfg.QueueLimit)
	case cfg.WaitTimeout <= 0:
		return nil, fmt.Errorf("ssr: ssr.wait_timeout must be positive, got %s", cfg.WaitTimeout)
	}
	return &Pool{
		memory:      uintptr(cfg.VMMemory),
		stack:       uintptr(cfg.VMStackDepth),
		timeout:     cfg.Timeout,
		waitTimeout: cfg.WaitTimeout,
		queueLimit:  cfg.QueueLimit,
		most:        cfg.VMs,
		dev:         dev,
		done:        make(chan struct{}),
		swapWake:    make(chan struct{}, 1),
		warned:      map[string]bool{},
	}, nil
}

// prewarm loads the first n VMs of the pool, and fails with the error of the first that fails.
func (p *Pool) prewarm(n int) error {
	for range n {
		vm, err := loadVM(p)
		if err != nil {
			return p.sources.explain(err, true)
		}
		p.size++
		p.putIdle(vm)
	}
	p.started = true
	return nil
}

// Render waits for an idle VM and renders in into a whole HTML document.
// Waiting honours ctx, ssr.queue_limit and ssr.wait_timeout. A full queue or an
// expired wait returns core.ErrSSRBusy. Once a VM is taken the render runs to completion
// or to the ssr.timeout budget, because stopping it halfway would cost the VM.
// A budget overrun returns an error that matches context.DeadlineExceeded. When the router
// redirects the URL, Render returns a *RedirectError.
//
// The VM writes a slot where the page carries the text of a Load's data, and Render fills the slots
// once the VM is back in the pool (see slots.go), so the page it returns is the whole document.
func (p *Pool) Render(ctx context.Context, in Input) (string, error) {
	page, err := p.RenderPage(ctx, in)
	return page.HTML, err
}

// RenderPage is Render with the hashes of the scripts and styles the bundle wrote when in.CSP is set
// (see csp.go). The page is the one Render returns.
func (p *Pool) RenderPage(ctx context.Context, in Input) (Page, error) {
	in.Nonce = NewNonce()
	html, err := p.renderInVM(ctx, in)
	if html == "" {
		return Page{}, err
	}
	texts := in.Texts
	if in.PageTexts != nil {
		texts = in.PageTexts
	}
	filled, fillErr := FillSlots(html, in.Nonce, texts)
	if fillErr != nil {
		return Page{}, fillErr
	}
	if !in.CSP {
		return Page{HTML: filled}, err
	}
	page, markErr := takeMarks(filled, in.Nonce)
	if markErr != nil {
		return Page{}, markErr
	}
	return page, err
}

// renderInVM is Render up to the VM's answer, with the slots still in it.
func (p *Pool) renderInVM(ctx context.Context, in Input) (string, error) {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return "", ErrClosed
	}
	p.renders.Add(1)
	p.mu.Unlock()
	defer p.renders.Done()

	if !in.Deadline.IsZero() && !time.Now().Before(in.Deadline) {
		return "", timedOut(p.timeout, nil)
	}
	vm, err := p.acquire(ctx, in.Deadline)
	if err != nil {
		return "", err
	}
	// select picks at random among ready cases, so a canceled request or a closing
	// pool can still win the idle VM. Hand it back unused.
	if err := p.stopped(ctx); err != nil {
		p.putIdle(vm)
		return "", err
	}
	if p.devServer != nil {
		var refreshErr error
		if vm, refreshErr = p.refresh(vm); refreshErr != nil {
			p.putIdle(vm)
			return "", refreshErr
		}
	}
	timeout := p.timeout
	if !in.Deadline.IsZero() {
		timeout = min(timeout, time.Until(in.Deadline))
		if timeout <= 0 {
			p.putIdle(vm)
			return "", timedOut(p.timeout, nil)
		}
	}
	// Do not keep another copy of the input while waiting or encode rejected work.
	input, err := json.Marshal(in, core.JSONWrite)
	if err != nil {
		p.putIdle(vm)
		return "", fmt.Errorf("ssr: encode input: %w", err)
	}
	// The VM goes back to the pool only when the render left it in a known state. Otherwise it
	// is replaced, also when a Go panic, from the engine or a Go function the bundle calls,
	// leaves Render: the panic goes on up and the pool keeps its size.
	keep := false
	p.busy.Add(1)
	start := time.Now()
	defer func() {
		p.renderTime.Add(int64(time.Since(start)))
		p.rendered.Add(1)
		p.busy.Add(-1)
		if keep {
			p.release(vm)
		} else {
			p.failed.Add(1)
			p.retire(vm)
		}
	}()
	if p.acquired != nil {
		p.acquired()
	}
	vm.SetClock(core.RenderClock(ctx))
	// Clear before release or retirement, including when a callback panics.
	defer vm.SetClock(nil)
	html, err := RenderVM(vm.VM, input, in.Texts, timeout)
	var redirect *RedirectError
	if err != nil && !errors.As(err, &redirect) {
		if p.dev {
			// What the page printed before it failed helps to find why. A VM that cannot say is
			// retired anyway.
			_ = p.logConsole(ctx, vm.VM.VM, in.URL)
		}
		return "", p.sources.explain(err, false)
	}
	if p.dev {
		if consoleErr := p.logConsole(ctx, vm.VM.VM, in.URL); consoleErr != nil {
			core.Logger().Warn("tifa: ssr: could not read what the render printed", "err", consoleErr)
			return html, err
		}
		// A warning must not fail the page. A VM that cannot list them is replaced.
		if warnErr := p.warnIntl(vm.VM.VM); warnErr != nil {
			core.Logger().Warn("tifa: ssr: could not read the Intl warnings", "err", warnErr)
			return html, err
		}
	}
	if p.dev || p.reads {
		if readErr := p.takeReads(ctx, vm.VM.VM); readErr != nil {
			core.Logger().Warn("tifa: ssr: could not read where the render read the time", "err", readErr)
			return html, err
		}
	}
	// A redirect is an answer, not a failure: the VM goes back to the pool.
	keep = true
	return html, err
}

// acquire takes an idle VM, waiting up to ssr.wait_timeout for one. A render with a deadline
// (Input.Deadline) waits no later than that: it then fails as a render that ran out of time.
//
// A render that finds no idle VM makes the pool load one more, when it may (see grow). The queue
// then holds one render more than ssr.queue_limit while the VM loads: the render that waits for it
// would have found it idle had the pool loaded it at the start.
func (p *Pool) acquire(ctx context.Context, deadline time.Time) (*pooledVM, error) {
	if err := p.stopped(ctx); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		vm := p.idle[n-1]
		p.idle[n-1] = nil
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		return vm, nil
	}
	p.grow()
	limit := p.queueLimit
	if p.growing {
		limit++
	}
	if len(p.queue) >= limit {
		p.mu.Unlock()
		p.rejected.Add(1)
		return nil, fmt.Errorf("%w: queue is full", core.ErrSSRBusy)
	}
	handed := make(chan *pooledVM, 1)
	p.queue = append(p.queue, handed)
	p.mu.Unlock()
	// The wait ends after ssr.wait_timeout, or at the render's deadline when that comes first.
	end := time.Now().Add(p.waitTimeout)
	late := func() error {
		p.rejected.Add(1)
		return fmt.Errorf("%w: wait exceeded %s", core.ErrSSRBusy, p.waitTimeout)
	}
	if !deadline.IsZero() && deadline.Before(end) {
		end = deadline
		late = func() error { return timedOut(p.timeout, nil) }
	}
	timer := time.NewTimer(time.Until(end))
	defer timer.Stop()
	if p.waiting != nil {
		p.waiting(timer)
	}
	select {
	case vm := <-handed:
		// A ready VM must not win a select after the wait budget expired.
		if !time.Now().Before(end) {
			p.returnIdle(vm)
			return nil, late()
		}
		return vm, nil
	case <-timer.C:
		p.leave(handed)
		return nil, late()
	case <-ctx.Done():
		p.leave(handed)
		return nil, ctx.Err()
	case <-p.done:
		p.leave(handed)
		return nil, ErrClosed
	}
}

// leave takes a render that stopped waiting out of the queue. A VM may have been handed to it
// meanwhile: it goes to the next render, or back to the idle VMs.
func (p *Pool) leave(handed chan *pooledVM) {
	p.mu.Lock()
	if i := slices.Index(p.queue, handed); i >= 0 {
		p.queue = slices.Delete(p.queue, i, i+1)
		p.wakeSwap()
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.returnIdle(<-handed)
}

// give hands vm to the render that has waited longest, or puts it with the idle VMs in the order
// they went idle, after those that went idle before it. The VM that came back last renders next:
// with little traffic the same few VMs render, with their memory and the code the engine made for
// the pages warm, and the others give their free memory back (see trimIdle). When renders still
// wait after one took vm, every VM is busy and the pool may grow. Called under mu, and vm belongs
// to its next owner once give returns.
func (p *Pool) give(vm *pooledVM) {
	if len(p.queue) > 0 {
		handed := p.queue[0]
		p.queue = slices.Delete(p.queue, 0, 1)
		handed <- vm
		if len(p.queue) > 0 {
			p.grow()
		}
		return
	}
	i := len(p.idle)
	for i > 0 && p.idle[i-1].idleSince.After(vm.idleSince) {
		i--
	}
	p.idle = slices.Insert(p.idle, i, vm)
}

// grow starts loading one more VM when the pool holds fewer than ssr.vms and no other VM loads to
// grow it, so the pool grows one VM at a time while renders wait. The VM serves once it has loaded,
// and stays: VMs that wait idle give their free memory back (see trimIdle), and closing them would
// make the next busy time pay for loading them again. Called under mu by a render that found every
// VM busy.
func (p *Pool) grow() {
	if p.closing || p.growing || p.size >= p.most {
		return
	}
	p.growing = true
	p.size++
	p.refills.Go(func() {
		vm := p.loadRetrying("add")
		p.mu.Lock()
		defer p.mu.Unlock()
		p.growing = false
		if vm == nil {
			return // Close interrupted the load
		}
		vm.idleSince = time.Now()
		p.give(vm)
		p.wakeSwap()
	})
}

func (p *Pool) stopped(ctx context.Context) error {
	select {
	case <-p.done:
		return ErrClosed
	default:
		return ctx.Err()
	}
}

// retire closes vm and starts its replacement in the background.
// Close waits for the replacement, so it runs while a render still holds the pool open.
func (p *Pool) retire(vm *pooledVM) {
	p.refills.Go(func() {
		p.closeVM(vm)
		p.refill()
	})
}

// refill loads one VM into the pool. Failure recovery closes the old VM first. Unlike a proactive
// swap, it must restore a slot whose VM can no longer serve requests.
func (p *Pool) refill() {
	if vm := p.loadRetrying("replace"); vm != nil {
		p.putIdle(vm)
	}
}

// loadRetrying loads one VM, to replace one or to add one (what). A failure is logged and retried
// with a growing delay until it succeeds, so lost capacity is never silent. It returns nil once the
// pool closes.
func (p *Pool) loadRetrying(what string) *pooledVM {
	for delay := retryDelay; ; delay = min(2*delay, maxRetryDelay) {
		select {
		case <-p.done:
			return nil
		default:
		}
		vm, err := p.load()
		if err == nil {
			return vm
		}
		select {
		case <-p.done:
			// Close interrupted the load.
			return nil
		default:
		}
		core.Logger().Error("tifa: ssr: could not "+what+" a VM, retrying", "err", p.sources.explain(err, true), "delay", delay)
		timer := time.NewTimer(delay)
		select {
		case <-p.done:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// Close stops new renders, wakes renders still waiting for a VM with ErrClosed,
// waits for renders in progress and pending replacements, then closes every VM.
// It returns the errors from closing VMs. Calling it again returns the same result.
func (p *Pool) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closing = true
		if p.trimTimer != nil {
			p.trimTimer.Stop()
		}
		p.mu.Unlock()
		close(p.done)
		p.renders.Wait()
		p.refills.Wait()
		p.mu.Lock()
		idle := p.idle
		p.idle = nil
		p.mu.Unlock()
		for _, vm := range idle {
			p.closeVM(vm)
		}
		// The bytecode stays for a VM loaded from it outside the pool until it is closed.
		if p.bytecode != nil {
			p.bytecode.Close()
		}
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

func openVM(p *Pool) (*pooledVM, error) {
	limit, stop := loadLimits(p)
	select {
	case <-stop:
		// A VM loaded now would only be closed.
		return nil, ErrClosed
	default:
	}
	var vm *VM
	var err error
	if p.devServer != nil {
		vm, err = p.devServer.load(p, limit, stop)
	} else {
		vm, err = load(p.bytecode, p.memory, p.stack, p.timeout, vmChecks{dev: p.dev, reads: p.reads}, limit, stop)
	}
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.counts.created++
	p.counts.peak = max(p.counts.peak, p.counts.created-p.counts.closed)
	p.mu.Unlock()
	// Load ended with a GC and set the threshold.
	size := vm.MemorySize()
	p.held.Add(size)
	return &pooledVM{VM: vm, live: size, baseline: size, threshold: vm.GCThreshold()}, nil
}

// loadLimits returns how long a VM of p may take to load, 0 for no limit, and what interrupts the
// load. The first VMs of a bundle load under startTimeout, which stops a bundle that never ends.
// Once they have loaded, the bundle ends, and a VM that replaces one has no limit: on a machine
// short of CPU its load can take longer, and a limit would throw that work away on every try and
// leave the pool without the VM until the machine eases. Close interrupts it instead. The modules
// of a dev VM change with every edit, so that each load may never end: every dev load has the
// limit, and Close interrupts it, also the first, which may wait for the dev server.
func loadLimits(p *Pool) (time.Duration, <-chan struct{}) {
	switch {
	case p.devServer != nil:
		return startTimeout, p.done
	case p.started:
		return 0, p.done
	}
	return startTimeout, nil
}

// load loads a VM for refill and replaceGrown, which retry a Go panic, from the engine, as they
// retry a load error.
func (p *Pool) load() (vm *pooledVM, err error) {
	defer recovered(&err)
	return loadVM(p)
}

// recovered, deferred, turns a Go panic, from the engine, into the error *err. The pool loads,
// collects and closes VMs on goroutines of its own, where a panic has no caller to go up to and
// would end the process.
func recovered(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("panic: %v", r)
	}
}

// release puts vm back in the pool after a render it survived, through a goroutine that collects
// it first, after the render has given its answer (see collect). A GC takes about as long as the
// garbage it frees, so collecting here takes it out of the renders, which with the threshold of
// gcThreshold rarely collect. A young GC after each render visits only the objects made since the
// last GC, mostly the garbage of that render, where a full GC visits the objects of the bundle
// too, so it takes a fraction of the time of the full GC it replaces.
func (p *Pool) release(vm *pooledVM) {
	engineGC := vm.GCThreshold() != vm.threshold
	if engineGC {
		// The engine collected during the render and set the threshold to 1.5 times what its GC
		// left, which counts what the render held then, so the live size stays the one of the last
		// GC between renders.
		vm.need = min(max(vm.need, vm.GCThreshold()), 4*vm.live)
		p.mu.Lock()
		p.counts.renderGCs++
		p.mu.Unlock()
	} else if vm.need > 2*vm.live {
		vm.need -= (vm.need - 2*vm.live) / needDecay
	}
	thresholdErr := vm.setThreshold(p.memory)
	vm.young++
	vm.renders++
	vm.dirty = true
	p.refills.Go(func() {
		if thresholdErr != nil {
			core.Logger().Error("tifa: ssr: setting the GC threshold failed, replacing the VM", "err", thresholdErr)
			p.closeVM(vm)
			p.refill()
			return
		}
		p.collect(vm, engineGC)
	})
}

// collect runs a GC between renders on vm and puts it back in the pool, a full one after a render
// in which the engine collected (see runGC). Close waits for it, and once Close has started vm
// goes back as it is, for Close to close it. A GC that fails replaces vm.
func (p *Pool) collect(vm *pooledVM, engineGC bool) {
	select {
	case <-p.done:
		p.putIdle(vm)
		return
	default:
	}
	if err := p.runGC(vm, engineGC); err != nil {
		// The GC runs the callbacks of a FinalizationRegistry it queued, so a callback of the app that
		// throws comes out of it, and its error gets the places of the sources like a render's.
		core.Logger().Error("tifa: ssr: GC between renders failed, replacing the VM", "err", p.sources.explain(err, false))
		p.closeVM(vm)
		p.refill()
		return
	}
	p.putIdle(vm)
}

// grown says whether the pool should replace vm with a fresh VM: its live size after a full GC is
// past growthBound, and the pool is not waiting after a misfit (see refitRenders). Called under mu.
//
// The bound is set by the limit, not by what the VM held after Load. A VM grows as its pages warm
// up and then stays: each kind of page loads its modules and libraries the first time it renders,
// the engine makes code for each function at its first call, and caches of the app and its
// libraries fill as new pages render, up to their limits. The example shop's VM ends at 2 to 2.5
// times what it held after Load once it rendered its 155 pages, and 4 times when its prices change
// on every render. A fresh VM grows the same way, so a bound tied to the size after Load replaced
// the shop's VMs over and over.
func (p *Pool) grown(vm *pooledVM) bool {
	return vm.live > growthBound(vm, p.memory) && !time.Now().Before(p.refitAfter)
}

// hardBound is the live size past which a VM is replaced: half of ssr.vm_memory, 64 MiB of the
// default 128 MiB. The shop's VM settles at 18 to 39 MB, so a healthy VM stays well under it, and
// the other half is room for what a render allocates: a page of the shop takes 2 to 3 MiB above
// the live size and a 100 KB Markdown document 35 MiB. A VM that leaks is replaced there, before
// its renders run out of memory. It is at least 175% of the baseline, so a bundle that starts near
// the limit does not cause repeated reloads without recovering any space.
func (vm *pooledVM) hardBound(memory uintptr) int64 {
	return max(vm.baseline+vm.baseline/2+vm.baseline/4, int64(memory/2))
}

// refitRenders is how many renders a VM loaded to replace a grown VM must run before it grows past
// growthBound for the pool to replace it in turn. One that grows past it sooner shows that the
// app's pages need more than ssr.vm_memory leaves: a fresh VM would grow the same way. The pool
// then logs it once and waits refitPause before it replaces a grown VM again, a minute the first
// time and twice as long each next time, up to maxRefitPause. A VM that runs out of memory in a
// render is still replaced at once.
const refitRenders = 8 * fullGCEvery

const (
	minRefitPause = time.Minute
	maxRefitPause = time.Hour
)

// noteMisfit records that a VM loaded to replace a grown VM grew past growthBound within
// refitRenders renders, and says whether to log it, the first time. Called under mu.
func (p *Pool) noteMisfit() (log bool) {
	p.refitPause = min(max(2*p.refitPause, minRefitPause), maxRefitPause)
	p.refitAfter = time.Now().Add(p.refitPause)
	log, p.misfit = !p.misfit, true
	return log
}

// putIdle publishes only VMs exclusively owned by its caller. Admission and swap
// selection share mu, so a new waiter cannot race the decision to start loading.
func (p *Pool) putIdle(vm *pooledVM) {
	p.mu.Lock()
	vm.idleSince = time.Now()
	if vm.dirty {
		p.armTrim(idleRelease)
	}
	// Read before give: the next owner may write vm as soon as it has it.
	grown := p.grown(vm)
	var misfit bool
	live, bound := vm.live, growthBound(vm, p.memory)
	if vm.replacement && vm.renders < refitRenders {
		if grown {
			misfit, grown = p.noteMisfit(), false
		}
	} else if vm.replacement && vm.renders == refitRenders && live <= bound {
		p.refitPause = 0 // a fresh VM fits
	}
	pause := p.refitPause
	p.give(vm)
	if !p.closing && !p.swapping && grown {
		p.swapping = true
		p.refills.Go(p.replaceGrown)
	}
	p.wakeSwap()
	p.mu.Unlock()
	if misfit {
		core.Logger().Error("tifa: ssr: a VM loaded to replace one that grew past the memory it may keep grew past it too, "+
			"so the pages of this app need more than ssr.vm_memory leaves: raise ssr.vm_memory. "+
			"The pool waits before it replaces a grown VM again, longer each time this repeats",
			"live_bytes", live, "bound_bytes", bound, "vm_memory_bytes", p.memory, "renders", refitRenders, "pause", pause)
	}
}

// armTrim makes the timer run trimIdle in d, unless it is armed to run no later or the pool is
// closing. A VM that comes back while trimIdle runs arms it an idleRelease ahead, and trimIdle then
// asks for the sooner time of a VM that went idle before. Called under mu.
func (p *Pool) armTrim(d time.Duration) {
	at := time.Now().Add(d)
	if p.closing || p.trimArmed && !at.Before(p.trimAt) {
		return
	}
	p.trimArmed, p.trimAt = true, at
	if p.trimTimer == nil {
		p.trimTimer = time.AfterFunc(d, p.trimIdle)
	} else {
		p.trimTimer.Reset(d)
	}
}

// trimIdle gives the free memory of each VM that rendered and has waited idleRelease back to the
// system. It takes such a VM from the idle VMs as a render takes one, one at a time, so it never
// works on a VM that renders or is collected, and a render that comes meanwhile takes another idle
// VM, or waits for it as it waits for any VM, about half a millisecond. The VMs that have not
// waited long enough make the timer run again when they will have. The others are rendering or
// collecting, and a VM that comes back to the pool later arms the timer in putIdle. Close waits
// for it, as it does for a collection.
func (p *Pool) trimIdle() {
	p.mu.Lock()
	p.trimArmed = false
	if p.closing {
		p.mu.Unlock()
		return
	}
	p.refills.Add(1)
	p.mu.Unlock()
	defer p.refills.Done()
	if p.trimming != nil {
		p.trimming()
	}
	for {
		vm, next := p.takeDue()
		if vm == nil {
			p.armTrimAfter(next)
			return
		}
		if err := p.giveBack(vm); err != nil {
			core.Logger().Warn("tifa: ssr: giving memory back from an idle VM failed, replacing the VM", "err", err)
			p.closeVM(vm)
			p.refill()
			continue
		}
		vm.dirty = false
		p.mu.Lock()
		p.counts.trimmed++
		p.mu.Unlock()
		p.returnIdle(vm)
	}
}

// takeDue takes the idle VM that has waited longest of those that rendered and have waited
// idleRelease since. With none, it returns how long until the next of them will have, 0 for none.
func (p *Pool) takeDue() (vm *pooledVM, next time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, vm := range p.idle {
		if !vm.dirty {
			continue
		}
		wait := idleRelease - time.Since(vm.idleSince)
		if wait <= 0 {
			p.idle = slices.Delete(p.idle, i, i+1)
			return vm, 0
		}
		if next == 0 || wait < next {
			next = wait
		}
	}
	return nil, next
}

// returnIdle puts back a VM that was taken from the idle VMs and did not render: by trimIdle, or by a
// render that gave up its wait as the VM came. It keeps the time it went idle, and so its place among
// the idle VMs. The replacement may have looked for an idle VM meanwhile and found none, so this wakes
// it, as putIdle does for a VM that comes back from a render.
func (p *Pool) returnIdle(vm *pooledVM) {
	p.mu.Lock()
	p.give(vm)
	p.wakeSwap()
	p.mu.Unlock()
}

// armTrimAfter arms the timer for d, if d is not 0.
func (p *Pool) armTrimAfter(d time.Duration) {
	if d == 0 {
		return
	}
	p.mu.Lock()
	p.armTrim(d)
	p.mu.Unlock()
}

// giveBack gives the free memory of vm back to the system. It returns a Go panic, from the engine,
// as an error, as runGC does.
func (p *Pool) giveBack(vm *pooledVM) (err error) {
	defer recovered(&err)
	if p.releasing != nil {
		p.releasing(vm)
	}
	_, err = vm.ReleaseMemory()
	return err
}

// Called under mu. Notifications are hints, the worker always checks the state.
func (p *Pool) wakeSwap() {
	if p.swapping {
		select {
		case p.swapWake <- struct{}{}:
		default:
		}
	}
}

// grownIdle inspects only idle VMs, while admission is locked and no requests
// wait. With fresh it exchanges one VM before releasing the lock: fresh takes its place among the
// idle VMs. Without fresh it only checks whether loading a replacement would be useful. A VM that
// trimIdle holds is not idle: trimIdle wakes the replacement when the VM is back (see returnIdle).
func (p *Pool) grownIdle(fresh *pooledVM) *pooledVM {
	if p.closing || len(p.queue) != 0 {
		return nil
	}
	for i, vm := range p.idle {
		if p.grown(vm) && !(vm.replacement && vm.renders < refitRenders) {
			if fresh != nil {
				fresh.idleSince = vm.idleSince
				p.idle[i] = fresh
			}
			return vm
		}
	}
	return nil
}

// replaceGrown owns the spare until it is exchanged or closed. The old VM keeps
// serving during loading and backoff. Close cancels waits and joins this worker.
func (p *Pool) replaceGrown() {
	var fresh *pooledVM
	defer func() {
		if fresh != nil {
			p.closeVM(fresh)
		}
	}()
	delay, warned := retryDelay, false
	for {
		p.mu.Lock()
		if p.closing {
			p.swapping = false
			p.mu.Unlock()
			return
		}
		var freshLive int64
		if fresh != nil {
			freshLive = fresh.live
		}
		old := p.grownIdle(fresh)
		if old == nil {
			// No more candidates when every VM is idle. Busy VMs will notify on return.
			if len(p.idle) == p.size && len(p.queue) == 0 {
				if fresh != nil {
					p.mu.Unlock()
					p.closeVM(fresh)
					fresh = nil
					continue
				}
				p.swapping = false
				p.mu.Unlock()
				return
			}
			p.mu.Unlock()
			select {
			case <-p.done:
			case <-p.swapWake:
			}
			continue
		}
		if fresh != nil {
			p.counts.replaced++
			p.mu.Unlock()
			core.Logger().Warn("tifa: ssr: replaced a growing VM", "baseline_bytes", old.baseline, "live_bytes", old.live, "bound_bytes", growthBound(old, p.memory), "fresh_bytes", freshLive)
			fresh = nil
			p.closeVM(old)
			delay, warned = retryDelay, false
			continue
		}
		// The decision to load is serialized with queue admission. Requests arriving
		// after this point continue using the old VM while the load runs.
		p.mu.Unlock()
		var err error
		fresh, err = p.load()
		if err == nil {
			fresh.replacement = true
			continue
		}
		select {
		case <-p.done:
			// Close interrupted the load. The loop ends below.
		default:
			if !warned {
				core.Logger().Error("tifa: ssr: could not replace a growing VM, retrying with backoff", "err", p.sources.explain(err, true))
				warned = true
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-p.done:
			timer.Stop()
		case <-timer.C:
		}
		delay = min(2*delay, maxRetryDelay)
	}
}

// runGC runs a young GC on vm, then a full GC when the young GC left 1.5 times the live size or
// more. It runs only the full GC when vm ran fullGCEvery renders since its last full GC. With full it runs only the full GC: the engine collected during the render, and
// set its threshold from what the render held then. The full GC sets the live size and threshold
// from what is left, and the memory the VM holds free goes back to the system. runGC returns a Go panic, from the engine, as an error: in the goroutine of
// collect it has no caller to go up to, and would end the process.
func (p *Pool) runGC(vm *pooledVM, full bool) (err error) {
	defer recovered(&err)
	if p.collecting != nil {
		p.collecting(vm)
	}
	if !full && vm.young < fullGCEvery {
		if err := collectWithin(context.Background(), vm.VM, beastjs.YoungGC, p.timeout); err != nil {
			return err
		}
		if vm.MemorySize() < vm.live+vm.live/2 {
			p.mu.Lock()
			p.counts.youngGCs++
			p.mu.Unlock()
			return nil
		}
	}
	if err := collectWithin(context.Background(), vm.VM, beastjs.FullGC, p.timeout); err != nil {
		return err
	}
	vm.young = 0
	live := vm.MemorySize()
	p.held.Add(live - vm.live)
	vm.live = live
	if err := vm.setThreshold(p.memory); err != nil {
		return err
	}
	// What the VM holds free goes back to the system, as after Load. The renders until the next full GC
	// take what they need again, and a full GC is rare (see fullGCEvery). Keeping the room the
	// threshold leaves above the live size kept all of it, since that is more than a VM holds free.
	if _, err := vm.ReleaseMemory(); err != nil {
		return err
	}
	vm.dirty = false
	p.mu.Lock()
	p.counts.idleGCs++
	p.mu.Unlock()
	return nil
}

// gcThreshold is the GC threshold of a VM for its next render, live being what its last GC between
// renders left, need what renders have shown they need (see pooledVM) and memory its limit. It is
// twice the live size, so that the garbage of several renders fits before a GC between renders,
// or need when that is more: a render that holds more than the live size until it ends, such as a
// large page, made the engine collect during it, and would again in each render. It is no more than
// half way to the limit, so that a render that makes more garbage than that still collects it
// before it runs out of memory.
func gcThreshold(live, need, memory int64) int64 {
	return min(max(2*live, need), live/2+memory/2)
}

// closeVM closes vm. A Go panic, from the engine, counts as an error of closing it: Close returns
// it, and vm counts as closed.
func (p *Pool) closeVM(vm *pooledVM) {
	err := func() (err error) {
		defer recovered(&err)
		if p.closingVM != nil {
			p.closingVM(vm)
		}
		return vm.Close()
	}()
	p.held.Add(-int64(vm.live))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.counts.closed++
	if err != nil {
		p.failure = errors.Join(p.failure, fmt.Errorf("ssr: close VM: %w", err))
	}
}

// Stats returns the state of the pool now and what it did since it started.
func (p *Pool) Stats() core.SSRStats {
	p.mu.Lock()
	vms := p.counts.created - p.counts.closed
	replaced := p.counts.replaced
	queued := len(p.queue)
	p.mu.Unlock()
	return core.SSRStats{
		VMs: vms, Busy: int(p.busy.Load()), Queued: queued,
		Renders: uint64(p.rendered.Load()), Failed: uint64(p.failed.Load()), RenderTime: time.Duration(p.renderTime.Load()),
		Rejected: uint64(p.rejected.Load()),
		Replaced: uint64(replaced), Memory: p.held.Load(),
	}
}

func (p *Pool) stats() poolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts
}

// tooBig adds to err, an error of compiling the bundle or of loading a VM, the setting to raise
// when it ran out of memory: the bundle needs more than ssr.vm_memory gives a VM before it renders
// a page, so every VM fails the same way. An app with many large packages, such as several chart
// libraries, gets there.
func (p *Pool) tooBig(err error) error {
	if !outOfMemory(err) {
		return err
	}
	return fmt.Errorf("%w\n%w: the bundle needs more memory than ssr.vm_memory gives a VM before it renders a page. "+
		"Raise ssr.vm_memory (SSR_VM_MEMORY), now %dMiB, or move components that draw only in the browser into .client.tsx files.",
		err, ErrOutOfMemory, p.memory>>20)
}
