package ssr

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liustack/beastjs"

	"github.com/liustack/tifa/internal/config"
)

// The dev VMs of tifa dev with dev.ssr: runner. tifa dev builds no SSR bundle then: a dev VM
// imports the server modules of the app from Vite's dev server, through the module runner of the
// app's Vite (vite/module-runner), which asks the runner endpoint of the driver for each module
// (runnerEndpoint in js/vite/driver.mjs). Only server.DevMain makes a dev pool (NewDevPool), and
// only a dev VM has the two Go functions that reach the dev server, __tifa_vite and __tifa_eval:
// the VMs of NewPool and Load do no I/O.
//
// A dev VM keeps the modules it imported. After a bundle step, Update says which modules changed,
// and a VM drops those and the modules that import them before its next render, then imports the
// entry again (devServer.refresh). A VM that may hold modules of two different builds of the
// dependencies Vite optimized, or that missed an update, is replaced by a fresh one.

// DevRunner is where the dev VMs reach Vite's dev server: the address of the runner endpoint of
// tifa dev's driver on 127.0.0.1, and the token it asks for.
type DevRunner struct {
	Addr  string
	Token string
}

// DevUpdate is what the last bundle step of tifa dev says about the server modules.
type DevUpdate struct {
	// Epoch names the build of the dependencies Vite optimized, and of the dev server, that the
	// modules come from. Generation counts the bundle steps, and Changed lists the modules whose
	// code changed since the one before.
	Epoch      string
	Generation int
	Changed    []string
	// Assets is the value of __TIFA_ASSETS__: the tags that load the stylesheets and the browser
	// modules.
	Assets string
}

const (
	// devMemory is what a dev VM may take beyond ssr.vm_memory: it holds every module apart, with
	// the code nobody calls that the SSR bundle leaves out.
	devMemory = 512 << 20
	// devWait is the least ssr.wait_timeout of a dev pool: a render may wait for a VM that loads
	// the modules after a change.
	devWait = time.Minute
	// devInvokeTimeout is how long a dev VM waits for one answer of the dev server, which may
	// restart or optimize dependencies first.
	devInvokeTimeout = 2 * time.Minute
	// devHistory is how many updates a dev pool keeps the changed modules of. A VM further behind
	// is replaced.
	devHistory = 64
	// devEntry is the server entry, which defines startRender.
	devEntry = "/.tifa/server.ts"
)

// devRunnerEnd is what devServer puts in place of the export line of the module runner.
//
//go:embed devrunner.js
var devRunnerEnd string

// devServer is the dev server for the VMs of a dev pool: how to reach it, the script that makes
// the module runner, and what the updates said.
type devServer struct {
	runner  DevRunner
	client  *http.Client
	name    string // the file of the module runner, which names the script in stack traces
	script  string
	modules *devSources

	mu sync.Mutex
	// latest is the last update Pool.Update could bring a VM to, which renders bring their VMs to.
	latest DevUpdate
	// since is the generation the epoch of latest changed at: a VM loaded before it is replaced.
	since int
	// changed holds the changed modules of the last devHistory updates, by generation.
	changed map[int][]string
}

// NewDevPool makes the pool of server.DevMain under tifa dev with the module runner: it loads one
// VM, which imports the server modules through runner, and loads more as renders need them, up to
// cfg.VMs. Its VMs may take devMemory more than cfg.VMMemory, and renders wait at least devWait.
func NewDevPool(runner DevRunner, u DevUpdate, cfg config.SSR) (*Pool, error) {
	cfg.VMMemory += devMemory
	cfg.WaitTimeout = max(cfg.WaitTimeout, devWait)
	p, err := newPool(cfg, true)
	if err != nil {
		return nil, err
	}
	ds, err := openDevServer(runner)
	if err != nil {
		return nil, err
	}
	ds.update(u)
	p.devServer, p.sources = ds, ds.modules
	if err := p.prewarm(1); err != nil {
		return nil, errors.Join(fmt.Errorf("ssr: import the server modules: %w", err), p.Close())
	}
	return p, nil
}

// Update tells the dev pool of a new bundle step: each VM brings its modules up to date before
// its next render.
//
// An idle VM brings its modules up to date now: an error of the code a module runs as it is
// imported fails the update, as one of an SSR bundle fails NewPool, and the next render finds the
// VM ready. After a failed update the renders keep the modules of the update before, as the front
// end served keeps its build, so the render memo never holds the HTML of new modules under the key
// of the old build. The next update brings the VMs past both.
func (p *Pool) Update(u DevUpdate) error {
	if p.devServer == nil {
		return errors.New("ssr: Update of a pool that loads an SSR bundle")
	}
	p.devServer.record(u)
	p.mu.Lock()
	n := len(p.idle)
	if n == 0 {
		p.mu.Unlock()
		p.devServer.commit(u)
		return nil
	}
	vm := p.idle[n-1]
	p.idle[n-1] = nil
	p.idle = p.idle[:n-1]
	p.mu.Unlock()
	vm, err := p.refreshTo(vm, u)
	p.putIdle(vm)
	if err == nil {
		p.devServer.commit(u)
	}
	return err
}

// Runner returns where the dev VMs of p reach the dev server, and false for a pool of a bundle.
func (p *Pool) Runner() (DevRunner, bool) {
	if p.devServer == nil {
		return DevRunner{}, false
	}
	return p.devServer.runner, true
}

// openDevServer asks the runner endpoint for the module runner and makes the script of the VMs.
func openDevServer(runner DevRunner) (*devServer, error) {
	ds := &devServer{runner: runner, client: &http.Client{Timeout: devInvokeTimeout}, changed: map[int][]string{}}
	var boot struct {
		Runner     string `json:"runner"`
		RunnerFile string `json:"runnerFile"`
		Root       string `json:"root"`
	}
	answer, err := ds.ask(context.Background(), http.MethodGet, "/boot", nil)
	text := answer.text
	var status *devStatusError
	var dial *net.OpError
	switch {
	case errors.As(err, &status) && status.code == http.StatusForbidden:
		// Another tifa dev took the port of the one that wrote the address, which stopped.
		return nil, fmt.Errorf("ssr: the tifa dev of this app is not running: %s answers for another tifa dev", runner.Addr)
	case errors.As(err, &dial) && dial.Op == "dial":
		return nil, fmt.Errorf("ssr: the tifa dev of this app is not running: nothing answers at %s", runner.Addr)
	case err == nil:
		err = json.Unmarshal(text, &boot)
	}
	if err != nil {
		return nil, fmt.Errorf("ssr: reach Vite's dev server: %w", err)
	}
	if ds.script, err = runnerScript(boot.Runner); err != nil {
		return nil, fmt.Errorf("ssr: %s: %w", boot.RunnerFile, err)
	}
	ds.name = boot.RunnerFile
	ds.modules = &devSources{root: boot.Root, modules: map[string]*sources{}}
	return ds, nil
}

// exportLine matches the line that ends the module runner of Vite and exports its names.
var exportLine = regexp.MustCompile(`(?m)^export \{[^}]*\};?\s*\z`)

// runnerScript makes the module a dev VM runs from the source of vite/module-runner: the module
// with its export line replaced by devrunner.js. The module imports nothing and ends with one
// export line: runnerScript refuses a module without it, and an import fails to load, as a VM has
// no module loader. Its top level makes a TextDecoder, which a VM has only once host.js of the server entry ran: a stand-in that
// is gone by then takes its place.
func runnerScript(module string) (string, error) {
	end := exportLine.FindStringIndex(module)
	if end == nil {
		return "", errors.New("the module runner of Vite does not end with the one export line tifa dev replaces")
	}
	body := module[:end[0]]
	return "const __tifaNoTextDecoder = typeof TextDecoder === 'undefined'\n" +
		"if (__tifaNoTextDecoder) globalThis.TextDecoder = class TextDecoder { decode() { throw new TypeError('TextDecoder is not ready') } }\n" +
		body + "\n" + devRunnerEnd, nil
}

// ask sends a request to the runner endpoint and returns its answer: the body and the epoch it
// names, and for a module the source map the answer names.
func (ds *devServer) ask(ctx context.Context, method, target string, body []byte) (devAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+ds.runner.Addr+target, bytes.NewReader(body))
	if err != nil {
		return devAnswer{}, err
	}
	req.Header.Set("X-Tifa-Token", ds.runner.Token)
	res, err := ds.client.Do(req)
	if err != nil {
		return devAnswer{}, err
	}
	defer res.Body.Close()
	text, err := readBody(res)
	if err != nil {
		return devAnswer{}, err
	}
	if res.StatusCode != http.StatusOK {
		return devAnswer{}, &devStatusError{code: res.StatusCode, text: fmt.Sprintf("%s %s: %s: %s", method, target, res.Status, text)}
	}
	a := devAnswer{text: text, epoch: res.Header.Get("X-Tifa-Epoch"), mapRev: res.Header.Get("X-Tifa-Map-Rev")}
	if a.mapRev != "" {
		if a.moduleID, err = url.PathUnescape(res.Header.Get("X-Tifa-Module-Id")); err != nil {
			return devAnswer{}, fmt.Errorf("%s %s: wrong X-Tifa-Module-Id: %w", method, target, err)
		}
	}
	return a, nil
}

// sourceMap asks the runner endpoint for the source map of the module id that came as map rev, in
// base64. It returns "" when the endpoint has none: the module was fetched again since, and the
// places of its code stay unnamed.
func (ds *devServer) sourceMap(id, rev string) string {
	answer, err := ds.ask(context.Background(), http.MethodGet, "/sourcemap?id="+url.QueryEscape(id)+"&rev="+url.QueryEscape(rev), nil)
	if err != nil {
		return ""
	}
	return string(answer.text)
}

// preload asks the runner endpoint for the answers to the requests that a VM that loads makes, which
// it keeps from the VMs before. It returns them by the data of the request. A VM that gets none asks
// for each module, so an error here shows when the first of those fails.
func (ds *devServer) preload(ctx context.Context) map[string]devReply {
	answer, err := ds.ask(ctx, http.MethodGet, "/preload", nil)
	if err != nil {
		return nil
	}
	entries := map[string]devReply{}
	body := string(answer.text)
	field := func() (string, bool) {
		if len(body) < 4 {
			return "", false
		}
		n := int(binary.BigEndian.Uint32([]byte(body[:4])))
		if len(body)-4 < n {
			return "", false
		}
		value := body[4 : 4+n]
		body = body[4+n:]
		return value, true
	}
	for body != "" {
		key, ok1 := field()
		text, ok2 := field()
		id, ok3 := field()
		rev, ok4 := field()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil
		}
		if rev == "0" {
			rev = ""
		}
		entries[key] = devReply{text: text, epoch: answer.epoch, moduleID: id, mapRev: rev}
	}
	return entries
}

// readBody reads the body of res into a slice of the size it announces, which saves the copies
// that growing one makes of the megabytes a VM that loads gets.
func readBody(res *http.Response) ([]byte, error) {
	if res.ContentLength <= 0 {
		return io.ReadAll(res.Body)
	}
	text := make([]byte, res.ContentLength)
	if _, err := io.ReadFull(res.Body, text); err != nil {
		return nil, err
	}
	return text, nil
}

// devAnswer is an answer of the runner endpoint. The answer to a module names its source map,
// number mapRev of the module moduleID, which sourceMap asks for.
type devAnswer struct {
	text     []byte
	epoch    string
	moduleID string
	mapRev   string
}

// devStatusError is an answer of the runner endpoint other than 200 OK.
type devStatusError struct {
	code int
	text string
}

func (e *devStatusError) Error() string { return e.text }

// update records u and makes it the latest.
func (ds *devServer) update(u DevUpdate) {
	ds.record(u)
	ds.commit(u)
}

// record keeps the modules u changed, see Pool.Update.
func (ds *devServer) record(u DevUpdate) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.changed[u.Generation] = u.Changed
	delete(ds.changed, u.Generation-devHistory)
}

// commit makes u, recorded, the update renders bring their VMs to.
func (ds *devServer) commit(u DevUpdate) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if u.Epoch != ds.latest.Epoch {
		ds.since = u.Generation
	}
	ds.latest = u
}

// current returns the latest update.
func (ds *devServer) current() DevUpdate {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return ds.latest
}

// plan says what vm needs to have the modules of u, recorded: nothing, to drop the modules of
// changed and import the entry again, or, with fresh, to be replaced.
func (ds *devServer) plan(link *devLink, u DevUpdate) (changed []string, fresh bool) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	since := ds.since
	if u.Epoch != ds.latest.Epoch {
		since = u.Generation
	}
	if link.mixed || link.generation < since {
		return nil, true
	}
	changed = slices.Clone(link.pending)
	for g := link.generation + 1; g <= u.Generation; g++ {
		ids, ok := ds.changed[g]
		if !ok {
			return nil, true
		}
		changed = append(changed, ids...)
	}
	return changed, false
}

// load loads a dev VM: the globals every VM has, the module runner, then the server entry. Its
// modules are those of the latest update.
func (ds *devServer) load(p *Pool, limit time.Duration, stop <-chan struct{}) (*VM, error) {
	return loadWith(func(vm *VM) error {
		link, err := newDevLink(ds, vm, stop)
		if err != nil {
			return err
		}
		link.preload = ds.preload(link.ctx)
		module, err := vm.EvalFile(ds.name, ds.script, beastjs.EvalModule)
		if err != nil {
			return err
		}
		if err := link.awaitValue(vm, module); err != nil {
			return err
		}
		ds.mu.Lock()
		u := ds.latest
		ds.mu.Unlock()
		if err := vm.setAssets(u.Assets); err != nil {
			return err
		}
		link.generation, link.assets = u.Generation, u.Assets
		err = link.await(vm, "globalThis.__tifa_dev.load()")
		link.preload = nil
		return err
	}, p.memory, p.stack, p.timeout, vmChecks{dev: true, reads: true}, limit, stop)
}

// refresh brings the modules of vm up to date before a render, see refreshTo.
func (p *Pool) refresh(vm *pooledVM) (*pooledVM, error) {
	return p.refreshTo(vm, p.devServer.current())
}

// refreshTo brings the modules of vm to those of u, and returns the VM to render in and give back
// to the pool: vm, or a fresh VM loaded in its place after vm was closed. An error is what the
// render fails with, and the VM it returns stays behind with the modules it could not update kept
// as pending: the next refresh tries again, with the changes made meanwhile, so a broken module
// fails each render until it is fixed. A Go panic retires the VM it held, so the pool keeps its
// size, and goes on up.
func (p *Pool) refreshTo(vm *pooledVM, u DevUpdate) (*pooledVM, error) {
	held, done := vm, false
	defer func() {
		if !done {
			p.retire(held)
		}
	}()
	changed, fresh := p.devServer.plan(vm.link, u)
	if fresh {
		next, err := loadVM(p)
		if err != nil {
			done = true
			return vm, p.sources.explain(err, true)
		}
		held = next
		p.closeVM(vm)
		// The fresh VM has the modules the dev server has now, those of u or newer.
		vm, next.link.generation = next, max(next.link.generation, u.Generation)
	} else if len(changed) > 0 || vm.link.generation < u.Generation {
		if err := vm.link.update(vm.VM, changed); err != nil {
			vm.link.pending = changed
			done = true
			return vm, p.sources.explain(err, true)
		}
		vm.link.generation, vm.link.pending = u.Generation, nil
	}
	if vm.link.assets != u.Assets {
		if err := vm.setAssets(u.Assets); err != nil {
			done = true
			return vm, err
		}
		vm.link.assets = u.Assets
	}
	done = true
	return vm, nil
}

// setAssets sets globalThis.__TIFA_ASSETS__, which the server entry reads for each render under
// tifa dev with the module runner.
func (vm *VM) setAssets(assets string) error {
	_, err := vm.Call(`(assets) => { globalThis.__TIFA_ASSETS__ = assets }`, assets)
	return err
}

// devLink is how a dev VM reaches the dev server: the requests it sent and the answers that came.
// Only the goroutine that holds the VM uses it, but for the answers, which come on replies.
type devLink struct {
	server *devServer
	ctx    context.Context
	cancel context.CancelFunc
	// replies brings the answers of the requests in waiting, by their number.
	replies chan devReply
	waiting map[int]devPromise
	next    int
	// maps are the numbers of the source maps of the modules the VM got, by module ID, until devEval
	// takes them.
	maps map[string]string
	// preload are the answers of the dev server that the VM takes as it loads, by the data of the
	// request. The VM drops them once it has loaded: from then on its modules change by update,
	// from the dev server.
	preload map[string]devReply
	// epoch is the epoch of the answers the VM got, and mixed is set once two answers named
	// different epochs: the VM may hold modules of two builds of the dependencies.
	epoch string
	mixed bool
	// generation is the update the modules of the VM are from, and assets the __TIFA_ASSETS__ it
	// has. pending are the modules an update failed to bring up to date, which the next one drops
	// too.
	generation int
	assets     string
	pending    []string
}

type devReply struct {
	id       int
	text     string
	epoch    string
	moduleID string
	mapRev   string
}

// devPromise settles the promise __tifa_vite returned.
type devPromise struct{ resolve, reject beastjs.Value }

// devLinks finds the devLink of a VM, for the Go functions of dev VMs.
var devLinks sync.Map // *beastjs.VM to *devLink

// devFunctions are the Go functions of the dev VMs, made once a dev pool loads its first VM, so
// that a program that never runs tifa dev has none.
var devFunctions = sync.OnceValue(func() []*beastjs.Builtin {
	return []*beastjs.Builtin{
		beastjs.NewBuiltin(devFunctionNames[0], 2, devInvoke),
		beastjs.NewBuiltin(devFunctionNames[1], 3, devEval),
	}
})

// devFunctionNames are the names of devFunctions on the global object.
var devFunctionNames = [...]string{"__tifa_vite", "__tifa_eval"}

// newDevLink gives vm the Go functions of a dev VM. stop ends the requests in flight.
func newDevLink(ds *devServer, vm *VM, stop <-chan struct{}) (*devLink, error) {
	ctx, cancel := context.WithCancel(context.Background())
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	link := &devLink{server: ds, ctx: ctx, cancel: cancel, replies: make(chan devReply), waiting: map[int]devPromise{}, maps: map[string]string{}}
	vm.link = link
	devLinks.Store(vm.VM, link)
	global := vm.GlobalObject()
	defer global.Free()
	for i, b := range devFunctions() {
		fn, err := vm.NewBuiltinFunction(b)
		if err != nil {
			return nil, err
		}
		atom, err := vm.NewAtom(devFunctionNames[i])
		if err == nil {
			err = vm.SetPropertyValue(global, atom, fn)
		}
		fn.Free()
		if err != nil {
			return nil, err
		}
	}
	return link, nil
}

// close ends the requests of the link in flight and forgets its promises.
func (l *devLink) close() {
	l.cancel()
	for id, w := range l.waiting {
		w.resolve.Free()
		w.reject.Free()
		delete(l.waiting, id)
	}
	devLinks.Range(func(vm, link any) bool {
		if link == l {
			devLinks.Delete(vm)
		}
		return true
	})
}

// devInvoke is __tifa_vite(name, data): it asks the dev server what the module runner asks for,
// with data the JSON of its arguments, and returns a promise of the JSON text of the answer,
// {result} or {error}, which the runner's transport hands on. The request runs on a goroutine of
// its own: drain settles the promise. beastjs's RegisterAsyncFunc would take its place.
func devInvoke(a beastjs.Args) (beastjs.Value, error) {
	link, ok := devLinks.Load(a.VM())
	if !ok {
		return beastjs.UndefinedValue, errors.New("__tifa_vite: not a dev VM")
	}
	name, ok1 := a.String(0)
	data, ok2 := a.String(1)
	if !ok1 || !ok2 {
		return beastjs.UndefinedValue, errors.New("__tifa_vite: want a name and the JSON of the data")
	}
	l := link.(*devLink)
	pc, err := a.VM().NewPromiseCapability()
	if err != nil {
		return beastjs.UndefinedValue, err
	}
	id := l.next
	l.next++
	l.waiting[id] = devPromise{resolve: pc.Resolve, reject: pc.Reject}
	body, err := json.Marshal(struct {
		Name string         `json:"name"`
		Data jsonTextString `json:"data"`
	}{name, jsonTextString(data)})
	if err != nil {
		return beastjs.UndefinedValue, err
	}
	if name == "fetchModule" {
		if r, ok := l.preload[data]; ok {
			r.id = id
			go func() {
				select {
				case l.replies <- r:
				case <-l.ctx.Done():
				}
			}()
			return pc.Promise, nil
		}
	}
	go func() {
		answer, err := l.server.ask(l.ctx, http.MethodPost, "/invoke", body)
		if err != nil {
			answer.text, _ = json.Marshal(map[string]any{"error": map[string]string{"name": "Error", "message": "tifa dev: Vite's dev server: " + err.Error()}})
		}
		select {
		case l.replies <- devReply{id: id, text: string(answer.text), epoch: answer.epoch, moduleID: answer.moduleID, mapRev: answer.mapRev}:
		case <-l.ctx.Done():
		}
	}()
	return pc.Promise, nil
}

// jsonTextString is JSON text that goes into a JSON value as it is.
type jsonTextString string

func (s jsonTextString) MarshalJSON() ([]byte, error) { return []byte(s), nil }

// drain runs the jobs of vm and settles the answers of the dev server they wait for until no
// request is in flight, and returns how long it waited for answers. beastjs's vm.Await would take
// its place.
func (l *devLink) drain(vm *VM) (waited time.Duration, err error) {
	for {
		if _, err := vm.ExecutePendingJobs(); err != nil {
			return waited, err
		}
		if len(l.waiting) == 0 {
			return waited, nil
		}
		start := time.Now()
		var r devReply
		select {
		case r = <-l.replies:
		case <-l.ctx.Done():
			return waited + time.Since(start), ErrClosed
		}
		waited += time.Since(start)
		if r.mapRev != "" {
			l.maps[r.moduleID] = r.mapRev
		}
		if r.epoch != "" {
			if l.epoch == "" {
				l.epoch = r.epoch
			} else if r.epoch != l.epoch {
				l.mixed = true
			}
		}
		w := l.waiting[r.id]
		delete(l.waiting, r.id)
		_, err := w.resolve.Call(beastjs.UndefinedValue, r.text)
		w.resolve.Free()
		w.reject.Free()
		if err != nil {
			return waited, err
		}
	}
}

// await evaluates source, which gives a promise, and waits until it settles. A rejection is the
// error, with the stack trace of the reason.
func (l *devLink) await(vm *VM, source string) error {
	promise, err := vm.EvalValue(source, beastjs.EvalGlobal)
	if err != nil {
		return err
	}
	return l.awaitValue(vm, promise)
}

// awaitValue is await of the promise, which it frees.
func (l *devLink) awaitValue(vm *VM, promise beastjs.Value) error {
	defer promise.Free()
	settled := false
	var failed error
	then, err := promise.Then(func(beastjs.Value) { settled = true }, func(reason beastjs.Value) {
		settled = true
		failed = beastjs.ErrorFromValue(reason)
	})
	then.Free()
	if err != nil {
		return err
	}
	if _, err := l.drain(vm); err != nil {
		return err
	}
	if !settled {
		return errors.New("ssr: the server modules wait for work that nothing settles")
	}
	if l.mixed {
		return errors.New("ssr: Vite optimized the dependencies again while the VM imported the server modules")
	}
	return failed
}

// update drops the modules of changed and those that import them, imports the entry again and
// takes the functions RenderVM calls of the new entry.
func (l *devLink) update(vm *VM, changed []string) error {
	if len(changed) == 0 {
		return nil
	}
	ids, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	if err := vm.SetEvalTimeout(startTimeout); err != nil {
		return err
	}
	if err := l.await(vm, "globalThis.__tifa_dev.update("+strconv.Quote(string(ids))+")"); err != nil {
		return err
	}
	vm.freeFunctions()
	if err := vm.takeFunctions(); err != nil {
		return err
	}
	for _, check := range []string{takeReads, takeConsole} {
		if _, err := vm.Eval(check, beastjs.EvalGlobal); err != nil {
			return err
		}
	}
	return nil
}

// devEval is __tifa_eval(code, id, params): it compiles the code of the module id, as the module
// runner of Vite gives it, into an async function of params, which takes what the module imports
// and exports with. Its stack frames name id, and the source map of the module, which the dev server
// keeps (see sourceMap), is asked for by the devSources of the pool when it names a place in the
// sources. The function starts a line
// before the code, which the runner tells the dev server (startOffset in devrunner.js).
// A //# sourceURL of beastjs would let the runner's own evaluator do this.
func devEval(a beastjs.Args) (beastjs.Value, error) {
	link, ok := devLinks.Load(a.VM())
	if !ok {
		return beastjs.UndefinedValue, errors.New("__tifa_eval: not a dev VM")
	}
	code, ok1 := a.String(0)
	id, ok2 := a.String(1)
	params, ok3 := a.String(2)
	if !ok1 || !ok2 || !ok3 {
		return beastjs.UndefinedValue, errors.New("__tifa_eval: want the code, the module ID and the parameters")
	}
	l := link.(*devLink)
	var sourceMap func() string
	if rev, ok := l.maps[id]; ok {
		delete(l.maps, id)
		sourceMap = func() string { return l.server.sourceMap(id, rev) }
	}
	wrapped := "(async function (" + params + ") {\"use strict\";\n" + code + "\n})"
	name := strings.ReplaceAll(id, "\x00", "�")
	l.server.modules.set(name, wrapped, sourceMap)
	return a.VM().EvalFile(name, wrapped, beastjs.EvalGlobal)
}

// devSources names the places of the modules of the dev VMs in their sources: by the source map
// of each module, which devEval keeps by the name it compiled the module under. The sources are
// named relative to root, the root of the app.
type devSources struct {
	root    string
	mu      sync.Mutex
	modules map[string]*sources
}

// modulePlace matches a frame of a beastjs stack trace, "at name (module:line:column)", one a line:
// the place is all that is between the parentheses, so a module whose path has a space or a
// parenthesis is matched whole. placeParts splits a place into the module, its line and column.
var (
	modulePlace = regexp.MustCompile(`(?m)\((.+:\d+:\d+)\)\r?$`)
	placeParts  = regexp.MustCompile(`^(.+):(\d+):(\d+)$`)
)

// set keeps the code of a module and sourceMap, which gets its source map in base64 when a place of
// the module is first named, nil for a module without one.
func (d *devSources) set(name, code string, sourceMap func() string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.modules[name] = &sources{code: code, fetch: sourceMap}
}

// source returns the file, line and column, from 0, of a place modulePlace matched.
func (d *devSources) source(place string) (string, int, int, bool) {
	m := placeParts.FindStringSubmatch(place)
	if m == nil {
		return "", 0, 0, false
	}
	d.mu.Lock()
	s := d.modules[m[1]]
	d.mu.Unlock()
	if s == nil {
		return "", 0, 0, false
	}
	line, _ := strconv.Atoi(m[2])
	column, _ := strconv.Atoi(m[3])
	file, sourceLine, sourceColumn, ok := s.source(line, column)
	if !ok {
		return "", 0, 0, false
	}
	return d.relative(m[1], file), sourceLine, sourceColumn, true
}

// relative names file, a source of the module name, relative to the root of the app.
func (d *devSources) relative(name, file string) string {
	if !path.IsAbs(file) && !isWindowsAbs(file) {
		file = path.Join(path.Dir(name), file)
	}
	root := strings.TrimSuffix(strings.ReplaceAll(d.root, `\`, "/"), "/") + "/"
	return strings.TrimPrefix(file, root)
}

// isWindowsAbs reports whether file starts with a drive letter, as Vite writes a path on Windows.
func isWindowsAbs(file string) bool {
	return len(file) > 2 && file[1] == ':' && (file[2] == '/' || file[2] == '\\')
}

func (d *devSources) name(place string) string {
	if file, line, column, ok := d.source(place); ok {
		return fmt.Sprintf("%s:%d:%d", file, line+1, column+1)
	}
	return place
}

func (d *devSources) explain(err error, _ bool) error {
	_, _, text, ok := explainStack(err, d.rename)
	if !ok {
		return err
	}
	return &explainedError{err: err, text: text}
}

func (d *devSources) rename(stack string) string {
	var b strings.Builder
	last := 0
	for _, m := range modulePlace.FindAllStringSubmatchIndex(stack, -1) {
		b.WriteString(stack[last:m[2]])
		b.WriteString(d.name(stack[m[2]:m[3]]))
		last = m[3]
	}
	return b.String() + stack[last:]
}

func (d *devSources) first(frame string) (string, bool) {
	m := modulePlace.FindStringSubmatch(frame)
	if m == nil {
		return "", false
	}
	return d.name(m[1]), true
}

func (d *devSources) appPlace(stack string) (string, bool) {
	for _, m := range modulePlace.FindAllStringSubmatch(stack, maxFrames) {
		file, line, column, ok := d.source(m[1])
		if !ok || frameworkFile(file) {
			continue
		}
		return fmt.Sprintf("%s:%d:%d", file, line+1, column+1), true
	}
	return "", false
}
