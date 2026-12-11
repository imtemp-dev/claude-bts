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

// bts #166: a worker committed code while its drive waited for a lane.  The
// run was stamped with the code as it ended, so it read as proving code the
// drive may never have launched, and nothing said which code it proved.  A
// drive during which the code changed now records both fingerprints and
// does not pass; the drive must run again on code that holds still.
func TestProveRun_TheCodeChangedDuringTheDrive(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	start, _ := engine.CodeHash(root, id)

	// The drive launches the fixed code, then the code changes under it.
	moving := driveCmd + ` && printf '# committed meanwhile\n' >> src/relay.py`
	j, err := executeProveRun(root, id, "zero-is-refused", moving, []string{".verify/zero.txt"}, driveVerdict, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	end, _ := engine.CodeHash(root, id)
	if j.Run.CodeHashAtStart != start || j.Run.CodeHash != end || start == end {
		t.Fatalf("the run must name the code it launched on (%s) and the code it ended on (%s): %+v", start, end, j.Run)
	}
	if j.Passed() {
		t.Fatal("a drive during which the code changed proves neither version and must not pass")
	}
	if l := proveFailedLine("zero-is-refused", j, 30); !strings.Contains(l, "the code changed during the drive") {
		t.Errorf("the failure must say why: %s", l)
	}
	if !changelogHas(t, root, id, "failed (the code changed during the drive)") {
		t.Error("the changelog must say why the drive did not count")
	}
	rec, _ := state.LoadProveRecord(root, id)
	if r := engine.CheckAppProven(rec, end, id); r == "" {
		t.Fatal("the gate must not count it")
	}

	// Driven again on code that holds still: it passes, and names that code.
	if j, err = executeProveRun(root, id, "zero-is-refused", driveCmd, []string{".verify/zero.txt"}, driveVerdict, 30, io.Discard); err != nil || !j.Passed() {
		t.Fatalf("a drive on still code passes: %+v %v", j, err)
	}
	if j.Run.CodeHashAtStart != "" || j.Run.CodeHash != end {
		t.Fatalf("a run on still code records one fingerprint: %+v", j.Run)
	}
	if l := provePassedLine("zero-is-refused", j); !strings.Contains(l, "code "+shortHash(end)) {
		t.Errorf("the pass line names the code it proved: %s", l)
	}
}
