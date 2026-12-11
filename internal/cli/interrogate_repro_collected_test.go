package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #161: an adversary wrote its repro as a jest test under repro/, which
// the project's jest config does not collect.  jest ran no test, verify
// dropped the finding as stopped before its assertion, and nothing said the
// repro was never collected.  The drop reason says so now, naming the file.
func TestInterrogateVerify_ARunnerThatCollectsNoReproSaysSo(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.test.js"), []byte("test('zero', () => expect(0).toBe(1))\n"), 0644)
	// jest 27.5.1's own output when its roots leave repro/ out.
	jest := `printf 'No tests found, exiting with code 1\nRun with --passWithNoTests to exit with code 0\nPattern: repro/zero.test.js - 0 matches\n'; exit 1`
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": jest, "expect": "zero", "repro_files": []string{"repro/zero.test.js"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	v, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := v.Findings[0]
	if f.Status != state.InterrogateDropped || !strings.Contains(f.DropReason, "it ran no test") {
		t.Fatalf("a repro the runner did not collect is dropped as running no test: %+v", f)
	}
	if !strings.Contains(f.DropReason, "the test runner collected none of repro/zero.test.js") {
		t.Errorf("the reason names the repro the runner did not collect: %s", f.DropReason)
	}
}

// A runner that collected the repro but ran no test in it (a suite that
// failed to load, every test skipped) is dropped as before, without the
// hint: the files were collected.
func TestInterrogateVerify_ACollectedReproGetsNoHint(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.test.js"), []byte("test.skip('zero', () => {})\n"), 0644)
	jest := `printf 'Tests:       1 skipped, 1 total\n'; exit 1`
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": jest, "expect": "zero", "repro_files": []string{"repro/zero.test.js"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	v, err := executeInterrogateVerify(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f := v.Findings[0]; f.Status != state.InterrogateDropped || strings.Contains(f.DropReason, "collected none") {
		t.Fatalf("a collected repro that ran no test is dropped without the hint: %+v", f)
	}
}
