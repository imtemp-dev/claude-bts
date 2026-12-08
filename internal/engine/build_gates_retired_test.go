package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #28: a falsifier whose test is gone for good, retired with the
// user's reason, is skipped by every falsifier gate, and a gate that fails
// on another invariant names it, so a retirement is never invisible.
func TestBuildGates_SkipARetiredFalsifier(t *testing.T) {
	gone := &state.Falsifier{
		Command: "t1", Red: run(1, "old"), Green: run(0, "old"),
		Retired: &state.Retirement{Reason: "the feature was removed", Phase: "complete", Command: "t1"},
	}
	gone.Green.NoTests = "jest: Tests: 14 skipped, 14 total"
	kept := func() *state.Falsifier {
		return &state.Falsifier{Command: "t2", Red: run(1, "h1"), Green: run(0, "h1"),
			Mutation: &state.MutationRun{Command: "t2", ExitCode: 1, Matched: true, BaseHash: "h1"}}
	}
	ids := []string{"INV-001", "INV-002"}

	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{"INV-001": gone, "INV-002": kept()}}
	for name, got := range map[string]string{
		"falsifiers_red":          CheckFalsifiersRed(ev, ids, "h1", "r-1"),
		"carried_green":           CheckCarriedGreen(ev, ids, "h1", "r-1"),
		"falsifiers_green":        CheckFalsifiersGreen(ev, ids, "h1", "r-1"),
		"falsifiers_able_to_fail": CheckFalsifiersAbleToFail(ev, ids, "h1", "r-1"),
	} {
		if got != "" {
			t.Errorf("%s must skip a retired falsifier (stale, no mutation, ran no test): %q", name, got)
		}
	}

	// Another invariant fails: the message names the retired one too.
	broken := kept()
	broken.Red, broken.Green, broken.Mutation = run(0, "h1"), run(1, "h1"), nil
	ev.Falsifiers["INV-002"] = broken
	for name, got := range map[string]string{
		"falsifiers_red":          CheckFalsifiersRed(ev, ids, "h1", "r-1"),
		"carried_green":           CheckCarriedGreen(ev, ids, "h1", "r-1"),
		"falsifiers_green":        CheckFalsifiersGreen(ev, ids, "h1", "r-1"),
		"falsifiers_able_to_fail": CheckFalsifiersAbleToFail(ev, ids, "h1", "r-1"),
	} {
		if !strings.Contains(got, "INV-002") {
			t.Errorf("%s must still fail on INV-002: %q", name, got)
		}
		if !strings.HasSuffix(got, "Retired, so not checked: INV-001.") {
			t.Errorf("%s must name the retired INV-001 at its end: %q", name, got)
		}
	}

	if got := RetiredInvariants(ev); len(got) != 1 || got[0] != "INV-001" {
		t.Errorf("RetiredInvariants = %v, want [INV-001]", got)
	}
}

// A retired falsifier's prompt-only mutation asks for no journey: the
// invariant is no longer claimed.
func TestPromptGuardedInvariants_SkipsARetiredFalsifier(t *testing.T) {
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t1", Mutation: &state.MutationRun{Files: []string{"skills/a/SKILL.md"}},
			Retired: &state.Retirement{Reason: "the skill was removed"}},
		"INV-002": {Command: "t2", Mutation: &state.MutationRun{Files: []string{"skills/b/SKILL.md"}}},
	}}
	if got := PromptGuardedInvariants(ev); len(got) != 1 || got[0] != "INV-002" {
		t.Errorf("PromptGuardedInvariants = %v, want [INV-002]", got)
	}
}

func TestRenderFalsifierTable_ARetiredFalsifierSaysSo(t *testing.T) {
	domain := writeDomainMd(t, "## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n| INV-001 | one issue per PR | relay |\n")
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "pytest tests/test_relay.py::test_one_issue", Retired: &state.Retirement{Reason: "relay\nwas removed"}},
	}}
	table, err := RenderFalsifierTable(ev, domain)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(table, "| INV-001 | (retired: relay was removed) | `pytest tests/test_relay.py::test_one_issue` |") {
		t.Errorf("the Test cell names the retirement and the command stays:\n%s", table)
	}
}
