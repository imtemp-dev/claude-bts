package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #207: `bts recipe status` took no id, so with another recipe
// active in the checkout it showed that one, and /bts-implement's spec
// gate, which reads it for the recipe it was given, failed closed.  With
// an id it shows that recipe; without one, the active recipe as before.
func TestRecipeStatus_ShowsTheRecipeItNames(t *testing.T) {
	root := newRecipeFixture(t, "r-a-active", "verify", 0, 0, nil)
	if err := state.SaveRecipeState(root, &state.RecipeState{
		ID: "r-b-named", Type: "blueprint", Topic: "the named one", Phase: "finalize", Level: 3,
	}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	out, err := runOutput(t, recipeStatusCmd, "recipe", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Active recipe: r-a-active") {
		t.Errorf("no id: want the active recipe, got:\n%s", out)
	}

	out, err = runOutput(t, recipeStatusCmd, "recipe", "status", "r-b-named")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "r-b-named") || !strings.Contains(out, "Phase:        finalize") || strings.Contains(out, "r-a-active") {
		t.Errorf("an id: want that recipe's status alone, got:\n%s", out)
	}

	if _, err := runOutput(t, recipeStatusCmd, "recipe", "status", "r-missing"); err == nil {
		t.Error("an id with no recipe: want an error, got none")
	}
}
