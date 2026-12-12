package hook

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #313: FIX DONE records the files the fix changed since its start;
// one with no start to diff from still completes, recording none.
func TestFixDone_RecordsTheFilesItChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, withStart := range []bool{true, false} {
		root, id := setupStopRoot(t)
		git := func(args ...string) {
			t.Helper()
			if out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		git("init", "-q")
		src := filepath.Join(root, "src", "login.py")
		_ = os.MkdirAll(filepath.Dir(src), 0755)
		_ = os.WriteFile(src, []byte("ok = given == stored\n"), 0644)
		git("add", "-A")
		git("commit", "-q", "-m", "base")
		recipe, _ := state.LoadRecipeState(root, id)
		recipe.Type, recipe.Phase = "fix", "test"
		if withStart {
			if err := state.StampRecipeStart(root, recipe); err != nil {
				t.Fatal(err)
			}
		}
		_ = state.SaveRecipeState(root, recipe)
		dir := state.RecipeDir(root, id)
		_ = os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644)
		_ = os.WriteFile(src, []byte("ok = bcrypt.check(given, stored)\n"), 0644)
		h, _ := state.RecipeImplHash(root, id)
		_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(fmt.Sprintf(
			`{"recipe_id":%q,"status":"pass","total":1,"passed":1,"recorded_by":"bts","impl_hash":%q}`, id, h)), 0644)
		for _, gate := range []string{"interrogate_clean", "app_proven"} {
			if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: gate, Doc: state.CodeDoc, DocHash: h, Reason: "the user decided"}); err != nil {
				t.Fatal(err)
			}
		}
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "<bts>FIX DONE</bts>"})
		if err != nil || out.Decision == "block" {
			t.Fatalf("FIX DONE passes: %+v %v", out, err)
		}
		rs, _ := state.LoadRecipeState(root, id)
		if rs.Phase != "complete" {
			t.Fatalf("the fix completes (start %v): %q", withStart, rs.Phase)
		}
		switch {
		case withStart && (rs.ChangesRecordedAt == "" || len(rs.ChangedFiles) != 1 || rs.ChangedFiles[0].Path != "src/login.py"):
			t.Errorf("the changed file is recorded: %+v", rs.ChangedFiles)
		case !withStart && rs.ChangesRecordedAt != "":
			t.Errorf("with no start, nothing is recorded: %+v", rs)
		}
	}
}
