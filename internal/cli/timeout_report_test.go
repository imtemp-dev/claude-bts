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

// bts #224, #89, #154: after #191 named a timeout in check build and the
// falsifier commands, these still reported a run the timeout killed as a
// plain exit 137 or as a failure.  Each names it as timed out now, with the
// limit it had; the run is still recorded as the run it is, not a pass.

// A test run that timed out says so, records it, and says that a wait
// before the tests (a lock, a device) counts against the limit (#89).
func TestTestRun_ATimeoutIsReportedAsOne(t *testing.T) {
	root, id := newTestRunFixture(t)
	tr, err := executeTestRun(root, id, "sleep 30", "", 1, testCounts{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Status != "fail" || !tr.TimedOut {
		t.Fatalf("a timed-out run is recorded as one, and not as a pass: %+v", tr)
	}
	if saved, _ := state.LoadTestResults(root, id); saved == nil || !saved.TimedOut {
		t.Errorf("test-results.json must say the run timed out: %+v", saved)
	}
	l := testRunLine(tr, 1)
	if !strings.Contains(l, "exit=137 TIMED OUT after 1s") || !strings.Contains(l, "lock") {
		t.Errorf("the line must name the timeout and the wait it counts: %q", l)
	}
	if !changelogHas(t, root, id, "exit=137 (timed out) status=fail") {
		t.Error("the changelog must say the run timed out")
	}
	if l := testRunLine(&state.TestResults{Status: "fail", ExitCode: 1, Iterations: 2}, 1); !strings.Contains(l, "status=fail exit=1 iteration=2") || strings.Contains(l, "TIMED OUT") {
		t.Errorf("a run that ended reads as before: %q", l)
	}
}

// A drive the timeout killed says so on its line and in the changelog
// (#154).
func TestProveRun_ATimeoutIsReportedAsOne(t *testing.T) {
	root, id := newBuildFixture(t)
	if _, err := executeProvePlan(root, id, []string{"slow"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	j, err := executeProveRun(root, id, "slow", "sleep 5", nil, driveVerdict, 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if j.Passed() || j.Run == nil || !j.Run.TimedOut {
		t.Fatalf("a timed-out drive is recorded as one and does not pass: %+v", j)
	}
	if l := proveFailedLine("slow", j, 1); !strings.Contains(l, "exit=137 TIMED OUT after 1s") {
		t.Errorf("the line must name the timeout: %q", l)
	}
	if !changelogHas(t, root, id, "run slow failed: exit=137 (timed out)") {
		t.Error("the changelog must say the drive timed out")
	}
}

// A generator the timeout killed says so in `bts check generated`'s list.
func TestGeneratedCheck_ATimeoutIsReportedAsOne(t *testing.T) {
	g := &state.GeneratedRun{Runs: []*state.CommandRun{
		{Command: "make types", ExitCode: 0},
		{Command: "make gen", ExitCode: 137, TimedOut: true},
	}}
	got := strings.Join(generatedRunLines(g, 1), "\n")
	if !strings.Contains(got, "exit=137 TIMED OUT after 1s") || !strings.Contains(got, "exit=0   make types") {
		t.Errorf("a generator the timeout killed must read as timed out:\n%s", got)
	}
}

// A mutation the timeout killed is logged as timed out, not as not killed.
func TestMutationSummary_ATimeoutIsReportedAsOne(t *testing.T) {
	got := mutationSummary("INV-001", &state.MutationRun{ExitCode: 137, TimedOut: true, Patch: "mutations/INV-001.patch"})
	if !strings.Contains(got, "INV-001 timed out: exit=137 (timed out)") || strings.Contains(got, "not killed") {
		t.Errorf("a mutation the timeout killed must read as timed out: %q", got)
	}
	if got := mutationSummary("INV-001", &state.MutationRun{ExitCode: 0, Patch: "p"}); !strings.Contains(got, "INV-001 not killed: exit=0") {
		t.Errorf("a mutation that survived reads as before: %q", got)
	}
}

// A copy's setup the timeout killed says so, not "failed (exit=137)".
func TestCopySetup_ATimeoutIsReportedAsOne(t *testing.T) {
	err := runCopySetup(t.TempDir(), "sleep 5", 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "timed out in the copy after 1s") || strings.Contains(err.Error(), "failed in the copy") {
		t.Errorf("a setup the timeout killed must read as timed out: %v", err)
	}
	if err := runCopySetup(t.TempDir(), "exit 2", 30, io.Discard); err == nil || !strings.Contains(err.Error(), "failed in the copy (exit=2)") {
		t.Errorf("a setup that failed reads as before: %v", err)
	}
}

// A recheck the timeout killed is no verdict: the finding keeps its status
// and its last recheck, as a run that stopped before its assertion does,
// instead of turning a fixed finding open again (#89).
func TestInterrogateRecheck_ATimeoutIsNoVerdict(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(reproScript), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	fixed, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil || fixed.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("F-001 is fixed: %+v, %v", fixed.Findings[0], err)
	}
	last := fixed.Findings[0].Recheck

	// The repro now hangs, as one waiting on a lock does.
	err = state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error {
		r.Findings[0].Command = "sleep 5"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	_, err = executeInterrogateRecheck(root, id, 1, &out)
	if err == nil || !strings.Contains(err.Error(), "F-001 timed out (killed while still running) after 1s") {
		t.Errorf("the recheck must say F-001 timed out and was not recorded: %v", err)
	}
	after, _ := state.LoadInterrogateRun(root, id)
	if f := after.Findings[0]; f.Status != state.InterrogateFixed || f.Recheck == nil || f.Recheck.RunAt != last.RunAt {
		t.Errorf("a timed-out recheck keeps the finding's status and its last recheck: %+v / %+v", f, f.Recheck)
	}
	if !changelogHas(t, root, id, "F-001 timed out, not recorded") {
		t.Error("the changelog must say the recheck timed out")
	}
}

// A control run the timeout stopped shows nothing either way, so it does
// not say the recipe's tests fail in the copy too.
func TestControlCopyRun_ATimeoutIsNoDiagnosis(t *testing.T) {
	root, id := newBuildFixture(t)
	if err := state.SaveTestResults(root, id, &state.TestResults{RecipeID: id, Status: "pass", Command: "sleep 5", RecordedBy: "bts"}); err != nil {
		t.Fatal(err)
	}
	c := controlCopyRun(root, id, "", 1)
	if c.passed || !c.timedOut || !strings.Contains(c.detail, "timed out (killed while still running) in such a copy after 1s") || strings.Contains(c.detail, "fail in such a copy too") {
		t.Errorf("a control run the timeout stopped must read as timed out: %+v", c)
	}
	err := couldNotRunError(id, "make env", c, []suspectRun{{id: "F-001", why: "no module named x"}}, false)
	if !strings.Contains(err.Error(), "larger --timeout") || strings.Contains(err.Error(), "fix the setup") {
		t.Errorf("a control run the timeout stopped blames no setup: %v", err)
	}
}

// bts #229: a verify rerun the timeout stopped was dropped, so a finding
// whose repro hangs (the hang may be the defect) left interrogate_clean
// met unchecked.  It stays open now, named as timed out, until a recheck
// with a longer timeout settles it: a pass makes it fixed (and later
// rechecks guard it), and a failure at its assertion makes it reproduced.
func TestInterrogateVerify_ATimeoutKeepsTheFindingOpen(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	writeReport(t, root, id, run.Adversaries[0], []map[string]any{{"title": "it hangs", "command": "sleep 2"}})
	writeReport(t, root, id, run.Adversaries[1], []map[string]any{})
	var out strings.Builder
	v, err := executeInterrogateVerify(root, id, 1, &out)
	if err != nil {
		t.Fatal(err)
	}
	if f := v.Findings[0]; f.Status != state.InterrogateReproduced || f.Verify == nil || !f.Verify.TimedOut {
		t.Fatalf("a timed-out verify rerun stays open: %+v", f)
	}
	if !strings.Contains(out.String(), "F-001 timed out (killed while still running) after 1s: kept open, no verdict") ||
		!strings.Contains(out.String(), "--recheck --timeout") {
		t.Errorf("verify must say the rerun timed out and how to give it longer:\n%s", out.String())
	}
	if !changelogHas(t, root, id, "1 reproduced, 0 dropped (1 timed out, kept open)") {
		t.Error("the changelog must name the timed-out finding")
	}
	hash, _ := engine.CodeHash(root, id)
	if r := engine.CheckInterrogateClean(root, v, hash, id); r == "" {
		t.Fatal("interrogate_clean must stay blocked on a finding that timed out")
	}

	// Rechecked with a longer timeout, it passes: fixed, never dropped, so
	// a later recheck still guards it.
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f := rc.Findings[0]; f.Status != state.InterrogateFixed {
		t.Fatalf("a finding that timed out and then passes is fixed: %+v", f)
	}
	if r := engine.CheckInterrogateClean(root, rc, hash, id); r != "" {
		t.Fatalf("the gate is met once the finding is settled: %s", r)
	}
}

// A finding that timed out at verify and then failed at a recheck is a
// real one: once its fix passes, it is fixed, not dropped.
func TestInterrogateRecheck_ATimedOutFindingThatFailedIsFixed(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(reproScript), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sleep 2; sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil || rc.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("given longer it fails at its assertion: reproduced: %+v %v", rc.Findings[0], err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if rc, err = executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || rc.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("its fix makes it fixed: %+v %v", rc.Findings[0], err)
	}
}

// The hang was the defect: the code changes to fix it, and the first
// recheck to an end passes.  That is a fix, not a finding that never
// failed, so it is fixed and a later recheck still guards it: undoing the
// fix reopens it.
func TestInterrogateRecheck_AFixedHangIsFixedNotDropped(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	hang := `grep -q 'return x > 0' src/relay.py || sleep 5`
	writeReport(t, root, id, run.Adversaries[0], []map[string]any{{"title": "allow(0) hangs", "command": hang}})
	writeReport(t, root, id, run.Adversaries[1], []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := executeInterrogateRecheck(root, id, 1, io.Discard); err == nil {
		t.Fatal("a recheck that times out again is not recorded, and says so")
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil || rc.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the hang's fix makes it fixed: %+v %v", rc.Findings[0], err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(buggyCode), 0644)
	hash, _ := engine.CodeHash(root, id)
	r, _ := state.LoadInterrogateRun(root, id)
	if reason := engine.CheckInterrogateClean(root, r, hash, id); reason == "" {
		t.Fatal("with the fix undone the gate must not be met")
	}
}

// Given longer, a finding that timed out at verify stops before its
// assertion: verify's rule applies, and it is dropped rather than kept open
// for good.
func TestInterrogateRecheck_ATimedOutFindingThatStopsIsDropped(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	writeReport(t, root, id, run.Adversaries[0], []map[string]any{
		{"title": "it hangs", "command": "sleep 2; echo boom; exit 1", "expect": "test_zero_is_refused"},
	})
	writeReport(t, root, id, run.Adversaries[1], []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f := rc.Findings[0]; f.Status != state.InterrogateDropped || !strings.Contains(f.DropReason, "after timing out at verify") {
		t.Fatalf("it is dropped as verify would have: %+v", f)
	}
}

// A fix attempt turns the hang into a crash before the assertion: on
// changed code the stop is not verify's no-verdict, so it is not recorded
// and the finding stays open; the gate stays blocked.
func TestInterrogateRecheck_AStopOnChangedCodeKeepsItOpen(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	cmd := `grep -q 'return x > 0' src/relay.py && { echo crashed; exit 1; } || sleep 5`
	writeReport(t, root, id, run.Adversaries[0], []map[string]any{
		{"title": "allow(0) hangs", "command": cmd, "expect": "test_zero_is_refused"},
	})
	writeReport(t, root, id, run.Adversaries[1], []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if f := rc.Findings[0]; f.Status != state.InterrogateReproduced || f.Recheck != nil {
		t.Fatalf("a stop on changed code is not recorded and keeps it open: %+v", f)
	}
	if err == nil || !strings.Contains(err.Error(), "timed out at verify and has never run to its assertion") {
		t.Errorf("the error says why no rerun settles it and the way on: %v", err)
	}
	hash, _ := engine.CodeHash(root, id)
	if r := engine.CheckInterrogateClean(root, rc, hash, id); r == "" {
		t.Fatal("the gate must stay blocked")
	}
}
