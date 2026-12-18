package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// executeRecipeCancel cancels the recipe named by id, or with no id the one
// cancelTarget resolves, once cancelRefused lets it.  It took no id and
// cancelled the first recipe in progress by name, which could be one merged
// in from another worktree, whose cancel then reached that worktree's branch
// and its feature item (bts #316).
func executeRecipeCancel(root, id, sessionID string, w io.Writer) error {
	var r *state.RecipeState
	if id != "" {
		if id != filepath.Base(id) {
			return fmt.Errorf("no recipe %q in this worktree; give a recipe id, as `bts recipe status` lists them", id)
		}
		loaded, err := state.LoadRecipeState(root, id)
		if err != nil {
			return fmt.Errorf("no recipe %s in this worktree: %w", id, err)
		}
		r = loaded
	} else {
		resolved, err := cancelTarget(root, sessionID)
		if err != nil {
			return err
		}
		if resolved == nil {
			fmt.Fprintln(w, "No recipe in progress to cancel."+arrivedNote(root))
			return nil
		}
		r = resolved
	}
	if err := cancelRefused(root, r, sessionID); err != nil {
		return err
	}

	previousPhase := r.Phase
	r.Phase = "cancelled"
	if err := state.SaveRecipeState(root, r); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	// Through the phase log, so the observers see it: a feature-bound
	// recipe's cancellation reaches the feature store, and its item can be
	// claimed again.  The metric matches every other path.
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      r.ID,
		Phase:         "cancelled",
		PreviousPhase: previousPhase,
	})
	if err := state.LogPhaseChangeVia(root, r.ID, previousPhase, "cancelled", state.PhaseViaCLI); err != nil {
		fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
	}
	fmt.Fprintf(w, "Recipe %s cancelled.\n", r.ID)
	return nil
}

// cancelTarget is the recipe a cancel with no id means: the one in
// progress this session owns, else the only one in progress here.  More
// than one, none of them this session's, is refused: nothing says which.
func cancelTarget(root, sessionID string) (*state.RecipeState, error) {
	if sessionID != "" {
		if r, err := state.ActiveRecipeFor(root, sessionID); err == nil && r != nil && r.OwnerSession == sessionID {
			return r, nil
		}
	}
	open, err := state.RecipesInProgress(root)
	if err != nil {
		return nil, err
	}
	switch len(open) {
	case 0:
		return nil, nil
	case 1:
		return open[0], nil
	}
	ids := make([]string, 0, len(open))
	for _, o := range open {
		ids = append(ids, fmt.Sprintf("%s (owner %s)", o.ID, shortOwner(o.OwnerSession)))
	}
	return nil, fmt.Errorf("%d recipes are in progress in this worktree (%s), and none is this session's: name the one to cancel, `bts recipe cancel <id>`",
		len(open), strings.Join(ids, ", "))
}

// cancelRefused says why r may not be cancelled from here, or nil.
func cancelRefused(root string, r *state.RecipeState, sessionID string) error {
	switch r.Phase {
	case "complete", "cancelled":
		return fmt.Errorf("recipe %s is %s; there is nothing to cancel", r.ID, r.Phase)
	}
	if err := state.CheckWorkedHere(root, r, sessionID); err != nil {
		return err
	}
	// Outside Claude Code there is no session to compare: a person in a
	// terminal may cancel a recipe whose session is gone.
	if sessionID != "" && r.OwnerSession != "" && r.OwnerSession != sessionID {
		return fmt.Errorf("session %s works recipe %s, not this one: cancel it from that session, or run `bts recipe claim %s` here first, as a command of its own, to take it over",
			shortOwner(r.OwnerSession), r.ID, r.ID)
	}
	return nil
}

// arrivedNote names the recipes in progress that came from another
// worktree, which this one leaves alone, or "".
func arrivedNote(root string) string {
	arrived := state.RecipesArrived(root)
	if len(arrived) == 0 {
		return ""
	}
	ids := make([]string, 0, len(arrived))
	for _, r := range arrived {
		ids = append(ids, r.ID)
	}
	return fmt.Sprintf(" (merged in from another worktree, which works it, so left alone here: %s)", strings.Join(ids, ", "))
}

// shortOwner is a session id as the hooks print it.
func shortOwner(id string) string {
	if id == "" {
		return "none"
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
