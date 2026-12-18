package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts recipe claim <id>: make this worktree the one that works the recipe
// (its Origin, bts #316), and the Claude Code session that runs it the
// recipe's owner. The CLI never sees a session id; the PostToolUse hook
// does, and binds the session whose Bash call ran this command
// (internal/hook/ownership.go). Run outside Claude Code, it changes only
// the worktree.
var recipeClaimCmd = &cobra.Command{
	Use:   "claim <recipe-id>",
	Short: "Make this worktree, and the Claude Code session that runs this, the recipe's (the session is bound by the bts hook)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		return executeRecipeClaim(root, args[0], os.Stdout)
	},
}

// executeRecipeClaim records this worktree on the recipe and leaves the
// owner request the PostToolUse hook binds the session by.
func executeRecipeClaim(root, id string, w io.Writer) error {
	recipe, err := checkClaimable(root, id)
	if err != nil {
		return err
	}
	// This worktree works it from now on, also a recipe that came in from
	// another worktree, which this worktree then no longer leaves alone.
	if recipe.Origin == "" || recipe.Origin != state.WorktreeID(root) {
		if err := state.StampOrigin(root, recipe); err != nil {
			return err
		}
		if err := state.SaveRecipeState(root, recipe); err != nil {
			return fmt.Errorf("record this worktree on %s: %w", recipe.ID, err)
		}
	}
	// The hook binds the session only when this request is waiting: text
	// that merely names this command ran nothing and leaves none.
	if err := state.WriteOwnerRequest(root, recipe.ID, "claim"); err != nil {
		return fmt.Errorf("record the claim request: %w", err)
	}
	prev := recipe.OwnerSession
	if prev == "" {
		prev = "none"
	}
	fmt.Fprintf(w, "Claiming %s (owner session now: %s). This worktree works it now. The bts PostToolUse hook binds the Claude Code session that ran this command; "+
		"outside Claude Code the owner session stays as it is. Check with `bts recipe status`.\n", recipe.ID, prev)
	return nil
}

// checkClaimable returns the recipe when it exists and is still open, and
// is not a feature item's recipe that another worktree still holds or
// whose attempt already ended.
func checkClaimable(root, id string) (*state.RecipeState, error) {
	recipe, err := state.LoadRecipeState(root, id)
	if err != nil {
		return nil, fmt.Errorf("no recipe %s: %w", id, err)
	}
	switch recipe.Phase {
	case "complete", "cancelled":
		return nil, fmt.Errorf("recipe %s is %s; there is nothing to claim", id, recipe.Phase)
	}
	if !state.Arrived(root, recipe) || recipe.Feature == "" {
		return recipe, nil
	}
	// A feature item's recipe that came in with a merge or a rebase.  The
	// store's claim names the worktree that works it: while that worktree
	// holds it, it is worked or finished there, and a takeover here would
	// leave two worktrees on one item, or reopen a finished attempt with
	// this worktree's stale copy.  A claim naming this worktree is its own
	// recipe, whose id here was lost.
	// A cancelled attempt leaves the item open for a new one; the copy here
	// is left as it is, so the restack or merge that brings the cancel
	// replaces it cleanly.
	anew := fmt.Sprintf("the item is open again: claim it for a new attempt here with `bts recipe create --feature %s --item %s`, and leave this stale copy as it is",
		recipe.Feature, recipe.FeatureItem)
	w := state.FeatureClaimOf(recipe).Worktree
	if w != "" && !state.SamePath(w, root) {
		if there, err := state.LoadRecipeState(w, recipe.ID); err == nil {
			switch {
			case state.Unfinished(there):
				return nil, fmt.Errorf("recipe %s is item %s's, which worktree %s still works (phase %s there): work it there.  "+
					"To move the item here instead, cancel it there, then claim the item for a new attempt here with `bts recipe create --feature %s --item %s`",
					recipe.ID, recipe.FeatureItem, w, there.Phase, recipe.Feature, recipe.FeatureItem)
			case there.Phase == "cancelled":
				return nil, fmt.Errorf("recipe %s is item %s's, which worktree %s cancelled: %s", recipe.ID, recipe.FeatureItem, w, anew)
			}
			return nil, fmt.Errorf("recipe %s is item %s's, which worktree %s finished (phase %s there); this copy is older: merge that worktree's branch here instead of taking it over",
				recipe.ID, recipe.FeatureItem, w, there.Phase)
		}
	}
	switch outcome := state.FeatureAttemptOutcome(recipe); outcome {
	case "":
	case "cancelled":
		return nil, fmt.Errorf("recipe %s is item %s's, whose attempt a%d was cancelled in the feature store: %s", recipe.ID, recipe.FeatureItem, recipe.FeatureAttempt, anew)
	default:
		return nil, fmt.Errorf("recipe %s is item %s's, whose attempt a%d ended %s in the feature store; this copy is older: merge the branch that ended it instead of taking it over",
			recipe.ID, recipe.FeatureItem, recipe.FeatureAttempt, outcome)
	}
	return recipe, nil
}
