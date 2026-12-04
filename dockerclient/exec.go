package dockerclient

import (
	"context"
	"time"
)

// execExitWait bounds how long WaitExecExit waits for the daemon to report
// the exit code after an exec's output stream has closed.
const execExitWait = 5 * time.Second

// WaitExecExit waits for the exec to finish and returns its exit code. The
// daemon can report the process as running for a moment after its output
// stream closes, so it polls ExecInspect every 50 ms, for at most five
// seconds. Past that it returns an error that matches ErrExecUnfinished.
func WaitExecExit(ctx context.Context, c Client, execID string) (int, error) {
	deadline := time.Now().Add(execExitWait)
	for {
		ins, err := c.ExecInspect(ctx, execID)
		if err != nil {
			return 0, err
		}
		if !ins.Running {
			return ins.ExitCode, nil
		}
		if time.Now().After(deadline) {
			return 0, &StreamError{
				Problem: "exec " + execID + " was still running " + execExitWait.String() + " after its output closed; the process may be detached from its stdio, list the container's processes with `docker top <container>`",
				Err:     ErrExecUnfinished,
			}
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
