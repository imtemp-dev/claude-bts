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

// A proven finding closed only when the adversary's own command passed.
// On true-shark the chosen fix refused the input another way than two
// repros asserted (a 400 before the token rule, where one repro wanted
// InvalidContinuationToken and another a narrowed 200), so the repros kept
// failing and `waive` was the only way out, although a regression test red
// before the fix and green after pinned it (trial problem #83, Multica
// AGEN-60).
//
// Here the repro asserts a ValueError, the fix returns False instead, and
// the regression test pins the fix: it passes on the code and fails with
// the fix reverted.
const (
	shapeRepro    = "grep -q 'raise ValueError' src/relay.py || { echo 'BUG: allow(0) is not refused with ValueError'; exit 1; }\n"
	pinTest       = `grep -q 'return x > 0' src/relay.py || { echo 'FAILED tests/test_relay.py::test_zero_is_refused'; exit 1; }`
	pinTestID     = "tests/test_relay.py::test_zero_is_refused"
	revertFixDiff = "--- a/src/relay.py\n+++ b/src/relay.py\n@@ -1,2 +1,2 @@\n def allow(x):\n-    return x > 0\n+    return x >= 0\n"
	editTestDiff  = "--- a/tests/test_relay.py\n+++ b/tests/test_relay.py\n@@ -1 +1 @@\n-x\n+y\n"
)

func TestInterrogatePin_ClosesAFindingFixedAnotherWay(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "shape.sh"), []byte(shapeRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/shape.sh", "repro_files": []string{"repro/shape.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}

	// The fix refuses allow(0) by returning False; the repro still fails.
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if r, _ := executeInterrogateRecheck(root, id, 30, io.Discard); r.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("the repro asserts another refusal, so it still fails: %s", r.Findings[0].Status)
	}

	patch := func(body string) string { return writePatch(t, root, body) }
	for _, c := range []struct{ name, cmd, revert, want string }{
		{"a revert that edits a test", pinTest, patch(editTestDiff), "a test"},
		{"a test that fails on the code", "sh -c 'exit 1'", patch(revertFixDiff), "fails on the current code"},
		{"a test that passes with the fix reverted", "true", patch(revertFixDiff), "still passes with the fix reverted"},
		{"a failure that does not name the test", "grep -q 'return x > 0' src/relay.py", patch(revertFixDiff), "--expect"},
	} {
		_, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: c.cmd, RevertFile: c.revert, Expect: pinTestID, TimeoutSec: 30}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error naming %q, got %v", c.name, c.want, err)
		}
	}
	// A test the timeout stops reads as timed out, not as failing (bts #224).
	_, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: "sleep 5", RevertFile: patch(revertFixDiff), Expect: pinTestID, TimeoutSec: 1}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "timed out (killed while still running) on the current code after 1s") || strings.Contains(err.Error(), "exit 137") {
		t.Errorf("a pin test the timeout stopped must read as timed out: %v", err)
	}
	if r, _ := state.LoadInterrogateRun(root, id); r.Findings[0].Status != state.InterrogateReproduced || r.Findings[0].Pin != nil {
		t.Fatalf("a refused pin must change nothing: %+v", r.Findings[0])
	}
	if _, err := os.Stat(filepath.Join(state.RecipeDir(root, id), "interrogate", "pins", "F-001.patch")); err == nil {
		t.Fatal("a refused pin must store no patch")
	}

	// A comment after the last recheck gives the pin a fingerprint no
	// earlier run recorded files for.  A patch applies only as written
	// (bts #268): the revert written for the file without the comment has
	// no line after its change, so git looks for it only at the file's end.
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode+"# refused by returning False\n"), 0644)
	if _, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: patch(revertFixDiff), Expect: pinTestID, TimeoutSec: 30}, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "has no line after its change, and git applies such a hunk only to a file that is just its lines; "+
			"text equal to its lines is at src/relay.py:1 (the patch was written for line 1)") {
		t.Errorf("a revert written against other code is refused, saying why git does not find it: %v", err)
	}
	revertNow := "--- a/src/relay.py\n+++ b/src/relay.py\n@@ -1,3 +1,3 @@\n def allow(x):\n-    return x > 0\n+    return x >= 0\n # refused by returning False\n"
	f, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: patch(revertNow), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != state.InterrogateFixed || f.Pin == nil || !f.Pin.Revert.Killed() || !f.Recheck.Passed() {
		t.Fatalf("the finding is fixed, pinned by a test that passes now and failed with the fix reverted: %+v", f)
	}
	hash, _ := engine.CodeHash(root, id)
	r, _ := state.LoadInterrogateRun(root, id)
	if reason := engine.CheckInterrogateClean(root, r, hash, id); reason != "" {
		t.Fatalf("a pinned finding meets the gate: %s", reason)
	}
	// The pin's run, made in the project itself, recorded its files too: a
	// task list that names one more unchanged file keeps it (bts #162).
	if err := os.WriteFile(filepath.Join(root, "src", "util.py"), []byte("def util():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	listTasks(t, root, id, "src/relay.py", "src/util.py")
	if reason := interrogateGate(t, root, id); reason != "" {
		t.Errorf("a task list that names one more unchanged file keeps the pin's recheck: %s", reason)
	}

	// The recheck reruns the pinned test, not the repro: the finding stays
	// fixed while the fix holds, and reopens when it is undone.
	if r, _ := executeInterrogateRecheck(root, id, 30, io.Discard); r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the pinned test passes, so the finding stays fixed: %s", r.Findings[0].Status)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(buggyCode), 0644)
	if r, _ := executeInterrogateRecheck(root, id, 30, io.Discard); r.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("with the fix undone the pinned test fails and the finding reopens: %s", r.Findings[0].Status)
	}

	errs, err := engine.ValidateRecipeDir(state.RecipeDir(root, id))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range errs {
		if e.File == "changelog.jsonl" && strings.Contains(e.Message, "invalid action") {
			t.Errorf("bts validate rejects an action the CLI writes: %s", e.Message)
		}
	}
}

// bts #95: `git diff -R` labels the old side b/ and the new side a/, so a
// revert patch made that way was refused for want of a/ on its --- line,
// though git apply takes it as it is.  This is `git diff -R` of fixedCode
// in a tree that committed buggyCode.
const revertFixGitDiffR = "diff --git b/src/relay.py a/src/relay.py\nindex f85965e..e8ab1b7 100644\n" +
	"--- b/src/relay.py\n+++ a/src/relay.py\n@@ -1,2 +1,2 @@\n def allow(x):\n-    return x > 0\n+    return x >= 0\n"

func TestInterrogatePin_TakesAGitDiffRRevert(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "shape.sh"), []byte(shapeRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/shape.sh", "repro_files": []string{"repro/shape.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)

	f, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest,
		RevertFile: writePatch(t, root, revertFixGitDiffR), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err != nil {
		t.Fatalf("a git diff -R revert is a git-style diff: %v", err)
	}
	if f.Status != state.InterrogateFixed || f.Pin == nil || !f.Pin.Revert.Killed() {
		t.Fatalf("pinned by a test that fails with the fix reverted: %+v", f)
	}
	if got := f.Pin.Revert.Files; len(got) != 1 || got[0] != "src/relay.py" {
		t.Errorf("the revert changes src/relay.py, got %v", got)
	}
}

// --revert takes a file's path, as falsifier mutate's --patch does
// (bts #192, after #139).  The help says so, and diff text passed in its
// place is told so rather than read as a file name that does not exist.
func TestInterrogatePin_RevertTakesAFilePath(t *testing.T) {
	if u := interrogatePinCmd.Flags().Lookup("revert").Usage; !strings.HasPrefix(u, "Path to a file") {
		t.Errorf("--revert help does not say it takes a file path: %q", u)
	}
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "shape.sh"), []byte(shapeRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/shape.sh", "repro_files": []string{"repro/shape.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}

	_, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: revertFixDiff, Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--revert takes the path of a file holding the diff, not the diff text") || strings.Contains(err.Error(), "+++ b/") {
		t.Errorf("diff text passed as --revert: %v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "F-001.patch") {
		t.Errorf("the refusal should suggest a file named for the finding: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "F-001.patch")
	_, err = executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: missing, Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--revert file") || !strings.Contains(err.Error(), missing) {
		t.Errorf("a --revert file that does not exist: %v", err)
	}
	if r, _ := state.LoadInterrogateRun(root, id); r.Findings[0].Pin != nil {
		t.Fatalf("a refused pin must change nothing: %+v", r.Findings[0])
	}
}

// bts #109 (swingwork f-002 i5): a fixed finding's repro drove a screen
// mode a later refactor removed, so the recheck could not run it, and pin
// refused it as not reproduced.  A fixed finding can be pinned too: the
// regression test, shown to fail with the fix reverted, replaces the repro
// in later rechecks.
func TestInterrogatePin_RepointsAFixedFindingWhoseReproIsGone(t *testing.T) {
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
	if r, _ := executeInterrogateRecheck(root, id, 30, io.Discard); r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("F-001 is fixed: %s", r.Findings[0].Status)
	}

	pin := func() (*state.InterrogateFinding, error) {
		return executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: writePatch(t, root, revertFixDiff), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	}
	setCommand := func(c, expect string) {
		t.Helper()
		if err := state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error {
			r.Findings[0].Command, r.Findings[0].Expect = c, expect
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Its repro still runs and passes: no pin is needed.
	if _, err := pin(); err == nil || !strings.Contains(err.Error(), "needs no pin") {
		t.Fatalf("a fixed finding whose recheck still passes is not pinned: %v", err)
	}
	// Its repro fails at its assertion: the fix regressed, and a pin must
	// not hide it.
	setCommand(`echo 'FAILED test_zero_is_refused'; exit 1`, "test_zero_is_refused")
	if _, err := pin(); err == nil || !strings.Contains(err.Error(), "the fix regressed") {
		t.Fatalf("a fixed finding whose repro fails at its assertion is not pinned: %v", err)
	}
	// It fails and names no expect text: bts cannot tell, and says how on.
	setCommand(`echo 'FAILED test_zero_is_refused'; exit 1`, "")
	if _, err := pin(); err == nil || !strings.Contains(err.Error(), "cannot tell a regression from a target that is gone") {
		t.Fatalf("with no expect text the pin is refused with the way on: %v", err)
	}

	// The repro ran no test (its test was removed), exiting 0: a stop, so
	// it can be pinned; checked here before the pin, then reset.
	setCommand(`printf 'ok  \texample.com/relay\t0.01s [no tests to run]\n'`, "")
	if err := checkCannotRecheck(root, id, mustFinding(t, root, id), pinOptions{TimeoutSec: 30}, io.Discard); err != nil {
		t.Fatalf("a repro that ran no test can no longer run: %v", err)
	}

	// The repro's runner is gone (exit 127 in every shell): the regression
	// test replaces it.
	setCommand("missing-repro-runner repro/gone.sh", "")
	f, err := pin()
	if err != nil {
		t.Fatalf("a fixed finding whose repro can no longer run can be pinned: %v", err)
	}
	if f.Status != state.InterrogateFixed || f.Pin == nil || f.Pin.Command != pinTest {
		t.Fatalf("the finding stays fixed, pinned by the regression test: %+v", f)
	}
	if r, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the recheck runs the pinned test: %+v %v", r.Findings[0], err)
	}

	// A dropped or waived finding is still refused.
	err = state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error {
		r.Findings[0].Status, r.Findings[0].Pin = state.InterrogateDropped, nil
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: writePatch(t, root, revertFixDiff), Expect: pinTestID, TimeoutSec: 30}, io.Discard); err == nil || !strings.Contains(err.Error(), "only a reproduced or fixed finding") {
		t.Errorf("a dropped finding cannot be pinned: %v", err)
	}
}

// mustFinding is the first finding of the recipe's interrogate run.
func mustFinding(t *testing.T, root, id string) *state.InterrogateFinding {
	t.Helper()
	r, err := state.LoadInterrogateRun(root, id)
	if err != nil || r == nil || len(r.Findings) == 0 {
		t.Fatalf("no finding: %v", err)
	}
	return r.Findings[0]
}

// A fixed finding whose repro misses a dependency in a fresh copy, where
// the recipe's own tests fail too: the copy lacks setup, so the stop says
// nothing about the target, and the pin is refused with the way on.
func TestInterrogatePin_AFixedFindingInACopyWithoutSetupIsNotPinned(t *testing.T) {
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
	if r, _ := executeInterrogateRecheck(root, id, 30, io.Discard); r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("F-001 is fixed: %s", r.Findings[0].Status)
	}
	// Both the repro and the recipe's tests need a tool no copy has.
	if err := state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error {
		r.Findings[0].Command = "./env/bin/depcli repro"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveTestResults(root, id, &state.TestResults{RecipeID: id, Status: "pass", Command: "./env/bin/depcli", RecordedBy: "bts"}); err != nil {
		t.Fatal(err)
	}
	_, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: writePatch(t, root, revertFixDiff), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "give the copies a setup") {
		t.Fatalf("a stop the copy's missing setup explains is not a pin: %v", err)
	}
}
