package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #299: before bts #268 a pin could place its revert with less context
// (git apply -C1 or -C0), so the revert may have changed other lines than
// the fix, and its failing test shows nothing about the fix.  Gate
// interrogate_clean names such a pin, a recheck cannot clear it, and the
// finding can be pinned again while its pinned test still passes; a pinned
// test that now fails at its assertion is still a regression.
func TestInterrogatePin_APlacedRevertIsNotCountedUntilPinnedAgain(t *testing.T) {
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
	relay := filepath.Join(root, "src", "relay.py")
	_ = os.WriteFile(relay, []byte(fixedCode), 0644)
	pin := func() (*state.InterrogateFinding, error) {
		return executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest,
			RevertFile: writePatch(t, root, revertFixDiff), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	}
	if _, err := pin(); err != nil {
		t.Fatal(err)
	}
	if got := interrogateGate(t, root, id); got != "" {
		t.Fatalf("a pin applied as written meets the gate: %s", got)
	}
	update := func(change func(r *state.InterrogateRun)) {
		t.Helper()
		if err := state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error { change(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	// The pin as one recorded before bts #268 that placed its revert.
	update(func(r *state.InterrogateRun) { r.Findings[0].Pin.Revert.AppliedWith = "-C1" })

	placed := "The pin that closed F-001 placed its revert with less context (git apply -C1 or -C0, before bts #268), " +
		"so it may have reverted other lines than the fix and shows nothing about it; a recheck cannot clear that. " +
		"Pin each again with a revert that applies as written, through " +
		"`bts interrogate pin " + id + " --finding <id> --cmd \"<its test>\" --revert <file> --expect \"<its test id>\"`, " +
		"starting from the revert stored for it, interrogate/pins/<id>.patch in the recipe's directory."
	if got := interrogateGate(t, root, id); got != placed {
		t.Fatalf("the gate must name a pin that placed its revert:\n got: %s\nwant: %s", got, placed)
	}
	// Doctor names it too, for a recipe whose gates no longer run.
	doctor := func() []doctorIssue { return checkInterrogateRecords(root, id) }
	if issues := doctor(); len(issues) != 1 || issues[0].level != "warning" ||
		issues[0].message != "the pin that closed F-001 placed its revert with less context (git apply -C1 or -C0, before bts #268), "+
			"so it may have reverted other lines than the fix, and its failing test shows nothing about the fix" ||
		issues[0].fix != "pin each again with a revert that applies as written: "+
			"`bts interrogate pin "+id+" --finding <id> --cmd \"<its test>\" --revert <file> --expect \"<its test id>\"`, "+
			"starting from the revert stored for it, interrogate/pins/<id>.patch in the recipe's directory" || issues[0].section != "verification" {
		t.Fatalf("doctor must warn of a pin that placed its revert: %+v", issues)
	}
	// A recheck reruns the pinned test, which passes, and cannot clear it.
	if r, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the pinned test passes, so the finding stays fixed: %+v %v", r, err)
	}
	if got := interrogateGate(t, root, id); got != placed {
		t.Errorf("a recheck must not clear a placed pin: %s", got)
	}
	// The code changed after the recheck: only a new pin clears it, which
	// refreshes the recheck too, so the gate asks for the pin alone.
	_ = os.WriteFile(relay, []byte(fixedCode+"# refused by returning False\n"), 0644)
	if got := interrogateGate(t, root, id); got != placed {
		t.Errorf("a placed pin on changed code asks for a new pin only, not a recheck: %s", got)
	}
	_ = os.WriteFile(relay, []byte(fixedCode), 0644)

	// Another finding open, reopened under a placed pin: the gate names it
	// as open, beside F-001's pin, and doctor names only the fixed one.
	update(func(r *state.InterrogateRun) {
		r.Findings = append(r.Findings, &state.InterrogateFinding{ID: "F-002", Title: "another", Command: "false", Status: state.InterrogateReproduced,
			Pin: &state.InterrogatePin{Command: "false", Revert: &state.MutationRun{AppliedWith: "-C0"}}})
	})
	if got := interrogateGate(t, root, id); !strings.HasPrefix(got, "Interrogate findings are open: F-002 reproduced and not fixed. ") || !strings.HasSuffix(got, " "+placed) {
		t.Errorf("an open finding and a placed pin are both named: %s", got)
	}
	if issues := doctor(); len(issues) != 1 || !strings.HasPrefix(issues[0].message, "the pin that closed F-001 placed") {
		t.Errorf("doctor names only the fixed finding's placed pin: %+v", issues)
	}
	update(func(r *state.InterrogateRun) { r.Findings = r.Findings[:1] })

	// The fix regressed: the pinned test fails at its assertion, and a new
	// pin must not hide it.
	_ = os.WriteFile(relay, []byte(buggyCode), 0644)
	if _, err := pin(); err == nil || !strings.Contains(err.Error(), "F-001: its recheck fails at its assertion (exit 1), so the fix regressed") {
		t.Fatalf("a placed pin whose test now fails is a regression, not a pin: %v", err)
	}
	if f := mustFinding(t, root, id); f.Pin == nil || f.Pin.Revert.AppliedWith != "-C1" {
		t.Fatalf("a refused pin changes nothing: %+v", f.Pin)
	}

	// The fix holds and its pinned test passes: the finding is pinned again,
	// with a revert that applies as written, which is stored in place of the
	// one placed, and it meets the gate.
	_ = os.WriteFile(relay, []byte(fixedCode), 0644)
	var out bytes.Buffer
	f, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest,
		RevertFile: writePatch(t, root, revertFixGitDiffR), Expect: pinTestID, TimeoutSec: 30}, &out)
	if err != nil {
		t.Fatalf("a placed pin whose test still passes can be pinned again: %v", err)
	}
	if !strings.Contains(out.String(), "[bts] F-001's pin placed its revert with less context: a new revert replaces it unless its pinned test now fails at its assertion: "+pinTest+"\n") {
		t.Errorf("the pin must say why it runs the placed pin's test first:\n%s", out.String())
	}
	if f.Status != state.InterrogateFixed || f.Pin == nil || f.Pin.Revert.AppliedWith != "" || !f.Pin.Revert.Killed() ||
		f.Pin.Revert.PatchHash != state.ContentHash([]byte(revertFixGitDiffR)) {
		t.Fatalf("pinned again with a revert that applies as written: %+v", f.Pin)
	}
	if got, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "interrogate", "pins", "F-001.patch")); string(got) != revertFixGitDiffR {
		t.Errorf("the new revert is stored in place of the one placed: %q", got)
	}
	if got := interrogateGate(t, root, id); got != "" {
		t.Errorf("a finding pinned again meets the gate: %s", got)
	}
	if issues := doctor(); len(issues) != 0 {
		t.Errorf("doctor has nothing to say of a finding pinned again: %+v", issues)
	}
	// Pinned as written, a passing pinned test needs no pin again.
	if _, err := pin(); err == nil || !strings.Contains(err.Error(), "needs no pin") {
		t.Errorf("a pin applied as written is not pinned again while its test passes: %v", err)
	}
}
