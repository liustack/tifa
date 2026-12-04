package devserver

import (
	"os"

	"golang.org/x/sys/windows"
)

// openShared opens name to read, like os.Open, and lets other programs delete or rename it while
// it is open. os.Open does not: it fails on a file or a directory that a delete or a rename holds
// at that moment, as a generator that writes its output again does, and such a delete or rename
// fails on what it has open.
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
