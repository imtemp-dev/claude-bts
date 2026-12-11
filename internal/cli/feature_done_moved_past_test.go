package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #218 item 1: a feature-bound recipe moved past DONE on the command
// line, which then passed IMPLEMENT DONE through its gate, completed "via
// gate" by its last phase change alone.  The manifest now also says how it
// moved past DONE, and the item's status notes it; completed_via keeps
// meaning the terminal marker's via.
func TestFeatureManifest_SaysAForcedMovePastDone(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := state.LoadRecipeState(wa, id)
	if err != nil || r.Type != "build" {
		t.Fatalf("the fixture's item is a build: %+v %v", r, err)
	}
	// The changelog first: a phase change syncs the snapshot, and a
	// terminal one is frozen from then.
	if err := state.LogPhaseChangeVia(wa, id, "verify", "implement", state.PhaseViaCLI); err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(wa, id, "test", "complete", state.PhaseViaGate); err != nil {
		t.Fatal(err)
	}
	r.Phase = "complete"
	if err := state.SaveRecipeState(wa, r); err != nil {
		t.Fatal(err)
	}
	if err := feature.Sync(wa, id); err != nil {
		t.Fatal(err)
	}

	m := snapshotManifest(t)
	if m["completed_via"] != "gate" {
		t.Errorf("completed_via is the terminal marker's via, got %v", m["completed_via"])
	}
	if got, _ := m["moved_past_done"].(string); !strings.Contains(got, "verify → implement, set on the command line") {
		t.Errorf("the manifest must say how the recipe moved past DONE, got moved_past_done=%q", got)
	}
	if note := itemState(t, fid, items[0]).Note; !strings.Contains(note, "moved past DONE without its gate") {
		t.Errorf("the item's status must note the forced move past DONE, got note %q", note)
	}
}

// A recipe whose DONE passed through its gate has no such note.
func TestFeatureManifest_NoNoteWhenDonePassedItsGate(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(wa, id, "verify", "finalize", state.PhaseViaGate); err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(wa, id, "test", "complete", state.PhaseViaGate); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(wa, id)
	r.Phase = "complete"
	if err := state.SaveRecipeState(wa, r); err != nil {
		t.Fatal(err)
	}
	if err := feature.Sync(wa, id); err != nil {
		t.Fatal(err)
	}
	if got, ok := snapshotManifest(t)["moved_past_done"]; ok {
		t.Errorf("no moved_past_done when DONE's gate passed it, got %v", got)
	}
	if note := itemState(t, fid, items[0]).Note; strings.Contains(note, "moved past DONE") {
		t.Errorf("no note when DONE's gate passed it, got %q", note)
	}
}

// snapshotManifest reads the one snapshot manifest in the store as JSON
// fields.
func snapshotManifest(t *testing.T) map[string]any {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(os.Getenv(feature.StoreEnv), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == feature.ManifestFile && filepath.Base(filepath.Dir(p)) == feature.SnapshotDir {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("one snapshot manifest, got %v", found)
	}
	m := map[string]any{}
	if err := state.ReadJSON(found[0], &m); err != nil {
		t.Fatal(err)
	}
	return m
}
