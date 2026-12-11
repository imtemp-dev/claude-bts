package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #202: reconcile refused a round that did not converge whatever
// override was in force, while DONE's gate passes the same round under
// the same overrides.  With the round-cap order's grants recorded on the
// round DONE judges, reconcile accepts it and says why.
func TestReconcile_ARoundFinishedUnderOverridesReconciles(t *testing.T) {
	id := "r-rec-ovr"
	root, printed := capRecipe(t, id, "blueprint", "full")
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) {
		t.Fatalf("no grant recorded: want ErrNotConverged, got %v", err)
	}
	followRemedyGrantsOnly(t, root, id, printed)
	// The grants alone are not the order: DONE still holds the round on
	// final_is_verified_draft until final.md carries its open findings,
	// and reconcile asks the same.
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) ||
		!strings.Contains(err.Error(), "final.md is missing") {
		t.Fatalf("grants with no final.md: want ErrNotConverged naming final.md, got %v", err)
	}
	writeFinal(t, root, id)
	plan, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true})
	if err != nil {
		t.Fatalf("every gate the round fails is granted and final.md is written: want a plan, got %v", err)
	}
	if plan.ToPhase != "finalize" || plan.Reason != "verify round 3 of draft.md finishes with its findings open under the overrides in force" {
		t.Errorf("plan = %+v, want finalize with the overrides named as the reason", plan)
	}

	// The round named is the one DONE judges, draft.md's, not a later
	// round of another document (review R-N1).
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 9, Doc: "wireframe.md", Critical: 4, Status: "continue"}); err != nil {
		t.Fatal(err)
	}
	plan, err = reconcileRecipe(root, id, reconcileOpts{dryRun: true})
	if err != nil || plan.ToIteration != 3 || !strings.Contains(plan.Reason, "verify round 3 of draft.md") {
		t.Fatalf("a later wireframe.md round: want draft.md's round 3 named, got %+v, %v", plan, err)
	}
}

// A verify log or an override ledger that cannot be read to its end (a
// line past the reader's limit) proves nothing, so no decision to finish
// with the findings open is read from it, and reconcile's refusal stands.
func TestReconcile_AnUnreadableRecordKeepsTheRefusal(t *testing.T) {
	long := strings.Repeat("x", 1<<20+16) + "\n"
	for _, file := range []string{"verify-log.jsonl", "overrides.jsonl"} {
		t.Run(file, func(t *testing.T) {
			id := "r-rec-unreadable"
			root, printed := capRecipe(t, id, "blueprint", "full")
			followRemedyGrantsOnly(t, root, id, printed)
			writeFinal(t, root, id)
			r, _ := state.LoadRecipeState(root, id)
			if !findingsOpenUnderOverrides(root, r) {
				t.Fatal("the fixture's grants must cover the round")
			}
			f, err := os.OpenFile(filepath.Join(state.RecipeDir(root, id), file), os.O_APPEND|os.O_WRONLY, 0644)
			if err != nil {
				t.Fatal(err)
			}
			_, werr := f.WriteString(long)
			if cerr := f.Close(); werr != nil || cerr != nil {
				t.Fatal(werr, cerr)
			}
			if findingsOpenUnderOverrides(root, r) {
				t.Errorf("%s cannot be read to its end: want the refusal kept", file)
			}
		})
	}
}

// Reconcile reads the round DONE's gate judges, the spec document's own,
// as /bts-implement's spec gate does since #207 item 4: a later converged
// round of another document does not make an open draft.md converged,
// and a later open one does not hold a converged draft.md.
func TestReconcile_ReadsTheSpecDocumentsOwnRound(t *testing.T) {
	id := "r-rec-open-draft"
	root := newRecipeFixture(t, id, "verify", 0, 0, []state.VerifyLogEntry{
		{Iteration: 2, Doc: "draft.md", Major: 1, Status: "continue"},
		{Iteration: 1, Doc: "wireframe.md", Status: "converged"},
	})
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) ||
		!strings.Contains(err.Error(), "verify round 2 of draft.md") {
		t.Errorf("draft.md open, wireframe.md converged after it: want ErrNotConverged naming draft.md, got %v", err)
	}

	id = "r-rec-converged-draft"
	root = newRecipeFixture(t, id, "verify", 0, 0, []state.VerifyLogEntry{
		{Iteration: 4, Doc: "draft.md", Status: "converged"},
		{Iteration: 7, Doc: "wireframe.md", Critical: 2, Status: "continue"},
	})
	plan, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true})
	if err != nil || plan.Reason != "verify round 4 of draft.md is converged" || plan.ToIteration != 4 {
		t.Errorf("draft.md converged, wireframe.md open after it: want a plan on draft.md's round 4, got %+v, %v", plan, err)
	}
}

// A grant counts only while a gate would apply it: one revoked, or one on
// a text of the document other than the one the round read, leaves a gate
// the round fails with no decision recorded, and reconcile refuses.
func TestReconcile_AGateWithNoGrantInForceKeepsTheRefusal(t *testing.T) {
	id := "r-rec-revoked"
	root, printed := capRecipe(t, id, "blueprint", "full")
	followRemedyGrantsOnly(t, root, id, printed)
	if _, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "convergence_budget", "--reason", "the user wants another try"); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) {
		t.Errorf("convergence_budget revoked: want ErrNotConverged, got %v", err)
	}

	// A round that fails none of DONE's gates and did not converge (a
	// legacy round with no document, here) has no override to explain
	// it, and reconcile's bar for it is as before.
	id = "r-rec-clean-continue"
	root = newRecipeFixture(t, id, "simulate", 0, 0, []state.VerifyLogEntry{
		{Iteration: 2, Status: "continue"},
	})
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) {
		t.Errorf("a clean continue round with no override: want ErrNotConverged, got %v", err)
	}

	id = "r-rec-edited"
	root, printed = capRecipe(t, id, "blueprint", "full")
	followRemedyGrantsOnly(t, root, id, printed)
	writeRecipeFile(t, root, id, "draft.md", "# Draft\n\n## Overview\n\nEdited after the grants.\n")
	if _, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true}); !errors.Is(err, ErrNotConverged) {
		t.Errorf("draft.md edited after the grants: want ErrNotConverged, got %v", err)
	}
}
