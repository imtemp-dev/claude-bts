package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// movedRecipe writes a blueprint recipe at phase whose changelog holds the
// given phase changes, each "from>to>via" ("" from is a new recipe), and,
// when reconciled is set, the entry `bts recipe reconcile` writes after
// the last one.
func movedRecipe(t *testing.T, phase string, moves []string, reconciled bool) (string, *state.RecipeState) {
	t.Helper()
	root := t.TempDir()
	r := &state.RecipeState{ID: "r-1", Type: "blueprint", Phase: phase}
	if err := os.MkdirAll(filepath.Join(state.RecipeDir(root, r.ID)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	for _, m := range moves {
		p := strings.Split(m, ">")
		from := p[0]
		if from == "" {
			from = "(new)"
		}
		if err := state.LogPhaseChangeVia(root, r.ID, from, p[1], p[2]); err != nil {
			t.Fatal(err)
		}
	}
	if reconciled {
		if err := state.AppendChangelog(root, r.ID, &state.ChangelogEntry{Action: "finalize", Result: "reconciled from phase=audit level=0.0 iter=0 (force=false)"}); err != nil {
			t.Fatal(err)
		}
	}
	return root, r
}

// Issue #218 (review R-B1): no marker reaches a recipe in finalize, so a
// recipe moved there past DONE without its gate is told the command that
// puts it back in the spec-loop phase the move left, where DONE reaches
// it.  In an implement phase DONE reaches it as it stands, and a recipe
// DONE's gate passed has no way back to take.
func TestDoneWayBack(t *testing.T) {
	cases := []struct {
		name       string
		phase      string
		moves      []string
		reconciled bool
		want       string
	}{
		{"forced into finalize", "finalize", []string{">verify>", "verify>finalize>cli"}, false, "bts recipe log r-1 --phase verify"},
		{"reconciled", "finalize", []string{">audit>", "audit>finalize>"}, true, "bts recipe log r-1 --phase audit"},
		{"cancelled in draft, then forced", "finalize", []string{">draft>", "draft>cancelled>cli", "cancelled>finalize>cli"}, false, "bts recipe log r-1 --phase draft"},
		{"cancelled before any recorded phase", "finalize", []string{"cancelled>finalize>cli"}, false, "bts recipe log r-1 --phase <the spec-loop phase its work reached>"},
		{"forced into implement", "implement", []string{">verify>", "verify>implement>cli"}, false, ""},
		{"set back into finalize from implement", "finalize", []string{">verify>", "verify>implement>cli", "implement>finalize>cli"}, false, "bts recipe log r-1 --phase verify"},
		{"passed by DONE's gate", "finalize", []string{">verify>", "verify>finalize>gate"}, false, ""},
		{"still in its loop", "verify", []string{">verify>"}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, r := movedRecipe(t, tc.phase, tc.moves, tc.reconciled)
			if got := DoneWayBack(root, r); got != tc.want {
				t.Errorf("DoneWayBack = %q, want %q (DoneMovedPast %q)", got, tc.want, DoneMovedPast(root, r))
			}
		})
	}
}
