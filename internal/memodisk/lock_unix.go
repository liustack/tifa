//go:build unix

package memodisk

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// tryLock takes an exclusive lock on f without waiting, and reports false when another open file
// holds it. The system drops the lock when the process ends.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// checkMode refuses a folder that users other than its owner may read or write: the pages in it
// may be those of signed-in visitors.
func checkMode(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("tifa: the folder of ssr.memo_disk %s has mode %#o, and others may read it: make it 0700", dir, perm)
	}
	return nil
}
