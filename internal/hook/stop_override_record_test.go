package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #174: the Stop hook records, on the phase change a completion
// marker makes, which overrides that marker's gates applied, so the
// reports keep them after the text or code they were pinned to changes.
// The entry is read raw, so these tests compile against the code before
// the record existed and can be shown failing there.

// rawPhaseEntry is the last changelog entry moving the recipe into
// phase, as raw JSON.
func rawPhaseEntry(t *testing.T, root, recipeID, phase string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(state.ChangelogPath(root, recipeID))
	if err != nil {
		t.Fatal(err)
	}
	var last map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e map[string]any
		if json.Unmarshal([]byte(line), &e) == nil && e["action"] == "phase" &&
			strings.HasSuffix(e["result"].(string), "→ "+phase) {
			last = e
		}
	}
	if last == nil {
		t.Fatalf("no phase change into %s in the changelog:\n%s", phase, data)
	}
	return last
}

func TestSpecDone_RecordsTheOverrideItPassedUnder(t *testing.T) {
	root, recipeID := falsifierGateFixture(t)
	h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, recipeID), "final.md"))
	if err != nil || !ok {
		t.Fatalf("hash final.md: %v ok=%v", err, ok)
	}
	if err := state.AppendOverride(root, recipeID, &state.OverrideRecord{
		Gate: "falsifier_assigned", Doc: "final.md", DocHash: h,
		Reason: "the invariant's probe ships with the migration",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("the override pinned to final.md as it is must carry DONE, blocked with: %s", out.Reason)
	}

	passed, _ := rawPhaseEntry(t, root, recipeID, "finalize")["passed"].(map[string]any)
	if passed == nil || passed["marker"] != "DONE" {
		t.Fatalf("the finalize entry must record the marker DONE passed, got %v", passed)
	}
	refs, _ := passed["overrides"].([]any)
	if len(refs) != 1 {
		t.Fatalf("the finalize entry must record the one override DONE passed under, got %v", passed["overrides"])
	}
	ref, _ := refs[0].(map[string]any)
	if ref["gate"] != "falsifier_assigned" || ref["doc"] != "final.md" || ref["doc_hash"] != h {
		t.Errorf("the record must name the grant applied, by gate, document and revision, got %v", ref)
	}
}

// IMPLEMENT DONE records the override its gates applied on the phase
// change into complete.
func TestImplementDone_RecordsTheOverrideItPassedUnder(t *testing.T) {
	root, recipeID := setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	recordImplHash(t, root, recipeID)
	if err := os.Remove(state.InterrogatePath(root, recipeID)); err != nil {
		t.Fatal(err)
	}
	h, err := state.RecipeImplHash(root, recipeID)
	if err != nil || h == "" {
		t.Fatalf("fingerprint: %q %v", h, err)
	}
	if err := state.AppendOverride(root, recipeID, &state.OverrideRecord{
		Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: h, Reason: "the user decided to ship without it",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("the override pinned to the code as it is must carry IMPLEMENT DONE, blocked with: %s", out.Reason)
	}
	passed, _ := rawPhaseEntry(t, root, recipeID, "complete")["passed"].(map[string]any)
	refs, _ := passed["overrides"].([]any)
	if passed == nil || passed["marker"] != "IMPLEMENT DONE" || len(refs) != 1 {
		t.Fatalf("the complete entry must record IMPLEMENT DONE passed under one override, got %v", passed)
	}
	if ref, _ := refs[0].(map[string]any); ref["gate"] != "interrogate_clean" || ref["doc"] != state.CodeDoc || ref["doc_hash"] != h {
		t.Errorf("the record must name the grant applied, by gate, document and revision, got %v", ref)
	}
}

// A build recipe's DONE records its own marker, and an empty list when no
// override applied.
func TestBuildSpecDone_RecordsThatNoOverrideApplied(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Critical: 0, Major: 0, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("one clean review with the evidence in place must finalize: %s", out.Reason)
	}
	passed, _ := rawPhaseEntry(t, root, id, "finalize")["passed"].(map[string]any)
	refs, isList := passed["overrides"].([]any)
	if passed == nil || passed["marker"] != "DONE build" || !isList || len(refs) != 0 {
		t.Errorf("the finalize entry must record DONE build passed with no override, as an empty list, got %v", passed)
	}
}

// A marker passed with no override records that none applied, which is
// not the same as an entry that records nothing.
func TestSpecDone_RecordsThatNoOverrideApplied(t *testing.T) {
	root, recipeID := falsifierGateFixture(t)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, recipeID), "final.md"), []byte("# Final\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("a spec with no invariant to falsify passes DONE, blocked with: %s", out.Reason)
	}
	passed, _ := rawPhaseEntry(t, root, recipeID, "finalize")["passed"].(map[string]any)
	refs, isList := passed["overrides"].([]any)
	if passed == nil || passed["marker"] != "DONE" || !isList || len(refs) != 0 {
		t.Errorf("the finalize entry must record DONE passed with no override, as an empty list, got %v", passed)
	}
}
