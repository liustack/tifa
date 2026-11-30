//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

// restartDev runs the program exe with args and env in place of this tifa dev, and returns once it
// ended: Windows cannot replace the program of a process. This process waits in between, as go
// tool waits for it. The new one shares its console and standard files, and is in the job object
// of this one (see devserver.BindChildren), so it ends when this one is killed. Ctrl-C reaches both
// through the console, and a stop request for this process (tifa dev stop read its process ID
// before the new one took the lock) is passed on to the new one. The exit status is the new one's.
func restartDev(exe string, args, env []string) error {
	child := exec.Command(exe, args...)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	child.Env = env
	// Without it Ctrl-C would end this process at once, and with it the job, the new one included.
	ctx, stop, err := stopContext(context.Background())
	if err != nil {
		return err
	}
	defer stop()
	if err := child.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	select {
	case err = <-exited:
	case <-ctx.Done():
		release, rerr := requestStop(child.Process.Pid)
		err = <-exited
		if rerr == nil {
			release()
		}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &exitError{code: exit.ExitCode()}
	}
	return err
}
