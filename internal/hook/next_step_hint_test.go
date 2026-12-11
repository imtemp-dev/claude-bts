package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #101: the hint was keyed to the phase, so a build recipe
// heard "Run /bts-falsify" through steps 9 to 13 (four times on
// swift-eagle after its falsifiers were recorded), and in the test phase
// the hint skipped Step 5.2 and sent the agent to drive the app before any
// adversary had reported.

func hintFor(t *testing.T, root, id string) string {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return nextStepHint(root, r)
}

func TestNextStepHint_BuildTailNamesTheFirstUnmetGate(t *testing.T) {
	root, id := setupBuildRoot(t)
	if h := hintFor(t, root, id); !strings.Contains(h, "/bts-falsify") {
		t.Fatalf("no falsifier recorded yet: falsify is next, got %q", h)
	}

	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	if h := hintFor(t, root, id); strings.Contains(h, "/bts-falsify") || !strings.Contains(h, "build_review_clean") {
		t.Fatalf("falsifiers recorded, final.md unreviewed: the review is next, got %q", h)
	}

	_ = os.Remove(filepath.Join(state.RecipeDir(root, id), "final.md"))
	if h := hintFor(t, root, id); !strings.Contains(h, "Write final.md") {
		t.Fatalf("no final.md: writing it is next, got %q", h)
	}

	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# Build spec\n"), 0644)
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Status: "continue"},
	})
	if h := hintFor(t, root, id); !strings.Contains(h, "output the DONE marker") || strings.Contains(h, "bts>") {
		t.Fatalf("every gate holds: DONE is next, named without its tags (#204), got %q", h)
	}
}

// Trial problem #123: a binary upgraded mid-recipe brought the
// scope_coverage gate to cool-crow's r-005, whose held templates do not
// describe final.md § 6.  The gate's message says how to write it, but the
// hint cut the message at its first sentence, so the NEXT line the model
// read at SessionStart was only "final.md has no Scope coverage section."
// (11-07 19:46Z).
func TestNextStepHint_CarriesTheGatesWholeInstruction(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "scope.md"),
		[]byte("## In Scope\n\n1. One issue per PR.\n2. Never post as the user.\n\n## Out of Scope\n"), 0644)
	h := hintFor(t, root, id)
	if !strings.Contains(h, "DONE gate scope_coverage") || !strings.Contains(h, "| Scope item | Held by |") || !strings.Contains(h, "| 1 | INV-001") {
		t.Fatalf("the hint must carry how to write the section, with an example row, got %q", h)
	}
}

func TestNextStepHint_TestPhaseFollowsTheResumeTable(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	r, _ := state.LoadRecipeState(root, id)
	r.Phase = "test"
	_ = state.SaveRecipeState(root, r)
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts"}`), 0644)

	if h := hintFor(t, root, id); !strings.Contains(h, "Step 5.2") {
		t.Fatalf("no mutation recorded: Step 5.2 comes before the interrogate, got %q", h)
	}

	ev, _ := state.LoadBuildEvidence(root, id)
	for _, inv := range []string{"INV-001", "INV-002"} {
		ev.Falsifiers[inv].Mutation = &state.MutationRun{Files: []string{"src/relay.py"}, ExitCode: 1, Matched: true}
	}
	_ = state.SaveBuildEvidence(root, id, ev)

	_ = os.WriteFile(filepath.Join(dir, "interrogate.json"), []byte(`{"round":1,"prepared_at":"2026-11-06T03:15:08Z"}`), 0644)
	if h := hintFor(t, root, id); !strings.Contains(h, "finish the interrogate") || strings.Contains(h, "drive the app") {
		t.Fatalf("prepared, not verified: the interrogate is not done, got %q", h)
	}

	_ = os.WriteFile(filepath.Join(dir, "interrogate.json"), []byte(`{"round":1,"prepared_at":"2026-11-06T03:15:08Z","verified_at":"2026-11-06T03:40:54Z"}`), 0644)
	if h := hintFor(t, root, id); !strings.Contains(h, "drive the app") {
		t.Fatalf("interrogate verified: driving the app is next, got %q", h)
	}

	// `bts prove plan` writes prove.json before any drive: neat-wolf heard
	// "run code review" while its drive was still running.
	if err := state.SaveProveRecord(root, id, &state.ProveRecord{Journeys: map[string]*state.Journey{"review": {}}}); err != nil {
		t.Fatal(err)
	}
	if h := hintFor(t, root, id); strings.Contains(h, "code review") || !strings.Contains(h, "prove stage") {
		t.Fatalf("a planned journey not yet driven: the prove stage is not done, got %q", h)
	}
	if err := state.SaveProveRecord(root, id, &state.ProveRecord{Journeys: map[string]*state.Journey{
		"review": {Deferred: &state.Deferral{Reason: "needs production", Owner: "jongyoon"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if h := hintFor(t, root, id); !strings.Contains(h, "code review") {
		t.Fatalf("every journey driven or deferred: code review is next, got %q", h)
	}
}

// bts #29: a spec loop the round cap stopped is not resumed by assessing
// the draft again.  The hint is the stop's summary, until the owner lifts
// the cap.
func TestNextStepHint_AStoppedLoopHintsItsRemedy(t *testing.T) {
	root, id := setupStopRoot(t)
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 6, Major: 1, Doc: "draft.md", Status: "failed", RoundCap: 6, FailedBy: state.FailedByRoundCap,
			DocHash: writeCappedDraft(t, root, id), FullPass: true},
	})
	if h := hintFor(t, root, id); !strings.Contains(h, "stopped at the round cap") || strings.Contains(h, "/bts-assess") {
		t.Fatalf("a capped loop: want the stop's summary, got %q", h)
	}
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte("verify:\n  max_rounds: 0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if h := hintFor(t, root, id); !strings.Contains(h, "/bts-assess") {
		t.Fatalf("the cap lifted: the loop resumes, got %q", h)
	}
}
