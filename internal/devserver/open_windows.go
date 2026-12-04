package devserver

import (
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

// openShared opens name to read, like os.Open, and lets other programs delete or rename it while
// it is open. os.Open does not: it fails with ERROR_SHARING_VIOLATION on a file or a directory
// that a delete or a rename has open at that moment, as a generator that writes its output again
// does, and such a delete or rename fails on what os.Open has open. A file already delete pending
// still answers ERROR_ACCESS_DENIED, see errAccessDenied.
func openShared(name string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}

// readDir is os.ReadDir through openShared. A name that is a file now fails with ENOTDIR, as with
// os.ReadDir.
func readDir(name string) ([]os.DirEntry, error) {
	f, err := openShared(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}
