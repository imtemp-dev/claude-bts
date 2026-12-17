package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// What pytest prints when the test module does not import (a collection
// error), and when the test runs and fails at its assertion.
const (
	pytestCollectionError = `printf 'ImportError while importing test module tests/test_relay.py\nE   ImportError: cannot import name allow\n=========================== short test summary info ============================\nERROR tests/test_relay.py\n!!!!!!!!!!!!!!!!!!!! Interrupted: 1 error during collection !!!!!!!!!!!!!!!!!!!!\n============================== 1 error in 0.12s ===============================\n'; exit 2`
	pytestAssertionFail   = `printf 'FAILED tests/test_relay.py::test_inv_001 - AssertionError\n============================== 1 failed in 0.05s ===============================\n'; exit 1`
	goBuildFailed         = `printf '# example.com/relay\n./relay.go:3:2: undefined: allow\nFAIL\texample.com/relay [build failed]\nFAIL\n'; exit 1`
)

// bts #167: on the skeleton a red run counts only when the test failed at
// its assertion.  One that stopped at an import or a build failure is
// refused, and a real assertion failure is recorded as before.
func TestExecuteFalsifierRed_RefusesARunThatFailedBeforeItsAssertion(t *testing.T) {
	root, id := newBuildFixture(t)
	for name, cmd := range map[string]string{"pytest collection error": pytestCollectionError, "go build failed": goBuildFailed} {
		_, err := executeFalsifierRed(root, id, "INV-001", cmd, 30, io.Discard)
		if !errors.Is(err, errRedForTheWrongReason) {
			t.Errorf("%s: want a refusal, got %v", name, err)
		}
		if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"] != nil {
			t.Fatalf("%s: a refused run must record nothing", name)
		}
	}
	run, err := executeFalsifierRed(root, id, "INV-001", pytestAssertionFail, 30, io.Discard)
	if err != nil || run.Passed() {
		t.Fatalf("a test that fails at its assertion is red: %+v %v", run, err)
	}
}

// `falsifier check --red` keeps the previous red run when the rerun
// stopped before its assertion.
func TestFalsifierCheckRed_KeepsTheRedRunWhenTheRerunFailedBeforeItsAssertion(t *testing.T) {
	root, id := newBuildFixture(t)
	if _, err := executeFalsifierRed(root, id, "INV-001", pytestAssertionFail, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	first := ev.Falsifiers["INV-001"].Red
	ev.Falsifiers["INV-001"].Command = pytestCollectionError
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	_, err := executeFalsifierCheck(root, id, true, 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "INV-001") {
		t.Fatalf("a rerun that stopped before its assertion must be named, got %v", err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if got := ev.Falsifiers["INV-001"].Red; got == nil || got.RunAt != first.RunAt || got.Command != first.Command {
		t.Fatalf("the previous red run must stand, got %+v want %+v", got, first)
	}
}
