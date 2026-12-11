package cli

import (
	"errors"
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
	plan, err := reconcileRecipe(root, id, reconcileOpts{dryRun: true})
	if err != nil {
		t.Fatalf("every gate the round fails is granted: want a plan, got %v", err)
	}
	if plan.ToPhase != "finalize" || !strings.Contains(plan.Reason, "findings open under the overrides in force") {
		t.Errorf("plan = %+v, want finalize with the overrides named as the reason", plan)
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
