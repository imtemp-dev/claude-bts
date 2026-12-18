package hook

import (
	"fmt"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A round the user sends from a local review page reaches a session only
// through `bts review wait`, which returns when it arrives.  A session that
// opened the page and ended its turn without one left the user's Confirm
// unseen for three hours while they believed the work was moving (bts
// #208).  These are the checks the stop and user-prompt hooks make for it.

// pendingRoundsLine names the rounds the user sent from a local page that
// no session has taken, or "" when there are none (or the page is not
// local: a claude.ai page's rounds are read with ArtifactData).
func pendingRoundsLine(sub review.Subject) string {
	s, err := review.Load(sub)
	if err != nil || s.Surface != review.SurfaceLocal {
		return ""
	}
	// One reading with the page and `bts review status` (review.Attend).
	// A round taken by a session that is not in a turn is as unanswered
	// as one never taken; at a stop, that includes this session's own,
	// since its marker reads idle from the stop on.
	a, err := review.Attend(sub)
	if err != nil || len(a.Pending)+len(a.Stalled) == 0 {
		return ""
	}
	var parts []string
	for _, p := range a.Pending {
		at := p.Submitted
		if at == "" {
			at = "an unknown time"
		}
		parts = append(parts, fmt.Sprintf("round %d (%s, sent %s)", p.Round, p.Kind, at))
	}
	what := "no session has taken it"
	if len(a.Stalled) > 0 {
		for _, n := range a.Stalled {
			parts = append(parts, fmt.Sprintf("round %d (taken, not answered)", n))
		}
		what = "no session in a turn is answering it"
	}
	return fmt.Sprintf("The user sent %s from the review page, and %s: run `bts review import %s` "+
		"and follow /bts-review-page (§ Round, § Update plan or § Confirm, by the round's kind) before ending the turn.",
		strings.Join(parts, ", "), what, sub.Arg())
}

// reviewStopBlock is the stop hook's block for a recipe whose review runs
// on a local page: a round the user sent that no session took, or a review
// that waits on the user (an open decision, open work on the page, or the
// recipe in discovery or scoping) with no session waiting for their next
// round.  "" when the turn may end.  The stop hook's block budget stands
// it down after repeated blocks on the same reason.
func reviewStopBlock(root string, recipe *state.RecipeState) string {
	sub := review.RecipeSubject(root, recipe.ID)
	s, err := review.Load(sub)
	if err != nil || s.Surface != review.SurfaceLocal || s.URL == "" {
		return ""
	}
	if line := pendingRoundsLine(sub); line != "" {
		return line
	}
	if review.SessionWaiting(sub) || !reviewAwaitsUser(root, recipe, sub) {
		return ""
	}
	return fmt.Sprintf("Recipe %s waits on the user's answer on its review page (%s), and no session is waiting for it: "+
		"a round they send now reaches nobody until a session checks.  Run `bts review wait %s` with run_in_background, "+
		"then end the turn (/bts-review-page § Local page, Wait).", recipe.ID, s.URL, recipe.ID)
}

// reviewAwaitsUser says whether the recipe's review is under way on its
// page: the recipe is in discovery or scoping, holds an open decision, or
// the page holds open work.
func reviewAwaitsUser(root string, recipe *state.RecipeState, sub review.Subject) bool {
	if recipe.Phase == "discovery" || recipe.Phase == "scoping" {
		return true
	}
	if open, err := state.OpenDecisions(root, recipe.ID); err == nil && len(open) > 0 {
		return true
	}
	open, err := review.OpenWork(sub, "")
	return err == nil && len(open) > 0
}
