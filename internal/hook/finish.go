package hook

import (
	"fmt"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// FinishResult is what `bts recipe finish` did: the marker it judged (the
// engine's name, engine.MarkerLabel prints it), and the recipe's phase
// before and after, or the gate's block reason.
type FinishResult struct {
	Marker   string
	From, To string
	Blocked  string
}

// FinishMarker is the completion marker a recipe would print now, as the
// engine names it: FIX DONE for a fix recipe, IMPLEMENT DONE in an
// implement phase, DONE in the spec loop.
func FinishMarker(r *state.RecipeState) string {
	switch {
	case r.Type == "fix":
		return engine.MarkerFixDone
	case state.IsImplementPhase(r.Phase):
		return engine.MarkerImplementDone
	}
	return engine.MarkerDone
}

// Finish runs, now, the completion gate the Stop hook runs when a turn ends
// with the recipe's marker: the same checks, the same phase change via the
// gate, the same ownership rule.  It is for a session that must go on
// after the recipe completes, as a Multica run does, which ends at its
// stop (trial problem #155).  The stop-block budget does not apply: that
// bounds a hook repeating one block, and a command reports and returns.
func Finish(root, recipeID, sessionID string) (*FinishResult, error) {
	r, err := state.GetActiveRecipe(root)
	if err != nil {
		return nil, err
	}
	if r == nil || r.ID != recipeID {
		// The recipe's own recipe.json may be what hides it (plan N5).
		for _, b := range state.UnreadableRecipes(root) {
			if b.ID == recipeID {
				return nil, fmt.Errorf("%s cannot be read (%v), so %s is not seen as active; restore it (`git show HEAD:%s` if it is tracked) or repair the JSON", b.Path, b.Err, recipeID, b.Path)
			}
		}
		active := "none"
		if r != nil {
			active = r.ID
		}
		return nil, fmt.Errorf("%s is not the active recipe (active: %s); finish completes the recipe this worktree is working", recipeID, active)
	}
	res := &FinishResult{Marker: FinishMarker(r), From: r.Phase}
	out, err := (&stopHandler{}).decide(root, &HookInput{
		SessionID: sessionID, CWD: root, HookEventName: "Stop", LastAssistantMessage: markerTag(res.Marker),
	})
	if err != nil {
		return nil, err
	}
	if out != nil && out.Decision == "block" {
		res.Blocked = out.Reason
	}
	if after, err := state.LoadRecipeState(root, recipeID); err == nil {
		res.To = after.Phase
	}
	return res, nil
}
