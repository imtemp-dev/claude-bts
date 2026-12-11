package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #224: after #191, these gates still read a run the timeout killed as
// a plain exit 137 or as a failure.  Each names it as timed out now, and
// the run still does not pass.

func timedOutRun(cmd, hash string) *state.CommandRun {
	return &state.CommandRun{Command: cmd, ExitCode: 137, TimedOut: true, CodeHash: hash}
}

func TestGeneratedGate_ATimeoutIsReportedAsOne(t *testing.T) {
	g := &state.GeneratedRun{Runs: []*state.CommandRun{timedOutRun("make gen", "h1")}}
	got := generatedFailure(g)
	if !strings.Contains(got, `"make gen" timed out (killed while still running)`) || strings.Contains(got, "exited 137") {
		t.Errorf("a generator the timeout killed must read as timed out: %q", got)
	}
	if got := generatedFailure(&state.GeneratedRun{Runs: []*state.CommandRun{{Command: "make gen", ExitCode: 2}}}); !strings.Contains(got, `"make gen" exited 2`) {
		t.Errorf("a generator that failed reads as before: %q", got)
	}
}

func TestAppProven_ATimedOutDriveIsReportedAsOne(t *testing.T) {
	rec := &state.ProveRecord{Journeys: map[string]*state.Journey{
		"slow":   {Run: timedOutRun("drive", "h1")},
		"broken": {Run: &state.CommandRun{Command: "drive", ExitCode: 1, CodeHash: "h1"}},
	}}
	got := CheckAppProven(rec, "h1", "r-1")
	if !strings.Contains(got, "slow timed out (killed while still running)") || !strings.Contains(got, "--timeout") {
		t.Errorf("a drive the timeout killed must read as timed out, with a larger --timeout offered: %q", got)
	}
	if !strings.Contains(got, "broken failed") || strings.Contains(got, "slow, broken") || strings.Contains(got, "broken, slow failed") {
		t.Errorf("only the drive that failed reads as failed: %q", got)
	}
}

func TestAbleToFail_ATimedOutMutationIsReportedAsOne(t *testing.T) {
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t1", Mutation: &state.MutationRun{Command: "t1", ExitCode: 137, TimedOut: true, BaseHash: "h1"}},
		"INV-002": {Command: "t2", Mutation: &state.MutationRun{Command: "t2", ExitCode: 0, BaseHash: "h1"}},
	}}
	got := CheckFalsifiersAbleToFail(ev, []string{"INV-001", "INV-002"}, "h1", "r-1")
	if !strings.Contains(got, "the mutation run for INV-001 timed out (killed while still running)") {
		t.Errorf("a mutation the timeout killed must read as timed out: %q", got)
	}
	if strings.Contains(got, "INV-001, INV-002") || !strings.Contains(got, "for INV-002, so it does not test that invariant yet") {
		t.Errorf("only the mutation that survived reads as not testing the invariant: %q", got)
	}
}

// The gate around a generator the timeout stopped says it did not finish,
// not to fix the generator.
func TestGeneratedCurrent_ATimeoutIsNotAFaultyGenerator(t *testing.T) {
	g := &state.GeneratedRun{Runs: []*state.CommandRun{timedOutRun("make gen", "h1")}, Files: []string{"api.json"}}
	got := CheckGeneratedCurrent(g, []GenerateRow{{Path: "api.json", Command: "make gen"}}, "h1", nil, "", "r-1")
	if !strings.Contains(got, "did not finish") || strings.Contains(got, "Fix the generator") {
		t.Errorf("a generator the timeout stopped must not read as faulty: %q", got)
	}
}
