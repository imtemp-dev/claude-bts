package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #149: IMPLEMENT DONE records the files the build recipe changed
// since its start, as FIX DONE does, so a later item of its feature that
// changes them can be told from drift.
func TestImplementDone_RecordsTheFilesItChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root, id := setupImplementRoot(t)
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	recipe, _ := state.LoadRecipeState(root, id)
	if err := state.StampRecipeStart(root, recipe); err != nil {
		t.Fatal(err)
	}
	_ = state.SaveRecipeState(root, recipe)
	// A file the recipe adds, outside its task list.
	extra := filepath.Join(root, "src", "extra.go")
	_ = os.MkdirAll(filepath.Dir(extra), 0755)
	_ = os.WriteFile(extra, []byte("package src\n"), 0644)

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil || out.Decision == "block" {
		t.Fatalf("IMPLEMENT DONE passes: %+v %v", out, err)
	}
	rs, _ := state.LoadRecipeState(root, id)
	if rs.Phase != "complete" {
		t.Fatalf("the recipe completes: %q", rs.Phase)
	}
	found := false
	for _, c := range rs.ChangedFiles {
		found = found || c.Path == "src/extra.go"
	}
	if rs.ChangesRecordedAt == "" || !found {
		t.Errorf("the changed files are recorded: %+v at %q", rs.ChangedFiles, rs.ChangesRecordedAt)
	}
}
