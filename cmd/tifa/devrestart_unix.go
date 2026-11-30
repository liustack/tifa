//go:build unix

package main

import "syscall"

// restartDev replaces this process with the program exe, given args and env. The process ID stays,
// so go tool, the terminal, the lock and tifa dev stop still know it. It returns only when the
// system refused.
func restartDev(exe string, args, env []string) error {
	return syscall.Exec(exe, append([]string{exe}, args...), env)
}
