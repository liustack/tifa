package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// moveAside renames the program at exe to <name>.old-<time>-<count><suffix> (see oldName) in the same folder, where go
// build can then write the new one, and deletes the programs earlier calls moved aside. On Windows
// the app of tifa dev runs from exe while go build writes its next version, and Windows refuses to
// write over or delete a program that runs, but lets it be renamed. The app keeps running from the
// new name until tifa dev stops it, and the next call deletes that file. A file Windows refuses to
// delete runs still or is held by another program, and is left for a later call. exe not being
// there is no error: the first build makes it, and a failed build leaves none.
func moveAside(exe string) error {
	dir, name := filepath.Split(exe)
	base := strings.TrimSuffix(name, exeSuffix)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".old-") && strings.HasSuffix(e.Name(), exeSuffix) {
			// A program that runs, or that another program holds open without sharing its deletion
			// (ERROR_SHARING_VIOLATION, which is not ErrPermission), stays for a later call.
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrPermission) && !heldByAnother(err) {
				return err
			}
		}
	}
	err = renameHeld(exe, filepath.Join(dir, oldName(base, time.Now().UnixNano())))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// heldWait bounds how long renameHeld waits for another program to close the file.
const heldWait = 2 * time.Second

// renameHeld is os.Rename, tried again for up to heldWait while another program has the file open
// without sharing its deletion. Windows then refuses the rename (ERROR_SHARING_VIOLATION, or "Access
// is denied" while the file is still held for a scan, which also failed TestMoveAsideMakesRoomWhileTheProgramRuns
// once on windows-11-arm, in the rename of a file just written). Neither
// tifa dev nor the app opens the program, but other programs may read a new one for a moment, such
// as a virus scanner. The rebuild after a save failed this way only in the windows-11-arm runners of
// GitHub Actions, the ones where the real-time protection of Microsoft Defender is on. The go
// command waits 2 seconds for the same reason when it renames or deletes files
// (cmd/internal/robustio). A file held for longer fails as before, with the error of the last try.
func renameHeld(from, to string) error {
	start := time.Now()
	for wait := time.Millisecond; ; wait = min(2*wait, 100*time.Millisecond) {
		err := os.Rename(from, to)
		if err == nil || !heldByAnother(err) || time.Since(start)+wait > heldWait {
			return err
		}
		time.Sleep(wait)
	}
}

// oldNames counts the names oldName gave.
var oldNames atomic.Uint64

// oldName is the name a program moved aside at the time now gets: <base>.old-<now>-<n><suffix>.
// The count n keeps two calls apart that see the same time, as Windows' clock moves on only every
// few milliseconds: a second rename onto the program the first moved aside, which still runs,
// fails with "Access is denied" for as long as it runs.
func oldName(base string, now int64) string {
	return fmt.Sprintf("%s.old-%d-%d%s", base, now, oldNames.Add(1), exeSuffix)
}
