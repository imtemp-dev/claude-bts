package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #218 (review R-B1): /bts-implement's Prerequisite 2 and doctor
// send a recipe moved past DONE without its gate to DONE, but the stop
// hook decides a marker only for an active recipe, and finalize, where
// `--phase finalize --force` and reconcile leave it, is not one: the
// marker passed unread and the recipe stayed marked.  Status, doctor and
// the hook now name the command that puts it back in its spec loop, and
// following it, DONE's gate passes the recipe and the mark goes.
func TestDoneMovedPast_InFinalizeTheWayBackReachesDone(t *testing.T) {
	for _, how := range []string{"forced", "reconciled"} {
		t.Run(how, func(t *testing.T) {
			id := "r-back-" + how
			root, printed := capRecipe(t, id, "blueprint", "full")
			followRemedy(t, root, id, printed, "")
			switch how {
			case "forced":
				if err := logPhase(t, root, id, "finalize", true); err != nil {
					t.Fatal(err)
				}
			case "reconciled":
				if _, err := reconcileRecipe(root, id, reconcileOpts{}); err != nil {
					t.Fatal(err)
				}
			}
			r, _ := state.LoadRecipeState(root, id)
			back := "bts recipe log " + id + " --phase verify"
			if r.Phase != "finalize" || engine.DoneMovedPast(root, r) == "" || engine.DoneWayBack(root, r) != back {
				t.Fatalf("phase %s, moved past %q, way back %q", r.Phase, engine.DoneMovedPast(root, r), engine.DoneWayBack(root, r))
			}

			t.Chdir(root)
			out, err := runOutput(t, recipeStatusCmd, "recipe", "status", id)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "Recipe (in finalize, moved past DONE without its gate): "+id) ||
				!strings.Contains(out, "no marker reaches a recipe in finalize: `"+back+"` puts it back in its spec loop") {
				t.Errorf("status does not name the way back:\n%s", out)
			}
			issues := checkDoneMovedPast(root, r)
			if len(issues) != 1 || issues[0].level != "warning" ||
				!strings.Contains(issues[0].fix, "run `"+back+"` to put it back in its spec loop, then end a turn with the DONE completion marker") ||
				!strings.Contains(issues[0].fix, "no marker reaches a recipe in finalize") {
				t.Errorf("doctor's fix does not name the way back: %+v", issues)
			}

			// DONE in finalize reaches nothing: the hook says so and names
			// the way back.
			reason := markDone(t, root)
			if !strings.Contains(reason, "No recipe is active, so the DONE marker was not checked") || !strings.Contains(reason, "run `"+back+"`") {
				t.Fatalf("DONE in finalize: want the way back, got %q", reason)
			}

			if err := logPhase(t, root, id, "verify", false); err != nil {
				t.Fatalf("the way back is refused: %v", err)
			}
			if reason := markDone(t, root); reason != "" {
				t.Fatalf("DONE back in the loop blocked:\n%s", reason)
			}
			r, _ = state.LoadRecipeState(root, id)
			if r.Phase != "finalize" || engine.DoneMovedPast(root, r) != "" || len(checkDoneMovedPast(root, r)) != 0 {
				t.Errorf("after DONE's gate: phase %s, moved past %q, doctor %+v", r.Phase, engine.DoneMovedPast(root, r), checkDoneMovedPast(root, r))
			}
		})
	}
}

// In an implement phase the recipe is active, so DONE reaches it where it
// is, and doctor says to emit it there.
func TestDoneMovedPast_InAnImplementPhaseDoneReachesIt(t *testing.T) {
	id := "r-back-implement"
	root, printed := capRecipe(t, id, "blueprint", "full")
	followRemedy(t, root, id, printed, "")
	confirmSpec(t, root, id)
	if err := logPhase(t, root, id, "implement", true); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	if engine.DoneWayBack(root, r) != "" {
		t.Fatalf("an implement phase needs no way back, got %q", engine.DoneWayBack(root, r))
	}
	issues := checkDoneMovedPast(root, r)
	if len(issues) != 1 || issues[0].fix != "end a turn with the DONE completion marker: its gate runs on the spec in this phase too, and its pass becomes the record" {
		t.Errorf("doctor's fix in an implement phase: %+v", issues)
	}
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE in implement blocked:\n%s", reason)
	}
	r, _ = state.LoadRecipeState(root, id)
	if engine.DoneMovedPast(root, r) != "" {
		t.Errorf("after DONE's gate the mark stays: %q", engine.DoneMovedPast(root, r))
	}
}

// Status names a recipe the way a hook reads it (review R-N3): one no
// hook reads as active is not called active.
func TestRecipeStatus_LabelsARecipeNoHookReadsAsActive(t *testing.T) {
	root := newRecipeFixture(t, "r-active", "verify", 0, 0, nil)
	for id, phase := range map[string]string{"r-done": "complete", "r-gone": "cancelled", "r-final": "finalize"} {
		if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "blueprint", Topic: "t", Phase: phase}); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	for id, want := range map[string]string{
		"r-active": "Active recipe: r-active",
		"r-done":   "Recipe: r-done",
		"r-gone":   "Recipe: r-gone",
		"r-final":  "Finalized recipe (ready for implementation): r-final",
	} {
		out, err := runOutput(t, recipeStatusCmd, "recipe", "status", id)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(strings.TrimSpace(out), want) {
			t.Errorf("status %s: want %q first, got:\n%s", id, want, out)
		}
	}
}
