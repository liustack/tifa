package devserver

import (
	"errors"

	"github.com/fsnotify/fsnotify"
)

// maxQueued is how many events pump keeps for the watcher before it drops them and reports
// fsnotify.ErrEventOverflow, which makes the watcher look at everything again.
const maxQueued = 1 << 16

// pumped is an event or an error that pump keeps.
type pumped struct {
	ev  fsnotify.Event
	err error
}

// pump reads the events and errors of a system watcher as they come and hands them on in the order
// they came, so that the system watcher never waits for the watcher, and the system's queue of
// events does not fill while the watcher is busy. The order matters: the watcher takes the event of
// a file of its own as the sign that every change before it was seen, so a report of events lost
// must not come after it.
//
// A report of events lost makes the watcher look at everything again, so pump drops the events
// before it. Once maxQueued events wait, pump drops them and the next one too, and reports them
// lost. When the system watcher closes its events or errors, pump closes both of its channels,
// dropping what was not read.
func pump(in <-chan fsnotify.Event, inErrs <-chan error) (<-chan fsnotify.Event, <-chan error) {
	out, outErrs := make(chan fsnotify.Event), make(chan error)
	go func() {
		defer close(out)
		defer close(outErrs)
		var queue []pumped
		events := 0 // in queue
		lost := func() {
			kept := []pumped{}
			for _, p := range queue {
				if p.err != nil && !errors.Is(p.err, fsnotify.ErrEventOverflow) {
					kept = append(kept, p)
				}
			}
			queue, events = append(kept, pumped{err: fsnotify.ErrEventOverflow}), 0
		}
		for {
			var send chan<- fsnotify.Event
			var sendErr chan<- error
			var head pumped
			if len(queue) > 0 {
				head = queue[0]
				if head.err != nil {
					sendErr = outErrs
				} else {
					send = out
				}
			}
			select {
			case ev, ok := <-in:
				if !ok {
					return
				}
				if events == maxQueued {
					lost()
					continue
				}
				queue = append(queue, pumped{ev: ev})
				events++
			case err, ok := <-inErrs:
				if !ok {
					return
				}
				if errors.Is(err, fsnotify.ErrEventOverflow) {
					lost()
					continue
				}
				queue = append(queue, pumped{err: err})
			case send <- head.ev:
				queue = queue[1:]
				events--
			case sendErr <- head.err:
				queue = queue[1:]
			}
		}
	}()
	return out, outErrs
}
