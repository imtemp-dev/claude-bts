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

	write(&state.TestResults{RecipeID: id, Status: "fail", ExitCode: -1, TimedOut: true, RecordedBy: "bts", Command: "go test ./..."})
	var issues []doctorIssue
	summary := finishStdout(t, func() { issues = checkTestFile(dir) })
	if len(issues) != 1 || !strings.Contains(issues[0].message, "timed out (killed while still running)") ||
		strings.Contains(issues[0].message, "--timeout") ||
		issues[0].fix != "Run `bts test run "+id+" --cmd \"go test ./...\"` again, with a larger --timeout if the tests need longer; a test that hangs is a failure to fix" {
		t.Errorf("doctor names the timeout, and the remedy once, in its fix, got %+v", issues)
	}
	// The summary line says how the run ended, not "0/0 fail" (#230's review).
	if !strings.Contains(summary, "· tests: timed out") || strings.Contains(summary, "0/0 fail") {
		t.Errorf("doctor's summary line names the timeout, got %q", summary)
	}
	t.Chdir(root)
	r, _ := state.LoadRecipeState(root, id)
	r.Phase = "test"
	_ = state.SaveRecipeState(root, r)
	out := runRecipeLog(t, root, id, "--phase", "review")
	if !strings.Contains(out, "tests not passing — the test run timed out") || strings.Contains(out, "fix before review") {
		t.Errorf("the phase warning must name the timeout, got:\n%s", out)
	}

	// Failures recorded before the timeout come first (#230's review).
	write(&state.TestResults{RecipeID: id, Status: "fail", ExitCode: 137, TimedOut: true, Total: 3, Passed: 1, Failed: 2, RecordedBy: "bts"})
	_ = finishStdout(t, func() { issues = checkTestFile(dir) })
	if len(issues) != 1 || !strings.Contains(issues[0].message, "with 2 of 3 test(s) already failed") || !strings.HasPrefix(issues[0].fix, "Fix those, then run") {
		t.Errorf("doctor names the failures before the timeout, got %+v", issues)
	}

	write(&state.TestResults{RecipeID: id, Status: "fail", Total: 3, Failed: 1, ExitCode: 1, RecordedBy: "bts"})
	_ = finishStdout(t, func() { issues = checkTestFile(dir) })
	if len(issues) != 1 || issues[0].message != "tests — 1/3 failed" || issues[0].fix != "Fix failing tests and re-run /bts-test" {
		t.Errorf("a failed run keeps its counts and its fix, got %+v", issues)
	}
	r.Phase = "test"
	_ = state.SaveRecipeState(root, r)
	if out := runRecipeLog(t, root, id, "--phase", "review"); !strings.Contains(out, "tests not passing — fix before review") {
		t.Errorf("a failed run's phase warning keeps its fix, got:\n%s", out)
	}
}
