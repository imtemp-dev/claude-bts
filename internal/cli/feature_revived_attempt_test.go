package cli

import (
	"errors"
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

// revivalFixture: item i1's a1 in worktree wa, cancelled, and a2 claimed
// in worktree wb.
func revivalFixture(t *testing.T) (fid, item, wa, a1, wb, a2 string) {
	t.Helper()
	_, main, fid, _, items, _ := prSetup(t)
	wa = worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	movePhase(t, wa, a1, "cancelled")
	wb = worktree(t, main, "agent/bts-worker/bbb", "master")
	a2, err = createFeatureRecipe(wb, fid, items[0], "", "")
	if err != nil {
		t.Fatalf("the cancel made the item claimable: %v", err)
	}
	return fid, items[0], wa, a1, wb, a2
}

// bts #218 item 4: a feature-bound recipe cancelled (its item claimable
// again), a second attempt claimed the item, and the first recipe was then
// taken up again.  Its sync reopened the cancelled attempt, so the item had
// two attempts at work, in two worktrees.  The cancelled attempt now stays
// cancelled, the sync says why and what to do, and Superseded says it
// before the move, for a caller that refuses it up front.
func TestFeature_ARevivedAttemptAfterALaterClaimStaysCancelled(t *testing.T) {
	fid, item, wa, a1, _, _ := revivalFixture(t)
	if why := feature.Superseded(wa, a1); !strings.Contains(why, "the newest is a2") {
		t.Fatalf("Superseded must answer before the move, got %q", why)
	}

	movePhase(t, wa, a1, "implement") // taken up again
	err := feature.Sync(wa, a1)
	var se *feature.SupersededError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "bts recipe log "+a1+" --phase cancelled") {
		t.Fatalf("the sync must refuse to reopen a1 and say what to do, got %v", err)
	}
	is := itemState(t, fid, item)
	if is.State != feature.StateActive || is.Latest == nil || is.Latest.N != 2 {
		t.Fatalf("a2 holds the item, got %s, latest %+v", is.State, is.Latest)
	}
	dir, _ := feature.Find(fid)
	f, _ := feature.Load(dir)
	atts := feature.Attempts(dir, f.Item(item))
	if len(atts) != 2 || atts[0].Manifest == nil || atts[0].Manifest.Outcome != "cancelled" {
		t.Fatalf("a1 stays cancelled in the store, got %+v", atts[0].Manifest)
	}
	assertRemedyClears(t, wa, a1, "cancelled")
	if why := feature.Superseded(wa, a1); !strings.Contains(why, "leave it cancelled") {
		t.Errorf("for a recipe still cancelled the text says to leave it so, got %q", why)
	}
}

// The revived a1, completed, cannot open the item's pull request: it would
// stand in for the item's.
func TestFeature_ARevivedAttemptOpensNoPullRequest(t *testing.T) {
	_, item, wa, a1, _, _ := revivalFixture(t)
	movePhase(t, wa, a1, "implement")
	commitFile(t, wa, "late.txt", "late\n")
	complete(t, wa, a1)
	if _, _, err := feature.OpenDraftPR(wa, mustFeature(t, wa, a1), item); err == nil || !strings.Contains(err.Error(), "the newest is a2") {
		t.Fatalf("feature pr from the superseded a1 must be refused, got %v", err)
	}
}

// A later attempt that ended (released, cancelled) still leaves the
// revived one out: Derive and a claim read only the newest attempt, so a1
// reopened under it would not hold the item and a third could claim it.
func TestFeature_ARevivedAttemptUnderAnEndedLaterOneStaysCancelled(t *testing.T) {
	_, _, wa, a1, wb, a2 := revivalFixture(t)
	movePhase(t, wb, a2, "cancelled")
	movePhase(t, wa, a1, "implement")
	if err := feature.Sync(wa, a1); err == nil || !strings.Contains(err.Error(), "or into a new claim when none does") {
		t.Fatalf("the sync must refuse, got %v", err)
	}
}

// A done attempt that a fix-forward followed is not reopened either.
func TestFeature_ADoneAttemptMovedBackAfterAFixForwardStaysDone(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	complete(t, wa, a1)
	wb := worktree(t, main, "agent/bts-worker/bbb", "master")
	if _, err := createFeatureRecipe(wb, fid, items[0], "fix", ""); err != nil {
		t.Fatalf("a fix-forward claims a done item: %v", err)
	}
	movePhase(t, wa, a1, "implement")
	err = feature.Sync(wa, a1)
	if err == nil || !strings.Contains(err.Error(), "finished") || !strings.Contains(err.Error(), "bts recipe log "+a1+" --phase complete --force") {
		t.Fatalf("the sync must refuse to reopen the done a1 and say how to put it back, got %v", err)
	}
	if is := itemState(t, fid, items[0]); is.State != feature.StateDone || is.DoneAttempt == nil || is.DoneAttempt.N != 1 {
		t.Fatalf("a1 stays the done attempt, got %s, done %+v", is.State, is.DoneAttempt)
	}
	assertRemedyClears(t, wa, a1, "complete")
}

// assertRemedyClears moves the recipe back to the phase its attempt ended
// in, as the refusal advises, and checks the sync then succeeds and the
// snapshot is no longer behind.
func assertRemedyClears(t *testing.T, root, id, phase string) {
	t.Helper()
	movePhase(t, root, id, phase)
	if err := feature.Sync(root, id); err != nil {
		t.Fatalf("the advised move back to %s must clear the refusal, got %v", phase, err)
	}
	r, _ := state.LoadRecipeState(root, id)
	if feature.Behind(root, r) {
		t.Fatalf("after the move back to %s the snapshot is not behind", phase)
	}
	if _, err := feature.SyncPending(root); err != nil {
		t.Fatalf("no sync error is left, got %v", err)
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
	if why := feature.Superseded(wa, a1); why != "" {
		t.Errorf("nothing superseded a1, got %q", why)
	}
	movePhase(t, wa, a1, "implement")
	if err := feature.Sync(wa, a1); err != nil {
		t.Fatal(err)
	}
	if is := itemState(t, fid, items[0]); is.State != feature.StateActive || is.Latest == nil || is.Latest.N != 1 {
		t.Fatalf("a1 holds the item again, got %s, latest %+v", is.State, is.Latest)
	}
}

// mustFeature is the feature id recipe id is bound to.
func mustFeature(t *testing.T, root, id string) string {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Feature
}
