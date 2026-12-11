package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// buildStoppedOn is a build recipe whose review of final.md logged three
// rounds with two majors, the third failed by failedBy ("" leaves it
// running).  ledger records the findings in the ledger as well.
func buildStoppedOn(t *testing.T, failedBy string, ledger bool) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-stop"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(t, root, 3)
	h := writeHashed(t, filepath.Join(dir, "final.md"), "# final.md\n\nText.\n")
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "build", Phase: "falsify"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		e := &state.VerifyLogEntry{Iteration: i, Major: 2, Doc: "final.md", FullPass: i == 1, DocHash: h,
			Dimensions: []string{"verify"}, Status: "continue"}
		if i == 3 {
			switch failedBy {
			case state.FailedByRoundCap:
				e.Status, e.FailedBy, e.RoundCap = "failed", failedBy, 3
			case state.FailedByConvergence:
				e.Status, e.FailedBy, e.Budget = "failed", failedBy, 2
			}
		}
		if ledger {
			if _, err := state.SyncFindings(root, id, e, []state.ReportedFinding{
				{Severity: "major", Title: "retry bound unstated", Anchor: "retry"},
				{Severity: "major", Title: "lock order unstated", Anchor: "lock"},
			}, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	return root, id
}

// grantFinal records build_review_clean on final.md as it is now.
func grantFinal(t *testing.T, root, id string) {
	t.Helper()
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: "build_review_clean", Doc: "final.md", DocHash: h,
		Reason: "decided"}); err != nil {
		t.Fatal(err)
	}
}

// Issue #209's review, 209-S5: the cap does not refuse a round; it logs
// it failed.  The fix order says so.
func TestLoopStop_TheFixOrderSaysTheCapLogsTheRoundFailed(t *testing.T) {
	root, id := cappedOn(t, "fix", "fix-spec.md")
	remedy := readStop(t, root, id).Remedy()
	if !strings.Contains(remedy, "logged past the cap as one more failed round") || strings.Contains(remedy, "which the cap refuses") {
		t.Errorf("the fix order must say a full round is logged past the cap, not refused:\n%s", remedy)
	}
}

// 209-S6: with no finding in the ledger to name, the grant names none and
// the order does not send the user to an empty ledger.
func TestLoopStop_ABuildStopWithNoLedgerSaysWhereTheFindingsAre(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByRoundCap, false)
	remedy := readStop(t, root, id).Remedy()
	for _, want := range []string{"--gate build_review_clean --no-findings", "so the grant names none",
		"the findings ledger holds none on final.md to name, so they are what round 3's verification.md reported"} {
		if !strings.Contains(remedy, want) {
			t.Errorf("want %q in:\n%s", want, remedy)
		}
	}
	if strings.Contains(remedy, "stay open in the findings ledger") {
		t.Errorf("the ledger holds nothing to list:\n%s", remedy)
	}
}

// The grant names the findings still open; one dismissed since is not
// excused, since nothing is owed on it.
func TestLoopStop_TheBuildGrantNamesOnlyOpenFindings(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByRoundCap, true)
	states, err := state.LoadFindings(root, id, "final.md")
	if err != nil || len(states) != 2 {
		t.Fatalf("two findings in the ledger, got %d (%v)", len(states), err)
	}
	if err := state.DismissFinding(root, id, states[0].ID, "not a defect"); err != nil {
		t.Fatal(err)
	}
	remedy := readStop(t, root, id).Remedy()
	if strings.Contains(remedy, "--finding "+states[0].ID) || !strings.Contains(remedy, "--finding "+states[1].ID) {
		t.Errorf("the grant names %s only:\n%s", states[1].ID, remedy)
	}
}

// After the grant the one-line summary says it is recorded and what is
// left: at the cap, telling the user nobody approved it; at the budget,
// whose grant carries the user's answer, the marker alone.
func TestLoopStop_TheBuildSummaryAfterTheGrant(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByRoundCap, true)
	grantFinal(t, root, id)
	if got := readStop(t, root, id).Summary(); !strings.Contains(got, "recorded: build_review_clean") || !strings.Contains(got, "nobody approved it") {
		t.Errorf("at the cap: %s", got)
	}
	root, id = buildStoppedOn(t, state.FailedByConvergence, true)
	grantFinal(t, root, id)
	s := readStop(t, root, id)
	if got := s.Summary(); !strings.Contains(got, "recorded: build_review_clean.  Left: the DONE marker") {
		t.Errorf("at the budget: %s", got)
	}
	if remedy := s.Remedy(); len(printedGrants(remedy)) != 0 || !strings.Contains(remedy, "The decision to finish with final.md's findings open is recorded") {
		t.Errorf("granted on the user's answer, the order names no grant again:\n%s", remedy)
	}
}

// At the budget with final.md edited since the round (the user chose to
// fix, say), the order does not tell the session to leave final.md as the
// round read it: no override applies to that round now, and it says why
// and the way back.
func TestLoopStop_TheBudgetOrderOnAnEditedFinalMd(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByConvergence, true)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# final.md\n\nFixed.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remedy := readStop(t, root, id).Remedy()
	if strings.Contains(remedy, "leave final.md as round 3 read it") || !strings.Contains(remedy, "No override can apply to round 3 now") {
		t.Errorf("an edited final.md takes no grant on round 3, and the order says so:\n%s", remedy)
	}
}

// An express recipe's DONE reads build_verify_clean, not the review's
// rounds: a stopped round on its final.md gives no order to grant
// build_review_clean, which grant would refuse.
func TestLoopStop_AnExpressRecipesStopGrantsNothing(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByRoundCap, true)
	r, _ := state.LoadRecipeState(root, id)
	r.Mode = state.ModeExpress
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if s := readStop(t, root, id); s.BuildReview() || len(printedGrants(s.Remedy())) != 0 {
		t.Errorf("an express recipe's stop is not the review's order:\n%s", s.Remedy())
	}
}

// 209-S2 and S3: build_review_clean takes an override only where DONE
// reads one: final.md's review stopped, by the cap or the budget, on a
// build recipe that is not express.
func TestOverridePin_BuildReviewCleanOnlyAtAStop(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T) (root, id string)
		refuse string
	}{
		{"running", func(t *testing.T) (string, string) { return buildStoppedOn(t, "", true) }, "final.md's review is not stopped"},
		{"lifted", func(t *testing.T) (string, string) {
			root, id := buildStoppedOn(t, state.FailedByRoundCap, true)
			writeSettings(t, root, 6)
			return root, id
		}, "verify.max_rounds is now 6"},
		{"express", func(t *testing.T) (string, string) {
			root, id := buildStoppedOn(t, state.FailedByRoundCap, true)
			r, _ := state.LoadRecipeState(root, id)
			r.Mode = state.ModeExpress
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}
			return root, id
		}, "an express build recipe's DONE reads build_verify_clean"},
		{"cap", func(t *testing.T) (string, string) { return buildStoppedOn(t, state.FailedByRoundCap, true) }, ""},
		{"budget", func(t *testing.T) (string, string) { return buildStoppedOn(t, state.FailedByConvergence, true) }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, id := tc.setup(t)
			_, err := OverridePin(root, id, "build_review_clean")
			switch {
			case tc.refuse == "" && err != nil:
				t.Errorf("a stopped review takes the grant, refused: %v", err)
			case tc.refuse != "" && (err == nil || !strings.Contains(err.Error(), tc.refuse)):
				t.Errorf("want a refusal saying %q, got %v", tc.refuse, err)
			}
		})
	}
}

// A log whose rounds name no document holds no review of final.md, so
// nothing is there to pin a grant to.
func TestOverridePin_BuildReviewCleanReadsOnlyFinalMdsRounds(t *testing.T) {
	root, id := buildStoppedOn(t, state.FailedByRoundCap, false)
	entries, _ := state.ReadVerifyLog(root, id)
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "verify-log.jsonl")); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		e.Doc, e.DocHash = "", ""
		if err := state.AppendVerifyLog(root, id, &e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := OverridePin(root, id, "build_review_clean"); err == nil || !strings.Contains(err.Error(), "no review of final.md is recorded") {
		t.Errorf("an unscoped log is no review of final.md, got %v", err)
	}
}
