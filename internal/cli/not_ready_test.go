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

// bts #87: two worktrees shared one simulator, and a drive ran against the
// other worktree's installed build and failed in a way that looked like an
// app bug.  bts cannot check the device before the drive holds its lane,
// so the drive checks it after, and reports a target it cannot drive by
// writing the reason to $BTS_NOT_READY_FILE: nothing is recorded, and the
// journey's last drive stands.

const notReadyDrive = `printf 'installed build is from another worktree\n' > "$BTS_NOT_READY_FILE"; exit 1`

func TestProveRun_NotReadyRecordsNothing(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused", "other"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	ev := []string{".verify/zero.txt"}
	if j, err := executeProveRun(root, id, "zero-is-refused", driveCmd, ev, driveVerdict, 30, io.Discard); err != nil || !j.Passed() {
		t.Fatalf("the first drive passes: %+v %v", j, err)
	}
	rec, _ := state.LoadProveRecord(root, id)
	last := rec.Journeys["zero-is-refused"].Run.RunAt

	j, run, err := executeProveRunWait(root, id, "zero-is-refused", notReadyDrive, ev, driveVerdict, 30, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil || !notDriven(run) || run.NotReady != "installed build is from another worktree" {
		t.Fatalf("a drive that reports the target not ready is not driven: %+v %+v", j, run)
	}
	rec, _ = state.LoadProveRecord(root, id)
	if got := rec.Journeys["zero-is-refused"]; got.Run.RunAt != last || !got.Passed() {
		t.Errorf("the journey's last drive stands: %+v", got)
	}
	if !changelogHas(t, root, id, "run zero-is-refused not driven: installed build is from another worktree; not recorded") {
		t.Error("the changelog says the drive was not driven")
	}
	if l, ok := proveRunOutcome("zero-is-refused", j, run, 30); ok || !strings.Contains(l, "not driven: installed build is from another worktree; nothing recorded in prove.json") {
		t.Errorf("the CLI line names the reason and that nothing was recorded, and fails: %q %v", l, ok)
	}
	logs := filepath.Join(state.LocalPath(root), "recipes", id)
	if data, _ := os.ReadFile(filepath.Join(logs, "prove-zero-is-refused.log")); strings.Contains(string(data), "another worktree") {
		t.Error("the standing drive's log is kept")
	}
	if _, err := os.Stat(filepath.Join(logs, "prove-zero-is-refused.not-recorded.log")); err != nil {
		t.Errorf("the not-driven run's log is kept apart: %v", err)
	}

	// A journey never driven stays undriven, even when the drive exits 0.
	if j, _, err := executeProveRunWait(root, id, "other", `echo not yet > "$BTS_NOT_READY_FILE"`, nil, driveVerdict, 30, 0, io.Discard); err != nil || j != nil {
		t.Fatalf("a reason with exit 0 is not a pass: %+v %v", j, err)
	}
	if rec, _ = state.LoadProveRecord(root, id); rec.Journeys["other"].Run != nil {
		t.Errorf("a journey never driven stays undriven: %+v", rec.Journeys["other"])
	}

	// --resume after a not-ready run still skips on the earlier pass.
	if l := proveAlready(root, id, "zero-is-refused", driveCmd, ev, driveVerdict); l == "" {
		t.Error("--resume skips the journey whose last drive passed")
	}
}

// Under run.wrap (#83) the wrapper takes the lane, and the drive inside it
// still reaches the not-ready file.
func TestProveRun_NotReadyThroughRunWrap(t *testing.T) {
	root, id := newBuildFixture(t)
	useRunWrap(t, root, "./with-lock.sh {cmd}")
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	j, run, err := executeProveRunWait(root, id, "zero-is-refused", notReadyDrive, nil, driveVerdict, 30, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil || !notDriven(run) {
		t.Errorf("the reason passes through the wrapper: %+v %+v", j, run)
	}
}

// What the timeout stopped, and an empty file, are recorded as before.
func TestProveRun_NotReadyNeedsAReasonAndAFinishedRun(t *testing.T) {
	shortGrace(t, 5*time.Second, time.Second)
	root, id := newBuildFixture(t)
	if _, err := executeProvePlan(root, id, []string{"slow"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	j, run, err := executeProveRunWait(root, id, "slow",
		`trap 'echo too late > "$BTS_NOT_READY_FILE"; exit 1' TERM; sleep 30 & wait`, nil, driveVerdict, 1, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if notDriven(run) || j == nil || !j.Run.TimedOut {
		t.Errorf("a drive the timeout stopped is recorded timed out, whatever its trap wrote: %+v %+v", j, run)
	}
	if l, ok := proveRunOutcome("slow", j, run, 1); ok || !strings.Contains(l, "TIMED OUT") || !strings.Contains(l, "it had reported the target not ready: too late") {
		t.Errorf("the timed-out line keeps the reason it wrote: %q", l)
	}
	if !changelogHas(t, root, id, "failed (after reporting the target not ready: too late)") {
		t.Error("the changelog keeps the reason")
	}
	j, run, err = executeProveRunWait(root, id, "slow", `: > "$BTS_NOT_READY_FILE"; exit 1`, nil, driveVerdict, 30, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if notDriven(run) || j == nil || j.Passed() || j.Run.ExitCode != 1 {
		t.Errorf("an empty file is no reason: the drive is recorded FAILED: %+v %+v", j, run)
	}
}

// Only prove run gets the variable; the reason is one trimmed line, cut.
func TestNotReady_OnlyProveRunGetsIt(t *testing.T) {
	t.Setenv(notReadyFileEnv, "") // a go test run as a drive inherits one
	plain, err := runShellCommandOpts(context.Background(), t.TempDir(), `printf 'file=[%s]' "$BTS_NOT_READY_FILE"`, shellOpts{StartSignal: true}, 5, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain.Output), "file=[]") {
		t.Errorf("a run without the not-ready signal (test run, falsifier, formatter) gets no variable: %s", plain.Output)
	}
	long := strings.Repeat("x", 300)
	run, err := runShellCommandOpts(context.Background(), t.TempDir(), `printf '  `+long+`  \nsecond line\n' > "$BTS_NOT_READY_FILE"`, shellOpts{NotReadySignal: true}, 5, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if run.NotReady != strings.Repeat("x", 200)+"…" {
		t.Errorf("the reason is cut to 200 characters: %q", run.NotReady)
	}
	for _, c := range []struct{ write, want string }{
		{`printf '\n  short reason  \nsecond line\n'`, "short reason"},
		{`printf 'ok\r\033[2Kspoofed\n'`, "ok[2Kspoofed"},
		{`mkfifo "$BTS_NOT_READY_FILE"`, ""},
		{`printf '   \n'`, ""},
	} {
		run, err := runShellCommandOpts(context.Background(), t.TempDir(), c.write+` > /dev/null; true`, shellOpts{NotReadySignal: true}, 5, io.Discard)
		if c.write[0] != 'm' {
			run, err = runShellCommandOpts(context.Background(), t.TempDir(), c.write+` > "$BTS_NOT_READY_FILE"`, shellOpts{NotReadySignal: true}, 5, io.Discard)
		}
		if err != nil {
			t.Fatal(err)
		}
		if run.NotReady != c.want {
			t.Errorf("%s: the reason is the first non-blank line, with no control characters, and a FIFO is no reason: %q", c.write, run.NotReady)
		}
	}
}
