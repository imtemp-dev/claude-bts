package statusline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A test run the timeout stopped reads as timed out, not as "0/0 fail"
// (bts #224).
func TestRenderTestDetail_ATimeoutIsReportedAsOne(t *testing.T) {
	root := t.TempDir()
	id := "r-1"
	if err := os.MkdirAll(filepath.Join(root, ".bts", "specs", "recipes", id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveTestResults(root, id, &state.TestResults{RecipeID: id, Status: "fail", ExitCode: 137, TimedOut: true}); err != nil {
		t.Fatal(err)
	}
	if got := renderTestDetail(root, id); got != "test timed out" {
		t.Errorf("got %q", got)
	}
}
