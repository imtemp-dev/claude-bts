package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// writeTimedOutRun records a test run the timeout stopped, as `bts test
// run` writes one since #228.
func writeTimedOutRun(t *testing.T, root, id string) {
	t.Helper()
	tr := &state.TestResults{RecipeID: id, Status: "fail", ExitCode: -1, TimedOut: true, RecordedBy: "bts", Command: "go test ./..."}
	data, _ := json.Marshal(tr)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "test-results.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// Issue #230: a test run the timeout stopped says nothing about the tests,
// and IMPLEMENT DONE and FIX DONE read it as "0 failed out of 0, fix and
// re-test".  They name the timeout and a larger --timeout instead.
func TestCompletionGates_ATimedOutTestRunIsNamedSo(t *testing.T) {
	fix := func(t *testing.T) (string, string) {
		root, id := setupStopRoot(t)
		r, _ := state.LoadRecipeState(root, id)
		r.Type = "fix"
		_ = state.SaveRecipeState(root, r)
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "fix-spec.md"), []byte("# Fix\n"), 0644); err != nil {
			t.Fatal(err)
		}
		return root, id
	}
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T) (string, string)
		marker string
	}{
		{"IMPLEMENT DONE", setupImplementRoot, "<bts>IMPLEMENT DONE</bts>"},
		{"FIX DONE", fix, "<bts>FIX DONE</bts>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := c.setup(t)
			writeTimedOutRun(t, root, id)
			out := stopWith(t, root, c.marker)
			if out.Decision != "block" || !strings.Contains(out.Reason, "timed out (killed while still running)") ||
				!strings.Contains(out.Reason, "with a larger --timeout") {
				t.Fatalf("the block must name the timeout and a larger --timeout, got %q: %s", out.Decision, out.Reason)
			}
			if strings.Contains(out.Reason, "failed out of") || strings.Contains(out.Reason, "ix and re-test") {
				t.Errorf("a run the timeout stopped is not a failure to fix: %s", out.Reason)
			}
			// The remedy runs the recorded command, and a larger limit
			// only if the tests need longer: a hang is a failure to fix.
			if !strings.Contains(out.Reason, "`bts test run "+id+" --cmd \"go test ./...\"` again") ||
				!strings.Contains(out.Reason, "if the tests need longer") || !strings.Contains(out.Reason, "a test that hangs is a failure to fix") {
				t.Errorf("the remedy names the rerun and hedges the limit: %s", out.Reason)
			}
		})
	}
}

// #230's review: a run the timeout stopped after some tests had already
// failed does say something about them, so the failures come first; a
// run that failed keeps its counts and its fix at both markers.
func TestCompletionGates_FailuresBeforeTheTimeoutAndAFailedRun(t *testing.T) {
	fix := func(t *testing.T) (string, string) {
		root, id := setupStopRoot(t)
		r, _ := state.LoadRecipeState(root, id)
		r.Type = "fix"
		_ = state.SaveRecipeState(root, r)
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "fix-spec.md"), []byte("# Fix\n"), 0644); err != nil {
			t.Fatal(err)
		}
		return root, id
	}
	write := func(t *testing.T, root, id string, tr *state.TestResults) {
		t.Helper()
		tr.RecipeID, tr.Status, tr.RecordedBy = id, "fail", "bts"
		data, _ := json.Marshal(tr)
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "test-results.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T) (string, string)
		marker string
		failed string
	}{
		{"IMPLEMENT DONE", setupImplementRoot, "<bts>IMPLEMENT DONE</bts>", "Tests not passing: 1 failed out of 3. Run /bts-implement %s to fix and re-test."},
		{"FIX DONE", fix, "<bts>FIX DONE</bts>", "Tests not passing: 1 failed out of 3. Fix and re-test."},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := c.setup(t)
			write(t, root, id, &state.TestResults{ExitCode: 137, TimedOut: true, Total: 3, Passed: 1, Failed: 2})
			out := stopWith(t, root, c.marker)
			if out.Decision != "block" || !strings.Contains(out.Reason, "with 2 of 3 test(s) already failed: fix those") ||
				strings.Contains(out.Reason, "says nothing about them") {
				t.Errorf("failures recorded before the timeout are named first, got %s", out.Reason)
			}
			write(t, root, id, &state.TestResults{ExitCode: 1, Total: 3, Passed: 2, Failed: 1})
			want := c.failed
			if strings.Contains(want, "%s") {
				want = strings.ReplaceAll(want, "%s", id)
			}
			if out := stopWith(t, root, c.marker); out.Decision != "block" || out.Reason != want {
				t.Errorf("a failed run keeps its counts and its fix:\n got %q\nwant %q", out.Reason, want)
			}
		})
	}
}
