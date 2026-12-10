package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A stale grant's row says why it does not apply, in the table and in
// --json: status and doctor never name a stale grant, so `override list`
// is where its reason is read.
func TestOverrideList_AStaleRowSaysWhy(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	if err != nil || !ok {
		t.Fatalf("hash draft.md: %v %v", ok, err)
	}
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "falsifier_assigned", Doc: "draft.md", DocHash: h, Reason: "written by hand",
	}); err != nil {
		t.Fatal(err)
	}
	const want = "granted on draft.md, while the gate reads final.md"
	js, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id, "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		State string `json:"state"`
		Why   string `json:"why"`
	}
	if err := json.Unmarshal([]byte(js), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("--all --json must give the one record: %v\n%s", err, js)
	}
	if rows[0].State != "stale" || rows[0].Why != want {
		t.Errorf("the stale row must say why it does not apply (%q), got %+v", want, rows[0])
	}
	text, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id, "--all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "WHY") || !strings.Contains(text, want) {
		t.Errorf("the table must show why the row is stale, got:\n%s", text)
	}
}
