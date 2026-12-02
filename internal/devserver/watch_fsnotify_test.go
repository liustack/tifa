//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd || windows)

package devserver

import (
	"errors"
	"testing"

	"github.com/fsnotify/fsnotify"
)

// pump keeps the events in order while none is read, past maxQueued it reports the overflow once
// until it is taken, and a drop after that reports it again.
func TestPumpQueuesAndReportsOverflow(t *testing.T) {
	in, inErrs := make(chan fsnotify.Event), make(chan error)
	out, errs := pump(in, inErrs)
	for i := range maxQueued + 10 {
		in <- fsnotify.Event{Name: string(rune('a' + i%26))}
	}
	if err := <-errs; !errors.Is(err, fsnotify.ErrEventOverflow) {
		t.Fatalf("error %v", err)
	}
	in <- fsnotify.Event{Name: "dropped after the overflow was taken"}
	if err := <-errs; !errors.Is(err, fsnotify.ErrEventOverflow) {
		t.Fatalf("error %v", err)
	}
	for i := range maxQueued {
		if ev := <-out; ev.Name != string(rune('a'+i%26)) {
			t.Fatalf("event %d is %q", i, ev.Name)
		}
	}
	in <- fsnotify.Event{Name: "last"}
	if ev := <-out; ev.Name != "last" {
		t.Fatalf("got %q", ev.Name)
	}
	close(in)
	if _, ok := <-out; ok {
		t.Fatal("events not closed")
	}
	if _, ok := <-errs; ok {
		t.Fatal("errors not closed")
	}
}
