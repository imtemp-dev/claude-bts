package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #196: an unpinned code-gate grant, written by hand, on a recipe
// whose code has no fingerprint (no tasks.json naming a file, outside a git
// repository).  The stop hook reads no override of a code gate there
// (implementGate returns the block before it looks), so the reports must
// not count the grant in force.
func TestRecipeOverrides_CodeGrantWithNoFingerprintIsNotInForce(t *testing.T) {
	root := t.TempDir()
	id := "r-001-nofp"
	if err := os.MkdirAll(state.RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "review"}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if h, err := state.RecipeImplHash(root, id); err == nil && h != "" {
		t.Skipf("the fixture has a code fingerprint (%s), so it cannot show the case", h)
	}
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "review_before_done", Doc: state.CodeDoc, Reason: "written by hand",
	}); err != nil {
		t.Fatal(err)
	}
	v, err := RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.InForce) != 0 {
		t.Errorf("the hook reads no code-gate override without a fingerprint, so none is in force; got %+v", v.InForce)
	}
	if len(v.Stale) != 1 || v.Stale[0].Gate != "review_before_done" {
		t.Errorf("the grant must be reported as not applying, got %+v", v)
	}
}

// Two grants of one gate both stand (one names no document, one names
// draft.md) and both match what the gate judges.  The hook applies the
// later one only (state.ActiveOverride), so only it is in force; the other
// is reported as replaced, not counted twice.
func TestRecipeOverrides_OnlyTheGrantTheHookChoosesIsInForce(t *testing.T) {
	root := t.TempDir()
	id := "r-001-two"
	dir := state.RecipeDir(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "verify"}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte("# Draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	h, ok, err := state.FileContentHash(filepath.Join(dir, "draft.md"))
	if err != nil || !ok {
		t.Fatalf("hash draft.md: %v %v", ok, err)
	}
	line, _ := json.Marshal(state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocHash: h, Major: 2, FullPass: true, Status: "continue"})
	if err := os.WriteFile(filepath.Join(dir, "verify-log.jsonl"), append(line, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"", "draft.md"} {
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: "verification_not_passed", Doc: doc, DocHash: h, Reason: "the owner decided",
		}); err != nil {
			t.Fatal(err)
		}
	}
	v, err := RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.InForce) != 1 || v.InForce[0].Doc != "draft.md" {
		t.Errorf("the hook applies the later grant only, so it alone is in force; got %+v", v.InForce)
	}
	if len(v.Stale) != 1 || v.Stale[0].Doc != "" || !strings.Contains(v.Stale[0].Why, "later record") {
		t.Errorf("the earlier grant is replaced by the later one, got %+v", v.Stale)
	}
}
