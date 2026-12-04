//go:build !windows

package devserver

import "os"

// openShared opens name to read. Only Windows keeps others from deleting what os.Open has open,
// see the Windows version.
func openShared(name string) (*os.File, error) { return os.Open(name) }

// readDir lists the directory name, see the Windows version.
func readDir(name string) ([]os.DirEntry, error) { return os.ReadDir(name) }
