package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #316: `bts recipe cancel` took no id and cancelled the first recipe
// in progress by name, which could be one merged in from another worktree.

const (
	cancelSID   = "aaaaaaaa-1111-4111-8111-111111111111"
	cancelOther = "bbbbbbbb-2222-4222-8222-222222222222"
	elsewhereID = "0123456789abcdef" // another worktree's id
)

// cancelRoot is a project whose worktree has an id.
func cancelRoot(t *testing.T) (root, here string) {
	t.Helper()
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".bts", "specs", "recipes"), 0755); err != nil {
		t.Fatal(err)
	}
	here, err := state.EnsureWorktreeID(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, here
}

func putRecipe(t *testing.T, root, id, phase, origin, owner string) {
	t.Helper()
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "build", Phase: phase, Origin: origin, OwnerSession: owner}); err != nil {
		t.Fatal(err)
	}
}

func phaseIn(t *testing.T, root, id string) string {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Phase
}

func cancelOut(t *testing.T, root, id, sid string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := executeRecipeCancel(root, id, sid, &out)
	return out.String(), err
}

func TestRecipeCancel_ANamedRecipe(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-001-a", "implement", here, "")
	putRecipe(t, root, "r-002-b", "implement", here, "")
	if out, err := cancelOut(t, root, "r-002-b", ""); err != nil || !strings.Contains(out, "Recipe r-002-b cancelled") {
		t.Fatalf("the recipe named is cancelled: %q, %v", out, err)
	}
	if phaseIn(t, root, "r-002-b") != "cancelled" || phaseIn(t, root, "r-001-a") != "implement" {
		t.Fatalf("only the recipe named moved: %s, %s", phaseIn(t, root, "r-001-a"), phaseIn(t, root, "r-002-b"))
	}
	// A finalized spec can be cancelled too; a finished recipe cannot.
	putRecipe(t, root, "r-003-spec", "finalize", here, "")
	if _, err := cancelOut(t, root, "r-003-spec", ""); err != nil || phaseIn(t, root, "r-003-spec") != "cancelled" {
		t.Fatalf("a finalized recipe is cancelled: %v", err)
	}
	for _, p := range []string{"complete", "cancelled"} {
		putRecipe(t, root, "r-004-done", p, here, "")
		if _, err := cancelOut(t, root, "r-004-done", ""); err == nil || !strings.Contains(err.Error(), "is "+p+"; there is nothing to cancel") {
			t.Fatalf("a %s recipe is refused: %v", p, err)
		}
	}
	for _, id := range []string{"r-999-none", "../r-001-a", "."} {
		if _, err := cancelOut(t, root, id, ""); err == nil || !strings.Contains(err.Error(), "no recipe") {
			t.Fatalf("%q: no such recipe here: %v", id, err)
		}
	}
	// A path that leads back to a recipe is no recipe id: it is refused,
	// and the recipe it leads to is not cancelled.
	putRecipe(t, root, "r-005-open", "implement", here, "")
	if _, err := cancelOut(t, root, "../recipes/r-005-open", ""); err == nil || !strings.Contains(err.Error(), "give a recipe id") ||
		phaseIn(t, root, "r-005-open") != "implement" {
		t.Fatalf("a path to a recipe is refused: %v, phase %s", err, phaseIn(t, root, "r-005-open"))
	}
}

// One that came in from another worktree is refused, named or not, until
// this worktree claims it.
func TestRecipeCancel_AnArrivedRecipeIsRefused(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-001-main", "implement", elsewhereID, cancelOther)
	var ae *state.ArrivedError
	for _, sid := range []string{"", cancelSID} {
		if _, err := cancelOut(t, root, "r-001-main", sid); !errors.As(err, &ae) {
			t.Fatalf("session %q: the arrived recipe named is refused: %v", sid, err)
		}
	}
	// With no id it is not the target: no recipe of this worktree is open.
	out, err := cancelOut(t, root, "", cancelSID)
	if err != nil || !strings.Contains(out, "No recipe in progress to cancel") || !strings.Contains(out, "r-001-main") {
		t.Fatalf("with no id, nothing to cancel, and the arrived recipe named as left alone: %q, %v", out, err)
	}
	// Its owner session works it here.
	if _, err := cancelOut(t, root, "r-001-main", cancelOther); err != nil {
		t.Fatalf("its owner session cancels it: %v", err)
	}
	// Claimed, it is this worktree's.
	putRecipe(t, root, "r-002-main", "implement", elsewhereID, "")
	var claimed bytes.Buffer
	if err := executeRecipeClaim(root, "r-002-main", &claimed); err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(root, "r-002-main"); r.Origin != here {
		t.Fatalf("the claim records this worktree: %q", r.Origin)
	}
	if _, err := cancelOut(t, root, "r-002-main", ""); err != nil || phaseIn(t, root, "r-002-main") != "cancelled" {
		t.Fatalf("a claimed recipe is cancelled: %v", err)
	}
}

// Another session's recipe is refused when this run has a session id; a
// person in a terminal, with none, may cancel a recipe whose session is
// gone.
func TestRecipeCancel_AnotherSessionsRecipe(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-001-a", "implement", here, cancelOther)
	_, err := cancelOut(t, root, "r-001-a", cancelSID)
	if err == nil || !strings.Contains(err.Error(), "session bbbbbbbb works recipe r-001-a") || !strings.Contains(err.Error(), "bts recipe claim r-001-a") {
		t.Fatalf("another session's recipe is refused, naming it: %v", err)
	}
	if phaseIn(t, root, "r-001-a") != "implement" {
		t.Fatal("the refused cancel moved the recipe")
	}
	if _, err := cancelOut(t, root, "r-001-a", ""); err != nil || phaseIn(t, root, "r-001-a") != "cancelled" {
		t.Fatalf("with no session id it is cancelled: %v", err)
	}
}

// With no id: the session's own recipe, else the only one in progress
// here; more, none of them the session's, is refused.
func TestRecipeCancel_WithNoID(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-000-main", "implement", elsewhereID, "") // sorts first, arrived
	putRecipe(t, root, "r-001-a", "implement", here, cancelOther)
	putRecipe(t, root, "r-002-b", "implement", here, cancelSID)
	if _, err := cancelOut(t, root, "", cancelSID); err != nil || phaseIn(t, root, "r-002-b") != "cancelled" {
		t.Fatalf("the session's own recipe is cancelled: %v", err)
	}
	if phaseIn(t, root, "r-000-main") != "implement" || phaseIn(t, root, "r-001-a") != "implement" {
		t.Fatal("a recipe sorted first was cancelled")
	}

	putRecipe(t, root, "r-003-c", "implement", here, "")
	_, err := cancelOut(t, root, "", cancelSID)
	if err == nil || !strings.Contains(err.Error(), "2 recipes are in progress in this worktree (r-001-a (owner bbbbbbbb), r-003-c (owner none))") ||
		!strings.Contains(err.Error(), "bts recipe cancel <id>") {
		t.Fatalf("two, none the session's, is refused, listing them: %v", err)
	}
	if phaseIn(t, root, "r-001-a") != "implement" || phaseIn(t, root, "r-003-c") != "implement" {
		t.Fatal("the refused cancel moved a recipe")
	}

	putRecipe(t, root, "r-001-a", "complete", here, cancelOther)
	if _, err := cancelOut(t, root, "", cancelSID); err != nil || phaseIn(t, root, "r-003-c") != "cancelled" {
		t.Fatalf("the only one in progress here is cancelled: %v", err)
	}
	if out, err := cancelOut(t, root, "", ""); err != nil || !strings.Contains(out, "No recipe in progress to cancel") {
		t.Fatalf("none left: %q, %v", out, err)
	}
}

// `bts recipe log <id> --phase` moves no recipe that came in from another
// worktree: the side door past cancel.
func TestRecipeLog_APhaseMoveOfAnArrivedRecipeIsRefused(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	root, _ := cancelRoot(t)
	putRecipe(t, root, "r-001-main", "implement", elsewhereID, "")
	for _, to := range []string{"cancelled", "test", "complete"} {
		err := logPhase(t, root, "r-001-main", to, true)
		var ae *state.ArrivedError
		if !errors.As(err, &ae) {
			t.Fatalf("--phase %s: refused: %v", to, err)
		}
	}
	if phaseIn(t, root, "r-001-main") != "implement" {
		t.Fatal("the arrived recipe moved")
	}
	// Its owner session, named in the environment, works it here.
	putRecipe(t, root, "r-002-main", "implement", elsewhereID, cancelOther)
	t.Setenv("CLAUDE_CODE_SESSION_ID", cancelOther)
	if err := logPhase(t, root, "r-002-main", "cancelled", false); err != nil || phaseIn(t, root, "r-002-main") != "cancelled" {
		t.Fatalf("its owner session moves it: %v", err)
	}
}

// status, which the skills run with no id to find the recipe to resume,
// does not offer an arrived recipe as the active one, and says what it is
// when it is named.
func TestRecipeStatus_AnArrivedRecipe(t *testing.T) {
	root, _ := cancelRoot(t)
	putRecipe(t, root, "r-001-main", "implement", elsewhereID, "")
	t.Chdir(root)
	out, err := runOutput(t, recipeStatusCmd, "recipe", "status")
	if err != nil || !strings.HasPrefix(out, "No active recipe.") || !strings.Contains(out, "left alone here: r-001-main") {
		t.Fatalf("no active recipe, and the arrived one named: %q, %v", out, err)
	}
	out, err = runOutput(t, recipeStatusCmd, "recipe", "status", "r-001-main")
	if err != nil || !strings.HasPrefix(out, "Recipe (merged in from another worktree, which works it; this worktree leaves it alone): r-001-main") {
		t.Fatalf("named, it is labelled as arrived: %q, %v", out, err)
	}
}

// create records the worktree that works the recipe, making its id on the
// first recipe.
func TestRecipeCreate_RecordsThisWorktree(t *testing.T) {
	root := newModeProject(t)
	if state.WorktreeID(root) != "" {
		t.Fatal("the fixture already has a worktree id")
	}
	id, err := executeRecipeCreate(root, "fix", "stamp", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	if r.Origin == "" || r.Origin != state.WorktreeID(root) || state.Arrived(root, r) {
		t.Fatalf("the new recipe is this worktree's: origin %q, worktree %q", r.Origin, state.WorktreeID(root))
	}
}

func TestRecipeClaim_RecordsThisWorktree(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-001-legacy", "implement", "", "")
	var out bytes.Buffer
	if err := executeRecipeClaim(root, "r-001-legacy", &out); err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(root, "r-001-legacy"); r.Origin != here {
		t.Fatalf("a recipe from before origins is stamped: %q", r.Origin)
	}
	if !strings.Contains(out.String(), "This worktree works it now") {
		t.Fatalf("the claim says so: %q", out.String())
	}
	if _, err := os.Stat(state.OwnerRequestPath(root, "r-001-legacy")); err != nil {
		t.Fatalf("the owner request is left for the hook: %v", err)
	}
	// A worktree with no id yet gets one.
	fresh := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fresh, ".bts", "specs", "recipes"), 0755)
	putRecipe(t, fresh, "r-001-main", "implement", elsewhereID, "")
	if err := executeRecipeClaim(fresh, "r-001-main", &out); err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(fresh, "r-001-main"); r.Origin == "" || r.Origin != state.WorktreeID(fresh) || state.Arrived(fresh, r) {
		t.Fatalf("the claimed recipe is this worktree's: %+v", r)
	}
}

// A feature item's recipe that came in is not claimed here while its
// claim's worktree holds it (two worktrees on one item, or a finished
// attempt reopened from an older copy), nor once its attempt ended.  Only
// an abandoned attempt, its worktree gone, can be taken over.
func TestRecipeClaim_AnItemsRecipeFromAnotherWorktree(t *testing.T) {
	root, _ := cancelRoot(t)
	there := filepath.Join(t.TempDir(), "there")
	r := &state.RecipeState{ID: "r-001-item", Type: "build", Phase: "implement", Origin: elsewhereID,
		Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 1, FeatureDir: t.TempDir()}
	claim := func(worktree string) {
		t.Helper()
		if err := state.WriteJSON(state.FeatureClaimPath(r), map[string]string{"worktree": worktree, "branch": "item-i1"}); err != nil {
			t.Fatal(err)
		}
	}
	claim(there)
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"implement", "finalize"} {
		theirs := *r
		theirs.Phase = phase
		if err := state.SaveRecipeState(there, &theirs); err != nil {
			t.Fatal(err)
		}
		_, err := checkClaimable(root, r.ID)
		if err == nil || !strings.Contains(err.Error(), "which worktree "+there+" still works (phase "+phase+" there)") ||
			!strings.Contains(err.Error(), "cancel it there, then claim the item for a new attempt here with `bts recipe create --feature f-001 --item i1`") {
			t.Fatalf("phase %s there: refused, naming the worktree and the way to move the item: %v", phase, err)
		}
	}
	done := *r
	done.Phase = "complete"
	_ = state.SaveRecipeState(there, &done)
	if _, err := checkClaimable(root, r.ID); err == nil || !strings.Contains(err.Error(), "which worktree "+there+" finished (phase complete there)") ||
		!strings.Contains(err.Error(), "merge that worktree's branch") {
		t.Fatalf("finished there: refused, pointing at the merge: %v", err)
	}
	// Cancelled there: the item is open again, for a new attempt.
	done.Phase = "cancelled"
	_ = state.SaveRecipeState(there, &done)
	if _, err := checkClaimable(root, r.ID); err == nil || !strings.Contains(err.Error(), "which worktree "+there+" cancelled: the item is open again") ||
		!strings.Contains(err.Error(), "`bts recipe create --feature f-001 --item i1`") {
		t.Fatalf("cancelled there: refused, pointing at a new attempt: %v", err)
	}

	// Its worktree is gone: an attempt the store records as ended is still
	// refused; an abandoned one can be taken over.
	_ = os.RemoveAll(there)
	manifest := filepath.Join(filepath.Dir(state.FeatureClaimPath(r)), "snapshot", "manifest.json")
	if err := state.WriteJSON(manifest, map[string]any{"schema": 1, "recipe_id": r.ID, "phase": "complete", "outcome": "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := checkClaimable(root, r.ID); err == nil || !strings.Contains(err.Error(), "whose attempt a1 ended done in the feature store") ||
		!strings.Contains(err.Error(), "merge the branch that ended it") {
		t.Fatalf("an ended attempt: refused: %v", err)
	}
	_ = state.WriteJSON(manifest, map[string]any{"schema": 1, "recipe_id": r.ID, "phase": "cancelled", "outcome": "cancelled"})
	if _, err := checkClaimable(root, r.ID); err == nil || !strings.Contains(err.Error(), "whose attempt a1 was cancelled in the feature store: the item is open again") ||
		!strings.Contains(err.Error(), "`bts recipe create --feature f-001 --item i1`") {
		t.Fatalf("a cancelled attempt: refused, pointing at a new attempt: %v", err)
	}
	_ = state.WriteJSON(manifest, map[string]any{"schema": 1, "recipe_id": r.ID, "phase": "implement"})
	if _, err := checkClaimable(root, r.ID); err != nil {
		t.Fatalf("an abandoned attempt, its worktree gone: claimable: %v", err)
	}

	// A claim naming this worktree, through a symlink too, is this
	// worktree's own recipe whose id was lost: claimable, though this
	// worktree holds it open.
	for _, w := range []string{root, symlinkTo(t, root)} {
		claim(w)
		_ = state.WriteJSON(manifest, map[string]any{"schema": 1, "recipe_id": r.ID, "phase": "implement"})
		if _, err := checkClaimable(root, r.ID); err != nil {
			t.Fatalf("a claim naming this worktree (%s): claimable: %v", w, err)
		}
	}
}

// symlinkTo is a link to dir, or dir itself where links cannot be made.
func symlinkTo(t *testing.T, dir string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		return dir
	}
	return link
}

// The other writes that would carry a change back to the recipe's branch
// refuse an arrived recipe: its mode, and reconcile (a dry run writes
// nothing).  Its owner session works it here.
func TestRecipeModeAndReconcile_RefuseAnArrivedRecipe(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	root, _ := cancelRoot(t)
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: "r-001-main", Type: "build", Phase: "scoping", Mode: state.ModeExpress, Origin: elsewhereID, OwnerSession: cancelOther}); err != nil {
		t.Fatal(err)
	}
	var ae *state.ArrivedError
	if err := executeRecipeMode(root, "r-001-main", state.ModeFull, ""); !errors.As(err, &ae) {
		t.Fatalf("mode: refused: %v", err)
	}
	if _, err := reconcileRecipe(root, "r-001-main", reconcileOpts{}); !errors.As(err, &ae) {
		t.Fatalf("reconcile: refused: %v", err)
	}
	if _, err := reconcileRecipe(root, "r-001-main", reconcileOpts{dryRun: true}); errors.As(err, &ae) {
		t.Fatalf("a dry run is not refused as a write: %v", err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", cancelOther)
	if err := executeRecipeMode(root, "r-001-main", state.ModeFull, ""); err != nil {
		t.Fatalf("its owner session moves it: %v", err)
	}
}

// `bts feature pr` and `restack` with no args take this worktree's item,
// not a newer one merged in from another worktree.
func TestItemArgs_LeavesOutAnArrivedRecipe(t *testing.T) {
	root, here := cancelRoot(t)
	for _, r := range []*state.RecipeState{
		{ID: "r-001-mine", Phase: "complete", Origin: here, Feature: "f-001", FeatureItem: "i1", StartedAt: "2026-12-01T00:00:00Z"},
		{ID: "r-002-main", Phase: "implement", Origin: elsewhereID, Feature: "f-001", FeatureItem: "i2", StartedAt: "2026-12-10T00:00:00Z"},
	} {
		if err := state.SaveRecipeState(root, r); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	_, fid, item, err := itemArgs(nil)
	if err != nil || fid != "f-001" || item != "i1" {
		t.Fatalf("this worktree's item: %s %s, %v", fid, item, err)
	}
}

// doctor names an arrived recipe instead of counting it among the active
// ones it says to cancel.
func TestDoctor_NamesAnArrivedRecipeWithoutCountingIt(t *testing.T) {
	root, here := cancelRoot(t)
	putRecipe(t, root, "r-001-main", "implement", elsewhereID, "")
	putRecipe(t, root, "r-002-mine", "implement", here, "")
	out := runDoctorChild(t, root)
	if strings.Contains(out, "active recipes found") || !strings.Contains(out, "merged in here and left alone: r-001-main") {
		t.Fatalf("doctor:\n%s", out)
	}
	putRecipe(t, root, "r-003-mine", "implement", here, "")
	if out := runDoctorChild(t, root); !strings.Contains(out, "2 active recipes found") || !strings.Contains(out, "bts recipe cancel <id>") {
		t.Fatalf("two of this worktree's are counted:\n%s", out)
	}
}

// A recipe of this worktree whose record here was lost (its item's claim
// names this worktree, its attempt open) still holds the templates before
// a create; a stale copy of an ended attempt does not.
func TestRecipeCreate_ALostRecipeHoldsTheTemplates(t *testing.T) {
	root, _ := cancelRoot(t)
	t.Setenv("HOME", t.TempDir())
	versionFile := filepath.Join(root, ".bts", "config", ".template-version")
	if err := os.MkdirAll(filepath.Dir(versionFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(versionFile, []byte("v0.0.1-old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: "r-001-lost", Type: "build", Phase: "implement", Origin: elsewhereID,
		Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 1, FeatureDir: t.TempDir()}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(state.FeatureClaimPath(r), map[string]string{"worktree": root}); err != nil {
		t.Fatal(err)
	}
	refreshTemplatesBeforeCreate(root)
	if got, _ := os.ReadFile(versionFile); strings.TrimSpace(string(got)) != "v0.0.1-old" {
		t.Fatalf("the lost recipe holds the templates: %q", got)
	}
	manifest := filepath.Join(filepath.Dir(state.FeatureClaimPath(r)), "snapshot", "manifest.json")
	if err := state.WriteJSON(manifest, map[string]any{"schema": 1, "outcome": "cancelled"}); err != nil {
		t.Fatal(err)
	}
	refreshTemplatesBeforeCreate(root)
	if got, _ := os.ReadFile(versionFile); strings.TrimSpace(string(got)) == "v0.0.1-old" {
		t.Fatalf("a stale copy holds nothing: %q", got)
	}
}
