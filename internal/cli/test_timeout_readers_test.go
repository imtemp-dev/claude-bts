package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #230: doctor and the `recipe log` phase warning read a test run
// the timeout stopped as failing tests to fix.  They name the timeout and
// a larger --timeout; a run that failed keeps its counts and its fix.
func TestTestResultReaders_ATimedOutRunIsNamedSo(t *testing.T) {
	root, id := newTestRunFixture(t)
	dir := state.RecipeDir(root, id)
	write := func(tr *state.TestResults) {
		t.Helper()
		data, _ := json.Marshal(tr)
		if err := os.WriteFile(filepath.Join(dir, "test-results.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}

	write(&state.TestResults{RecipeID: id, Status: "fail", ExitCode: -1, TimedOut: true, RecordedBy: "bts"})
	var issues []doctorIssue
	_ = finishStdout(t, func() { issues = checkTestFile(dir) })
	if len(issues) != 1 || !strings.Contains(issues[0].message, "timed out (killed while still running)") ||
		issues[0].fix != "Re-run `bts test run` with a larger --timeout" {
		t.Errorf("doctor must name the timeout and a larger --timeout, got %+v", issues)
	}
	t.Chdir(root)
	r, _ := state.LoadRecipeState(root, id)
	r.Phase = "test"
	_ = state.SaveRecipeState(root, r)
	out := runRecipeLog(t, root, id, "--phase", "review")
	if !strings.Contains(out, "tests not passing — the test run timed out") || strings.Contains(out, "fix before review") {
		t.Errorf("the phase warning must name the timeout, got:\n%s", out)
	}

	write(&state.TestResults{RecipeID: id, Status: "fail", Total: 3, Failed: 1, ExitCode: 1, RecordedBy: "bts"})
	_ = finishStdout(t, func() { issues = checkTestFile(dir) })
	if len(issues) != 1 || issues[0].message != "tests — 1/3 failed" || issues[0].fix != "Fix failing tests and re-run /bts-test" {
		t.Errorf("a failed run keeps its counts and its fix, got %+v", issues)
	}
}
