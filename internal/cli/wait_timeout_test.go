package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #89, #163: a run's --timeout counted the time its command waited for
// a lock, a device or a lane, so a wait was killed and recorded as a
// failure.  With --wait-timeout the command gets $BTS_STARTED_FILE and
// touches it once it holds what it waited for: until then only the wait
// budget counts, from then the timeout does, and a run still waiting when
// the budget runs out is stopped and records nothing.

func waitRun(t *testing.T, cmdStr string, timeout, wait int) (*shellRun, time.Duration) {
	t.Helper()
	start := time.Now()
	run, err := runShellCommandOpts(context.Background(), t.TempDir(), cmdStr, shellOpts{StartSignal: true, WaitSec: wait}, timeout, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return run, time.Since(start)
}

// A wait before the signal does not count against the timeout.
func TestWaitTimeout_TheWaitDoesNotCount(t *testing.T) {
	run, _ := waitRun(t, `sleep 3; touch "$BTS_STARTED_FILE"; sleep 1`, 2, 10)
	if run.TimedOut || run.ExitCode != 0 || !run.Started || run.StoppedWaiting {
		t.Errorf("a 3s wait and a 1s run pass under a 2s timeout: %+v", run)
	}
	if run.StartedAfter < 2*time.Second || run.StartedAfter > 5*time.Second {
		t.Errorf("the start is noted about 3s in: %s", run.StartedAfter)
	}
}

// No signal within the wait budget: stopped while waiting, which also
// reads as timed out, through the same SIGTERM path, so the trap runs.
func TestWaitTimeout_NoSignalStopsTheRunAsWaiting(t *testing.T) {
	shortGrace(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	run, err := runShellCommandOpts(context.Background(), dir, `trap 'echo cleaned > cleaned; exit 3' TERM; sleep 30 & wait`,
		shellOpts{WaitSec: 1}, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !run.StoppedWaiting || !run.TimedOut || run.ExitCode != 137 || run.Started {
		t.Errorf("a run that never signalled is stopped as waiting, and reads as timed out: %+v", run)
	}
	if _, err := os.Stat(filepath.Join(dir, "cleaned")); err != nil {
		t.Errorf("the TERM trap runs: %v", err)
	}
	if !strings.Contains(string(run.Output), "stopped while waiting: no start signal ($BTS_STARTED_FILE) within the 1s --wait-timeout") {
		t.Errorf("the output says it was stopped while waiting:\n%s", run.Output)
	}
}

// From the signal the timeout counts, and a run it stops is not waiting.
func TestWaitTimeout_TheTimeoutCountsFromTheSignal(t *testing.T) {
	run, took := waitRun(t, `touch "$BTS_STARTED_FILE"; sleep 30 & wait`, 1, 30)
	if !run.TimedOut || run.StoppedWaiting || !run.Started {
		t.Errorf("a run past its timeout after the signal is timed out, not waiting: %+v", run)
	}
	if took > 5*time.Second {
		t.Errorf("stopped after %s, want about the 1s timeout", took)
	}
	if !strings.Contains(string(run.Output), "stopped 1s after its start signal") {
		t.Errorf("the output says the timeout ran from the signal:\n%s", run.Output)
	}
}

// Only the first touch counts: a second one does not extend the run.
func TestWaitTimeout_ASecondTouchDoesNotExtend(t *testing.T) {
	run, took := waitRun(t, `touch "$BTS_STARTED_FILE"; sleep 1.5; touch "$BTS_STARTED_FILE"; sleep 30 & wait`, 2, 30)
	if !run.TimedOut || run.StoppedWaiting {
		t.Errorf("the run is stopped by its timeout: %+v", run)
	}
	if took > 3200*time.Millisecond {
		t.Errorf("stopped after %s: the second touch at 1.5s moved the 2s timeout", took)
	}
}

// With no wait budget the signal changes nothing but Started, and a
// command run without the option gets no variable.
func TestWaitTimeout_ZeroKeepsTodaysClock(t *testing.T) {
	run, err := runShellCommandOpts(context.Background(), t.TempDir(), `touch "$BTS_STARTED_FILE"; sleep 30 & wait`,
		shellOpts{StartSignal: true}, 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !run.Started || !run.TimedOut || run.StoppedWaiting || !strings.Contains(string(run.Output), "TIMEOUT: stopped after 1s") {
		t.Errorf("wait 0 times out from launch as before, noting the start: %+v\n%s", run, run.Output)
	}
	plain, err := runShellCommand(t.TempDir(), `printf 'file=[%s]' "$BTS_STARTED_FILE"`, 5, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain.Output), "file=[]") || plain.Signal {
		t.Errorf("a plain run exports no start file: %s", plain.Output)
	}
}

// A temp dir that cannot be made drops the advisory signal from a run with
// no wait budget, which runs as before; with a budget it is an error.
func TestWaitTimeout_NoTempDirOnlyBlocksAWaitBudget(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	run, err := runShellCommandOpts(context.Background(), t.TempDir(), "echo ran", shellOpts{StartSignal: true}, 5, io.Discard)
	if err != nil || run.ExitCode != 0 || run.Signal {
		t.Errorf("a run without a wait budget runs without the signal: %+v %v", run, err)
	}
	if _, err := runShellCommandOpts(context.Background(), t.TempDir(), "echo ran", shellOpts{WaitSec: 5}, 5, io.Discard); err == nil || !strings.Contains(err.Error(), "--wait-timeout") {
		t.Errorf("a wait budget with no start file is refused: %v", err)
	}
}

// A TERM trap that touches the file after the wait ran out does not make
// the run read as started.
func TestWaitTimeout_ATrapTouchIsNoStart(t *testing.T) {
	run, _ := waitRun(t, `trap 'touch "$BTS_STARTED_FILE"; exit 0' TERM; sleep 30 & wait`, 30, 1)
	if !run.StoppedWaiting || run.Started {
		t.Errorf("stopped while waiting, not started: %+v", run)
	}
	if n := startNote(&shellRun{Signal: true}); !strings.Contains(n, "larger --timeout") || !strings.Contains(n, "--wait-timeout") {
		t.Errorf("a run that never signalled is told both remedies: %q", n)
	}
}

// A test run stopped while waiting leaves test-results.json as it was and
// says so in the changelog.
func TestTestRun_StoppedWaitingRecordsNothing(t *testing.T) {
	root, id := newTestRunFixture(t)
	if _, err := executeTestRun(root, id, "true", "", 30, testCounts{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	before, _ := state.LoadTestResults(root, id)
	tr, run, err := executeTestRunWait(root, id, "sleep 30", "", 30, 1, testCounts{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if tr != nil || !run.StoppedWaiting {
		t.Fatalf("a run stopped while waiting has no result: %+v %+v", tr, run)
	}
	after, _ := state.LoadTestResults(root, id)
	if after.RunAt != before.RunAt || after.Iterations != before.Iterations || after.Status != "pass" {
		t.Errorf("test-results.json is untouched: before %+v, after %+v", before, after)
	}
	if !changelogHas(t, root, id, "stopped while waiting: no start signal within 1s; not recorded") {
		t.Error("the changelog says the run was stopped while waiting")
	}
	if l := stoppedWaitingLine("test run", run, "test-results.json"); !strings.Contains(l, "nothing recorded in test-results.json") {
		t.Errorf("the line says nothing was recorded: %q", l)
	}
}

// The timeout line says whether the command had signalled its start.
func TestTestRun_TheTimeoutLineSaysWhetherItStarted(t *testing.T) {
	root, id := newTestRunFixture(t)
	tr, run, err := executeTestRunWait(root, id, "sleep 30", "", 1, 0, testCounts{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if l := testRunLineFor(tr, 1, run); !strings.Contains(l, "TIMED OUT after 1s") || !strings.Contains(l, "had not touched $BTS_STARTED_FILE") {
		t.Errorf("a run that never signalled may have been waiting: %q", l)
	}
	tr, run, err = executeTestRunWait(root, id, `touch "$BTS_STARTED_FILE"; sleep 30`, "", 1, 0, testCounts{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if l := testRunLineFor(tr, 1, run); !strings.Contains(l, "it signalled its start 0s in") {
		t.Errorf("a run that signalled says when: %q", l)
	}
}

// A drive stopped while waiting for its lane leaves the journey's last
// drive in prove.json; one that signals after a wait longer than its
// timeout is driven and recorded with its verdict and evidence.
func TestProveRun_WaitForALane(t *testing.T) {
	root, id := newBuildFixture(t)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	ev := []string{".verify/zero.txt"}
	j, run, err := executeProveRunWait(root, id, "zero-is-refused", `sleep 3; touch "$BTS_STARTED_FILE"; `+driveCmd, ev, driveVerdict, 2, 10, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !run.Started || j == nil || !j.Passed() || len(j.EvidenceMissing) != 0 {
		t.Fatalf("a drive that waited 3s for its lane passes under a 2s timeout: %+v %+v", j, run)
	}
	rec, _ := state.LoadProveRecord(root, id)
	last := rec.Journeys["zero-is-refused"].Run.RunAt

	j, run, err = executeProveRunWait(root, id, "zero-is-refused", "sleep 30", ev, driveVerdict, 30, 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil || !run.StoppedWaiting {
		t.Fatalf("a drive stopped while waiting has no result: %+v %+v", j, run)
	}
	rec, _ = state.LoadProveRecord(root, id)
	if got := rec.Journeys["zero-is-refused"]; got.Run.RunAt != last || !got.Passed() {
		t.Errorf("prove.json keeps the last drive: %+v", got)
	}
	if !changelogHas(t, root, id, "run zero-is-refused stopped while waiting: no start signal within 1s; not recorded") {
		t.Error("the changelog says the drive was stopped while waiting")
	}
}

// A wait budget that, with the timeout and the grace, passes the agent
// harness's two hours is warned about; none is not.
func TestWaitBudgetWarning(t *testing.T) {
	if w := waitBudgetWarning(3600, 3600); !strings.Contains(w, "past the agent harness's 7200s limit") {
		t.Errorf("an hour of wait and an hour of drive is warned about: %q", w)
	}
	if w := waitBudgetWarning(0, 9000); w != "" {
		t.Errorf("no wait budget, no warning: %q", w)
	}
	if w := waitBudgetWarning(600, 900); w != "" {
		t.Errorf("a budget well inside the cap is not warned about: %q", w)
	}
}
