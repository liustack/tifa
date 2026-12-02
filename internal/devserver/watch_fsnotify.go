//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd || windows)

package devserver

import "github.com/fsnotify/fsnotify"

// watchesFiles reports that a directory watch reports the edits of its files too, as inotify
// does: files take no watch of their own.
const watchesFiles = false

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
