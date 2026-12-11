package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// verdictRecipe is a recipe directory with draft.md as body, and the
// round's verify log entries, each on the text it names.
func verdictRecipe(t *testing.T, rounds ...state.VerifyLogEntry) (root, id, dir string) {
	t.Helper()
	root, id = t.TempDir(), "r-001-verdict"
	dir = state.RecipeDir(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for i := range rounds {
		if err := state.AppendVerifyLog(root, id, &rounds[i]); err != nil {
			t.Fatal(err)
		}
	}
	return root, id, dir
}

var allDimensions = []string{"audit", "simulate", "verify"}

// hashOf is the revision of a file with text body.
func hashOf(body string) string { return state.ContentHash([]byte(body)) }

// Issue #200, item 2: while the round's document is changed, every grant
// was reported as not applying because "draft.md changed since the round
// read it", though for a grant on another document or another revision
// restoring the text would not revive it.  Each grant says its own reason;
// the ones the round's text would revive say the change, and say it as
// data (Revivable), so a reader adds what that means for it.  Before, the
// reason itself promised the revival, and revoke's message, which says
// the revocation ends it, contradicted it (the review's 200-B1).
func TestVerdict_WhileTheDocumentIsChangedEachGrantSaysItsOwnReason(t *testing.T) {
	read := hashOf("# the text the round read\n")
	for _, missing := range []bool{false, true} {
		root, id, dir := verdictRecipe(t, state.VerifyLogEntry{
			Iteration: 1, Doc: "draft.md", DocHash: read, Major: 1, FullPass: true, Dimensions: allDimensions, Status: "continue"})
		writeHashed(t, filepath.Join(dir, "draft.md"), "# edited since\n")
		change := "changed since"
		if missing {
			if err := os.Remove(filepath.Join(dir, "draft.md")); err != nil {
				t.Fatal(err)
			}
			change = "is missing from"
		}

		records := []state.OverrideRecord{
			{Gate: "verification_not_passed", Doc: "wireframe.md", DocHash: "sha256:w", Reason: "r"},
			{Gate: "full_pass_before_final", Doc: "draft.md", DocHash: "sha256:other", Reason: "r"},
			{Gate: "replicated_clean_pass", Doc: "draft.md", DocHash: read, Reason: "r"},
			// Unpinned, from an older ledger: the round's text revives it too.
			{Gate: "convergence_budget", Doc: "draft.md", Reason: "r"},
		}
		judge := NewOverrideJudge(root, id)
		for i, want := range []string{
			"granted on wireframe.md, while the gate reads draft.md",
			"granted on a revision of draft.md other than the one the gate judges",
			change,
			change,
		} {
			applies, why, revivable := judge.Verdict(records, i)
			if applies || !strings.Contains(why, want) || revivable != (i >= 2) {
				t.Errorf("missing=%v record %d: want %q, revivable %v; got applies=%v revivable=%v %q", missing, i, want, i >= 2, applies, revivable, why)
			}
			if i < 2 && strings.Contains(why, change) {
				t.Errorf("missing=%v record %d: restoring the text would not revive it, so the change is not its reason: %q", missing, i, why)
			}
			if strings.Contains(why, "applies again") {
				t.Errorf("missing=%v record %d: the reason states why, and the revival is data: %q", missing, i, why)
			}
		}
	}
}

// Issue #200's review, 200-S1: the revert shape of #193.  A delta round
// read edited text B, and the document was reverted to A, its last full
// pass.  A grant pinned to B would apply with B back, but rule 3 then
// blocks DONE on draft.md, so it is not revivable: its reason says the
// full round is the way on, as grant's refusal does.
func TestVerdict_TheRevertShapePromisesNoRevival(t *testing.T) {
	a, b := hashOf("# Draft A\n"), hashOf("# Draft B\n")
	root, id, dir := verdictRecipe(t,
		state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocHash: a, Major: 1, FullPass: true, Dimensions: allDimensions, Status: "continue"},
		state.VerifyLogEntry{Iteration: 2, Doc: "draft.md", DocHash: b, Major: 1, Dimensions: []string{"verify"}, Status: "continue"})
	writeHashed(t, filepath.Join(dir, "draft.md"), "# Draft A\n")
	if s := SubjectOf(root, id, "verification_not_passed"); !s.Changed || s.Rev != b || RoundTextRestorable(root, id, s) {
		t.Fatalf("the fixture is the revert shape: round 2's text B, not restorable, file at A; got %+v", s)
	}

	records := []state.OverrideRecord{{Gate: "verification_not_passed", Doc: "draft.md", DocHash: b, Reason: "r"}}
	applies, why, revivable := NewOverrideJudge(root, id).Verdict(records, 0)
	if applies || revivable || !strings.Contains(why, "changed since") || !strings.Contains(why, "full verify round") {
		t.Fatalf("with B back rule 3 blocks DONE, so the grant is not revivable and the full round is the way on; got applies=%v revivable=%v %q", applies, revivable, why)
	}
	view := StaleOverride{OverrideRecord: records[0], Why: why, Revivable: revivable}
	if strings.Contains(view.Explanation(), "applies again") {
		t.Errorf("the reports must not promise a revival that lands on rule 3: %q", view.Explanation())
	}
}

// StaleOverride.Explanation is what the reports print: the reason, and
// for a revivable grant, that it applies again with the round's text back.
func TestStaleOverride_ExplanationSaysARevivableGrantAppliesAgain(t *testing.T) {
	s := StaleOverride{Why: "draft.md changed since the verify round the gate judges read it"}
	if got := s.Explanation(); got != s.Why {
		t.Errorf("a grant that is not revivable gives its reason alone, got %q", got)
	}
	s.Revivable = true
	if got := s.Explanation(); !strings.HasPrefix(got, s.Why) || !strings.Contains(got, "it applies again once the text the round read is back") {
		t.Errorf("a revivable grant says it applies again with the round's text back, got %q", got)
	}
}
