package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// runDoctorChild runs `bts doctor` in root in a child test process and
// returns what it printed: runDoctor calls os.Exit on errors, which would
// end this test binary.
func runDoctorChild(t *testing.T, root string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDoctorChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "BTS_DOCTOR_CHILD_ROOT="+root)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// TestDoctorChildProcess is runDoctorChild's child: it runs doctor in the
// root its parent names, and does nothing on its own.
func TestDoctorChildProcess(t *testing.T) {
	root := os.Getenv("BTS_DOCTOR_CHILD_ROOT")
	if root == "" {
		t.Skip("runs only as runDoctorChild's child process")
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	_ = doctorCmd.RunE(doctorCmd, nil)
}

// Doctor's two reports from #218 are tested as functions elsewhere; these
// check `bts doctor` prints them (review mutants m24, m26).
func TestDoctor_PrintsAForcedMoveAndAFeatureRecipeBehindTheStore(t *testing.T) {
	id := "r-forced-doctor-wired"
	root := forcedPastDone(t, id)
	out := runDoctorChild(t, root)
	if !strings.Contains(out, "DONE: moved past without its gate (verify → implement, set on the command line)") ||
		!strings.Contains(out, "end a turn with the DONE completion marker") {
		t.Errorf("doctor does not print the forced move and its fix:\n%s", out)
	}

	_, _, _, _, wb, a2 := revivalFixture(t)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(wb, a2), "notes.md"), []byte("written after the last sync\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out = runDoctorChild(t, wb)
	if !strings.Contains(out, a2) || !strings.Contains(out, "→ bts feature harvest") {
		t.Errorf("doctor does not print the recipe behind the store and its harvest:\n%s", out)
	}
}
