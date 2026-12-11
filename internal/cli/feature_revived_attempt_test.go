package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// movePhase moves a recipe to phase on the command line, as `bts recipe
// log --phase` does; the feature store's phase observer syncs it.
func movePhase(t *testing.T, root, id, to string) {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	from := r.Phase
	r.Phase = to
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(root, id, from, to, state.PhaseViaCLI); err != nil {
		t.Fatal(err)
	}
}

// bts #218 item 4: a feature-bound recipe cancelled (its item claimable
// again), a second attempt claimed the item, and the first recipe was then
// taken up again.  Its sync reopened the cancelled attempt, so the item had
// two attempts at work, in two worktrees.  The cancelled attempt now stays
// cancelled, and the sync says why and what to do.
func TestFeature_ARevivedAttemptAfterALaterClaimStaysCancelled(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	movePhase(t, wa, a1, "cancelled")
	wb := worktree(t, main, "agent/bts-worker/bbb", "master")
	if _, err := createFeatureRecipe(wb, fid, items[0], "", ""); err != nil {
		t.Fatalf("the cancel made the item claimable: %v", err)
	}

	movePhase(t, wa, a1, "implement") // taken up again
	err = feature.Sync(wa, a1)
	if err == nil || !strings.Contains(err.Error(), "a2") || !strings.Contains(err.Error(), "bts recipe cancel "+a1) {
		t.Fatalf("the sync must refuse to reopen a1 and say what to do, got %v", err)
	}
	if why := feature.Superseded(wa, a1); why == "" {
		t.Errorf("Superseded must say a1 was superseded, for a caller that refuses the move up front")
	}
	is := itemState(t, fid, items[0])
	if is.State != feature.StateActive || is.Latest == nil || is.Latest.N != 2 {
		t.Fatalf("a2 holds the item, got %s, latest %+v", is.State, is.Latest)
	}
	dir, _ := feature.Find(fid)
	f, _ := feature.Load(dir)
	atts := feature.Attempts(dir, f.Item(items[0]))
	if len(atts) != 2 || atts[0].Manifest == nil || atts[0].Manifest.Outcome != "cancelled" {
		t.Fatalf("a1 stays cancelled in the store, got %+v", atts[0].Manifest)
	}
}

// With no later attempt, a cancelled recipe taken up again reopens its
// attempt, as before: nothing else holds the item.
func TestFeature_ARevivedAttemptWithNoLaterClaimReopens(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	movePhase(t, wa, a1, "cancelled")
	movePhase(t, wa, a1, "implement")
	if err := feature.Sync(wa, a1); err != nil {
		t.Fatal(err)
	}
	if why := feature.Superseded(wa, a1); why != "" {
		t.Errorf("nothing superseded a1, got %q", why)
	}
	if is := itemState(t, fid, items[0]); is.State != feature.StateActive || is.Latest == nil || is.Latest.N != 1 {
		t.Fatalf("a1 holds the item again, got %s, latest %+v", is.State, is.Latest)
	}
}
