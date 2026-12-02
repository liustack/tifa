//go:build windows

package memodisk

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockOffset is where the lock sits in the lock file, far past its end. Windows allows a lock
// there, and a lock keeps other handles from the bytes it covers.
const lockOffset = 1 << 40

// tryLock takes an exclusive lock on f without waiting, and reports false when another open file
// holds it. Like flock on Unix the lock belongs to the open file, and the system drops it when the
// process ends.
func tryLock(f *os.File) (bool, error) {
	overlapped := windows.Overlapped{Offset: lockOffset & 0xffffffff, OffsetHigh: lockOffset >> 32}
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

// checkMode checks nothing on Windows, whose folders have no mode bits for others: a folder under
// the user's profile is the user's own.
func checkMode(string) error { return nil }
