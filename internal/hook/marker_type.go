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
// (#217).  IMPLEMENT DONE while the recipe is still in its spec loop is
// refused as well: handleImplementDone reads the implement records, not
// the phase, so it completed a recipe whose spec no gate checked (a gap
// older than #180).  A type bts does not know, or none, reaches every
// marker.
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
		kind := engine.RecipeKind(recipe.Type)
		return fmt.Sprintf("The %s marker does not complete %s, so %s was not checked and nothing was completed: "+
			"%s completes with %s (bts-recipe-protocol.md § Completion).  Go on with the step %s's skill is at, "+
			"which names its marker.", engine.MarkerLabel(marker), kind, recipe.ID, kind,
			strings.Join(labels, " and "), recipe.ID)
	}
	// The spec loop's phases are the ones rule 3 covers; finalize is its
	// end, and a recipe there is not active, so no marker reaches it.
	if marker == engine.MarkerImplementDone && state.Rule3Applies(recipe.Phase) {
		return fmt.Sprintf("%s is in phase %s, before DONE: its spec loop has not passed the DONE marker, so IMPLEMENT DONE "+
			"was not checked and nothing was completed.  Implementation starts after DONE: finish the spec loop and emit DONE, "+
			"then `/bts-implement %s`.", recipe.ID, recipe.Phase, recipe.ID)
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

// doneOutOfReach says why a DONE marker ended a turn with no recipe
// active reached nothing, when a recipe moved past DONE without its gate
// sits in finalize, or "".  /bts-implement's Prerequisite 2 and doctor
// send such a recipe to DONE, but the stop hook decides a marker only for
// an active recipe and finalize is not one, so the marker passed unread
// and the recipe stayed marked (#218).  Each such recipe is named with the
// command that puts it back in its spec loop, where DONE reaches it.
func doneOutOfReach(root string) string {
	recipes, _ := state.ListRecipes(root)
	var named []string
	for _, r := range recipes {
		if back := engine.DoneWayBack(root, r); back != "" {
			named = append(named, fmt.Sprintf("%s (%s): run `%s`", r.ID, engine.DoneMovedPast(root, r), back))
		}
	}
	if len(named) == 0 {
		return ""
	}
	return "No recipe is active, so the DONE marker was not checked and nothing was completed.  A recipe moved past DONE without " +
		"its gate sits in finalize, where no marker reaches it: put it back in its spec loop first, then end a turn with the DONE " +
		"marker, and its gate runs on the spec.  " + strings.Join(named, "; ") + "."
}
