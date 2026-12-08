package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A run that failed before its own test or assertion (a database reset, a
// page that did not load) says nothing about the code, so it is no
// verdict: not a wrong falsifier (bts #90), not a surviving mutant (#94),
// not a reproduced finding (#34).

// envFalsifier is INV-001's falsifier behind a setup step that fails while
// db.down exists in the project, as a database reset on a shared stack
// fails under load: it exits before the test and prints no test id.
const envFalsifier = `[ ! -f db.down ] || { echo 'db reset: connection refused'; exit 2; }; ` + fixtureFalsifier

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0644); err != nil {
		t.Fatal(err)
	}
}

// newKilledEnvFixture is the mutate fixture with INV-001's falsifier behind
// the setup step, and a killed mutation that gives it its test id.
func newKilledEnvFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = newMutateFixture(t)
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = envFalsifier
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatalf("the mutation must be killed: %v", err)
	}
	return root, id
}

// bts #90: `bts falsifier check` read a run whose setup failed before any
// test ran as WRONG.
func TestFalsifierCheck_ARunThatStopsBeforeItsTestIsNoVerdict(t *testing.T) {
	root, id := newKilledEnvFixture(t)
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Fatal(err)
	}

	touch(t, filepath.Join(root, "db.down"))
	results, err := executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "INV-001") || !strings.Contains(err.Error(), "stopped before") {
		t.Fatalf("a run that stopped before its test must be named as such, got %v", err)
	}
	if !strings.Contains(err.Error(), "connection refused") || !strings.Contains(err.Error(), "falsifier check "+id) {
		t.Errorf("the error shows the end of the run's output and the command to run again: %v", err)
	}
	if _, ok := results["INV-001"]; ok {
		t.Errorf("the run is no result, so not WRONG: %+v", results["INV-001"])
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if g := ev.Falsifiers["INV-001"].Green; g == nil || !g.Passed() {
		t.Fatalf("the earlier green run stays recorded: %+v", g)
	}

	// A failure in its own test is still a verdict.
	_ = os.Remove(filepath.Join(root, "db.down"))
	broken := strings.Replace(guardedCode, "return x > 0", "return True", 1)
	if err := os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	results, err = executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err != nil || results["INV-001"] == nil || results["INV-001"].Passed() {
		t.Fatalf("a failure in the test itself is recorded and reads WRONG: %+v, %v", results["INV-001"], err)
	}
}

// bts #94: `bts falsifier mutate --rerun` recorded a run whose setup step
// failed as a falsifier that did not fail with its guard broken.
func TestMutateRerun_AnEnvironmentFailureIsNotASurvivingMutant(t *testing.T) {
	root, id := newKilledEnvFixture(t)
	touch(t, filepath.Join(root, "db.down")) // the copy takes it too

	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "INV-001") || !strings.Contains(err.Error(), "stopped before") {
		t.Fatalf("a rerun that stopped before its test must be named as such, got %v", err)
	}
	if strings.Contains(err.Error(), "--inv <id> --patch") {
		t.Errorf("an environment failure is not a stale patch: %v", err)
	}
	if m := results["INV-001"]; m != nil {
		t.Errorf("the run is no result, so not NOT KILLED: %+v", m)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if m := ev.Falsifiers["INV-001"].Mutation; m == nil || !m.Killed() {
		t.Fatalf("the killed run stays recorded: %+v", m)
	}
}

// bts #94: a setup that fails in the rerun's copy is the environment too,
// not a patch to write again.
func TestMutateRerun_ASetupFailureIsAnEnvironmentFailure(t *testing.T) {
	root, id := newKilledEnvFixture(t)
	results, err := executeMutateRerun(root, id, "echo 'db reset: connection refused'; exit 3", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "INV-001") || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("the failed setup must be named with its output, got %v", err)
	}
	if strings.Contains(err.Error(), "--inv <id> --patch") {
		t.Errorf("a failed setup is not a stale patch: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("nothing ran: %+v", results)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if m := ev.Falsifiers["INV-001"].Mutation; m == nil || !m.Killed() {
		t.Fatalf("the killed run stays recorded: %+v", m)
	}
}

// crashingRepro fails at its assertion while the bug is there, after a
// page load that times out while page.down exists in the project (trial
// problem #176, bts #34).
const (
	crashingRepro  = "[ ! -f page.down ] || { echo 'page.goto: Timeout 30000ms exceeded'; exit 1; }\n" + reproScript
	reproAssertion = "BUG: allow(0) is true"
)

// bts #34: an interrogate rerun that crashed before its assertion read
// reproduced.
func TestInterrogateVerify_ARerunThatStopsBeforeItsAssertionIsNotReproduced(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(crashingRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "expect": reproAssertion, "repro_files": []string{"repro/zero.sh"}},
		{"title": "the same, with no expect text", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{
		{"title": "fails at its own assertion", "command": "sh -c 'echo \"" + reproAssertion + "\"; exit 1'", "expect": reproAssertion},
	})
	touch(t, filepath.Join(root, "page.down"))

	verified, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f1, f2, f3 := verified.Findings[0], verified.Findings[1], verified.Findings[2]
	if f1.Status != state.InterrogateDropped || !strings.Contains(f1.DropReason, "stopped before") || !strings.Contains(f1.DropReason, "page.goto") {
		t.Errorf("F-001 stopped at the page load, before its assertion: dropped with why, got %s (%s)", f1.Status, f1.DropReason)
	}
	if f2.Status != state.InterrogateReproduced {
		t.Errorf("with no expect text a failure reads reproduced, as before: %s", f2.Status)
	}
	if f3.Status != state.InterrogateReproduced || f3.Expect != reproAssertion {
		t.Errorf("F-003 failed at its assertion: reproduced, with its expect text kept, got %s %q", f3.Status, f3.Expect)
	}
}

func TestInterrogateRecheck_ARerunThatStopsBeforeItsAssertionKeepsItsStatus(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(crashingRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "expect": reproAssertion, "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, nil)
	if v, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil || v.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("F-001 fails at its assertion: reproduced, got %v", err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if r, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("F-001 passes on the fix: fixed, got %v", err)
	}

	touch(t, filepath.Join(root, "page.down"))
	_, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "F-001") || !strings.Contains(err.Error(), "stopped before") || !strings.Contains(err.Error(), "page.goto") {
		t.Fatalf("the recheck names the rerun that stopped before its assertion, with its output: %v", err)
	}
	after, _ := state.LoadInterrogateRun(root, id)
	if f := after.Findings[0]; f.Status != state.InterrogateFixed || !f.Recheck.Passed() {
		t.Fatalf("F-001 keeps its status and its passing recheck: %s %+v", f.Status, f.Recheck)
	}

	// With the page loading again, the bug back fails at its assertion.
	_ = os.Remove(filepath.Join(root, "page.down"))
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(buggyCode), 0644)
	if r, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || r.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("a failure at its assertion reads reproduced: %v", err)
	}
}

// bts #34 at verify's second look (bts #80): a command that passes now and
// crashes before its assertion on the code the adversaries saw is no
// defect fixed before verify.
func TestInterrogateVerify_ACrashOnTheCodeTheAdversariesSawIsNotAFix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root, id := newBuildFixture(t)
	if err := os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(buggyCode), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"},
		{"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run, err := executeInterrogatePrepare(root, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, a := range run.Adversaries {
			_ = os.RemoveAll(a.Copy)
		}
	})
	// On the code the adversaries saw, the page never loads.
	crashOnSeen := "grep -q 'x >= 0' src/relay.py && { echo 'page.goto: Timeout 30000ms exceeded'; exit 1; }\n" + reproScript
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(crashOnSeen), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "expect": reproAssertion, "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, nil)
	if err := os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644); err != nil {
		t.Fatal(err)
	}
	verified, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f := verified.Findings[0]; f.Status != state.InterrogateDropped || f.FixedBeforeVerify || !strings.Contains(f.DropReason, "stopped before") {
		t.Fatalf("the run on the code they saw stopped before its assertion: dropped, saying so, got %s %v (%s)", f.Status, f.FixedBeforeVerify, f.DropReason)
	}
}
