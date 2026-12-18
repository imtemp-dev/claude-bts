package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #150: an interrogate or review fix added files the recipe's tasks
// never named (TabScreen, SheetScreen, useStackOptions), and `bts
// interrogate pin --revert` refused a revert of the fix in them: a patch
// had to touch a file of tasks.json or the wireframe.  A fix recipe names
// none, so every pin on one was refused.  A file the recipe changed since
// its start counts now; a file it never changed, and a test, do not.

func gitIn(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// startedRecipe stamps the recipe's start on a committed tree.
func startedRecipe(t *testing.T, root, id string) {
	t.Helper()
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "base")
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.StampRecipeStart(root, r); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
}

func writeFileT(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func onePatch(f string) []byte {
	return []byte("--- a/" + f + "\n+++ b/" + f + "\n@@ -1 +1 @@\n-x\n+y\n")
}

func TestCheckMutationPatch_AFileTheRecipeAddedCounts(t *testing.T) {
	root, id := newBuildFixture(t)
	writeFileT(t, root, "src/other.py", "x\n")
	startedRecipe(t, root, id)
	// The interrogate fix adds a file the tasks never named.
	writeFileT(t, root, "src/tab_screen.py", "x\n")

	if _, err := checkMutationPatch(root, id, onePatch("src/tab_screen.py")); err != nil {
		t.Errorf("a revert in a file the recipe added is accepted: %v", err)
	}
	if _, err := checkMutationPatch(root, id, onePatch("src/other.py")); err == nil || !strings.Contains(err.Error(), "changed since its start") {
		t.Errorf("a file the recipe never changed is still refused, saying what counts: %v", err)
	}
	writeFileT(t, root, "tests/test_tab.py", "x\n")
	if _, err := checkMutationPatch(root, id, onePatch("tests/test_tab.py")); err == nil || !strings.Contains(err.Error(), "a test") {
		t.Errorf("a test the recipe added is still refused as a test: %v", err)
	}
}

// A fix recipe has no tasks.json or wireframe: the files it changed are
// its code.
func TestCheckMutationPatch_AFixRecipePinsInTheFilesItChanged(t *testing.T) {
	root := newModeProject(t)
	writeFileT(t, root, "src/relay.py", "x\n")
	id, err := executeRecipeCreate(root, "fix", "relay", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	startedRecipe(t, root, id)
	writeFileT(t, root, "src/relay.py", "y\n")
	if _, err := checkMutationPatch(root, id, onePatch("src/relay.py")); err != nil {
		t.Errorf("a fix recipe's revert in the file it changed is accepted: %v", err)
	}
}

// A start this checkout cannot diff from is said in the refusal.
func TestCheckMutationPatch_AnUnknownStartIsSaid(t *testing.T) {
	root, id := newBuildFixture(t)
	writeFileT(t, root, "src/tab_screen.py", "x\n")
	_, err := checkMutationPatch(root, id, onePatch("src/tab_screen.py"))
	if err == nil || !strings.Contains(err.Error(), "unknown here") {
		t.Errorf("no recorded start: the refusal says what the recipe changed is unknown, got %v", err)
	}
}
