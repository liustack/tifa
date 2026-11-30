package ssr

import (
	"context"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/liustack/beastjs"
	"github.com/liustack/beastjs/intl"
	"github.com/liustack/beastjs/temporal"
	beastjsurl "github.com/liustack/beastjs/url"
)

// fromVM reads JSON the VM wrote with JSON.stringify. A JavaScript string may hold a lone
// surrogate, which JSON.stringify writes as an escape such as \ud800: it becomes U+FFFD, as it
// does when a string crosses from the VM to Go, instead of failing.
var fromVM = jsontext.AllowInvalidUTF8(true)

// Compile, Load and RenderVM are the steps a Pool takes, exported so that measurements outside
// the package can time and inspect each one. Code that serves pages uses a Pool.

// Compile turns the bundle, an ES module, into bytecode once, in a throwaway VM.
// Every VM of the pool, including replacements, loads this bytecode. The VMs share the source text
// of its functions, which their toString returns, and the tables error stacks read their lines
// from: these stay in the one copy of the bytecode, outside the memory of every VM and of
// ssr.vm_memory. The caller closes the bytecode, and its memory goes once the last VM that loaded
// it is closed too.
func Compile(source string, memory uintptr, timeout time.Duration) (bytecode *beastjs.SharedBytecode, err error) {
	vm, err := beastjs.NewVM()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, vm.Close()) }()
	vm.SetMemoryLimit(memory)
	if err := vm.SetEvalTimeout(timeout); err != nil {
		return nil, err
	}
	code, err := vm.Compile(source, beastjs.EvalModule)
	if err != nil {
		return nil, err
	}
	return beastjs.NewSharedBytecode(code)
}

// Check compiles the bundle as NewPool does, without running it, so that tifa build finds code
// the server could not compile, such as code only sloppy mode allows in a CommonJS file. The
// error gives the place in the sources by sourceMap, the source map of the bundle (nil without
// one). The memory limit and timeout are those of the build, not of a VM of the server: they
// only keep a broken compile from running away.
func Check(source string, sourceMap []byte) error {
	bytecode, err := Compile(source, checkMemory, checkTimeout)
	if err != nil {
		return fmt.Errorf("ssr: compile bundle: %w", (&sources{code: source, raw: sourceMap}).explain(err, true))
	}
	return bytecode.Close()
}

const (
	checkMemory  = 1 << 30
	checkTimeout = time.Minute
)

// startTimeout is how long compiling the bundle and loading the first VMs (the bundle's top level
// code) may take. ssr.timeout is the budget of a render, and a slow or busy machine can take longer
// than a short one to start, so it does not limit this. The limit only stops code that never ends.
// A VM that replaces another has no limit: the bundle has loaded already (see Pool.refill).
var startTimeout = time.Minute

// Load creates a VM, gives it Intl and Temporal and runs the bundle's top level code, which
// defines startRender. A top-level await of the bundle finishes here: Load runs the jobs it
// waits for, and fails when it still waits once none is left, since a VM has no timers and does
// no I/O that could settle it. Go callbacks provide formatting, dates and secure random bytes.
// Intl and Temporal use embedded zone data, and crypto reads the OS entropy source on demand.
// There is no module loader or application network or file I/O.
//
// Intl formats in en-US and UTC when a page passes no locale or timeZone, never in the host's
// language or zone. The local time of Date (getHours, toString, new Date(2026, 0, 1)) is UTC
// too: the engine's offset from UTC is always 0, and the zone of the process, which the app's
// Go code uses, is left alone. intl.Register only puts stand-ins on the VM: the first use of Intl or a
// toLocale* method installs the rest, so a VM whose pages never format costs a few KB more.
// dev runs intlcheck.js too, which installs Intl at once to watch it, and readcheck.js.
// Temporal is lazy too. Date, Temporal and Intl share the VM clock, live during
// prewarming. Pool.Render may set a request clock after loading. Values already
// captured by module initialization stay unchanged. The default zone follows Intl.
// URL and URLSearchParams are the engine's (package url), parsed in Go, registered before the
// bundle runs: the core-js in the host script finds them good and installs nothing of its own.
//
// stack is how deep calls may nest, in the engine's stack slots (ssr.vm_stack_depth). Deeper
// calls throw RangeError: Maximum call stack size exceeded. The slots live on the goroutine
// stack of the render, not in the memory the limit counts: a slot takes about 1 KB.
//
// The bundle's top level code runs under startTimeout, not under timeout, the budget of a render,
// which only limits the finalizer callbacks that run once loading ends.
//
// Load takes the functions RenderVM calls from the global object once, so that a render parses no
// code of its own: globalThis.startRender as the bundle left it, which a render calls even when
// the bundle replaces it later.
func Load(bytecode *beastjs.SharedBytecode, memory, stack uintptr, timeout time.Duration, dev bool) (*VM, error) {
	return load(bytecode, memory, stack, timeout, vmChecks{dev: dev, reads: dev}, startTimeout, nil)
}

// vmChecks are the checks of the app's code a VM runs: dev for those of tifa dev (Intl, console and
// the reads of the time), reads for the reads of the time alone, which tifatest.StartPages runs.
type vmChecks struct{ dev, reads bool }

// load is Load with limit, how long the bundle's top level code may run, 0 for no limit, which the
// finalizer callbacks after it get too, and stop, which ends the load with an interrupt once it is
// closed. A nil stop never does.
func load(bytecode *beastjs.SharedBytecode, memory, stack uintptr, timeout time.Duration, checks vmChecks, limit time.Duration, stop <-chan struct{}) (*VM, error) {
	return loadWith(func(vm *VM) error {
		_, err := vm.EvalSharedBytecode(bytecode)
		return err
	}, memory, stack, timeout, checks, limit, stop)
}

// loadWith is load with run in place of running the bundle: what defines startRender, after the
// globals every VM has. The dev VMs of tifa dev import the server modules there, see devServer.
func loadWith(run func(*VM) error, memory, stack uintptr, timeout time.Duration, checks vmChecks, limit time.Duration, stop <-chan struct{}) (*VM, error) {
	js, err := beastjs.NewVM()
	if err != nil {
		return nil, err
	}
	if stop != nil {
		loaded := make(chan struct{})
		var watch sync.WaitGroup
		watch.Go(func() {
			select {
			case <-loaded:
				return
			case <-stop:
			}
			// The next call into javascript drops an Interrupt asked between two calls, so it is
			// asked again until the load ends.
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for {
				js.Interrupt()
				select {
				case <-loaded:
					return
				case <-tick.C:
				}
			}
		})
		// No Interrupt reaches the VM once load has returned it.
		defer func() { close(loaded); watch.Wait() }()
	}
	if limit == 0 {
		timeout = 0
	}
	vm := &VM{VM: js}
	vm.SetMemoryLimit(memory)
	vm.SetMaxStackSize(stack)
	if err = vm.SetEvalTimeout(limit); err == nil {
		// The engine asks for url.Register after the eval timeout and before intl.Register.
		err = registerURL(vm.VM)
	}
	if err == nil {
		err = intl.Register(vm.VM)
	}
	if err == nil {
		err = temporal.Register(vm.VM)
	}
	if err == nil {
		err = registerRandom(vm.VM)
	}
	if err == nil {
		err = registerHash(vm.VM)
	}
	if err == nil {
		err = registerEscape(vm.VM)
	}
	if err == nil {
		err = registerCopyProps(vm.VM)
	}
	if err == nil {
		err = registerTags(vm.VM)
	}
	if err == nil && emitCheck != nil {
		err = emitCheck(vm.VM)
	}
	if err == nil {
		err = registerAsyncContext(vm.VM)
	}
	if err == nil && checks.dev {
		_, err = vm.Eval(intlCheck, beastjs.EvalGlobal)
	}
	if err == nil && (checks.dev || checks.reads) {
		_, err = vm.Eval(readCheck, beastjs.EvalGlobal)
	}
	if err == nil && checks.dev {
		_, err = vm.Eval(consoleCheck, beastjs.EvalGlobal)
	}
	if err == nil {
		err = run(vm)
	}
	if err == nil {
		err = vm.takeFunctions()
	}
	// What the bundle read as it loaded is the same for every render, and what it printed is not
	// printed again by each VM of the pool.
	if err == nil && (checks.dev || checks.reads) {
		_, err = vm.Eval(takeReads, beastjs.EvalGlobal)
	}
	if err == nil && checks.dev {
		_, err = vm.Eval(takeConsole, beastjs.EvalGlobal)
	}
	if err != nil {
		return nil, errors.Join(err, vm.Close())
	}
	// What loading left as garbage goes now, so that the live size of the VM is what the bundle
	// keeps, and the first render gets the threshold of the next ones. The memory it took goes
	// back to the system: a VM of the pool may wait long for its first render, which takes it
	// again.
	vm.RunGC()
	if err := runFinalizers(vm, timeout); err != nil {
		return nil, errors.Join(err, vm.Close())
	}
	vm.SetGCThreshold(gcThreshold(vm.MemorySize(), 0, memory))
	if _, err := vm.ReleaseMemory(0); err != nil {
		return nil, errors.Join(err, vm.Close())
	}
	return vm, nil
}

// runFinalizers runs the jobs a GC outside a render queued: the callbacks of a FinalizationRegistry
// whose targets it freed. The GC runs no JavaScript, and they would otherwise run in the next
// render. They are app code, so they run under a time budget of their own, timeout, and the
// memory limit of the VM, and until no job is left, the jobs they queue included. A callback that
// throws, or runs out of time or memory, is an error.
func runFinalizers(vm *VM, timeout time.Duration) error {
	if err := vm.SetEvalTimeout(timeout); err != nil {
		return err
	}
	if _, err := vm.ExecutePendingJobs(); err != nil {
		return fmt.Errorf("ssr: FinalizationRegistry callback: %w", err)
	}
	return nil
}

// intlCheck is what tifa dev runs on each VM to find the Intl calls that use the defaults.
//
//go:embed intlcheck.js
var intlCheck string

// readCheck is what tifa dev runs on each VM to find where a render reads the time or a random
// number, see Reads.
//
//go:embed readcheck.js
var readCheck string

// consoleCheck is what tifa dev runs on each VM to collect what the page prints with console.log
// and the like, see logConsole.
//
//go:embed consolecheck.js
var consoleCheck string

// VM is a VM of the bundle, made by Load, with the functions RenderVM calls.
type VM struct {
	*beastjs.VM
	// link is how a dev VM of tifa dev reaches Vite's dev server, nil for every other VM.
	link *devLink
	// global is the global object, which startRender gets as this, as a call by its name would
	// give it. reset clears globalThis.renderResult, and readResult is the function of
	// readResult.
	global, reset, startRender, readResult beastjs.Value
}

// takeFunctions takes the functions RenderVM calls from the global object.
func (vm *VM) takeFunctions() error {
	values := [...]*beastjs.Value{&vm.global, &vm.reset, &vm.startRender, &vm.readResult}
	for i, source := range [...]string{"globalThis", resetResult, "globalThis.startRender", readResult} {
		v, err := vm.EvalValue(source, beastjs.EvalGlobal)
		if err != nil {
			for _, taken := range values[:i] {
				taken.Free()
			}
			return err
		}
		*values[i] = v
	}
	return nil
}

// Close frees the functions RenderVM calls and closes the VM.
func (vm *VM) Close() error {
	vm.freeFunctions()
	if vm.link != nil {
		vm.link.close()
	}
	return vm.VM.Close()
}

// freeFunctions frees the functions RenderVM calls.
func (vm *VM) freeFunctions() {
	for _, v := range [...]*beastjs.Value{&vm.global, &vm.reset, &vm.startRender, &vm.readResult} {
		v.Free()
	}
}

// runJobs runs the jobs queued in vm, as ExecutePendingJobs does. A dev VM of tifa dev also waits
// for the answers of Vite's dev server the jobs ask for, and runs the jobs they queue, until none
// is pending (see devLink.settle). The time it waits moves *deadline later: the render does not pay
// for the work of the dev server.
func (vm *VM) runJobs(deadline *time.Time) error {
	if vm.link == nil {
		_, err := vm.ExecutePendingJobs()
		return err
	}
	waited, err := vm.link.settle(vm)
	*deadline = deadline.Add(waited)
	return err
}

// RenderVM runs one request in vm: startRender(input, ...texts), then the microtasks it queued,
// then reads globalThis.renderResult. Each of texts is an argument of startRender of its own.
// When input holds a nonce, the page has a slot where the text of a Load's data goes, and the
// caller fills the slots with FillSlots, as Pool.Render does.
//
// A render that left no result once no job is left waits for work nothing can settle, since a VM
// has no timers and does no I/O: when the bundle set globalThis.stopRender for it, RenderVM calls
// it, runs the jobs that queued and reads the result again. Any error leaves vm in an unknown
// state.
func RenderVM(vm *VM, input []byte, texts []string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	// Each phase gets only what is left of the request's budget.
	budget := func() error {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return timedOut(timeout, nil)
		}
		return vm.SetEvalTimeout(remaining)
	}
	phase := func(name string, err error) error {
		if err == nil {
			return nil
		}
		if interrupted(err) || !time.Now().Before(deadline) {
			return timedOut(timeout, err)
		}
		if outOfMemory(err) {
			return fmt.Errorf("%w in %s (%w)", ErrOutOfMemory, name, err)
		}
		return fmt.Errorf("ssr: %s: %w", name, err)
	}
	if err := budget(); err != nil {
		return "", err
	}
	if _, err := vm.reset.Call(beastjs.UndefinedValue); err != nil {
		return "", phase("reset result", err)
	}
	if err := budget(); err != nil {
		return "", err
	}
	args := make([]any, 1+len(texts))
	args[0] = string(input)
	for i, text := range texts {
		args[1+i] = text
	}
	if _, err := vm.startRender.Call(vm.global, args...); err != nil {
		return "", phase("startRender", err)
	}
	if err := budget(); err != nil {
		return "", err
	}
	if err := vm.runJobs(&deadline); err != nil {
		return "", phase("microtasks", err)
	}
	if err := budget(); err != nil {
		return "", err
	}
	value, err := vm.readResult.Call(beastjs.UndefinedValue)
	if err != nil {
		return "", phase("read result", err)
	}
	if stopped, ok := value.(bool); ok && !stopped {
		if err := budget(); err != nil {
			return "", err
		}
		if err := vm.runJobs(&deadline); err != nil {
			return "", phase("microtasks", err)
		}
		if err := budget(); err != nil {
			return "", err
		}
		if value, err = vm.readResult.Call(beastjs.UndefinedValue); err != nil {
			return "", phase("read result", err)
		}
	}
	text, ok := value.(string)
	if !ok {
		return "", errors.New("ssr: render left unresolved work after draining microtasks")
	}
	// A page is the HTML itself, so it crosses the boundary without a JSON round trip. Anything
	// else is JSON, which starts with {.
	if strings.HasPrefix(text, "<") {
		return text, nil
	}
	var result struct {
		Redirect *RedirectError `json:"redirect"`
		Error    string         `json:"error"`
		Levels   int            `json:"levels"`
	}
	if err := json.Unmarshal([]byte(text), &result, fromVM); err != nil {
		return "", fmt.Errorf("ssr: decode result: %w", err)
	}
	if result.Error != "" {
		return "", &scriptError{text: result.Error, levels: result.Levels}
	}
	if result.Redirect != nil {
		return "", result.Redirect
	}
	return "", errors.New("ssr: render returned neither HTML nor a redirect or an error")
}

// resetResult clears globalThis.renderResult before a render.
const resetResult = `() => { globalThis.renderResult = undefined }`

// readResult takes globalThis.renderResult. Without one it calls globalThis.stopRender, when the
// bundle set it, and returns false.
const readResult = `() => {
  const result = globalThis.renderResult
  globalThis.renderResult = undefined
  if (result !== undefined || typeof globalThis.stopRender !== 'function') return result
  globalThis.stopRender()
  return false
}`

// RedirectError is what Render returns when the router answers the URL with a redirect, as
// TanStack Router does for a URL it spells differently (/%61 for /a). The VM is fine.
type RedirectError struct {
	Location string `json:"location"`
	Status   int    `json:"status"`
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("ssr: the router redirects to %s (%d)", e.Location, e.Status)
}

// ErrOutOfMemory matches a render that hit the VM's memory limit (ssr.vm_memory).
var ErrOutOfMemory = errors.New("ssr: VM out of memory")

// outOfMemory reports that the call ended because an allocation exceeded the VM's limit, also
// when the limit left no room for the error object. Page code cannot catch it: no catch, finally
// or promise handler runs, so the bundle never reports it as an error of its own. What page code
// throws never counts, whatever its name and message.
func outOfMemory(err error) bool {
	var e *beastjs.Error
	return errors.As(err, &e) && e.OutOfMemory
}

// interrupted reports that the eval timeout stopped the call. Nothing else interrupts a VM of the
// pool, so it is the time budget. What page code throws never counts, whatever its name and
// message.
func interrupted(err error) bool {
	var e *beastjs.Error
	return errors.As(err, &e) && e.Interrupted
}

func timedOut(timeout time.Duration, cause error) error {
	if cause == nil {
		return fmt.Errorf("ssr: render timed out after %s: %w", timeout, context.DeadlineExceeded)
	}
	return fmt.Errorf("ssr: render timed out after %s: %w (%w)", timeout, context.DeadlineExceeded, cause)
}

// registerURL is url.Register of the engine, a variable so that a test can make it fail.
var registerURL = beastjsurl.Register

type urlOption = beastjsurl.Option
