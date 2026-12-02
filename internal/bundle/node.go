package bundle

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liustack/tifa/internal/foreign"
	"github.com/liustack/tifa/internal/realpath"
	"github.com/liustack/tifa/internal/toolenv"
	"github.com/liustack/tifa/js"
)

// Node runs the driver (js/vite/driver.mjs) on Node in an application root, where it loads the
// application's own Vite. The process starts with the first request and serves every later one,
// so Vite loads once. Requests run one at a time, and Close may run during one.
type Node struct {
	root    string
	output  io.Writer // gets what Node prints, Vite's warnings and errors among it
	mode    string    // NODE_ENV of the process: production, or development for tifa dev
	notices Notices   // gets what the driver reports between answers, nil drops it

	mu      sync.Mutex // held by a request
	answers *bufio.Scanner
	replies chan []byte // the answers after the first one, closed when the driver exits
	readErr error       // why reading stopped, set before replies closes
	next    int
	err     error // why the process is gone, nil while it runs or before it starts

	process sync.Mutex // guards the fields below, which start sets and Close reads
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	pipe    *channel      // the answers of the driver
	exited  chan struct{} // closed once the process has exited, waitErr then tells how
	waitErr error
	closing bool // Close was called: no request starts the process again

	closeOnce sync.Once
	closeErr  error
}

// closeTimeout is how long the driver may take to close once its stdin ends, when tifa closes it
// or dies. It waits for the request it runs and its output, and after this time stops and exits,
// so a build that never ends does not keep it, and Vite's dev server, alive. Close kills a driver
// that is still there a second later.
var closeTimeout = 5 * time.Second

var (
	errClosed      = errors.New("the Vite driver is closed")                     // of a request after Close
	errInterrupted = errors.New("the Vite driver was closed before it answered") // of a request Close interrupts
)

// NewNode prepares a driver for the application at root. Nothing runs until the first request.
// output receives what Node and Vite print. Its builds are production builds, whatever NODE_ENV
// tifa runs with.
func NewNode(root string, output io.Writer) *Node {
	return &Node{root: root, output: output, mode: "production"}
}

// answer is one line the driver writes: the id of the request, an error, and the result fields.
type answer struct {
	ID    int    `json:"id"`
	Error string `json:"error"`
}

// DriverDirPrefix starts the name of the folder under .tifa that holds the driver file of one
// process. The process that made it removes it, and codegen.Write leaves it alone: tifa check
// starts its driver before it takes the lock, while tifa dev may write .tifa.
const DriverDirPrefix = "driver-"

// driverCommand returns the command that runs the driver on the Node at node, and the function
// that removes the file it runs. The driver is a file, not an argument of node -e: it is 40 KB,
// and one argument may be at most 32,767 characters on Windows and 128 KiB on Linux. The file
// lies in .tifa/ of the root, so that the driver finds the application's Vite from where it is,
// as it does when it runs in the root. Its stdin stays free for the requests. Node has read the
// file once the driver has answered, so remove runs then.
func (n *Node) driverCommand(node string) (*exec.Cmd, func(), error) {
	tifa := filepath.Join(n.root, ".tifa")
	if err := os.MkdirAll(tifa, 0o755); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp(tifa, DriverDirPrefix)
	if err != nil {
		return nil, nil, err
	}
	remove := func() { os.RemoveAll(dir) }
	// Node runs in the root, so a root relative to the working directory must not reach it as is.
	script, err := filepath.Abs(filepath.Join(dir, "driver.mjs"))
	if err != nil {
		remove()
		return nil, nil, err
	}
	if err := os.WriteFile(script, []byte(js.ViteDriver), 0o644); err != nil {
		remove()
		return nil, nil, err
	}
	return exec.Command(node, script, strconv.FormatInt(closeTimeout.Milliseconds(), 10)), remove, nil
}

// start runs the driver and reads its first answer, which tells whether Vite loaded.
func (n *Node) start() error {
	node, err := exec.LookPath("node")
	if err != nil {
		return errors.New("tifa bundles the front end with Vite, which runs on Node, and node is not on PATH")
	}
	dir, err := realpath.Resolve(n.root)
	if err != nil {
		return err
	}
	ch, err := newChannel()
	if err != nil {
		return err
	}
	cmd, remove, err := n.driverCommand(node)
	if err != nil {
		ch.Close()
		return err
	}
	defer remove()
	// Vite takes its root from the working directory and Rolldown names modules by their real paths,
	// so the directory is the real one: on Windows a root with a short name such as RUNNER~1 would
	// make the keys of Vite's manifest relative paths that start with ../.
	cmd.Dir = dir
	// Vite and @vitejs/plugin-react pick the React build and the JSX transform by NODE_ENV, so
	// tifa sets it rather than take it from the shell.
	cmd.Env = nodeEnv(os.Environ(), n.mode)
	cmd.Env = append(cmd.Env, ch.env()...)
	cmd.Stdout, cmd.Stderr = n.output, n.output
	// A process Node starts may keep stdout and stderr open after Node exits.
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		ch.Close()
		return err
	}
	n.process.Lock()
	if n.closing {
		n.process.Unlock()
		ch.Close()
		return errClosed
	}
	err = cmd.Start()
	if err != nil {
		n.process.Unlock()
		ch.Close()
		return fmt.Errorf("starting node: %w", err)
	}
	exited := make(chan struct{})
	n.cmd, n.stdin, n.pipe, n.exited = cmd, stdin, ch, exited
	ch.exited = exited
	n.process.Unlock()
	go func() {
		err := cmd.Wait()
		n.process.Lock()
		n.waitErr = err
		n.process.Unlock()
		close(exited)
	}()
	n.answers = bufio.NewScanner(ch)
	n.answers.Buffer(nil, 64<<20)
	var first answer
	if err := n.read(&first); err != nil {
		return err
	}
	if first.Error != "" {
		return errors.New(first.Error)
	}
	n.replies = make(chan []byte, 1) // one request at a time, so at most one answer waits
	go n.readAnswers()
	return nil
}

// Notices gets what the driver of tifa dev reports between answers, from the goroutine that
// reads them, so its methods must not block.
type Notices interface {
	// Changed gets the absolute path of a file outside the root that Vite's dev server saw change.
	Changed(file string)
	// Restarted says that Vite's dev server restarted, or tried to, and no other restart runs. A
	// file outside the root may have changed meanwhile without Changed hearing of it.
	Restarted()
}

// notice is a line the driver writes without a request, see Notices.
// fromNode reads the JSON lines of the driver. A JavaScript string may hold a lone surrogate,
// which JSON.stringify writes as an escape such as \ud800: it becomes U+FFFD instead of failing.
var fromNode = jsontext.AllowInvalidUTF8(true)

// packageJSON reads a package.json of node_modules the way Node does, which takes the last of
// two members with the same name.
var packageJSON = jsontext.AllowDuplicateNames(true)

type notice struct {
	Notice string `json:"notice"`
	File   string `json:"file"`
}

// readAnswers reads the driver's lines after the first answer. It hands notices to n.notices and
// answers to n.replies.
func (n *Node) readAnswers() {
	defer close(n.replies)
	for n.answers.Scan() {
		line := slices.Clone(n.answers.Bytes())
		var nt notice
		if json.Unmarshal(line, &nt, fromNode) == nil && (nt.Notice == "changed" || nt.Notice == "restarted") {
			switch {
			case n.notices == nil:
			case nt.Notice == "changed":
				n.notices.Changed(nt.File)
			default:
				n.notices.Restarted()
			}
			continue
		}
		n.replies <- line
	}
	n.readErr = n.answers.Err()
}

// read decodes the next answer into v.
func (n *Node) read(v any) error {
	if !n.answers.Scan() {
		return n.lost(n.answers.Err())
	}
	return json.Unmarshal(n.answers.Bytes(), v, fromNode)
}

// lost returns why the driver's answers stopped: err, the error of reading them, or else how the
// driver exited.
func (n *Node) lost(err error) error {
	if err != nil {
		return err
	}
	<-n.exited
	if waitErr := n.exitErr(); waitErr != nil {
		return fmt.Errorf("the Vite driver exited: %w", waitErr)
	}
	return errors.New("the Vite driver exited")
}

// call sends the request op with the fields of req and decodes the answer into result, which may
// be nil. A failure of Vite, such as a build error, comes back as the error.
func (n *Node) call(op string, req map[string]any, result any) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.process.Lock()
	closing := n.closing
	n.process.Unlock()
	if closing {
		n.err = errClosed
		return n.err
	}
	if n.cmd == nil {
		if err := n.start(); err != nil {
			return n.fail(err)
		}
	}
	n.next++
	msg := map[string]any{"id": n.next, "op": op}
	for k, v := range req {
		msg[k] = v
	}
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if _, err := n.stdin.Write(append(line, '\n')); err != nil {
		return n.fail(fmt.Errorf("the Vite driver stopped: %w", err))
	}
	raw, ok := <-n.replies
	if !ok {
		return n.fail(n.lost(n.readErr))
	}
	var a answer
	if err := json.Unmarshal(raw, &a, fromNode); err != nil {
		return err
	}
	if a.ID != n.next {
		return fmt.Errorf("the Vite driver answered request %d, want %d", a.ID, n.next)
	}
	if a.Error != "" {
		return errors.New(a.Error)
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(raw, result, fromNode)
}

// fail ends the process after err, and returns the error of every later request. When Close
// caused err, the process is left to Close, which lets it end on its own first. Call it with n.mu
// held.
func (n *Node) fail(err error) error {
	n.process.Lock()
	closing := n.closing
	n.process.Unlock()
	if closing {
		n.err = errInterrupted
		return n.err
	}
	n.err = err
	n.stop()
	return err
}

// exitErr is how the process exited, once it has.
func (n *Node) exitErr() error {
	n.process.Lock()
	defer n.process.Unlock()
	return n.waitErr
}

// stop ends a process that failed, and leaves nothing for Close to do. Call it with n.mu held.
func (n *Node) stop() {
	n.process.Lock()
	n.closing = true
	n.process.Unlock()
	if n.cmd == nil {
		return
	}
	n.stdin.Close()
	_ = n.cmd.Process.Kill()
	<-n.exited
	n.pipe.Close()
}

// Close ends the driver: it closes stdin, which stops Vite's dev server, and waits for Node to
// exit, closeTimeout and a second at most, then kills it. A request it interrupts returns
// errInterrupted. Close may run during a request, and later calls return what the first returned.
func (n *Node) Close() error {
	n.closeOnce.Do(func() { n.closeErr = n.close() })
	return n.closeErr
}

func (n *Node) close() error {
	n.process.Lock()
	stopped := n.closing
	n.closing = true
	cmd, stdin, pipe, exited := n.cmd, n.stdin, n.pipe, n.exited
	n.process.Unlock()
	if cmd == nil || stopped {
		return nil
	}
	// Closing the channel ends a request that still reads it, should the driver hang.
	defer pipe.Close()
	stdin.Close()
	wait := closeTimeout + time.Second
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
		_ = cmd.Process.Kill()
		<-exited
		return fmt.Errorf("the Vite driver did not exit %s after its stdin closed and was killed", wait)
	}
	return n.exitErr()
}

// LangKey is where a file writes a lang key in an htmlAttributes object.
type LangKey struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// LangKeys returns, by file, where each sets lang in an htmlAttributes object it writes out: the
// exported htmlAttributes, or the htmlAttributes a head returns. The files are read like those of
// Exports. An object that is not written out in the file, such as a name, is not seen.
func (n *Node) LangKeys(files []string) (map[string][]LangKey, error) {
	abs := make([]string, len(files))
	for i, f := range files {
		var err error
		if abs[i], err = filepath.Abs(f); err != nil {
			return nil, err
		}
	}
	var result struct {
		Found map[string][]LangKey `json:"found"`
	}
	if err := n.call("htmlLang", map[string]any{"files": abs}, &result); err != nil {
		return nil, err
	}
	out := make(map[string][]LangKey, len(files))
	for i, f := range files {
		out[f] = result.Found[abs[i]]
	}
	return out, nil
}

// Exports returns the names each file exports, sorted, by file. The files are TypeScript or
// JavaScript, with or without JSX, and are parsed alone: nothing runs and imports stay unresolved.
// Types are left out, and so are the names re-exported with export * from another module.
func (n *Node) Exports(files []string) (map[string][]string, error) {
	abs := make([]string, len(files))
	for i, f := range files {
		var err error
		if abs[i], err = filepath.Abs(f); err != nil {
			return nil, err
		}
	}
	var result struct {
		Exports map[string][]string `json:"exports"`
	}
	if err := n.call("exports", map[string]any{"files": abs}, &result); err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(files))
	for i, f := range files {
		out[f] = result.Exports[abs[i]]
	}
	return out, nil
}

// Foreign reads the files like Exports and returns, by file, what the check for code of other
// frameworks needs. Files that do not parse are left out.
func (n *Node) Foreign(files []string) (map[string]*foreign.Facts, error) {
	abs := make([]string, len(files))
	for i, f := range files {
		var err error
		if abs[i], err = filepath.Abs(f); err != nil {
			return nil, err
		}
	}
	var result struct {
		Found map[string]*foreign.Facts `json:"found"`
	}
	if err := n.call("foreign", map[string]any{"files": abs}, &result); err != nil {
		return nil, err
	}
	out := make(map[string]*foreign.Facts, len(files))
	for i, f := range files {
		if facts := result.Found[abs[i]]; facts != nil {
			out[f] = facts
		}
	}
	return out, nil
}

// nodeEnv returns environ for the Node process, with NODE_ENV set to mode and the memory of
// Rolldown given back at once.
//
// MIMALLOC_PURGE_DELAY is the setting of mimalloc, the allocator of Rolldown (the bundler of Vite
// 8). By default mimalloc returns freed memory to the system 4 seconds late and only when the
// program allocates again, so after an SSR build Node holds about 1 GB for nothing. If Rolldown
// changes its allocator this setting silently does nothing. A value the user set stays.
func nodeEnv(environ []string, mode string) []string {
	env := slices.DeleteFunc(toolenv.Tool(environ), func(kv string) bool {
		return strings.HasPrefix(kv, "NODE_ENV=")
	})
	env = append(env, "NODE_ENV="+mode)
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "MIMALLOC_PURGE_DELAY=") }) {
		env = append(env, "MIMALLOC_PURGE_DELAY=0")
	}
	return env
}
