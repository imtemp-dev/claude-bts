package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #202: the resume summary printed "Pending findings: N" from the
// verify log's last round in every phase after DONE, which passes a round
// with findings open only under overrides recorded to finish with them.
// The count is the spec loop's, so it is shown only while the loop runs.
func TestBuildWorkState_PendingFindingsOnlyInTheSpecLoop(t *testing.T) {
	failed := `{"iteration":3,"critical":0,"major":2,"minor":0,"status":"failed","failed_by":"round_cap"}` + "\n"
	for phase, want := range map[string]int{
		"verify": 2, "improve": 2, "draft": 2, "falsify": 2,
		"implement": 0, "test": 0, "review": 0, "sync": 0,
	} {
		root := setupWorkStateRoot(t)
		id := "r-pending-" + phase
		saveTestRecipe(t, root, id, phase)
		if err := os.WriteFile(filepath.Join(RecipeDir(root, id), "verify-log.jsonl"), []byte(failed), 0644); err != nil {
			t.Fatal(err)
		}
		ws, err := BuildWorkState(root)
		if err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
		if ws.PendingFindings != want {
			t.Errorf("phase %s: PendingFindings = %d, want %d", phase, ws.PendingFindings, want)
		}
		if shown := strings.Contains(ws.Summary, "Pending findings"); shown != (want > 0) {
			t.Errorf("phase %s: summary shows pending findings = %v, want %v:\n%s", phase, shown, want > 0, ws.Summary)
		}
	}
}
