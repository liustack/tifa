package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stopDevBeforeDeadline stops the tifa dev that holds the lock of app a little before the -timeout
// of go test ends the test binary. tifa dev --background detaches from the test, and a binary that
// runs out of time ends without running the Cleanups, so the one that stops it would not run and
// tifa dev would go on serving after the test run. It reads the lock when it fires, so it also
// stops a tifa dev the test started again.
func stopDevBeforeDeadline(t *testing.T, app string) {
	t.Helper()
	deadline, ok := t.Deadline()
	if !ok {
		return
	}
	const ahead = 15 * time.Second
	left := time.Until(deadline) - ahead
	if left <= 0 {
		return
	}
	timer := time.AfterFunc(left, func() {
		data, err := os.ReadFile(filepath.Join(app, ".tifa", "dev.lock"))
		if err != nil {
			return
		}
		var lock struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(data, &lock) != nil || lock.PID <= 0 {
			return
		}
		p, err := os.FindProcess(lock.PID)
		if err != nil {
			return
		}
		// An interrupt lets tifa dev stop the app and Vite as it does for Ctrl-C. Windows has no
		// interrupt to send to another process.
		if p.Signal(os.Interrupt) != nil {
			p.Kill()
		}
	})
	t.Cleanup(func() { timer.Stop() })
}
