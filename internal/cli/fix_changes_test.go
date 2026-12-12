package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #313: a fix recipe writes no tasks.json, so --amends answered no
// drift in real runs and a completed fix warned about every later edit.
// The files a fix changed are recorded at FIX DONE: they answer an amended
// recipe's drift, and they are the fix's own fingerprint.

// fixProject: a git project with a completed build recipe (tasks on
// src/card.ts and src/list.ts, tested), and a fix recipe that amends it,
// created after.
func fixProject(t *testing.T) (root, target, fix string) {
	t.Helper()
	root = newModeProject(t)
	for _, f := range []string{"src/card.ts", "src/list.ts", "src/other.ts"} {
		writeGraphFile(t, root, f, f+" v1\n")
	}
	gitT(t, root, "init", "-q")
	gitT(t, root, "-c", "user.email=t@example.com", "-c", "user.name=t", "add", "-A")
	gitT(t, root, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "base")
	var err error
	target, err = executeRecipeCreate(root, "build", "cards", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	tasks := `{"recipe_id": "` + target + `", "tasks": [{"id": "t1", "file": "src/card.ts", "status": "done"}, {"id": "t2", "file": "src/list.ts", "status": "done"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, target), "tasks.json"), []byte(tasks), 0644)
	h, _ := state.RecipeImplHash(root, target)
	_ = state.SaveTestResults(root, target, &state.TestResults{RecipeID: target, Status: "pass", ImplHash: h, RecordedBy: "bts"})
	complete(t, root, target)
	fix, err = executeRecipeCreate(root, "fix", "card bug", target, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return root, target, fix
}

func completeFix(t *testing.T, root, fix string) {
	t.Helper()
	r, _ := state.LoadRecipeState(root, fix)
	if err := state.RecordFixChanges(root, r); err != nil {
		t.Fatal(err)
	}
	r.Phase = "complete"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
}

func TestFixChanges_AnswerTheAmendedRecipe(t *testing.T) {
	root, target, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "src/card.ts v2 (the fix)\n")
	if got := driftText(root, target); !strings.Contains(got, "being amended by "+fix) {
		t.Errorf("while the fix runs, the target's drift names it: %q", got)
	}
	completeFix(t, root, fix)
	if got := driftText(root, target); got != "" {
		t.Errorf("the completed fix, with no tasks.json, answers its file: %q", got)
	}
	// A later edit elsewhere is not the fix's drift.
	writeGraphFile(t, root, "src/other.ts", "src/other.ts v2\n")
	if got := driftText(root, fix); got != "" {
		t.Errorf("the fix is judged on its own files: %q", got)
	}
	// An edit to a file the fix changed is, named.
	writeGraphFile(t, root, "src/card.ts", "src/card.ts v3\n")
	if got := driftText(root, fix); !strings.Contains(got, "src/card.ts") {
		t.Errorf("the fix's own file moved: %q", got)
	}
	if got := driftText(root, target); !strings.Contains(got, "src/card.ts") {
		t.Errorf("the target's file moved after the fix: %q", got)
	}
}

// A file of the target the fix did not change still warns: the fix answers
// only its own files (the exact check; #312's case for recorded fixes).
func TestFixChanges_OnlyTheirOwnFiles(t *testing.T) {
	root, target, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "src/card.ts v2 (the fix)\n")
	completeFix(t, root, fix)
	writeGraphFile(t, root, "src/list.ts", "src/list.ts v2 (someone else)\n")
	if got := driftText(root, target); !strings.Contains(got, "outside what the fixes amending it changed") {
		t.Errorf("drift in a file the fix never touched still warns: %q", got)
	}
}

// A fix that amends a recorded fix answers that fix's file: the first fix's
// drift is judged against the second's record.
func TestFixChanges_AFixOfAFix(t *testing.T) {
	root, _, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "v2 (fix 1)\n")
	completeFix(t, root, fix)
	fix2, err := executeRecipeCreate(root, "fix", "card bug again", fix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "src/card.ts", "v3 (fix 2)\n")
	if got := driftText(root, fix); !strings.Contains(got, "being amended by "+fix2) {
		t.Errorf("while fix 2 runs, fix 1's drift names it: %q", got)
	}
	completeFix(t, root, fix2)
	if got := driftText(root, fix); got != "" {
		t.Errorf("fix 2 answers fix 1's file: %q", got)
	}
}

// No tasks.json is written, and the fix's fingerprint for its gates stays
// the tree's.
func TestFixChanges_NoTasksJSON(t *testing.T) {
	root, _, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "v2\n")
	completeFix(t, root, fix)
	if _, err := os.Stat(filepath.Join(state.RecipeDir(root, fix), "tasks.json")); err == nil {
		t.Error("no tasks.json for a fix")
	}
	h, _ := state.RecipeImplHash(root, fix)
	tree, _ := state.TreeHash(root)
	if h != tree {
		t.Errorf("the fix's gate fingerprint is still the tree: %s vs %s", h, tree)
	}
}

// recipe log --phase complete --force on a fix records its changes too.
func TestFixChanges_ForcedComplete(t *testing.T) {
	root, _, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "v2\n")
	t.Cleanup(func() { resetFlags(recipeLogCmd); rootCmd.SetArgs(nil) })
	rootCmd.SetArgs([]string{"recipe", "log", fix, "--phase", "complete", "--force"})
	_ = captureStderr(t, func() {
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	r, _ := state.LoadRecipeState(root, fix)
	if r.ChangesRecordedAt == "" || len(r.ChangedFiles) != 1 || r.ChangedFiles[0].Path != "src/card.ts" {
		t.Errorf("a forced completion records the fix's changes: %+v", r.ChangedFiles)
	}
}
