package hook

import (
	"fmt"
	"path/filepath"
	"strings"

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
//
// It gates the recipe it is named, not the one the worktree sorts first: a
// recipe merged in unfinished from another worktree can sort before this
// session's own (bts #294).  The name settles which recipe; ownership
// settles whether this session may complete it.  One that came in from
// another worktree is refused unless this session owns it (bts #316).  A
// recipe no session owns, or a finish run with no session, completes only
// the one recipe in progress here: with more, nothing says which is this
// session's.
func Finish(root, recipeID, sessionID string) (*FinishResult, error) {
	if recipeID != filepath.Base(recipeID) {
		return nil, fmt.Errorf("no recipe %q in this worktree; give a recipe id, as `bts recipe status` lists them", recipeID)
	}
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		// The recipe's own recipe.json may be what hides it (plan N5).
		for _, b := range state.UnreadableRecipes(root) {
			if b.ID == recipeID {
				return nil, fmt.Errorf("%s cannot be read (%v), so %s is not seen as active; restore it (`git show HEAD:%s` if it is tracked) or repair the JSON", b.Path, b.Err, recipeID, b.Path)
			}
		}
		return nil, fmt.Errorf("no recipe %s in this worktree", recipeID)
	}
	// A finished recipe is refused as finished below, from wherever it
	// came: there is nothing to take over.
	if r.Phase != "complete" && r.Phase != "cancelled" {
		if err := state.CheckWorkedHere(root, r, sessionID); err != nil {
			return nil, err
		}
	}
	if !state.InProgress(r.Phase) {
		// A finalized spec takes no marker: DONE would run the spec gate
		// on it again.
		if back := engine.DoneWayBack(root, r); back != "" {
			return nil, fmt.Errorf("%s was moved past DONE without its gate and sits in finalize: run `%s`, then finish it", recipeID, back)
		}
		if r.Phase == "" {
			return nil, fmt.Errorf("%s records no phase, so it is not in progress: set the phase its work is at (`bts recipe log %s --phase <phase>`), then finish it", recipeID, recipeID)
		}
		return nil, fmt.Errorf("%s is in phase %s, not in progress; finish completes a recipe in progress", recipeID, r.Phase)
	}
	if sessionID == "" || r.OwnerSession == "" {
		open, err := state.RecipesInProgress(root)
		if err != nil {
			return nil, err
		}
		if len(open) > 1 {
			ids := make([]string, 0, len(open))
			for _, o := range open {
				ids = append(ids, fmt.Sprintf("%s (owner %s)", o.ID, shortSession(o.OwnerSession)))
			}
			how := fmt.Sprintf("run `bts recipe claim %s` in the session that works it, then finish it there", recipeID)
			if sessionID == "" && r.OwnerSession != "" {
				// A claim would change nothing: the owner is known, and
				// this run cannot show it is that session.
				how = fmt.Sprintf("this run has no session id (CLAUDE_CODE_SESSION_ID is unset), and session %s works %s: "+
					"finish it from that session, or end that session's turn with its marker", shortSession(r.OwnerSession), recipeID)
			}
			return nil, fmt.Errorf("%d recipes are in progress in this worktree (%s), and nothing ties %s to this session; %s",
				len(open), strings.Join(ids, ", "), recipeID, how)
		}
	}
	res := &FinishResult{Marker: FinishMarker(r), From: r.Phase}
	out, err := (&stopHandler{}).decideRecipe(root, &HookInput{
		SessionID: sessionID, CWD: root, HookEventName: "Stop", LastAssistantMessage: markerTag(res.Marker),
	}, r)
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
