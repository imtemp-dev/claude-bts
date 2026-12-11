package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// logPhase runs `bts recipe log <id> --phase <to>` in root, with --force
// when force is set.
func logPhase(t *testing.T, root, id, to string, force bool) error {
	t.Helper()
	t.Chdir(root)
	args := []string{"recipe", "log", id, "--phase", to}
	if force {
		args = append(args, "--force")
	}
	return runQuiet(t, recipeLogCmd, args...)
}

// bts #218 (after #252): the sync refuses to reopen an ended attempt that
// later attempts followed, but only after the move is saved, as a warning
// the session can miss.  `bts recipe log` asks feature.Superseded first
// and refuses a move out of the ended phase up front, --force or not, so
// the recipe stays where its attempt ended.
func TestRecipeLog_AMoveOutOfASupersededAttemptsEndIsRefused(t *testing.T) {
	_, _, wa, a1, _, _ := revivalFixture(t)
	for _, force := range []bool{false, true} {
		err := logPhase(t, wa, a1, "implement", force)
		if err == nil || !strings.Contains(err.Error(), "the newest is a2") || !strings.Contains(err.Error(), "leave it cancelled") {
			t.Fatalf("force=%v: the move out of cancelled must be refused with Superseded's text, got %v", force, err)
		}
		if r, _ := state.LoadRecipeState(wa, a1); r.Phase != "cancelled" {
			t.Fatalf("force=%v: nothing moves, phase %s", force, r.Phase)
		}
	}
}

// Residual B: a done attempt that a fix-forward followed went complete →
// implement → complete again with new commits.  The sync refused the
// first move only as a warning, and the second found the attempt frozen
// at complete, so the work in between reached the store under neither
// guard.  The move out of complete is refused now, so the round trip does
// not start.
func TestRecipeLog_ADoneAttemptsRoundTripIsRefusedAtItsFirstMove(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	// The spec was confirmed when a1 was built, so the move into
	// implement meets every other gate (with --force for DONE's record).
	confirmSpec(t, wa, a1)
	complete(t, wa, a1)
	wb := worktree(t, main, "agent/bts-worker/bbb", "master")
	if _, err := createFeatureRecipe(wb, fid, items[0], "fix", ""); err != nil {
		t.Fatalf("a fix-forward claims a done item: %v", err)
	}
	err = logPhase(t, wa, a1, "implement", true)
	if err == nil || !strings.Contains(err.Error(), "the newest is a2") || !strings.Contains(err.Error(), "leave it in complete") {
		t.Fatalf("the move out of complete must be refused, got %v", err)
	}
	if r, _ := state.LoadRecipeState(wa, a1); r.Phase != "complete" {
		t.Fatalf("nothing moves, phase %s", r.Phase)
	}
	if is := itemState(t, fid, items[0]); is.State != feature.StateDone || is.DoneAttempt == nil || is.DoneAttempt.N != 1 {
		t.Fatalf("a1 stays the done attempt, got %s, done %+v", is.State, is.DoneAttempt)
	}
	// Nor through finalize: complete → finalize, a commit, finalize →
	// complete made the same round trip, since finalize is not live and
	// the sync froze the attempt at complete again.
	if err := logPhase(t, wa, a1, "finalize", true); err == nil || !strings.Contains(err.Error(), "stays in complete") {
		t.Fatalf("the move from complete into finalize must be refused, got %v", err)
	}
	if r, _ := state.LoadRecipeState(wa, a1); r.Phase != "complete" {
		t.Fatalf("nothing moves, phase %s", r.Phase)
	}
	// Set at finalize by hand before the check existed, it is not taken
	// on into implement either.
	movePhase(t, wa, a1, "finalize")
	if err := logPhase(t, wa, a1, "implement", true); err == nil || !strings.Contains(err.Error(), "the newest is a2") {
		t.Fatalf("the move out of finalize must be refused, got %v", err)
	}
	// The way back to where the attempt ended is never refused, from
	// another ended phase either.
	if err := logPhase(t, wa, a1, "complete", true); err != nil {
		t.Fatalf("the move back into complete is the remedy: %v", err)
	}
}

// bts #218 (after #252): a recipe taken up again before the check above
// existed, whose attempt later attempts superseded, never syncs: the sync
// refuses it every time.  The stop hook's sync warning, its note at FIX
// DONE, `bts feature status` and doctor still told the session the next
// turn end or session start retries it, or to run `bts feature harvest`,
// which runs the same refused sync.  They say what the refusal says now.
func TestFeature_ASupersededAttemptIsNotToldToRetry(t *testing.T) {
	// a1 finished the item; fix-forward a2 was cancelled and fix-forward
	// a3 claimed the item after it; a2 was then taken up again.
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	a1, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	complete(t, wa, a1)
	wb := worktree(t, main, "agent/bts-worker/bbb", "master")
	a2, err := createFeatureRecipe(wb, fid, items[0], "fix", "")
	if err != nil {
		t.Fatalf("a fix-forward claims a done item: %v", err)
	}
	movePhase(t, wb, a2, "cancelled")
	wc := worktree(t, main, "agent/bts-worker/ccc", "master")
	if _, err := createFeatureRecipe(wc, fid, items[0], "fix", ""); err != nil {
		t.Fatalf("another fix-forward claims the item: %v", err)
	}
	movePhase(t, wb, a2, "test") // taken up again before the check

	// FIX DONE's gates hold but the two prove gates, granted.
	t.Setenv("HOME", t.TempDir())
	dir := state.RecipeDir(wb, a2)
	if err := os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644); err != nil {
		t.Fatal(err)
	}
	h, err := state.RecipeImplHash(wb, a2)
	if err != nil || h == "" {
		t.Fatalf("fingerprint: %q %v", h, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(fmt.Sprintf(
		`{"recipe_id":%q,"status":"pass","total":1,"passed":1,"recorded_by":"bts","impl_hash":%q}`, a2, h)), 0644); err != nil {
		t.Fatal(err)
	}
	grantOnCode(t, wb, a2, "interrogate_clean", "app_proven")
	wa, a1 = wb, a2 // the revived recipe and its worktree, below

	retry := func(where, out string) {
		t.Helper()
		if !strings.Contains(out, "the newest is a3") {
			t.Errorf("%s says why the sync is refused: %s", where, out)
		}
		for _, s := range []string{"retries", "bts feature harvest"} {
			if strings.Contains(out, s) {
				t.Errorf("%s must not say %q for a refusal no retry clears: %s", where, s, out)
			}
		}
	}
	var out *hook.HookOutput
	stderr := stderrOf(t, func() {
		out, err = hook.NewStopHandler().Handle(&hook.HookInput{CWD: wa, LastAssistantMessage: "<bts>FIX DONE</bts>"})
	})
	if err != nil || out.Decision == "block" {
		t.Fatalf("FIX DONE passes: %v %+v", err, out)
	}
	retry("the stop hook", stderr)

	t.Chdir(wa)
	status, err := runOutput(t, featureStatusCmd, "feature", "status", fid)
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(status, "\n") {
		if strings.Contains(l, a1) && strings.Contains(l, "store") {
			line = l
		}
	}
	retry("feature status", line)

	// Doctor exits on its errors, so its feature check is read directly.
	issues := checkFeatureSync(wa)
	if len(issues) != 1 {
		t.Fatalf("doctor names the one recipe behind, got %+v", issues)
	}
	retry("doctor", issues[0].message+"\n"+issues[0].fix)
}

// A recipe behind the store that a sync can bring up is still told to
// harvest, and one superseded beside it is named apart.
func TestDoctor_ARecipeBehindTheStoreIsToldToHarvest(t *testing.T) {
	_, _, wa, a1, wb, a2 := revivalFixture(t)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(wb, a2), "notes.md"), []byte("written after the last sync\n"), 0644); err != nil {
		t.Fatal(err)
	}
	issues := checkFeatureSync(wb)
	if len(issues) != 1 || !strings.Contains(issues[0].message, a2) || issues[0].fix != "bts feature harvest" {
		t.Fatalf("a2 is behind and a harvest syncs it, got %+v", issues)
	}
	movePhase(t, wa, a1, "implement") // taken up again before the check
	issues = checkFeatureSync(wa)
	if len(issues) != 1 || !strings.Contains(issues[0].message, "will not sync") || issues[0].fix != "" {
		t.Fatalf("a1 is named as one no sync takes, got %+v", issues)
	}
}

// confirmSpec records the user's confirmation of the recipe's spec.
func confirmSpec(t *testing.T, root, id string) {
	t.Helper()
	if _, err := state.HoldDecision(root, id, &state.DecisionEvent{Key: specConfirmKey, Question: "Confirm the spec as written?"}); err != nil {
		t.Fatal(err)
	}
	if err := state.ResolveDecision(root, id, specConfirmKey, "yes"); err != nil {
		t.Fatal(err)
	}
}

// The remedy is a move back into the ended phase, which is never
// refused: a recipe already taken up again (before this check existed)
// goes back to cancelled through the command.  With no later attempt, a
// cancelled recipe is taken up again as before.
func TestRecipeLog_AMoveBackIntoTheEndedPhaseAndAnUnsupersededRevivalPass(t *testing.T) {
	_, _, wa, a1, _, _ := revivalFixture(t)
	movePhase(t, wa, a1, "implement") // taken up again before the check
	// A move between live phases is not this check's: the recipe is
	// already out of its ended phase, and the sync says so at each move.
	if err := logPhase(t, wa, a1, "test", true); err != nil && strings.Contains(err.Error(), "the newest is") {
		t.Fatalf("a move between live phases is not refused as superseded: %v", err)
	}
	if err := logPhase(t, wa, a1, "cancelled", false); err != nil {
		t.Fatalf("the move back into cancelled is the remedy: %v", err)
	}
	if r, _ := state.LoadRecipeState(wa, a1); r.Phase != "cancelled" {
		t.Fatalf("the remedy moves it, phase %s", r.Phase)
	}

	_, main, fid, _, items, _ := prSetup(t)
	wc := worktree(t, main, "agent/bts-worker/ccc", "master")
	c1, err := createFeatureRecipe(wc, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	confirmSpec(t, wc, c1)
	movePhase(t, wc, c1, "cancelled")
	if err := logPhase(t, wc, c1, "implement", true); err != nil {
		t.Fatalf("nothing superseded c1, so it is taken up again: %v", err)
	}
	if r, _ := state.LoadRecipeState(wc, c1); r.Phase != "implement" {
		t.Fatalf("c1 is taken up again, phase %s", r.Phase)
	}
}
