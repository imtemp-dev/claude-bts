package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// setFalsifier replaces INV-001's falsifier command in the mutate fixture.
func setFalsifier(t *testing.T, root, id, cmd string) {
	t.Helper()
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{"INV-001": {Command: cmd}}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
}

// bts #81: a run that failed in a copy where no setup ran says so, and
// names --setup and implement.setup_cmd, rather than only "break only the
// guard".  A missing node_modules shows up as a test runner's own error
// (a jest preset not found), which no dependency sign reads.
func TestFalsifierMutate_UnmatchedWithoutSetupNamesSetup(t *testing.T) {
	root, id := newMutateFixture(t)
	setFalsifier(t, root, id, `echo 'Preset ts-jest not found.'; exit 1`)
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	if !errors.Is(err, errMutationUnmatched) {
		t.Fatalf("want the unmatched error, got %v", err)
	}
	for _, want := range []string{"No setup ran", "--setup", "implement.setup_cmd"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %q", want, err)
		}
	}
}

// When the output shows a missing dependency, the error leads with it and
// names --setup; it does not tell the writer to break only the guard.
func TestFalsifierMutate_MissingDependencyNamesSetup(t *testing.T) {
	root, id := newMutateFixture(t)
	setFalsifier(t, root, id, `echo "Error: Cannot find module 'jest'"; exit 1`)
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	if err == nil {
		t.Fatal("a run that never reached the guard is not a kill")
	}
	msg := err.Error()
	for _, want := range []string{"Cannot find module jest", "--setup", "implement.setup_cmd"} {
		if !strings.Contains(msg, want) {
			t.Errorf("want %q in %q", want, msg)
		}
	}
	if strings.Contains(msg, "Break only the guard") {
		t.Errorf("the run never reached the guard; the advice must not be to break only the guard: %q", msg)
	}
}

// A run whose setup ran and that failed elsewhere keeps the plain advice.
func TestFalsifierMutate_UnmatchedAfterSetupKeepsThePlainAdvice(t *testing.T) {
	root, id := newMutateFixture(t)
	setFalsifier(t, root, id, `echo 'FAILED tests/test_relay.py::test_other'; exit 1`)
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, Setup: "true", TimeoutSec: 30,
	}, io.Discard)
	if !errors.Is(err, errMutationUnmatched) {
		t.Fatalf("want the unmatched error, got %v", err)
	}
	if strings.Contains(err.Error(), "No setup ran") {
		t.Errorf("a setup ran: %q", err)
	}
}
