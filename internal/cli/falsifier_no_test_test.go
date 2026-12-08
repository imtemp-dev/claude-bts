package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #28: a falsifier whose test was removed or renamed kept its command,
// which then selected no test.  jest printed "Tests: 14 skipped, 14 total"
// and exited 0, and `bts falsifier check` recorded the invariant green.

// jestNoTest is what jest prints for a -t filter that matches no test.
const jestNoTest = `printf 'Test Suites: 1 skipped, 0 of 1 total\nTests:       14 skipped, 14 total\n'`

// pytestNoTest is pytest -q with a -k that deselects every test.
const pytestNoTest = `printf '\n1 deselected in 0.01s\n'; exit 5`

// The issue's case: a carried invariant whose test is gone.
func TestFalsifierCheck_RecordsARunThatRanNoTest(t *testing.T) {
	root, id := newBuildFixture(t)
	writeCarriedDomain(t, root, id)
	if _, err := executeFalsifierRed(root, id, "INV-002", "exit 0", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-002"].Command = jestNoTest // the test was removed after it was recorded
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}

	results, err := executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	r := results["INV-002"]
	if r == nil || !strings.Contains(r.NoTests, "14 skipped, 14 total") {
		t.Fatalf("the run must be recorded as one that ran no test: %+v", r)
	}
	if falsifierRunAsExpected(r, true, false) {
		t.Error("a run that ran no test is not as expected, green or red")
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if g := ev.Falsifiers["INV-002"].Green; g == nil || g.NoTests == "" {
		t.Fatalf("build-evidence.json keeps the run with what its runner said: %+v", g)
	}

	// --red on the skeleton: pytest exits 5, which is not a red run either.
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	setPhase(t, root, id, "falsify")
	ev, _ = state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = pytestNoTest
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err = executeFalsifierCheck(root, id, true, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if r := results["INV-001"]; r == nil || !strings.Contains(r.NoTests, "deselected") || falsifierRunAsExpected(r, false, true) {
		t.Fatalf("pytest's exit 5 is a run that ran no test, not a red run: %+v", r)
	}
}

func TestFalsifierRun_RefusesACommandThatRunsNoTest(t *testing.T) {
	root, id := newBuildFixture(t)
	writeCarriedDomain(t, root, id)
	setPhase(t, root, id, "falsify")

	for _, c := range []struct{ name, inv, cmd, want string }{
		{"red on the skeleton, pytest exit 5", "INV-001", pytestNoTest, "deselected"},
		{"red on the skeleton, jest with no test file", "INV-001", `printf 'No tests found, exiting with code 1\n'; exit 1`, "No tests found"},
		{"carried, jest exit 0", "INV-002", jestNoTest, "14 skipped"},
	} {
		_, err := executeFalsifierRed(root, id, c.inv, c.cmd, 30, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "ran no test") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal naming the runner's words %q, got %v", c.name, c.want, err)
		}
	}
	if ev, _ := state.LoadBuildEvidence(root, id); len(ev.Falsifiers) != 0 {
		t.Fatalf("a refused falsifier must not be recorded: %+v", ev.Falsifiers)
	}
}

func TestFalsifierRepoint_RefusesACommandThatRunsNoTest(t *testing.T) {
	root, id := newBuildFixture(t)
	setPhase(t, root, id, "falsify")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	// On the skeleton a repoint keeps the run red; pytest's exit 5 is not.
	if _, err := executeFalsifierRepoint(root, id, "INV-001", pytestNoTest, "", 30, io.Discard); err == nil || !strings.Contains(err.Error(), "ran no test") {
		t.Fatalf("a repoint to a command that runs no test must be refused, got %v", err)
	}
	// Past the skeleton it must pass; jest's exit 0 with every test
	// skipped does not.
	setPhase(t, root, id, "test")
	if _, err := executeFalsifierRepoint(root, id, "INV-001", jestNoTest, "", 30, io.Discard); err == nil || !strings.Contains(err.Error(), "ran no test") {
		t.Fatalf("a repoint to a command that runs no test must be refused, got %v", err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; f.Command != "exit 1" || f.Green != nil {
		t.Fatalf("a refused repoint changes nothing: %+v", f)
	}
}

// A runner bts does not read: `falsifier run --expect` records the test's
// id, and a run whose output never names it ran no test.
func TestFalsifierRun_ExpectFallback(t *testing.T) {
	root, id := newBuildFixture(t)
	writeCarriedDomain(t, root, id)
	const testID = "cursor > an issued token still pages"

	if _, err := executeFalsifierRecord(root, id, "INV-002", "echo 'all done'", testID, 30, io.Discard); err == nil || !strings.Contains(err.Error(), "never names") {
		t.Fatalf("a run that never names its test must be refused, got %v", err)
	}
	if _, err := executeFalsifierRecord(root, id, "INV-002", "echo '✔ "+testID+"'", testID, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-002"]; f == nil || f.Expect != testID {
		t.Fatalf("the test's id is recorded with the falsifier: %+v", f)
	}

	// The check holds the rerun to the same id.
	ev.Falsifiers["INV-002"].Command = "echo 'all done'"
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err := executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if r := results["INV-002"]; r == nil || !strings.Contains(r.NoTests, "never names") {
		t.Fatalf("a rerun that never names the recorded test id ran no test: %+v", r)
	}
}

// A first mutation run that selected no test is not a falsifier that
// survived the broken guard: it reached no test.  The rerun keeps the
// previous mutation, as for any run that stopped before its test.
func TestFalsifierMutate_ARunThatRanNoTestIsNotASurvivor(t *testing.T) {
	root, id := newMutateFixture(t)
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = jestNoTest
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "ran no test") || strings.Contains(err.Error(), "passed with the guard broken") {
		t.Fatalf("want a refusal saying the run ran no test, got %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation != nil {
		t.Fatal("nothing is recorded for a run that ran no test")
	}

	root, id = newKilledEnvFixture(t)
	ev, _ = state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = jestNoTest
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "14 skipped") {
		t.Fatalf("a rerun that ran no test is named, got %v", err)
	}
	if results["INV-001"] != nil {
		t.Errorf("the rerun is no result: %+v", results["INV-001"])
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if m := ev.Falsifiers["INV-001"].Mutation; m == nil || !m.Killed() {
		t.Fatalf("the killed run stays recorded: %+v", m)
	}
}
