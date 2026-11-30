package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// heldByAnother reports whether err says that another program has the file open at this moment,
// which a rename and a delete need not to be the case. A scanner that reads a file just written
// makes Windows answer with a sharing violation, or with "Access is denied" as it does for a file
// waiting to be deleted. The go command (cmd/internal/robustio) tries again on both.
func heldByAnother(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
