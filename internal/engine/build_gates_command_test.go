package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A mutation run proves the command it ran.  Once the falsifier's command
// changes (a renamed test, `bts falsifier repoint`), that run says nothing
// about the new command, so the able-to-fail gate reads it as stale
// (trial problem #76, AGEN-56).
func TestCheckFalsifiersAbleToFail_MutationUnderAnotherCommandIsStale(t *testing.T) {
	killed := func(cmd string) *state.MutationRun {
		return &state.MutationRun{Command: cmd, ExitCode: 1, Expect: "t", Matched: true, BaseHash: "h1"}
	}
	same := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "pytest -k one_issue", Mutation: killed("pytest -k one_issue")},
	}}
	if reason := CheckFalsifiersAbleToFail(same, []string{"INV-001"}, "h1", "r-1"); reason != "" {
		t.Fatalf("a killed run under the current command on the current code meets the gate, got %q", reason)
	}
	moved := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "pytest -k one_issue", Mutation: killed("pytest -k inv_001")},
	}}
	if reason := CheckFalsifiersAbleToFail(moved, []string{"INV-001"}, "h1", "r-1"); !strings.Contains(reason, "command changed") {
		t.Fatalf("a run under another command must be stale, got %q", reason)
	}
}

// bts #268: before it, a patch that no longer applied as written was
// placed with less context (applied_with), wherever git first matched, so
// the kill it recorded may be of other lines than the guard.  Such a run
// counts for nothing, on the code it ran on too.
func TestCheckFalsifiersAbleToFail_APatchPlacedWithLessContextDoesNotCount(t *testing.T) {
	for _, with := range []string{"-C1", "-C0"} {
		ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
			"INV-001": {Command: "t", Mutation: &state.MutationRun{Command: "t", ExitCode: 1, Expect: "t", Matched: true, BaseHash: "h1", AppliedWith: with}},
			"INV-002": {Command: "u", Mutation: &state.MutationRun{Command: "u", ExitCode: 1, Expect: "u", Matched: true, BaseHash: "h1"}},
		}}
		reason := CheckFalsifiersAbleToFail(ev, []string{"INV-001", "INV-002"}, "h1", "r-1")
		if !strings.Contains(reason, "the mutation run for INV-001 placed its patch with less context") || strings.Contains(reason, "INV-002") {
			t.Errorf("%s: only INV-001's run must be refused, as placed: %q", with, reason)
		}
		// On code changed since, it is told as placed, which a rerun alone
		// may not settle.
		reason = CheckFalsifiersAbleToFail(ev, []string{"INV-001"}, "h2", "r-1")
		if !strings.Contains(reason, "the mutation run for INV-001 placed its patch with less context") {
			t.Errorf("%s: a placed run on changed code must be told as placed: %q", with, reason)
		}
	}
}
