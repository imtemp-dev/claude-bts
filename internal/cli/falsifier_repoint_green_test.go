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

func setPhase(t *testing.T, root, id, phase string) {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Phase = phase
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
}

// redOnTheSkeleton records INV-001 red in the falsify phase, then moves the
// recipe into implementation, with no `falsifier check` in between.
func redOnTheSkeleton(t *testing.T) (root, id string) {
	t.Helper()
	root, id = newBuildFixture(t)
	setPhase(t, root, id, "falsify")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	setPhase(t, root, id, "implement")
	return root, id
}

// bts #82: after implementation, with only the skeleton's red run
// recorded, repoint compared the new command with that red run and refused
// one that passes, which is what a falsifier does on the implementation.
// Past the skeleton the new command must pass on the current code; the
// mutation gate then asks it to fail with the guard broken.
func TestFalsifierRepoint_AfterImplementationTakesAGreenCommand(t *testing.T) {
	root, id := redOnTheSkeleton(t)

	if _, err := executeFalsifierRepoint(root, id, "INV-001", "exit 3", "", 30, io.Discard); err == nil || !strings.Contains(err.Error(), "must pass") {
		t.Fatalf("past the skeleton a failing command is refused, got %v", err)
	}
	run, err := executeFalsifierRepoint(root, id, "INV-001", "exit 0", "", 30, io.Discard)
	if err != nil || !run.Passed() {
		t.Fatalf("past the skeleton a command green on the implementation is taken: %+v, %v", run, err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	f := ev.Falsifiers["INV-001"]
	if f.Command != "exit 0" || f.Green == nil || f.Green.Command != "exit 0" {
		t.Fatalf("the new command and its green run are recorded: %+v", f)
	}
	if f.Red == nil || f.Red.Command != "exit 1" {
		t.Fatalf("the skeleton's red run stays as it was recorded: %+v", f.Red)
	}
	current, _ := engine.CodeHash(root, id)
	if reason := engine.CheckFalsifiersGreen(ev, []string{"INV-001"}, current, id); reason != "" {
		t.Fatalf("the repointed falsifier is green on the current code: %s", reason)
	}
	if reason := engine.CheckFalsifiersAbleToFail(ev, []string{"INV-001"}, current, id); reason == "" {
		t.Fatal("a green command is not shown able to fail until a mutation runs under it")
	}
}

// bts #69: after implementation, `falsifier run` on a recorded introduced
// invariant said "the test passed on the skeleton" and left no way to move
// its command.  It now names repoint, before running anything, and changes
// nothing.
func TestFalsifierRun_AfterImplementationNamesRepoint(t *testing.T) {
	root, id := redOnTheSkeleton(t)
	marker := filepath.Join(root, "ran")

	_, err := executeFalsifierRed(root, id, "INV-001", "touch ran && exit 0", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "bts falsifier repoint "+id+" --inv INV-001") {
		t.Fatalf("want the refusal to name repoint, got %v", err)
	}
	if _, serr := os.Stat(marker); serr == nil {
		t.Error("the refusal comes before the command runs")
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; f.Command != "exit 1" || f.Red == nil {
		t.Fatalf("a refused run changes nothing: %+v", f)
	}
}

// Before implementation nothing changes: a falsifier run records red, and
// repoint compares with the red run.
func TestFalsifierRun_OnTheSkeletonStillRecordsAgain(t *testing.T) {
	root, id := newBuildFixture(t)
	setPhase(t, root, id, "falsify")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 2", 30, io.Discard); err != nil {
		t.Fatalf("on the skeleton a falsifier is recorded again: %v", err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; f.Command != "exit 2" {
		t.Fatalf("the second run replaces the first: %+v", f)
	}
}
