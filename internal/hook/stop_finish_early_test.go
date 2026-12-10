package hook

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #125: on cool-crow (r-005, 11-10 22:23Z-22:32Z) the user
// said to finish a recipe whose implementation was complete and whose
// tests were green, without the interrogate round or the drive.  No
// implement gate could be overridden, so the session jumped the phase by
// hand, met each gate in turn, and cancelled a finished recipe.  The
// implement gates now take a recorded override, pinned to the code as it
// is ("(code)"), and each block names how to record one.
func TestImplementDone_TheUserCanFinishPastImplementGatesOnRecord(t *testing.T) {
	root, id := setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	recordImplHash(t, root, id)
	dir := state.RecipeDir(root, id)
	_ = os.Remove(state.InterrogatePath(root, id))
	_ = os.Remove(state.ProvePath(root, id))
	_ = os.Remove(filepath.Join(dir, "review.md"))
	_ = os.Remove(filepath.Join(dir, "deviation.md"))
	done := func() *HookOutput {
		t.Helper()
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := done()
	if out.Decision != "block" || !strings.Contains(out.Reason, "--gate interrogate_clean --no-findings") {
		t.Fatalf("the block must name how to record the user's decision to pass it, got %q", out.Reason)
	}

	grant := func() {
		t.Helper()
		hash, err := state.RecipeImplHash(root, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, gate := range []string{"interrogate_clean", "app_proven", "review_before_done", "sync_after_test"} {
			if err := state.AppendOverride(root, id, &state.OverrideRecord{
				Gate: gate, Doc: "(code)", DocHash: hash,
				Reason: "the user decided to finish: implementation complete, tests green",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	grant()

	// The overrides were about the code as it was.
	writeTaskFile(t, root, "package a\n\n// later\n")
	recordImplHash(t, root, id)
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "interrogate") {
		t.Fatalf("a change to the code makes the overrides stale, got %q", out.Reason)
	}

	grant()
	if out := done(); out.Decision == "block" {
		t.Fatalf("every unmet gate is overridden on the current code, so IMPLEMENT DONE passes; got %q", out.Reason)
	}
}

// Issue #165: a fix recipe runs the same prove stage (Step 9), and
// `bts recipe override grant` accepted interrogate_clean and app_proven for
// it, and status and doctor reported them in force, but FIX DONE called the
// two checks directly and ignored the record: the block named no way to
// record the user's decision, and a grant changed nothing.  FIX DONE now
// applies the override as IMPLEMENT DONE does, pinned to the fix recipe's
// code fingerprint (the whole tree, since a fix writes no tasks.json).
func TestFixDone_TheUserCanFinishPastProveGatesOnRecord(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root, id := setupStopRoot(t)
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	src := filepath.Join(root, "src", "login.py")
	_ = os.MkdirAll(filepath.Dir(src), 0755)
	_ = os.WriteFile(src, []byte("ok = given == stored\n"), 0644)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type, recipe.Phase = "fix", "test"
	_ = state.SaveRecipeState(root, recipe)
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644)
	recordTests := func() {
		t.Helper()
		h, err := state.RecipeImplHash(root, id)
		if err != nil || h == "" {
			t.Fatalf("a fix recipe in a git repository must have a fingerprint, got %q %v", h, err)
		}
		_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(fmt.Sprintf(
			`{"recipe_id":%q,"status":"pass","total":1,"passed":1,"recorded_by":"bts","impl_hash":%q}`, id, h)), 0644)
	}
	grant := func(gates ...string) {
		t.Helper()
		hash, err := state.RecipeImplHash(root, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, gate := range gates {
			if err := state.AppendOverride(root, id, &state.OverrideRecord{
				Gate: gate, Doc: state.CodeDoc, DocHash: hash,
				Reason: "the user decided to finish the fix: reproduction test green",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	done := func() *HookOutput {
		t.Helper()
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "<bts>FIX DONE</bts>"})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	recordTests()

	out := done()
	if out.Decision != "block" || !strings.Contains(out.Reason, "--gate interrogate_clean --no-findings") {
		t.Fatalf("the interrogate block must name how to record the user's decision to pass it, got %q", out.Reason)
	}
	grant("interrogate_clean")
	out = done()
	if out.Decision != "block" || !strings.Contains(out.Reason, "--gate app_proven --no-findings") {
		t.Fatalf("with interrogate_clean overridden, the drive block must name its own grant, got %q", out.Reason)
	}
	grant("app_proven")

	// The overrides were about the code as it was.
	_ = os.WriteFile(src, []byte("ok = bcrypt.check(given, stored)\n"), 0644)
	recordTests()
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "--gate interrogate_clean --no-findings") {
		t.Fatalf("a change to the code makes the overrides stale, got %q", out.Reason)
	}

	grant("interrogate_clean", "app_proven")
	if out := done(); out.Decision == "block" {
		t.Fatalf("both prove gates are overridden on the current code, so FIX DONE passes; got %q", out.Reason)
	}
	if rs, _ := state.LoadRecipeState(root, id); rs.Phase != "complete" {
		t.Fatalf("FIX DONE past the overrides completes the fix, got phase %q", rs.Phase)
	}
}

// Outside a git repository a fix recipe's code has no fingerprint, so
// `bts recipe override grant` refuses to record an override it could not
// pin.  The block must not name that command: it would send the session
// to a grant that fails.
func TestFixDone_OutsideGitTheBlockNamesNoGrant(t *testing.T) {
	root, id := setupStopRoot(t)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type, recipe.Phase = "fix", "test"
	_ = state.SaveRecipeState(root, recipe)
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(`{"recipe_id":"`+id+`","status":"pass","total":1,"passed":1}`), 0644)
	if h, _ := state.RecipeImplHash(root, id); h != "" {
		t.Skipf("the test directory is inside a git repository (fingerprint %s)", h)
	}
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: "<bts>FIX DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision != "block" || !strings.Contains(out.Reason, "No interrogate run") {
		t.Fatalf("FIX DONE without interrogate must block, got %q %q", out.Decision, out.Reason)
	}
	if strings.Contains(out.Reason, "override grant") {
		t.Fatalf("with no code fingerprint the grant would be refused, so the block must not name it, got %q", out.Reason)
	}
}
