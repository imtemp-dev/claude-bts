package hook

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #177: the session-start hint read the prove, review and sync
// records directly, so a resumed session whose recipe had an override in
// force was sent back to the step the user had decided to finish without:
// "run the prove stage", "run code review", "sync spec with
// implementation".  IMPLEMENT DONE and FIX DONE pass those gates under the
// override, and the hint now reads the overrides as they do.  A fix recipe
// was also told to sync, a step it does not have.  These tests use only
// helpers that exist before the fix, so each can be shown failing there.

// hintRecipe is setupImplementRoot's blueprint, in phase, with its task
// file written (so its code has a fingerprint) and the named records
// removed.
func hintRecipe(t *testing.T, phase string, remove ...string) (root, id string) {
	t.Helper()
	root, id = setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	setPhase(t, root, id, phase)
	for _, f := range remove {
		if err := os.Remove(filepath.Join(state.RecipeDir(root, id), f)); err != nil {
			t.Fatal(err)
		}
	}
	return root, id
}

func setPhase(t *testing.T, root, id, phase string) {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Phase = phase
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
}

// grantCode records an override of each gate, pinned to the code as it is.
func grantCode(t *testing.T, root, id string, gates ...string) {
	t.Helper()
	h, err := state.RecipeImplHash(root, id)
	if err != nil || h == "" {
		t.Fatalf("fingerprint: %q %v", h, err)
	}
	for _, g := range gates {
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: g, Doc: state.CodeDoc, DocHash: h, Reason: "the user decided to finish without this step",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func wantHint(t *testing.T, root, id, want string, not ...string) {
	t.Helper()
	h := hintFor(t, root, id)
	if !strings.Contains(h, "next: "+want) {
		t.Errorf("want next: %q, got %q", want, h)
	}
	for _, n := range not {
		if strings.Contains(h, n) {
			t.Errorf("the hint must not say %q, got %q", n, h)
		}
	}
}

// The test phase walks the prove stage, the review and the sync in the
// order IMPLEMENT DONE checks them; a step overridden on the code as it
// is is passed, as the gate passes it.
func TestNextStepHint_TestPhaseSkipsAnOverriddenStep(t *testing.T) {
	noRecords := []string{"interrogate.json", "prove.json", "review.md", "deviation.md"}
	noReview := []string{"review.md", "deviation.md"}
	unfinishedDrive := func(t *testing.T, root, id string) {
		t.Helper()
		if err := state.SaveProveRecord(root, id, &state.ProveRecord{Journeys: map[string]*state.Journey{"login": {}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name       string
		overridden []string
		remove     []string
		setup      func(t *testing.T, root, id string)
		want       string
		not        []string
	}{
		{"interrogate overridden", []string{"interrogate_clean"}, noRecords, nil,
			"drive the app", []string{"run the prove stage"}},
		{"both prove gates overridden", []string{"interrogate_clean", "app_proven"}, noRecords, nil,
			"run code review; interrogate_clean and app_proven pass under the overrides in force", []string{"/bts-prove"}},
		{"the drive overridden while its plan is unfinished", []string{"app_proven"}, noReview, unfinishedDrive,
			"run code review; app_proven passes under the override in force", []string{"prove stage"}},
		{"prove and review overridden", []string{"interrogate_clean", "app_proven", "review_before_done"}, noRecords, nil,
			"sync spec with implementation", nil},
		{"everything but the sync's record overridden", []string{"interrogate_clean", "app_proven", "review_before_done", "sync_after_test"}, noRecords, nil,
			"update project status (Step 7), then IMPLEMENT DONE", []string{"sync spec"}},
		// The interrogate round comes before the drive: an override of the
		// drive alone does not skip it.
		{"only the drive overridden, no interrogate round", []string{"app_proven"}, noRecords, nil,
			"run the prove stage", []string{"code review"}},
		{"the drive overridden, its plan unfinished, no interrogate round", []string{"app_proven"}, []string{"interrogate.json", "review.md", "deviation.md"}, unfinishedDrive,
			"finish the prove stage", []string{"code review"}},
		// A review override says nothing of the drive.
		{"the review overridden while the drive is unfinished", []string{"review_before_done"}, noReview, unfinishedDrive,
			"finish the prove stage", []string{"sync"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := hintRecipe(t, "test", c.remove...)
			if c.setup != nil {
				c.setup(t, root, id)
			}
			grantCode(t, root, id, c.overridden...)
			wantHint(t, root, id, c.want, c.not...)
		})
	}
}

func TestNextStepHint_ReviewPhaseSkipsAnOverriddenReview(t *testing.T) {
	root, id := hintRecipe(t, "review", "review.md", "deviation.md")
	wantHint(t, root, id, "run code review")
	grantCode(t, root, id, "review_before_done")
	wantHint(t, root, id, "sync spec with implementation", "code review")
	grantCode(t, root, id, "sync_after_test")
	wantHint(t, root, id, "update project status", "sync spec")
}

// The sync's override counts whether or not an older deviation.md is on
// disk: the user decided to finish without syncing the code as it is.
func TestNextStepHint_SyncPhaseSkipsAnOverriddenSync(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("older deviation.md on disk: %v", keep), func(t *testing.T) {
			root, id := hintRecipe(t, "sync")
			if !keep {
				if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "deviation.md")); err != nil {
					t.Fatal(err)
				}
			}
			wantHint(t, root, id, "sync spec with implementation")
			grantCode(t, root, id, "sync_after_test")
			wantHint(t, root, id, "update project status (Step 7), then IMPLEMENT DONE; sync_after_test passes under the override in force", "sync spec")
		})
	}
}

func TestNextStepHint_StatusPhaseCountsOverriddenReviewAndSync(t *testing.T) {
	root, id := hintRecipe(t, "status", "review.md", "deviation.md")
	wantHint(t, root, id, "update project status")
	grantCode(t, root, id, "review_before_done")
	wantHint(t, root, id, "update project status")
	grantCode(t, root, id, "sync_after_test")
	wantHint(t, root, id, "complete recipe; review_before_done and sync_after_test pass under the overrides in force")
}

// An override counts while it is pinned to the code as it is and not
// taken back; after an edit or a revoke the gate checks the step again,
// and so does the hint.
func TestNextStepHint_AStaleOrRevokedOverrideSkipsNothing(t *testing.T) {
	t.Run("stale", func(t *testing.T) {
		root, id := hintRecipe(t, "test", "interrogate.json", "prove.json", "review.md", "deviation.md")
		grantCode(t, root, id, "interrogate_clean", "app_proven")
		writeTaskFile(t, root, "package a\n\n// edited after the grant\n")
		wantHint(t, root, id, "run the prove stage", "pass under")
	})
	t.Run("revoked", func(t *testing.T) {
		root, id := hintRecipe(t, "test", "interrogate.json", "prove.json", "review.md", "deviation.md")
		grantCode(t, root, id, "interrogate_clean", "app_proven")
		for _, g := range []string{"interrogate_clean", "app_proven"} {
			if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: g, Reason: "taken back", Revoked: true}); err != nil {
				t.Fatal(err)
			}
		}
		wantHint(t, root, id, "run the prove stage", "pass under")
	})
}

// A build recipe's Step 5.2 is gate falsifiers_able_to_fail, which takes
// an override too.
func TestNextStepHint_BuildSkipsAnOverriddenStep52(t *testing.T) {
	root, id := setupBuildRoot(t)
	gitInit(t, root)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	setPhase(t, root, id, "test")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts"}`), 0644); err != nil {
		t.Fatal(err)
	}
	wantHint(t, root, id, "show each falsifier can fail")
	grantCode(t, root, id, "falsifiers_able_to_fail")
	wantHint(t, root, id, "run the prove stage", "Step 5.2")
}

// A fix recipe has no sync step: after its review comes Step 11, which
// runs /bts-status and ends with FIX DONE.  Its prove gates take an
// override pinned to the tree; review_before_done is not one of its
// gates, so a record of it, written by hand, changes nothing.
func TestNextStepHint_FixRecipe(t *testing.T) {
	root, id := fixHintRoot(t)
	dir := state.RecipeDir(root, id)

	wantHint(t, root, id, "run the prove stage")
	grantCode(t, root, id, "interrogate_clean", "app_proven")
	wantHint(t, root, id, "run code review; interrogate_clean and app_proven pass under the overrides in force", "/bts-prove")

	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "review_before_done", Doc: state.CodeDoc, DocHash: mustImplHash(t, root, id), Reason: "written by hand",
	}); err != nil {
		t.Fatal(err)
	}
	wantHint(t, root, id, "run code review")

	if err := os.WriteFile(filepath.Join(dir, "review.md"), []byte("# Review\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wantHint(t, root, id, "complete the fix", "sync")
	setPhase(t, root, id, "review")
	wantHint(t, root, id, "complete the fix", "sync")
}

// The fix-recipe sync hint, with no override: a fix whose prove stage and
// review are on record was told "sync spec with implementation" in phase
// test and in phase review.
func TestNextStepHint_FixRecipeHasNoSyncStep(t *testing.T) {
	root, id := fixHintRoot(t)
	if err := state.SaveInterrogateRun(root, id, &state.InterrogateRun{PreparedAt: "t", VerifiedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveProveRecord(root, id, &state.ProveRecord{NoSurface: "a library internal"}); err != nil {
		t.Fatal(err)
	}
	wantHint(t, root, id, "run code review")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "review.md"), []byte("# Review\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"test", "review", "sync"} {
		setPhase(t, root, id, phase)
		wantHint(t, root, id, "complete the fix (Step 11: /bts-status, then FIX DONE)", "sync")
	}
}

// fixHintRoot is a fix recipe in phase test, in a git repository (a fix's
// code fingerprint is the tree's), with passing tests and no prove record.
func fixHintRoot(t *testing.T) (root, id string) {
	t.Helper()
	root, id = setupStopRoot(t)
	gitInit(t, root)
	src := filepath.Join(root, "src", "login.py")
	_ = os.MkdirAll(filepath.Dir(src), 0755)
	if err := os.WriteFile(src, []byte("ok = given == stored\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	r.Type, r.Phase = "fix", "test"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644)
	if err := os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(fmt.Sprintf(
		`{"recipe_id":%q,"status":"pass","total":1,"passed":1,"recorded_by":"bts","impl_hash":%q}`, id, mustImplHash(t, root, id))), 0644); err != nil {
		t.Fatal(err)
	}
	return root, id
}

func gitInit(t *testing.T, root string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
}

func mustImplHash(t *testing.T, root, id string) string {
	t.Helper()
	h, err := state.RecipeImplHash(root, id)
	if err != nil || h == "" {
		t.Fatalf("fingerprint: %q %v", h, err)
	}
	return h
}
