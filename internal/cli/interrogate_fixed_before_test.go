package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #80: fixes made before `bts interrogate verify` turned every finding
// "dropped (passed on a fresh copy)", so the record lost six real defects.
// A command that passes on the current code is rerun on the code the
// adversaries saw; failing there, it is a defect fixed before verify.
func TestInterrogateVerify_AFindingFixedBeforeVerifyIsFixedNotDropped(t *testing.T) {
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
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(reproScript), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
		{"title": "claims a bug it cannot show", "command": "true"},
	})
	writeReport(t, root, id, a2, nil)

	// The fix lands before verify runs.
	if err := os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644); err != nil {
		t.Fatal(err)
	}
	verified, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f1, f2 := verified.Findings[0], verified.Findings[1]
	if f1.Status != state.InterrogateFixed || !f1.FixedBeforeVerify {
		t.Fatalf("F-001 fails on the code the adversaries saw and passes now: fixed before verify, got %s (%s)", f1.Status, f1.DropReason)
	}
	if f1.Verify == nil || f1.Verify.Passed() || f1.Recheck == nil || !f1.Recheck.Passed() {
		t.Fatalf("F-001 keeps the failing run on the code the adversaries saw and the passing run now: verify %+v, recheck %+v", f1.Verify, f1.Recheck)
	}
	if f2.Status != state.InterrogateDropped || f2.FixedBeforeVerify {
		t.Fatalf("F-002 passes on both codes: still dropped, got %s", f2.Status)
	}
	hash, _ := engine.CodeHash(root, id)
	if reason := engine.CheckInterrogateClean(root, verified, hash, id); reason != "" {
		t.Fatalf("a finding fixed before verify meets the gate without another run: %s", reason)
	}

	// A later recheck reruns it on the current code like any fixed finding.
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(buggyCode), 0644)
	rechecked, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if rechecked.Findings[0].Status != state.InterrogateReproduced {
		t.Fatalf("the fix reverted: F-001 is open again, got %s", rechecked.Findings[0].Status)
	}
}

// Outside git the run keeps no content to rerun on, so a finding that
// passes now stays dropped, and the reason says what was not checked.
func TestInterrogateVerify_FixedBeforeVerifyWithoutTheSeenCodeStaysDropped(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(reproScript), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, nil)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)

	verified, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := verified.Findings[0]
	if f.Status != state.InterrogateDropped || !strings.Contains(f.DropReason, "the code the adversaries saw was not kept") {
		t.Fatalf("no record to rerun on: dropped, saying so, got %s (%s)", f.Status, f.DropReason)
	}
}
