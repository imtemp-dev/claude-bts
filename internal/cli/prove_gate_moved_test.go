package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// After #166 a drive the code changed under does not pass, but app_proven
// reported it as "failed, recorded no passing checks, or left evidence
// missing", and the skill then sends the agent to fix the app or the
// drive, though both were fine.  The gate names the moved code now; a
// drive that failed its checks as well still reads as failed.
func TestCheckAppProven_NamesADriveTheCodeMovedUnder(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	moving := driveCmd + ` && printf '# meanwhile\n' >> src/relay.py`
	if _, err := executeProveRun(root, id, "zero-is-refused", moving, []string{".verify/zero.txt"}, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	gate := func() string {
		hash, _ := engine.CodeHash(root, id)
		rec, _ := state.LoadProveRecord(root, id)
		return engine.CheckAppProven(rec, hash, id)
	}
	if r := gate(); !strings.Contains(r, "the code changed while zero-is-refused was driven") || strings.Contains(r, "zero-is-refused failed") {
		t.Fatalf("the gate names the moved code, not a failure: %s", r)
	}

	// The same, with a failed check too: a failure, which a rerun on still
	// code will show again.
	failing := `mkdir -p .verify && echo x > .verify/zero.txt && printf '{"checks":[{"check":"allow(0) is refused","pass":false}]}' > .verify/verdict.json && printf '# again\n' >> src/relay.py`
	if _, err := executeProveRun(root, id, "zero-is-refused", failing, []string{".verify/zero.txt"}, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if r := gate(); !strings.Contains(r, "zero-is-refused failed") {
		t.Fatalf("a drive that failed its checks reads as failed: %s", r)
	}
}
