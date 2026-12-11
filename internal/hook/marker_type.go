package hook

import (
	"fmt"
	"slices"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// markerRefused says why the stop hook runs no gate on marker for recipe,
// or "".  A marker the recipe's type does not reach (engine.RecipeMarkers,
// bts-recipe-protocol.md § Completion) is refused: a fix recipe's DONE ran
// the spec gates of a recipe it is not (issue #180).  DONE past the spec
// loop, once its gate passed it, is refused too: it was routed to the spec
// gates again, and before #233 passed and moved a recipe in sync back to
// finalize.  A recipe moved past DONE without its gate (`--force`, or
// reconcile) may still pass DONE through it, which then is the record
// (#217).  A type bts does not know, or none, reaches every marker.
func markerRefused(root string, recipe *state.RecipeState, marker string) string {
	name := marker
	if marker == engine.MarkerDone && recipe.Type == "build" {
		name = engine.MarkerBuildDone
	}
	allowed := engine.RecipeMarkers(recipe.Type)
	if !slices.Contains(allowed, name) {
		labels := make([]string, 0, len(allowed))
		for _, m := range allowed {
			labels = append(labels, engine.MarkerLabel(m))
		}
		return fmt.Sprintf("The %s marker does not complete %s %s recipe, so %s was not checked and nothing was completed: "+
			"a %s recipe completes with %s (bts-recipe-protocol.md § Completion).  Go on with the step %s's skill is at, "+
			"which names its marker.", engine.MarkerLabel(marker), aOrAn(recipe.Type), recipe.Type, recipe.ID, recipe.Type,
			strings.Join(labels, " and "), recipe.ID)
	}
	// The implement phases come after the spec loop's end at finalize; a
	// complete or cancelled recipe is not active, so no marker reaches it.
	if marker == engine.MarkerDone && state.IsImplementPhase(recipe.Phase) && engine.DoneMovedPast(root, recipe) == "" {
		next := "No marker completes anything for it now."
		if slices.Contains(allowed, engine.MarkerImplementDone) {
			next = "Its next marker is IMPLEMENT DONE, once its implementation steps are done."
		}
		return fmt.Sprintf("%s is in phase %s, past DONE: the spec loop ended at finalize, so the DONE marker completes nothing now "+
			"and its gates were not run again.  %s", recipe.ID, recipe.Phase, next)
	}
	return ""
}

// aOrAn is the article before word.
func aOrAn(word string) string {
	if word != "" && strings.ContainsRune("aeiou", rune(word[0])) {
		return "an"
	}
	return "a"
}
