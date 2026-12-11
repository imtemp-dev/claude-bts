package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #209: the grant the capped build review's order prints is one
// `override grant` records, pinned to the text final.md's last review
// round read; a grant on another document is refused naming final.md.
func TestOverrideGrant_BuildReviewCleanIsPinnedToFinalMdsLastRound(t *testing.T) {
	root, id := t.TempDir(), "r-001-build-cap"
	dir := state.RecipeDir(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "build", Phase: "falsify"}); err != nil {
		t.Fatal(err)
	}
	// The cap the round recorded is the one in force: a raised cap lets
	// the review run on, and grant refuses then.
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 3\n")
	for name, body := range map[string]string{"final.md": "# Build spec\n", "draft.md": "# unrelated\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	h, _, _ := state.FileContentHash(filepath.Join(dir, "final.md"))
	e := &state.VerifyLogEntry{Iteration: 3, Doc: "final.md", Major: 2, FullPass: true, DocHash: h, Dimensions: []string{"verify"},
		Status: "failed", FailedBy: state.FailedByRoundCap, RoundCap: 3}
	if _, err := state.SyncFindings(root, id, e, []state.ReportedFinding{{Severity: "major", Title: "retry bound unstated", Anchor: "retry"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendVerifyLog(root, id, e); err != nil {
		t.Fatal(err)
	}
	// A round of another document after it: the gate still judges
	// final.md's last round, not the log's last.
	hw, _, _ := state.FileContentHash(filepath.Join(dir, "draft.md"))
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", FullPass: true, DocHash: hw, Status: "converged"}); err != nil {
		t.Fatal(err)
	}
	states, _ := state.LoadFindings(root, id, "final.md")
	if len(states) != 1 {
		t.Fatalf("the ledger holds one finding on final.md, got %d", len(states))
	}
	t.Chdir(root)
	args := func(doc string) []string {
		a := []string{"recipe", "override", "grant", id, "--gate", "build_review_clean", "--finding", states[0].ID,
			"--reason", "the round cap stopped final.md's review at round 3"}
		if doc != "" {
			a = append(a, "--doc", doc)
		}
		return a
	}
	if err := runQuiet(t, recipeOverrideGrantCmd, args("draft.md")...); err == nil || !strings.Contains(err.Error(), "reads final.md") {
		t.Fatalf("the gate reads final.md, so a grant on draft.md is refused naming it; got %v", err)
	}
	if err := runQuiet(t, recipeOverrideGrantCmd, args("")...); err != nil {
		t.Fatalf("the printed grant is recorded: %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 1 || recs[0].Doc != "final.md" || recs[0].DocHash != h {
		t.Fatalf("the grant must be pinned to final.md as round 3 read it (%s), got %+v", h, recs)
	}
}
