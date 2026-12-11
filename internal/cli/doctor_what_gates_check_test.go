package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// doctorRecipe is a recipe of type typ in phase, with each round of log
// recorded as given.
func doctorRecipe(t *testing.T, typ, phase string, log ...state.VerifyLogEntry) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-203"
	if err := os.MkdirAll(state.RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: phase}); err != nil {
		t.Fatal(err)
	}
	for i := range log {
		if err := state.AppendVerifyLog(root, id, &log[i]); err != nil {
			t.Fatal(err)
		}
	}
	return root, id
}

// Issue #203, part 1: doctor read the log's last line, while each
// completion gate reads its own round: draft.md's for the spec types,
// final.md's review for a build recipe, none for a fix recipe.  Another
// document's round with majors, logged last, made doctor err for good.
func TestCheckVerifyLog_ReadsTheRoundTheGateJudges(t *testing.T) {
	major := func(doc string) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: 2, Doc: doc, Major: 2, FullPass: true, Status: "continue"}
	}
	clean := func(doc string) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: 1, Doc: doc, FullPass: true, Status: "converged"}
	}
	for _, c := range []struct {
		name, typ, mode string
		log             []state.VerifyLogEntry
		errs            bool
	}{
		{"a design's clean draft.md, then a wireframe.md round with majors", "design", "", []state.VerifyLogEntry{clean("draft.md"), major("wireframe.md")}, false},
		{"a blueprint's draft.md with majors, then a clean wireframe.md round", "blueprint", "", []state.VerifyLogEntry{major("draft.md"), clean("wireframe.md")}, true},
		{"a build recipe's clean final.md review, then a domain.md round with majors", "build", "", []state.VerifyLogEntry{clean("final.md"), major("domain.md")}, false},
		{"a build recipe's final.md review with majors", "build", "", []state.VerifyLogEntry{major("final.md")}, true},
		// An express recipe's DONE runs `bts verify` on final.md
		// (build_verify_clean) and reads no round's findings.
		{"an express build recipe's final.md round with majors", "build", state.ModeExpress, []state.VerifyLogEntry{major("final.md")}, false},
		{"a fix recipe's fix-spec.md with majors: FIX DONE reads no round's findings", "fix", "", []state.VerifyLogEntry{major("fix-spec.md")}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := doctorRecipe(t, c.typ, "verify", c.log...)
			if c.mode != "" {
				r, err := state.LoadRecipeState(root, id)
				if err != nil {
					t.Fatal(err)
				}
				r.Mode = c.mode
				if err := state.SaveRecipeState(root, r); err != nil {
					t.Fatal(err)
				}
			}
			got := issuesNaming(checkVerifyLog(root, id, engine.OverrideView{}), "unresolved")
			if errs := len(got["error"]) > 0; errs != c.errs {
				t.Errorf("doctor errs %v, want %v: %v", errs, c.errs, got)
			}
		})
	}
}

// Issue #203, part 2: a fix recipe was told review.md and deviation.md
// are missing, though FIX DONE checks neither and a fix recipe has no sync
// step; the other types still are.
func TestDoctorAndRecipeLog_AFixRecipeIsNotToldReviewOrDeviationIsMissing(t *testing.T) {
	for _, c := range []struct {
		typ  string
		told bool
	}{{"fix", false}, {"debug", true}} {
		t.Run(c.typ, func(t *testing.T) {
			root, id := doctorRecipe(t, c.typ, "sync")
			dir := state.RecipeDir(root, id)
			if err := os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644); err != nil {
				t.Fatal(err)
			}
			r, _ := state.LoadRecipeState(root, id)
			told := false
			for _, is := range checkDocuments(dir, r, engine.OverrideView{}) {
				told = told || strings.Contains(is.message, "review.md")
			}
			if told != c.told {
				t.Errorf("doctor names a missing review.md: %v, want %v", told, c.told)
			}

			r.Phase = "review"
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}
			out := runRecipeLog(t, root, id, "--phase", "sync")
			if got := strings.Contains(out, "review.md"); got != c.told {
				t.Errorf("--phase sync names a missing review.md: %v, want %v:\n%s", got, c.told, out)
			}
			out = runRecipeLog(t, root, id, "--phase", "status")
			if got := strings.Contains(out, "deviation.md"); got != c.told {
				t.Errorf("--phase status names a missing deviation.md: %v, want %v:\n%s", got, c.told, out)
			}
		})
	}
}
