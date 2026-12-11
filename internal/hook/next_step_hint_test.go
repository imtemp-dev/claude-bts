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

// bts #299: Step 5.2 is done when gate falsifiers_able_to_fail holds but
// for the runs the code changed after, which the Completion step reruns.
// A run that placed its patch before bts #268, survived, timed out or ran
// a command since repointed shows nothing about its falsifier, so the hint
// stays at Step 5.2, names why, and names the rerun.
func TestNextStepHint_Step52NamesEachRunThatShowsNothing(t *testing.T) {
	// INV-002's run is killed, on code that changed since: not a gap.
	killed := func(inv string) *state.MutationRun {
		return &state.MutationRun{Command: "pytest -k " + inv, ExitCode: 1, Matched: true, BaseHash: "older code"}
	}
	// recipe sets INV-001's and INV-002's runs; hint reads the hint.
	recipe := func(t *testing.T, change func(m1, m2 *state.MutationRun)) (root, id string) {
		t.Helper()
		root, id = setupBuildRoot(t)
		gitInit(t, root)
		recordEvidence(t, root, id, 0, "INV-001", "INV-002")
		setPhase(t, root, id, "test")
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts"}`), 0644); err != nil {
			t.Fatal(err)
		}
		ev, _ := state.LoadBuildEvidence(root, id)
		for _, inv := range []string{"INV-001", "INV-002"} {
			ev.Falsifiers[inv].Mutation = killed(inv)
		}
		change(ev.Falsifiers["INV-001"].Mutation, ev.Falsifiers["INV-002"].Mutation)
		if err := state.SaveBuildEvidence(root, id, ev); err != nil {
			t.Fatal(err)
		}
		return root, id
	}
	hint := func(t *testing.T, change func(m *state.MutationRun)) (string, string) {
		t.Helper()
		root, id := recipe(t, func(m1, _ *state.MutationRun) { change(m1) })
		return hintFor(t, root, id), id
	}
	tail := func(id string) string {
		return "; break a guard with `bts falsifier mutate " + id + " --inv <id> --patch <file> --expect \"<its test id>\"`, " +
			"or rerun the stored mutations with `bts falsifier mutate " + id + " --rerun`)"
	}
	placedWhy := "the mutation run for INV-001 placed its patch with less context (git apply -C1 or -C0, before bts #268), " +
		"so it may have broken other lines than the guard: rerun it, and where the rerun refuses the patch, break the guard again in a new one"
	survivedWhy := func(inv string) string {
		return "the falsifier did not fail in its own test with the guard broken for " + inv + ", so it does not test that invariant yet: " +
			"make its test assert the invariant's outcome and run `bts falsifier check`, then mutate it again"
	}
	for _, c := range []struct {
		name   string
		change func(m *state.MutationRun)
		why    string
	}{
		{"placed before bts #268", func(m *state.MutationRun) { m.AppliedWith = "-C1" }, placedWhy},
		{"survived", func(m *state.MutationRun) { m.ExitCode = 0 }, survivedWhy("INV-001")},
		{"timed out", func(m *state.MutationRun) { m.TimedOut = true },
			"the mutation run for INV-001 " + state.TimedOutText + ", so it shows nothing yet: rerun it with a larger --timeout if it needs one"},
		{"repointed since", func(m *state.MutationRun) { m.Command = "pytest -k old_name" },
			"the falsifier's command changed after the mutation runs for INV-001"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, id := hint(t, c.change)
			want := "next: show each falsifier can fail (Step 5.2): " + c.why + tail(id)
			if !strings.Contains(h, want) || strings.Contains(h, "INV-002") {
				t.Errorf("want %q, and no word of INV-002, whose run only predates the code, got %q", want, h)
			}
		})
	}
	// Two kinds of gap: each is named, in the gate's order.
	root, id := recipe(t, func(m1, m2 *state.MutationRun) { m1.AppliedWith, m2.ExitCode = "-C1", 0 })
	if want := "next: show each falsifier can fail (Step 5.2): " + survivedWhy("INV-002") + "; " + placedWhy + tail(id); !strings.Contains(hintFor(t, root, id), want) {
		t.Errorf("want %q, got %q", want, hintFor(t, root, id))
	}
	// Runs the code changed after only: Step 5.2 is done, and the prove
	// stage is next.
	if h, _ := hint(t, func(*state.MutationRun) {}); strings.Contains(h, "Step 5.2") || !strings.Contains(h, "next: run the prove stage") {
		t.Errorf("killed runs on older code leave Step 5.2 done, got %q", h)
	}
	// With nothing left for Step 5.2, an override of its gate carried the
	// hint past nothing, so the hint does not name it.
	root, id = recipe(t, func(*state.MutationRun, *state.MutationRun) {})
	grantCode(t, root, id, "falsifiers_able_to_fail")
	wantHint(t, root, id, "run the prove stage", "falsifiers_able_to_fail")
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
