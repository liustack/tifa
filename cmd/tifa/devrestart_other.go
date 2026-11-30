//go:build !unix && !windows

package main

import "errors"

// restartDev fails here: tifa dev does not run on these systems.
func restartDev(string, []string, []string) error {
	return errors.New("tifa dev does not run on this system")
}
