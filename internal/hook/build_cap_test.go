package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// buildCappedFixture is a build recipe ready for DONE but for its review:
// three rounds on final.md, each with the same two majors in the ledger,
// the third stopped by verify.max_rounds=3 when capped, else still
// running.  citeDomain records the rounds reading domain.md beside it.
func buildCappedFixture(t *testing.T, capped, citeDomain bool) (root, id, hFinal string, findings []string) {
	t.Helper()
	root, id = setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	var cited map[string]string
	if citeDomain {
		h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "domain.md"))
		cited = map[string]string{"domain.md": h}
	}
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte("verify:\n  max_iterations: 0\n  max_rounds: 3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	hFinal = writeAndHash(t, filepath.Join(state.RecipeDir(root, id), "final.md"), "# Build spec\n")
	for i := 1; i <= 3; i++ {
		e := &state.VerifyLogEntry{Iteration: i, Doc: "final.md", Major: 2, FullPass: i == 1, DocHash: hFinal,
			Dimensions: []string{"verify"}, CitedHashes: cited, Status: "continue"}
		if capped && i == 3 {
			e.Status, e.FailedBy, e.RoundCap = "failed", state.FailedByRoundCap, 3
		}
		if _, err := state.SyncFindings(root, id, e, []state.ReportedFinding{
			{Severity: "major", Title: "retry bound unstated", Anchor: "retry"},
			{Severity: "major", Title: "lock order unstated", Anchor: "lock"},
		}, 0); err != nil {
			t.Fatal(err)
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	states, err := state.LoadFindings(root, id, "final.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range states {
		findings = append(findings, st.ID)
	}
	return root, id, hFinal, findings
}

// grantReview records build_review_clean's grant as the order prints it.
func grantReview(t *testing.T, root, id, hash string, findings []string) {
	t.Helper()
	if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: "build_review_clean", Doc: "final.md", DocHash: hash,
		Findings: findings, Reason: "the round cap stopped final.md's review at round 3"}); err != nil {
		t.Fatal(err)
	}
}

// Issue #209: a build recipe whose review of final.md stopped at the round
// cap had no exit: build_review_clean held DONE on the open majors and
// took no override, and the advice (move the findings into final.md,
// start implementing) was refused at each step.  DONE's block is now the
// stop's order, with the grant on the text the last round read; granted,
// the turn may end, DONE passes and records the grant, and implementing
// starts there.
func TestBuildDone_ACappedReviewGoesOnUnderTheGrant(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, true, false)
	out := buildDone(t, root)
	grant := "bts recipe override grant " + id + " --gate build_review_clean"
	for _, f := range findings {
		grant += " --finding " + f
	}
	grant += " --reason \"the round cap stopped final.md's review at round 3\""
	if out.Decision != "block" || !strings.Contains(out.Reason, "DONE is held by build_review_clean") || !strings.Contains(out.Reason, grant) {
		t.Fatalf("DONE at the cap must give the order with the grant %q, got %q:\n%s", grant, out.Decision, out.Reason)
	}
	if strings.Contains(out.Reason, "start implementing") || strings.Contains(out.Reason, "Known Uncertainties") {
		t.Errorf("the order neither edits final.md nor implements before DONE:\n%s", out.Reason)
	}
	if blind := blindStop(t, root); blind.Decision != "block" || !strings.Contains(blind.Reason, grant) {
		t.Errorf("before the grant the turn does not end silently, and names the grant:\n%s", blind.Reason)
	}

	grantReview(t, root, id, h, findings)
	if blind := blindStop(t, root); blind.Decision == "block" {
		t.Errorf("with the decision recorded the turn may end, blocked with:\n%s", blind.Reason)
	}
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("under the grant DONE passes, blocked with:\n%s", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
		t.Fatalf("DONE moves the recipe to finalize, got %s", r.Phase)
	}
	passed, _ := rawPhaseEntry(t, root, id, "finalize")["passed"].(map[string]any)
	refs, _ := passed["overrides"].([]any)
	if ref, _ := first(refs).(map[string]any); len(refs) != 1 || ref["gate"] != "build_review_clean" || ref["doc_hash"] != h {
		t.Errorf("the finalize entry records DONE build passed under the grant, got %v", passed)
	}
}

// The usual way to the cap: the full review left majors, final.md was
// fixed, and the delta reviews of the fix found majors again.  final.md
// is then the text the last round read but not the text a clean review
// covers; the grant on the last round's text covers that too, since it
// is what the review gate decides on, and DONE passes.
func TestBuildDone_ACappedDeltaReviewOfAFixGoesOnUnderTheGrant(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte("verify:\n  max_iterations: 0\n  max_rounds: 3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(state.RecipeDir(root, id), "final.md")
	h1 := writeAndHash(t, final, "# Build spec\n")
	if err := state.SaveVerifySnapshot(root, id, final); err != nil {
		t.Fatal(err)
	}
	h2 := writeAndHash(t, final, "# Build spec, fixed after round 1\n")
	for i, h := range []string{h1, h2, h2} {
		e := &state.VerifyLogEntry{Iteration: i + 1, Doc: "final.md", Major: 2, FullPass: i == 0, DocHash: h,
			Dimensions: []string{"verify"}, Status: "continue"}
		if i == 2 {
			e.Status, e.FailedBy, e.RoundCap = "failed", state.FailedByRoundCap, 3
		}
		if _, err := state.SyncFindings(root, id, e, []state.ReportedFinding{{Severity: "major", Title: "retry bound unstated", Anchor: "retry"}}, 0); err != nil {
			t.Fatal(err)
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "bts recipe override grant "+id+" --gate build_review_clean") {
		t.Fatalf("the order names the grant on the text round 3 read, got %q:\n%s", out.Decision, out.Reason)
	}
	states, _ := state.LoadFindings(root, id, "final.md")
	var ids []string
	for _, st := range states {
		ids = append(ids, st.ID)
	}
	grantReview(t, root, id, h2, ids)
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("under the grant on the text round 3 read DONE passes, blocked with:\n%s", out.Reason)
	}
}

func first(xs []any) any {
	if len(xs) == 0 {
		return nil
	}
	return xs[0]
}

// The grant is pinned to the text the last round read: final.md edited
// after it is held again, with the order's ways out.
func TestBuildDone_AnEditAfterTheGrantIsHeldAgain(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, true, false)
	grantReview(t, root, id, h, findings)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# Build spec, edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out := buildDone(t, root)
	if out.Decision != "block" {
		t.Fatal("a grant on the text round 3 read must not carry DONE past an edit made after it")
	}
	if !strings.Contains(out.Reason, "No override can apply to round 3 now: final.md changed since") ||
		strings.Contains(out.Reason, "bts recipe override grant") {
		t.Errorf("the order names why no grant applies and the way out, not a grant:\n%s", out.Reason)
	}
	// 209-N4: the grant made on that text applies again once it is back,
	// and a round on the edit need not be a full one.
	for _, want := range []string{"already granted on round 3's text applies again once that text is back",
		"a delta review of the changes will do", "logged as one more failed round"} {
		if !strings.Contains(out.Reason, want) {
			t.Errorf("the order must say %q:\n%s", want, out.Reason)
		}
	}
}

// The grant excuses what the review found on final.md's text; a document
// the review read beside it, edited since, still holds DONE.
func TestBuildDone_TheGrantDoesNotCoverACitedDocumentEditedSince(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, true, true)
	grantReview(t, root, id, h, findings)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "domain.md"), []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | one issue per PR | relay |\n| INV-002 | never post with the user token | relay |\n\nEdited after the review.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "final.md's review read domain.md, which changed after it") {
		t.Fatalf("an edit to domain.md after the review must still hold DONE, got %q: %s", out.Decision, out.Reason)
	}
}

// Outside a stop, the gate keeps its own advice and names no grant: the
// exit is the stop's, as the owner decided.
func TestBuildDone_OutsideTheCapTheReviewBlockNamesNoGrant(t *testing.T) {
	root, _, _, _ := buildCappedFixture(t, false, false)
	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "found 0 critical and 2 major") {
		t.Fatalf("the review's own block, got %q: %s", out.Decision, out.Reason)
	}
	if strings.Contains(out.Reason, "override grant") {
		t.Errorf("outside the cap no grant is offered:\n%s", out.Reason)
	}
}
