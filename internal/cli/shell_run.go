package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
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
	// Signal: the command was given BTS_STARTED_FILE (bts #89, #163).
	// Started: it touched the file, StartedAfter into the run.
	// StoppedWaiting: a --wait-timeout ran out before it did; the run also
	// reads as TimedOut, so a caller that ignores this stays fail-closed.
	Signal         bool
	Started        bool
	StartedAfter   time.Duration
	StoppedWaiting bool
	WaitSec        int
	// NotReady is the reason the command wrote to BTS_NOT_READY_FILE: it
	// held its lane and found the target not fit to run on (another
	// worktree's build installed, bts #87).  "": none written.
	NotReady string
	// CodeFiles are the files behind the code hash a recorded run took
	// after it (runRecordedOpts), by content hash; nil for a tree hash.
	CodeFiles map[string]string
}

// startedFileEnv names the file a command touches once it holds what it
// waited for (a lock, a device, a lane) and its work begins.
const startedFileEnv = "BTS_STARTED_FILE"

// notReadyFileEnv names the file a command writes a reason to when, with
// its lane held, it finds the target not fit to run on: the run is then
// no verdict either way.
const notReadyFileEnv = "BTS_NOT_READY_FILE"

// shellOpts are a run's options beyond its timeout.  StartSignal exports
// BTS_STARTED_FILE and notes when the command touches it.  WaitSec > 0
// also moves the clock: until the touch only WaitSec counts, and from the
// touch the timeout does; a command that never touches it is stopped
// after WaitSec as waiting.  The first touch alone counts.
type shellOpts struct {
	Env         []string
	StartSignal bool
	WaitSec     int
	// Wrap is the project's run.wrap ("<wrapper> {cmd}", bts #83): the
	// command runs inside it.  Empty: as given.
	Wrap string
	// NotReadySignal exports BTS_NOT_READY_FILE and reads the reason the
	// command wrote there (bts #87; prove run only).
	NotReadySignal bool
}

// projectRunWrap is the project's run.wrap, for the commands that may
// touch a resource the worktrees share.  No settings file reads as none;
// one that cannot be read or parsed is an error, unlike for
// implement.format_cmd: running without the project's lock is the bug
// run.wrap exists to stop, and nothing would show it.
func projectRunWrap(root string) (string, error) {
	cfg, err := engine.LoadSettings(root)
	if err != nil {
		return "", fmt.Errorf("read .bts/config/settings.yaml for run.wrap: %w; fix it, or the command would run outside the project's wrapper", err)
	}
	if _, err := cfg.Run.Wrapped("true"); err != nil {
		return "", err
	}
	return cfg.Run.Wrap, nil
}

// harnessCapSec is the agent harness's limit on one background task
// (Claude Code: 2 hours), which no bts budget lifts.
const harnessCapSec = 7200

// waitBudgetWarning warns when a wait budget, the timeout and the 30s
// grace together exceed the agent harness's cap on a background task, or
// returns "".
func waitBudgetWarning(waitSec, timeoutSec int) string {
	if waitSec <= 0 {
		return ""
	}
	total := waitSec + runTimeout(timeoutSec) + int(killGrace/time.Second)
	if total <= harnessCapSec {
		return ""
	}
	return fmt.Sprintf("[bts] warning: --wait-timeout %ds, --timeout %ds and the %s stop grace add up to %ds, past the agent harness's %ds limit on a background task: "+
		"the harness may stop this run first, and --wait-timeout does not lift that limit; lower the budgets, or run it outside the agent", waitSec, runTimeout(timeoutSec), killGrace, total, harnessCapSec)
}

// startNote says how far a run that the timeout stopped had come: whether
// it signalled a start, and when.  It is "" for a run given no signal.
func startNote(run *shellRun) string {
	switch {
	case run == nil || !run.Signal:
		return ""
	case run.Started:
		return fmt.Sprintf("it signalled its start %ds in", int(run.StartedAfter.Round(time.Second)/time.Second))
	}
	return "it had not touched $" + startedFileEnv + ": pass a larger --timeout if the work itself needs one; " +
		"if it was still waiting for a lock, device or lane, have it touch the file once it holds them and pass --wait-timeout for the wait"
}

// runShellCommand runs cmdStr via `sh -c` at root, tees its output to sink,
// and returns the exit code. The command runs in its own process group so
// a timeout kills the whole tree, not just the shell; a timeout or a kill
// by signal reads as exit 137. An error means the command could not start.
func runShellCommand(root, cmdStr string, timeoutSec int, sink io.Writer) (*shellRun, error) {
	return runShellCommandIn(context.Background(), root, cmdStr, nil, timeoutSec, sink)
}

// killGrace is how long a timed-out command's process group has between
// SIGTERM and SIGKILL, and interruptGrace the same after an interrupt.
var (
	killGrace      = 30 * time.Second
	interruptGrace = 5 * time.Second
)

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
	return runShellCommandOpts(parent, root, cmdStr, shellOpts{Env: env}, timeoutSec, sink)
}

// startPoll is how often a run given a start signal looks for the touch.
var startPoll = 100 * time.Millisecond

// runShellCommandOpts is runShellCommandIn with a start signal and a wait
// budget (shellOpts).
func runShellCommandOpts(parent context.Context, root, cmdStr string, o shellOpts, timeoutSec int, sink io.Writer) (*shellRun, error) {
	timeoutSec = runTimeout(timeoutSec)
	if o.WaitSec > 0 {
		o.StartSignal = true
	}
	if strings.TrimSpace(o.Wrap) != "" {
		wrapped, err := engine.RunSettings{Wrap: o.Wrap}.Wrapped(cmdStr)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(sink, "[bts] run.wrap: %s\n", wrapped)
		cmdStr = wrapped
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if o.WaitSec > 0 {
		ctx, cancel = context.WithCancel(parent) // the watcher below keeps the clock
	} else {
		ctx, cancel = context.WithTimeout(parent, time.Duration(timeoutSec)*time.Second)
	}
	defer cancel()

	env := o.Env
	var startFile, notReadyFile string
	if o.NotReadySignal {
		dir, err := os.MkdirTemp("", "bts-ready-")
		if err != nil {
			return nil, fmt.Errorf("not-ready signal file: %w", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		notReadyFile = filepath.Join(dir, "not-ready")
		env = append(append([]string{}, env...), notReadyFileEnv+"="+notReadyFile)
	}
	if o.StartSignal {
		dir, err := os.MkdirTemp("", "bts-start-")
		switch {
		case err != nil && o.WaitSec > 0:
			return nil, fmt.Errorf("start signal file for --wait-timeout: %w", err)
		case err != nil:
			o.StartSignal = false // only a note without a wait budget: run without it
		default:
			defer func() { _ = os.RemoveAll(dir) }()
			startFile = filepath.Join(dir, "started")
			env = append(append([]string{}, env...), startedFileEnv+"="+startFile)
		}
	}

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
	// A timed-out or interrupted command's whole process group gets SIGTERM
	// first, so a wrapper's cleanup trap runs and stops what it started (a
	// dev server, a device lock), and SIGKILL only if any of it outlives
	// the grace (bts #154).  Cancel blocks until the group is gone or has
	// been sent SIGKILL, and Wait waits for Cancel.  A process the command
	// moved to its own group or session is not signalled: its trap must
	// stop it.  WaitDelay stays short: it also bounds a command that exited
	// while something it started holds its output.
	var escalated bool
	grace := killGrace
	cmd.Cancel = func() error {
		start := time.Now()
		if parent.Err() != nil {
			grace = interruptGrace // the user pressed Ctrl-C (bts #78)
		}
		pgid := cmd.Process.Pid
		if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		for time.Since(start) < grace {
			// Any error reads as gone: macOS answers EPERM, not ESRCH,
			// for a group whose only member is a zombie.
			if syscall.Kill(-pgid, 0) != nil {
				return nil
			}
			if parent.Err() != nil && grace > interruptGrace {
				grace = interruptGrace // Ctrl-C during a timeout's grace
			}
			time.Sleep(100 * time.Millisecond)
		}
		escalated = syscall.Kill(-pgid, syscall.SIGKILL) == nil
		return nil
	}
	cmd.WaitDelay = 5 * time.Second

	// The watcher notes the start signal and, with a wait budget, keeps the
	// clock: WaitSec from launch until the touch, the timeout from it.
	// The watcher's results are read only after watchDone closes.
	launch := time.Now()
	var started, expired, expiredWaiting bool
	var startedAfter time.Duration
	stopWatch, watchDone := make(chan struct{}), make(chan struct{})
	if o.StartSignal {
		go func() {
			defer close(watchDone)
			deadline := launch.Add(time.Duration(o.WaitSec) * time.Second)
			tick := time.NewTicker(startPoll)
			defer tick.Stop()
			for {
				select {
				case <-stopWatch:
					return
				case now := <-tick.C:
					if !started {
						if _, err := os.Stat(startFile); err == nil {
							started, startedAfter = true, now.Sub(launch)
							deadline = now.Add(time.Duration(timeoutSec) * time.Second)
						}
					}
					if o.WaitSec > 0 && now.After(deadline) {
						expired, expiredWaiting = true, !started
						cancel()
						return
					}
				}
			}
		}()
	} else {
		close(watchDone)
	}

	runErr := cmd.Run()
	close(stopWatch)
	<-watchDone
	if o.StartSignal && !started && !expired {
		if _, err := os.Stat(startFile); err == nil { // touched since the last look, not by a TERM trap
			started, startedAfter = true, time.Since(launch)
		}
	}
	timedOut := ctx.Err() == context.DeadlineExceeded || expired
	interrupted := !timedOut && parent.Err() != nil

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.As(runErr, &exitErr):
			exitCode = exitErr.ExitCode()
			if exitCode < 0 {
				exitCode = 137 // killed by signal, e.g. our SIGTERM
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
		// A timed-out run reads as exit 137 whatever its trap exited with:
		// every reader goes by TimedOut, and the messages name the 137.
		exitCode = 137
		line := fmt.Sprintf("\n[bts] TIMEOUT: stopped after %ds: SIGTERM to its process group", timeoutSec)
		switch {
		case expiredWaiting:
			line = fmt.Sprintf("\n[bts] TIMEOUT: stopped while waiting: no start signal ($%s) within the %ds --wait-timeout: SIGTERM to its process group",
				startedFileEnv, o.WaitSec)
		case expired:
			line = fmt.Sprintf("\n[bts] TIMEOUT: stopped %ds after its start signal (it waited %ds before it): SIGTERM to its process group",
				timeoutSec, int(startedAfter.Round(time.Second)/time.Second))
		}
		if escalated {
			line += fmt.Sprintf(", then SIGKILL after %s, as it was still running", grace)
		}
		fmt.Fprintln(&buf, line)
		fmt.Fprintln(sink, line)
	}
	return &shellRun{ExitCode: exitCode, TimedOut: timedOut, Interrupted: interrupted, Output: buf.Bytes(),
		Signal: o.StartSignal, Started: started, StartedAfter: startedAfter, StoppedWaiting: expiredWaiting, WaitSec: o.WaitSec,
		NotReady: notReadyReason(notReadyFile)}, nil
}

// notReadyReason is the first line of what the command wrote to its
// not-ready file, trimmed and cut to 200 characters, or "" when it wrote
// nothing or the file is empty.
func notReadyReason(path string) string {
	if path == "" {
		return ""
	}
	// Only a regular file, and only its start: a FIFO would block, and the
	// reason is one line.
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, _ := io.ReadAll(io.LimitReader(f, 4096))
	line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
	// Control characters (a carriage return, an ANSI escape) would garble
	// the line bts prints.
	line = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, line))
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200]) + "…"
	}
	return line
}
