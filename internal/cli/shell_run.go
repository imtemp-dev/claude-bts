package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// shellRun is the outcome of one command bts executed itself, so the
// result comes from an exit code rather than from an agent's reading of
// the output.
type shellRun struct {
	ExitCode int
	TimedOut bool
	// Interrupted: the parent context ended before the command did (an
	// interrupt, bts #78), so its process group was killed.
	Interrupted bool
	Output      []byte
}

// runShellCommand runs cmdStr via `sh -c` at root, tees its output to sink,
// and returns the exit code. The command runs in its own process group so
// a timeout kills the whole tree, not just the shell; a timeout or a kill
// by signal reads as exit 137. An error means the command could not start.
func runShellCommand(root, cmdStr string, timeoutSec int, sink io.Writer) (*shellRun, error) {
	return runShellCommandIn(context.Background(), root, cmdStr, nil, timeoutSec, sink)
}

// runTimeout is the limit a run gets for a --timeout value: none given, or
// none above zero, is 600 seconds.
func runTimeout(sec int) int {
	if sec <= 0 {
		return 600
	}
	return sec
}

// runShellCommandIn is runShellCommand under a parent context, with env
// added to the environment bts inherited: a mutation copy's run marker
// (bts #78).  When the parent ends first, the process group is killed as
// on a timeout and the run reads as Interrupted.  Every other caller keeps
// runShellCommand.
func runShellCommandIn(parent context.Context, root, cmdStr string, env []string, timeoutSec int, sink io.Writer) (*shellRun, error) {
	timeoutSec = runTimeout(timeoutSec)
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var buf bytes.Buffer
	out := io.MultiWriter(sink, &buf)

	cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	cmd.Dir = root
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second

	runErr := cmd.Run()
	timedOut := ctx.Err() == context.DeadlineExceeded
	interrupted := !timedOut && parent.Err() != nil

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.As(runErr, &exitErr):
			exitCode = exitErr.ExitCode()
			if exitCode < 0 {
				exitCode = 137 // killed by signal, e.g. our timeout SIGKILL
			}
		case timedOut:
			exitCode = 137
		case interrupted:
			exitCode = 130 // interrupted before it started
		default:
			return nil, runErr
		}
	}
	if timedOut {
		fmt.Fprintf(&buf, "\n[bts] TIMEOUT: killed after %ds\n", timeoutSec)
		fmt.Fprintf(sink, "\n[bts] TIMEOUT: killed after %ds\n", timeoutSec)
	}
	return &shellRun{ExitCode: exitCode, TimedOut: timedOut, Interrupted: interrupted, Output: buf.Bytes()}, nil
}
