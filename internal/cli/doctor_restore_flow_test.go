package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #210: a restore between an improve and finalize put that
// document back as its rounds read it, so the improve never reached
// finalize.  A restore of another document does not, and a restore before
// the improve does not either.
func TestCheckFlowCompliance_ARestoreExcusesOnlyTheImproveItUndid(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []state.ChangelogEntry
		warn  bool
	}{
		{"improve, then finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "finalize", Output: "final.md"}}, true},
		{"improve, restore of draft.md, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "restore", Output: "draft.md"}, {Action: "finalize", Output: "final.md"}}, false},
		{"improve with no output, restore of draft.md, finalize", []state.ChangelogEntry{
			{Action: "improve"}, {Action: "restore", Output: "draft.md"}, {Action: "finalize", Output: "final.md"}}, false},
		{"improve, restore of wireframe.md, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "restore", Output: "wireframe.md"}, {Action: "finalize", Output: "final.md"}}, true},
		{"restore, then improve, finalize", []state.ChangelogEntry{
			{Action: "restore", Output: "draft.md"}, {Action: "improve", Output: "draft.md"}, {Action: "finalize", Output: "final.md"}}, true},
		{"improve, verify, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "verify"}, {Action: "finalize", Output: "final.md"}}, false},
		// An improve a restore excused does not hide an earlier one that
		// reached finalize unverified (review S1).
		{"improve of draft.md, improve of wireframe.md, restore of wireframe.md, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "improve", Output: "wireframe.md"},
			{Action: "restore", Output: "wireframe.md"}, {Action: "finalize", Output: "final.md"}}, true},
		{"improve by path, restore by name, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: ".bts/specs/recipes/r-001-flow/draft.md"}, {Action: "restore", Output: "draft.md"},
			{Action: "finalize", Output: "final.md"}}, false},
		{"improve, sync-check, finalize", []state.ChangelogEntry{
			{Action: "improve", Output: "draft.md"}, {Action: "sync-check"}, {Action: "finalize", Output: "final.md"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := t.TempDir(), "r-001-flow"
			for _, e := range c.steps {
				e := e
				if err := state.AppendChangelog(root, id, &e); err != nil {
					t.Fatal(err)
				}
			}
			r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "finalize"}
			var warned bool
			for _, is := range checkFlowCompliance(state.RecipeDir(root, id), r, engine.OverrideView{}) {
				warned = warned || strings.Contains(is.message, "improve before finalize")
			}
			if warned != c.warn {
				t.Errorf("warns %v, want %v", warned, c.warn)
			}
		})
	}
}
