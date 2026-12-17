package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

const (
	simConductor  = "agent_server/tests/phone/sim/conductor.py"
	simGuardCode  = "def one_active(nodes):\n    # the guard\n    return len(nodes) == 1\n"
	simFalsifier  = `grep -q 'return len(nodes) == 1' agent_server/tests/phone/sim/conductor.py || { echo 'FAILED test_one_active'; exit 1; }`
	simBreakGuard = "--- a/agent_server/tests/phone/sim/conductor.py\n+++ b/agent_server/tests/phone/sim/conductor.py\n" +
		"@@ -1,3 +1,3 @@\n def one_active(nodes):\n     # the guard\n-    return len(nodes) == 1\n+    return True\n"
)

// newSimFixture is a recipe that builds a test-only simulator under tests/
// (kept there so that it never ships), with a real test beside it and a
// helper outside it, as in bts #324.
func newSimFixture(t *testing.T, settings string) (root, id string) {
	t.Helper()
	root, id = newBuildFixture(t)
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(".bts", "specs", "recipes", id, "wireframe.md"),
		"## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n"+
			"| 1 | `"+simConductor+"` | create | — | the conductor |\n"+
			"| 2 | `agent_server/tests/phone/sim/test_conductor.py` | create | — | its tests |\n"+
			"| 3 | `agent_server/tests/phone/helpers.py` | modify | — | a helper |\n")
	write(simConductor, simGuardCode)
	write("agent_server/tests/phone/sim/test_conductor.py", "def test_one_active():\n    pass\n")
	write("agent_server/tests/phone/helpers.py", "def helper():\n    return 1\n")
	if settings != "" {
		write(filepath.Join(".bts", "config", "settings.yaml"), settings)
	}
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{"INV-001": {Command: simFalsifier}}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	return root, id
}

// With the simulator named in implement.code_paths, a mutation of its code
// runs and is killed; a patch to the test beside it, or to a helper under
// tests/ outside the code path, is still refused as a test.  Before #324
// every file under tests/ was a test, so the simulator's guard could not be
// mutated and falsifiers_able_to_fail could not pass.
func TestFalsifierMutate_CodeUnderTestsNamedInCodePaths(t *testing.T) {
	root, id := newSimFixture(t, "implement:\n  code_paths: [agent_server/tests/phone/sim]\n")
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, simBreakGuard), Expect: "FAILED test_one_active", TimeoutSec: 30,
	}, io.Discard)
	if err != nil || m == nil || !m.Killed() {
		t.Fatalf("a mutation of the simulator's guard must run and be killed: %+v %v", m, err)
	}

	for _, f := range []string{"agent_server/tests/phone/sim/test_conductor.py", "agent_server/tests/phone/helpers.py"} {
		patch := "--- a/" + f + "\n+++ b/" + f + "\n@@ -1 +1 @@\n-x\n+y\n"
		if _, err := checkMutationPatch(root, id, []byte(patch)); err == nil || !strings.Contains(err.Error(), "a test") {
			t.Errorf("a patch to %s is a patch to a test, got %v", f, err)
		}
	}
}

// Without the setting the simulator is a test, and the refusal says how
// to name code kept under a test directory.
func TestFalsifierMutate_RefusalNamesCodePaths(t *testing.T) {
	root, id := newSimFixture(t, "")
	_, err := checkMutationPatch(root, id, []byte(simBreakGuard))
	if err == nil || !strings.Contains(err.Error(), "a test") || !strings.Contains(err.Error(), "implement.code_paths") {
		t.Fatalf("want a refusal that names implement.code_paths, got %v", err)
	}
}
