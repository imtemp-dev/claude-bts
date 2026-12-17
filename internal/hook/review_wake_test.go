package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #208 gap 1: a coordinator opened a local review page for its fix
// spec, held the decision spec-confirm and ended its turn with no `bts
// review wait` running.  The owner pressed Confirm; nothing woke the
// session for three hours, and nothing told it once it was back.

// localReviewRecipe is a fix recipe in phase debate with a local review
// page and the open decision spec-confirm, as in the incident.
func localReviewRecipe(t *testing.T) (root, id string, sub review.Subject) {
	t.Helper()
	root = setupPreCompactRoot(t)
	id = "r-001-test"
	seedRecipe(t, root, id, "debate")
	r, _ := state.LoadRecipeState(root, id)
	r.Type = "fix"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "fix-spec.md"), []byte("# Fix spec\n"), 0644); err != nil {
		t.Fatal(err)
	}
	sub = review.RecipeSubject(root, id)
	if _, err := review.AttachLocal(sub, "http://127.0.0.1:1/p/r-001-test/?t=x", "spec"); err != nil {
		t.Fatal(err)
	}
	if _, err := state.HoldDecision(root, id, &state.DecisionEvent{Key: "spec-confirm", Question: "Confirm fix-spec v1?"}); err != nil {
		t.Fatal(err)
	}
	return root, id, sub
}

// sendRound writes a round the user sent from the local page, as the page
// stores it.
func sendRound(t *testing.T, sub review.Subject, n int, kind string) {
	t.Helper()
	dir := filepath.Join(review.DataPath(sub), "rounds")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"round": n, "kind": kind, "status": "submitted", "submitted": "2026-12-10T23:15:37Z", "count": 1})
	if err := os.WriteFile(filepath.Join(dir, "r-1.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func stopBlock(t *testing.T, root string) string {
	t.Helper()
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "Sent the link; waiting for the owner."})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision != "block" {
		return ""
	}
	return out.Reason
}

// Ending the turn with nothing waiting for the page is blocked with the
// command that waits; with a wait running it is allowed.
func TestStop_ALocalReviewWaitingOnTheUserNeedsAWaitingSession(t *testing.T) {
	root, _, sub := localReviewRecipe(t)
	got := stopBlock(t, root)
	if !strings.Contains(got, "bts review wait r-001-test") || !strings.Contains(got, "run_in_background") {
		t.Fatalf("the stop must ask for a background wait, got %q", got)
	}
	if err := review.TouchWaiting(sub); err != nil {
		t.Fatal(err)
	}
	if got := stopBlock(t, root); got != "" {
		t.Fatalf("with a session waiting the turn may end, got %q", got)
	}
}

// A round the user sent that no session took blocks the stop, waiting
// session or not, and names the round and the import.
func TestStop_ARoundNoSessionTookIsTakenBeforeTheTurnEnds(t *testing.T) {
	root, _, sub := localReviewRecipe(t)
	if err := review.TouchWaiting(sub); err != nil {
		t.Fatal(err)
	}
	sendRound(t, sub, 1, "confirm")
	got := stopBlock(t, root)
	if !strings.Contains(got, "round 1 (confirm") || !strings.Contains(got, "bts review import r-001-test") {
		t.Fatalf("the stop must name the round and the import, got %q", got)
	}
}

// The prompt names such a round in any phase; before, the reminder spoke
// only in discovery and scoping or with open work on the page.
func TestUserPromptSubmit_NamesARoundNoSessionTook(t *testing.T) {
	root, id, sub := localReviewRecipe(t)
	recipe, _ := state.LoadRecipeState(root, id)
	if got := reviewReminder(root, recipe); got != "" {
		t.Fatalf("nothing sent, nothing open: no reminder, got %q", got)
	}
	sendRound(t, sub, 1, "confirm")
	got := reviewReminder(root, recipe)
	if !strings.Contains(got, "round 1 (confirm, sent 2026-12-10T23:15:37Z)") || !strings.Contains(got, "bts review import r-001-test") {
		t.Errorf("the reminder must name the round, got %q", got)
	}
}

// A claude.ai page is not read: its rounds are the platform's, and its
// comment notifications wake a watching session.
func TestStop_AClaudeAIPageIsNotHeld(t *testing.T) {
	root := setupPreCompactRoot(t)
	seedRecipe(t, root, "r-001-test", "debate")
	if _, err := review.Attach(review.RecipeSubject(root, "r-001-test"), "https://claude.ai/artifact/x", "spec"); err != nil {
		t.Fatal(err)
	}
	if _, err := state.HoldDecision(root, "r-001-test", &state.DecisionEvent{Key: "spec-confirm", Question: "Confirm?"}); err != nil {
		t.Fatal(err)
	}
	if got := stopBlock(t, root); strings.Contains(got, "review") {
		t.Fatalf("a claude.ai page does not hold the stop, got %q", got)
	}
}
