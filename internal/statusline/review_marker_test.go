package statusline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #208: a round the user sent from a local review page that nothing
// takes showed nowhere the user looks while working; the status line marks
// it next to the phase.
func TestRenderRecipeSegment_MarksAnUnattendedReviewRound(t *testing.T) {
	root := t.TempDir()
	id := "r-1-review"
	if err := os.MkdirAll(state.RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".bts", "local"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "build", Phase: "scoping"}); err != nil {
		t.Fatal(err)
	}
	if got := renderRecipeSegment(root); strings.Contains(got, "✉") {
		t.Fatalf("no rounds, no mark: %q", got)
	}
	sub := review.RecipeSubject(root, id)
	_ = review.PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "count": 1, "status": "submitted", "kind": "confirm", "submitted": "2026-12-10T23:15:37Z"})
	if got := renderRecipeSegment(root); !strings.Contains(got, "✉1 ") {
		t.Fatalf("a round nothing takes is marked: %q", got)
	}
	if err := review.TouchWaiting(sub); err != nil {
		t.Fatal(err)
	}
	if got := renderRecipeSegment(root); strings.Contains(got, "✉") {
		t.Fatalf("a wait takes it: no mark, got %q", got)
	}
}
