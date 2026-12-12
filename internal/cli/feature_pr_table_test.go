package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #270: final.md's falsifier table is written on the skeleton, before
// the mutations name their tests, and the pull request copied it with an
// empty Test column.  The pull request's table is rendered from the
// falsifier records.
func TestFeaturePR_InvariantTableFromTheRecords(t *testing.T) {
	_, main, fid, _, items, gh := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(wa, id)
	_ = os.WriteFile(filepath.Join(dir, "domain.md"), []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n| INV-001 | a is one | a.js |\n"), 0644)
	// final.md's table as written on the skeleton: no test named.
	final := "# Door\n\nThe door opens.\n\n## 2. Invariants and their falsifiers\n\n| Invariant | Test | Command |\n| --- | --- | --- |\n| INV-001 |  | `node --test test/a.test.js` |\n"
	_ = os.WriteFile(filepath.Join(dir, "final.md"), []byte(final), 0644)
	_ = state.SaveBuildEvidence(wa, id, &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "node --test test/a.test.js", Mutation: &state.MutationRun{Expect: "a is one"}},
	}})
	commitFile(t, wa, "door.txt", "door\n")
	complete(t, wa, id)
	if _, _, err := feature.OpenDraftPR(wa, fid, items[0]); err != nil {
		t.Fatal(err)
	}
	body := gh.bodies[0]
	if !strings.Contains(body, "| INV-001 | `a is one` | `node --test test/a.test.js` |") {
		t.Errorf("the table names the recorded test:\n%s", body)
	}
}
