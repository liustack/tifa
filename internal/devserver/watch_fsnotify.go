//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd || windows)

package devserver

import "github.com/fsnotify/fsnotify"

// watchesFiles reports that a directory watch reports the edits of its files too, as inotify
// does: files take no watch of their own.
const watchesFiles = false

// maxQueued is how many events pump keeps for the watcher before it drops them and reports
// fsnotify.ErrEventOverflow, which makes the watcher look at everything again.
const maxQueued = 1 << 16

// newSystemWatcher returns fsnotify's watcher: inotify on Linux. macOS and the BSDs have tifa's
// own kqueue watcher (watch_kqueue.go), Windows its own (watch_windows.go).
func newSystemWatcher() (*systemWatcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	events, errs := pump(fw.Events, fw.Errors)
	return &systemWatcher{add: fw.Add, remove: fw.Remove, close: fw.Close, events: events, errors: errs}, nil
}

// pump reads the events and errors of fsnotify as they come and hands them on in order, so that
// fsnotify never waits for the watcher, and the system's queue of events does not fill while the
// watcher is busy. fsnotify on Windows needed it most: its Add and Remove went through the
// goroutine that sends its events, and with 50 events unread, the watcher and fsnotify waited for
// each other. Once maxQueued events wait, pump drops the next ones and hands on
// fsnotify.ErrEventOverflow, once until the watcher took it. When fsnotify closes its events, pump
// closes both of its channels, dropping what was not read.
func pump(in <-chan fsnotify.Event, inErrs <-chan error) (<-chan fsnotify.Event, <-chan error) {
	out, outErrs := make(chan fsnotify.Event), make(chan error)
	go func() {
		defer close(out)
		defer close(outErrs)
		var events []fsnotify.Event
		var errs []error
		overflowed := false
		for {
			var send chan<- fsnotify.Event
			var next fsnotify.Event
			if len(events) > 0 {
				send, next = out, events[0]
			}
			var sendErr chan<- error
			var nextErr error
			if len(errs) > 0 {
				sendErr, nextErr = outErrs, errs[0]
			}
			select {
			case ev, ok := <-in:
				if !ok {
					return
				}
				switch {
				case len(events) < maxQueued:
					events = append(events, ev)
				case !overflowed:
					overflowed = true
					errs = append(errs, fsnotify.ErrEventOverflow)
				}
			case err, ok := <-inErrs:
				if !ok {
					return
				}
				errs = append(errs, err)
			case send <- next:
				events = events[1:]
			case sendErr <- nextErr:
				errs = errs[1:]
				if nextErr == fsnotify.ErrEventOverflow {
					// The watcher looks at everything from now on: what is dropped next needs
					// another look.
					overflowed = false
				}
			}
		}
	}()
	return out, outErrs
}
