package devserver

import (
	"errors"
	"testing"

	"github.com/fsnotify/fsnotify"
)

// nextOf returns what pump hands on next: an event or an error, whichever it offers.
func nextOf(t *testing.T, out <-chan fsnotify.Event, errs <-chan error) (fsnotify.Event, error) {
	t.Helper()
	select {
	case ev := <-out:
		return ev, nil
	case err := <-errs:
		return fsnotify.Event{}, err
	}
}

// pump hands on events and errors in the order they came, while none is read.
func TestPumpKeepsTheOrder(t *testing.T) {
	in, inErrs := make(chan fsnotify.Event), make(chan error)
	out, errs := pump(in, inErrs)
	failed := errors.New("failed")
	in <- fsnotify.Event{Name: "a"}
	inErrs <- failed
	in <- fsnotify.Event{Name: "b"}
	// A pump that offers both at once is caught by chance.
	if ev, err := nextOf(t, out, errs); ev.Name != "a" {
		t.Fatalf("first came %v %v", ev, err)
	}
	if ev, err := nextOf(t, out, errs); err != failed {
		t.Fatalf("then came %v %v", ev, err)
	}
	if ev, err := nextOf(t, out, errs); ev.Name != "b" {
		t.Fatalf("last came %v %v", ev, err)
	}
	close(in)
}

// Events lost come before any event after them, and the events before them go: the watcher looks
// at everything again when it takes the report, and an event it took after it would say that a
// change made before was seen.
func TestPumpReportsLostEventsInOrder(t *testing.T) {
	for range 20 {
		in, inErrs := make(chan fsnotify.Event), make(chan error)
		out, errs := pump(in, inErrs)
		in <- fsnotify.Event{Name: "before"}
		inErrs <- fsnotify.ErrEventOverflow
		in <- fsnotify.Event{Name: "after"}
		if ev, err := nextOf(t, out, errs); !errors.Is(err, fsnotify.ErrEventOverflow) {
			t.Fatalf("first came %v %v", ev, err)
		}
		if ev, err := nextOf(t, out, errs); ev.Name != "after" {
			t.Fatalf("then came %v %v", ev, err)
		}
		close(in)
	}
}

// Past maxQueued events unread, pump reports the events lost, once, and queues the next ones after
// the report. When the events close, both its channels close.
func TestPumpReportsOverflow(t *testing.T) {
	in, inErrs := make(chan fsnotify.Event), make(chan error)
	out, errs := pump(in, inErrs)
	for range maxQueued + 1 {
		in <- fsnotify.Event{Name: "dropped"}
	}
	in <- fsnotify.Event{Name: "last"}
	if ev, err := nextOf(t, out, errs); !errors.Is(err, fsnotify.ErrEventOverflow) {
		t.Fatalf("first came %v %v", ev, err)
	}
	if ev, err := nextOf(t, out, errs); ev.Name != "last" {
		t.Fatalf("then came %v %v", ev, err)
	}
	close(in)
	if _, ok := <-out; ok {
		t.Fatal("events not closed")
	}
	if _, ok := <-errs; ok {
		t.Fatal("errors not closed")
	}
}
