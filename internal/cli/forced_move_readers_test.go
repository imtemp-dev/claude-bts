package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// forcedPastDone is a blueprint recipe moved past DONE on the command line
// with no grant recorded, its spec loop's last round clean.
func forcedPastDone(t *testing.T, id string) string {
	t.Helper()
	root := doneFixture(t, id, "blueprint", "verify")
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	if phaseOf(t, root, id) != "implement" {
		t.Fatal("the fixture's forced move did not happen")
	}
	return root
}

// Issue #218 item 1: doctor saw a forced move past DONE only as the open
// findings it left, so a recipe moved past with no grant and no finding
// open showed nothing.  It is a warning whose fix is the marker, and
// after DONE's gate passes the recipe there is nothing to report.
func TestDoctor_NamesAMovePastDONEWithNoGrant(t *testing.T) {
	id := "r-forced-doctor"
	root := forcedPastDone(t, id)
	r, _ := state.LoadRecipeState(root, id)
	issues := checkDoneMovedPast(root, r)
	if len(issues) != 1 || issues[0].level != "warning" ||
		!strings.Contains(issues[0].message, "moved past without its gate (verify → implement, set on the command line)") ||
		!strings.Contains(issues[0].fix, "DONE completion marker") || strings.Contains(issues[0].fix, "<bts>") {
		t.Fatalf("a forced move with no grant: want one warning naming it and the marker, got %+v", issues)
	}

	r.Phase = "complete"
	if issues := checkDoneMovedPast(root, r); len(issues) != 1 || issues[0].level != "info" || issues[0].fix != "" {
		t.Errorf("a completed recipe has no turn left for the marker: want history as info, got %+v", issues)
	}

	// With the round-cap order's grants standing, the move is the same
	// warning, and DONE's gate passing the recipe after it clears it.
	id = "r-forced-doctor-granted"
	root, printed := capRecipe(t, id, "debug", "full")
	specConfirmed(t, root, id)
	followRemedy(t, root, id, printed, "")
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	r, _ = state.LoadRecipeState(root, id)
	if issues := checkDoneMovedPast(root, r); len(issues) != 1 || issues[0].level != "warning" {
		t.Fatalf("a forced move with grants standing: want the warning, got %+v", issues)
	}
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the forced move:\n%s", reason)
	}
	r, _ = state.LoadRecipeState(root, id)
	if issues := checkDoneMovedPast(root, r); len(issues) != 0 {
		t.Errorf("DONE's gate passed the recipe: want nothing, got %+v", issues)
	}
}

// Issue #218 item 1: stats kept a recipe moved past DONE with no grant in
// its means, as evidence the gates held, though no gate checked its spec.
func TestStatsOutcomes_AForcedMoveIsOutOfTheMeans(t *testing.T) {
	id := "r-forced-stats"
	root := forcedPastDone(t, id)
	writeRecipeFile(t, root, id, "tasks.json",
		`{"recipe_id":"`+id+`","tasks":[{"id":"t-1","file":"a.go","action":"create","status":"done","description":"a"}]}`)
	outs, err := gatherOutcomes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 || outs[0].MovedPastDone != "verify → implement, set on the command line" || len(outs[0].Overrides) != 0 {
		t.Fatalf("want the forced move with no override recorded, got %+v", outs)
	}
	out := renderOutcomes(outs)
	for _, want := range []string{"1 recipe(s) moved past DONE without its gate", "(1 excluded for going past a gate)"} {
		if !strings.Contains(out, want) {
			t.Errorf("render: want %q in:\n%s", want, out)
		}
	}
	if cell := overridesCell(t, out, id); cell != "DONE:forced" {
		t.Errorf("the recipe's row marks the forced move as %q, want DONE:forced alone", cell)
	}
}

// overridesCell is the last cell of id's row in a rendered outcomes table.
func overridesCell(t *testing.T, out, id string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == id {
			return f[len(f)-1]
		}
	}
	t.Fatalf("no row for %s in:\n%s", id, out)
	return ""
}

// A recipe moved past DONE with grants standing is both: its row names the
// grants and the forced move, both notes count it, and it is excluded from
// the means once.
func TestStatsOutcomes_GrantsAndAForcedMoveAreBothShown(t *testing.T) {
	id := "r-forced-granted-stats"
	root, printed := capRecipe(t, id, "debug", "full")
	specConfirmed(t, root, id)
	followRemedy(t, root, id, printed, "")
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	writeRecipeFile(t, root, id, "tasks.json",
		`{"recipe_id":"`+id+`","tasks":[{"id":"t-1","file":"a.go","action":"create","status":"done","description":"a"}]}`)
	outs, err := gatherOutcomes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 || len(outs[0].Overrides) == 0 || outs[0].MovedPastDone == "" {
		t.Fatalf("want the grants and the forced move recorded, got %+v", outs)
	}
	out := renderOutcomes(outs)
	if cell := overridesCell(t, out, id); !strings.HasSuffix(cell, ",DONE:forced") || strings.HasPrefix(cell, "-") ||
		!strings.Contains(cell, "convergence_budget") {
		t.Errorf("the row's overrides cell is %q, want the grants then DONE:forced", cell)
	}
	for _, want := range []string{
		"1 recipe(s) finalized past a hard gate under a recorded override",
		"1 recipe(s) moved past DONE without its gate",
		"(1 excluded for going past a gate)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render: want %q in:\n%s", want, out)
		}
	}
}

// An override of sync_after_test in force, which IMPLEMENT DONE is to
// pass under, is a skipped sync too, not zero deviations.
func TestStatsOutcomes_ASyncOverrideInForceIsASkippedSync(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "sync")
	grantOnCode(t, root, id, "sync_after_test")
	outs, err := gatherOutcomes(root)
	if err != nil {
		t.Fatal(err)
	}
	var o *RecipeOutcome
	for i := range outs {
		if outs[i].ID == id {
			o = &outs[i]
		}
	}
	if o == nil || !o.SyncSkipped {
		t.Fatalf("an override of sync_after_test in force: want SyncSkipped, got %+v", o)
	}
	if out := renderOutcomes(outs); !strings.Contains(out, "sync skipped") {
		t.Errorf("the deviations cell must say the sync is skipped:\n%s", out)
	}
}

// Issue #202 item 3: stats read a sync passed under an override as zero
// deviations, a count no sync made.
func TestStatsOutcomes_ASkippedSyncIsNotZeroDeviations(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".bts", "local"), 0755); err != nil {
		t.Fatal(err)
	}
	id := "r-sync-skipped"
	writeOutcomeRecipe(t, root, id, func(dir string) {
		tasks := `{"recipe_id":"` + id + `","tasks":[{"id":"t-1","file":"a.go","action":"create","status":"done","description":"a"}]}`
		if err := os.WriteFile(filepath.Join(dir, "tasks.json"), []byte(tasks), 0644); err != nil {
			t.Fatal(err)
		}
	})
	appendChangelogLine(t, root, id,
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"sync → complete","via":"gate","passed":{"marker":"IMPLEMENT DONE","overrides":[{"gate":"sync_after_test","doc":"(code)","doc_hash":"abc"}]}}`)
	outs, err := gatherOutcomes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 || !outs[0].SyncSkipped {
		t.Fatalf("IMPLEMENT DONE passed under an override of sync_after_test: want SyncSkipped, got %+v", outs)
	}
	if out := renderOutcomes(outs); !strings.Contains(out, "sync skipped") {
		t.Errorf("the deviations cell must say the sync was skipped, not 0:\n%s", out)
	}

	outs[0].SyncSkipped = false
	if out := renderOutcomes(outs); strings.Contains(out, "sync skipped") {
		t.Errorf("a sync that ran prints its count:\n%s", out)
	}
}
