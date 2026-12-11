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
		})
	}
}
