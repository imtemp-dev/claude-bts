package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #200, item 2: while the round's document is changed, every grant
// was reported as not applying because "draft.md changed since the round
// read it", though for a grant on another document or another revision
// restoring the text would not revive it.  Each grant says its own reason;
// one on the round's revision says the change, and that it applies again
// once the round's text is back.
func TestVerdict_WhileTheDocumentIsChangedEachGrantSaysItsOwnReason(t *testing.T) {
	root, id := t.TempDir(), "r-001-verdict"
	dir := state.RecipeDir(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	read := writeHashed(t, filepath.Join(dir, "draft.md"), "# the text the round read\n")
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocHash: read, Major: 1, FullPass: true, Status: "continue"}); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, filepath.Join(dir, "draft.md"), "# edited since\n")

	records := []state.OverrideRecord{
		{Gate: "verification_not_passed", Doc: "wireframe.md", DocHash: "sha256:w", Reason: "r"},
		{Gate: "full_pass_before_final", Doc: "draft.md", DocHash: "sha256:other", Reason: "r"},
		{Gate: "replicated_clean_pass", Doc: "draft.md", DocHash: read, Reason: "r"},
	}
	judge := NewOverrideJudge(root, id)
	for i, want := range []string{
		"granted on wireframe.md, while the gate reads draft.md",
		"granted on a revision of draft.md other than the one the gate judges",
		"applies again once the text the round read is back",
	} {
		applies, why := judge.Verdict(records, i)
		if applies || !strings.Contains(why, want) {
			t.Errorf("record %d: want %q, got applies=%v %q", i, want, applies, why)
		}
		if i < 2 && strings.Contains(why, "changed since") {
			t.Errorf("record %d: restoring the text would not revive it, so the change is not its reason: %q", i, why)
		}
	}
}
