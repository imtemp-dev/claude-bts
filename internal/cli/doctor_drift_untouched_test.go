package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #312: a completed fix that answers by its tasks.json silenced the
// fingerprint warning of every recipe it amends, even one none of whose
// files it touched.  Repeatable --amends makes naming an extra target
// cheap, so a fix could clear a warning it had nothing to do with.
func TestCompleteDrift_AFixThatTouchedNoneOfTheTargetsFilesLeavesItsWarning(t *testing.T) {
	root := newModeProject(t)
	var targets []string
	for _, name := range []string{"card", "clip"} {
		id := completedRecipe(t, root, name)
		dir := state.RecipeDir(root, id)
		_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
		_ = os.WriteFile(filepath.Join(root, "src", name+".ts"), []byte("export const "+name+" = 1\n"), 0644)
		_ = os.WriteFile(filepath.Join(dir, "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":"src/`+name+`.ts","action":"create","status":"done"}]}`), 0644)
		// Its tests ran on other code than is there now.
		_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts","impl_hash":"sha256:before"}`), 0644)
		targets = append(targets, id)
	}
	fix, err := executeRecipeCreateList(root, "fix", "card only", targets, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":"src/card.ts"}]}`), 0644)
	complete(t, root, fix)

	if got := driftText(root, targets[0]); strings.Contains(got, "changed after it completed") {
		t.Errorf("the fix changed card's file: its warning is answered, got %q", got)
	}
	if got := driftText(root, targets[1]); !strings.Contains(got, "changed after it completed") {
		t.Errorf("the fix touched none of clip's files: its warning stays, got %q", got)
	}
}

// A target fingerprinted by the whole tree (no tasks, no wireframe) has no
// files of its own for a fix's tasks to touch: its warning stays.
func TestCompleteDrift_ATreeHashTargetIsNotAnsweredByTasks(t *testing.T) {
	root := newModeProject(t)
	// The tree fingerprint needs a git repository.
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(root, "main.ts"), []byte("x\n"), 0644)
	target := completedRecipe(t, root, "tree")
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, target), "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts","impl_hash":"sha256:before"}`), 0644)
	fix, err := executeRecipeCreateList(root, "fix", "elsewhere", []string{target}, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":"src/other.ts"}]}`), 0644)
	complete(t, root, fix)
	if got := driftText(root, target); !strings.Contains(got, "changed after it completed") {
		t.Errorf("a tree-fingerprinted target keeps its warning, got %q", got)
	}
}

// The residual, pinned: a fix by tasks that touched one of the target's
// files has no hashes, so the target's fingerprint gets no verdict, even
// for its other file.  A fix with recorded changes is judged file by file.
func TestCompleteDrift_AFixByTasksThatTouchedOneFileGivesNoVerdict(t *testing.T) {
	root := newModeProject(t)
	target := completedRecipe(t, root, "pair")
	dir := state.RecipeDir(root, target)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	for _, f := range []string{"a.ts", "b.ts"} {
		_ = os.WriteFile(filepath.Join(root, "src", f), []byte(f+"\n"), 0644)
	}
	_ = os.WriteFile(filepath.Join(dir, "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":"src/a.ts"},{"id":"t2","file":"src/b.ts"}]}`), 0644)
	_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts","impl_hash":"sha256:before"}`), 0644)
	fix, err := executeRecipeCreateList(root, "fix", "a only", []string{target}, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":" src/a.ts "}]}`), 0644)
	complete(t, root, fix)
	if got := driftText(root, target); strings.Contains(got, "changed after it completed") {
		t.Errorf("no hashes to judge by: no verdict, got %q", got)
	}
}
