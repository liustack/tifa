package devserver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
)

// Windows reports the changes of a whole directory tree through one handle on its top directory:
// ReadDirectoryChangesW with bWatchSubtree. A handle on a directory keeps a delete of it pending
// until the handle closes: the directory stays, can be neither listed nor replaced, and its parent
// cannot be removed. Watching each directory with a handle of its own, as fsnotify does, made an
// rm -rf of a watched folder fail with "The directory is not empty", and writing a file in the
// place of a folder just removed fail with "Access is denied". So tifa holds one handle per tree:
// on the top directory of each one that is added, and none on the directories inside it. Each
// directory added inside a tree is only noted, and the events of the tree are passed on for the
// directories added and their entries, as a watch of each directory would report them. The events
// of the rest, such as node_modules during an install, are dropped by the reader.

// watchesFiles reports that a directory watch reports the edits of its files too: files take no
// watch of their own.
const watchesFiles = false

// notifyBufSize is the buffer of each read: 64 KiB, the most a read of a directory on a network
// share takes. Tests shorten it.
var notifyBufSize = 64 << 10

// notifyFilter is what a read reports: names made, removed and renamed, and writes. These are the
// changes fsnotify asked for.
const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME | windows.FILE_NOTIFY_CHANGE_LAST_WRITE

// lostKey is the key of what add posts to the port when the changes of a tree it closed are lost.
// The key of a tree is never it: they count up from 1.
const lostKey = ^uintptr(0)

// beforeWait, when set, runs before the reader waits for the next completed read. Tests hold the
// reader with it.
var beforeWait func()

// stopWait is how long close waits for the reads it cancelled to end. A read keeps its buffer
// until then, so past stopWait the buffers are kept for good, see stuck.
const stopWait = 10 * time.Second

// stuck keeps the trees whose read did not end within stopWait after close, as Windows may still
// write to their buffers.
var (
	stuckMu sync.Mutex
	stuck   []*tree
)

// treeWatcher is the system watcher on Windows. One goroutine reads the completed reads of every
// tree from an I/O completion port. add and remove never wait for it. It sends the events and
// errors in the order they happened, and pump keeps that order and keeps the reader from waiting
// for the watcher: while it waits, the changes of a tree pile up in a buffer of the system that
// holds a few hundred, and the ones past it are lost.
type treeWatcher struct {
	port   windows.Handle
	events chan fsnotify.Event
	errs   chan error
	done   chan struct{} // closed by close: the reader sends nothing more
	read   chan struct{} // closed when the reader returned
	once   sync.Once

	mu     sync.Mutex
	closed bool
	dirs   map[string]*watchedDir // the directories added, by their folded path
	trees  map[uintptr]*tree      // the open trees, and closed ones whose read has not ended, by key
	next   uintptr                // the key of the last tree opened, 0 is that of close's wake up
}

// watchedDir is a directory added, and the tree that reports its changes.
type watchedDir struct {
	path string // as added
	tree *tree
}

// tree is a handle that reports the changes under the directory at path.
type tree struct {
	path    string // as added
	folded  string // path folded, see fold
	key     uintptr
	h       windows.Handle // windows.InvalidHandle once closed
	ov      windows.Overlapped
	buf     []byte
	dirs    int  // the directories added that it covers, its own included
	reading bool // a read is under way: it owns ov and buf
}

func (t *tree) open() bool { return t.h != windows.InvalidHandle }

// fold returns a path in the form two names of the same file have on a volume that ignores case.
// Windows' own rules for case come close to Unicode's simple lower case.
func fold(name string) string { return strings.ToLower(name) }

// covers reports whether the folded path name is dir or lies under it, both folded.
func covers(dir, name string) bool {
	return name == dir || strings.HasPrefix(name, strings.TrimSuffix(dir, `\`)+`\`)
}

func newSystemWatcher() (*systemWatcher, error) {
	port, err := windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 0)
	if err != nil {
		return nil, os.NewSyscallError("CreateIoCompletionPort", err)
	}
	w := &treeWatcher{
		port: port, events: make(chan fsnotify.Event), errs: make(chan error), done: make(chan struct{}), read: make(chan struct{}),
		dirs: map[string]*watchedDir{}, trees: map[uintptr]*tree{},
	}
	go w.readEvents()
	events, errs := pump(w.events, w.errs)
	return &systemWatcher{add: w.add, remove: w.remove, close: w.close, events: events, errors: errs}, nil
}

// add watches the directory name: through the tree that covers it, or a tree of its own.
func (w *treeWatcher) add(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("the file watcher is closed")
	}
	key := fold(name)
	if d := w.dirs[key]; d != nil {
		if d.tree.open() {
			return nil
		}
		delete(w.dirs, key) // its tree was deleted, see readEvents
	}
	for _, t := range w.trees {
		if t.open() && covers(t.folded, key) {
			w.dirs[key] = &watchedDir{path: name, tree: t}
			t.dirs++
			return nil
		}
	}
	t, err := w.openTree(name)
	if err != nil {
		return &os.PathError{Op: "watch", Path: name, Err: err}
	}
	// It may cover trees added before, such as the target of a link and then its parent. The
	// changes such a tree had not passed on yet go with its handle, so they are reported lost.
	tookIn := false
	for _, o := range w.trees {
		if o != t && o.open() && covers(t.folded, o.folded) {
			w.closeTree(o)
			tookIn = true
		}
	}
	if tookIn {
		_ = windows.PostQueuedCompletionStatus(w.port, 0, lostKey, nil)
	}
	for k, d := range w.dirs {
		if !d.tree.open() && covers(t.folded, k) {
			d.tree = t
			t.dirs++
		}
	}
	w.dirs[key] = &watchedDir{path: name, tree: t}
	t.dirs++
	return nil
}

// remove stops watching the directory name. A tree closes with the last directory it covers.
func (w *treeWatcher) remove(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := fold(name)
	d := w.dirs[key]
	if d == nil {
		return nil
	}
	delete(w.dirs, key)
	if d.tree.dirs--; d.tree.dirs == 0 {
		w.closeTree(d.tree)
	}
	return nil
}

// close closes every tree, and waits for their reads to end.
func (w *treeWatcher) close() error {
	w.once.Do(func() {
		w.mu.Lock()
		w.closed = true
		for _, t := range w.trees {
			w.closeTree(t)
		}
		w.mu.Unlock()
		close(w.done)
		// Wakes the reader, with no tree, should no read be under way.
		_ = windows.PostQueuedCompletionStatus(w.port, 0, 0, nil)
		<-w.read
		windows.CloseHandle(w.port)
	})
	return nil
}

// openTree opens a handle on the directory name and starts its first read. Called with mu held.
func (w *treeWatcher) openTree(name string) (*tree, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, err
	}
	w.next++
	t := &tree{path: name, folded: fold(name), key: w.next, h: h, buf: make([]byte, notifyBufSize)}
	if _, err := windows.CreateIoCompletionPort(h, w.port, t.key, 0); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if err := w.startRead(t); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	w.trees[t.key] = t
	return t, nil
}

// startRead starts the next read of the open tree t. It ends when there is a change to report,
// and Windows keeps the changes made until then. Called with mu held.
func (w *treeWatcher) startRead(t *tree) error {
	t.ov = windows.Overlapped{}
	err := windows.ReadDirectoryChanges(t.h, &t.buf[0], uint32(len(t.buf)), true, notifyFilter, nil, &t.ov, 0)
	if err != nil {
		return err
	}
	t.reading = true
	return nil
}

// closeTree closes the handle of t. A read under way ends with an error, and the tree stays in
// trees until the reader saw it end. Called with mu held.
func (w *treeWatcher) closeTree(t *tree) {
	if t.open() {
		windows.CloseHandle(t.h) // which also ends its read
		t.h = windows.InvalidHandle
	}
	if !t.reading {
		delete(w.trees, t.key)
	}
}

// notice is a change a read reported: what happened to the path under the tree.
type notice struct {
	action uint32
	rel    string
}

// readEvents passes on the changes the reads report, until close, and then waits for every read
// to end.
func (w *treeWatcher) readEvents() {
	defer close(w.read)
	defer close(w.errs)
	defer close(w.events)
	// A port lets as many of the threads that waited on it run as it allows, and a thread that
	// waited counts until it waits again: the reader keeps to one.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	stopping, sending := false, true
	for {
		if beforeWait != nil {
			beforeWait()
		}
		wait := uint32(windows.INFINITE)
		if stopping {
			if w.idle() {
				return
			}
			wait = uint32(stopWait / time.Millisecond)
		}
		var n uint32
		var key uintptr
		var ov *windows.Overlapped
		err := windows.GetQueuedCompletionStatus(w.port, &n, &key, &ov, wait)
		if ov == nil {
			switch {
			case err == nil && key == 0: // close's wake up
				stopping = true
			case err == nil && key == lostKey:
				if sending && !stopping {
					sending = w.sendError(fsnotify.ErrEventOverflow)
				}
			case stopping: // such as the wait for the cancelled reads timing out
				w.keepBuffers()
				return
			default:
				w.keepBuffers()
				if sending {
					w.sendError(os.NewSyscallError("GetQueuedCompletionStatus", err))
				}
				return
			}
			continue
		}
		var notices []notice
		var lost bool
		var fail error
		w.mu.Lock()
		t := w.trees[key]
		t.reading = false
		switch {
		case !t.open():
			delete(w.trees, key)
		case err == windows.ERROR_ACCESS_DENIED:
			fail = err
			w.closeTree(t)
		case err == nil && n > 0:
			notices = parseNotices(t.buf[:n])
			fail = w.restart(t)
		case err == nil || err == windows.ERROR_NOTIFY_ENUM_DIR || err == windows.ERROR_MORE_DATA:
			// More changes came than the buffer holds while no read was under way: they were
			// dropped.
			lost = true
			fail = w.restart(t)
		default:
			fail = os.NewSyscallError("ReadDirectoryChanges", err)
			w.closeTree(t)
		}
		if fail == windows.ERROR_ACCESS_DENIED {
			// The top directory of the tree was deleted, and the delete waited for its handle,
			// closed now. Its removal is reported as a watch of it reports its own.
			fail = nil
			notices = append(notices, notice{action: windows.FILE_ACTION_REMOVED})
		}
		w.mu.Unlock()
		if !sending {
			continue
		}
		for _, nt := range notices {
			name, ok := w.nameOf(t, nt.rel)
			if !ok {
				continue
			}
			if !w.send(fsnotify.Event{Name: name, Op: opOf(nt.action)}) {
				sending = false
				break
			}
		}
		if lost && sending {
			sending = w.sendError(fsnotify.ErrEventOverflow)
		}
		if fail != nil && sending {
			sending = w.sendError(fail)
		}
	}
}

// restart starts the next read of t, after the last one ended, and closes t if it cannot. The
// top directory of t deleted since refuses it with ERROR_ACCESS_DENIED, which comes back as it is.
// Called with mu held.
func (w *treeWatcher) restart(t *tree) error {
	err := w.startRead(t)
	if err == nil {
		return nil
	}
	w.closeTree(t)
	if err == windows.ERROR_ACCESS_DENIED {
		return err
	}
	return os.NewSyscallError("ReadDirectoryChanges", err)
}

// idle reports whether no read is under way any more.
func (w *treeWatcher) idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.trees) == 0
}

// keepBuffers keeps the trees whose read did not end, see stuck, as the reader stops. add opens
// no tree after it.
func (w *treeWatcher) keepBuffers() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	stuckMu.Lock()
	defer stuckMu.Unlock()
	for _, t := range w.trees {
		stuck = append(stuck, t)
	}
}

// send passes ev on, unless close was called. It returns whether it did.
func (w *treeWatcher) send(ev fsnotify.Event) bool {
	select {
	case w.events <- ev:
		return true
	case <-w.done:
		return false
	}
}

func (w *treeWatcher) sendError(err error) bool {
	select {
	case w.errs <- err:
		return true
	case <-w.done:
		return false
	}
}

// nameOf returns the name of the event about the path rel under t, which a read reported: in
// the form the directory was added in, which may differ in case from what the read says. It
// returns false when the path is neither a directory added nor in one.
func (w *treeWatcher) nameOf(t *tree, rel string) (string, bool) {
	full := t.path
	if rel != "" {
		full = filepath.Join(t.path, rel)
	}
	if name, ok := w.added(full); ok {
		return name, true
	}
	// A read may name a path by the short names of its directories (PROGRA~1).
	if strings.ContainsRune(rel, '~') {
		if long, err := longPathName(filepath.Dir(full)); err == nil {
			return w.added(filepath.Join(long, filepath.Base(full)))
		}
	}
	return "", false
}

// added returns the name of the event about the path full: under the directory it is in, if that
// was added, or the directory itself.
func (w *treeWatcher) added(full string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d := w.dirs[fold(filepath.Dir(full))]; d != nil {
		return filepath.Join(d.path, filepath.Base(full)), true
	}
	if d := w.dirs[fold(full)]; d != nil {
		return d.path, true
	}
	return "", false
}

func longPathName(name string) (string, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	if n >= uint32(len(buf)) {
		return "", windows.ERROR_INSUFFICIENT_BUFFER
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// parseNotices reads the FILE_NOTIFY_INFORMATION records in buf.
func parseNotices(buf []byte) []notice {
	var out []notice
	var head windows.FileNotifyInformation
	for off := 0; off+int(unsafe.Offsetof(head.FileName)) <= len(buf); {
		raw := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
		size := int(raw.FileNameLength / 2)
		start := off + int(unsafe.Offsetof(raw.FileName))
		if start+size*2 > len(buf) {
			break
		}
		name := unsafe.Slice(&raw.FileName, size)
		out = append(out, notice{action: raw.Action, rel: windows.UTF16ToString(name)})
		if raw.NextEntryOffset == 0 {
			break
		}
		off += int(raw.NextEntryOffset)
	}
	return out
}

// opOf returns the fsnotify operation of a FILE_ACTION: the old name of a rename is a Rename, as
// with inotify, and the new one a Create.
func opOf(action uint32) fsnotify.Op {
	switch action {
	case windows.FILE_ACTION_ADDED, windows.FILE_ACTION_RENAMED_NEW_NAME:
		return fsnotify.Create
	case windows.FILE_ACTION_REMOVED:
		return fsnotify.Remove
	case windows.FILE_ACTION_RENAMED_OLD_NAME:
		return fsnotify.Rename
	default:
		return fsnotify.Write
	}
}
