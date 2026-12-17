package engine

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// simCodePaths is a project that keeps a test-only simulator under tests/
// so that it never ships, and names it as code (bts #324).
const simCodePaths = "implement:\n  code_paths:\n    - agent_server/tests/phone/sim\n"

var simFiles = []string{
	"agent_server/tests/phone/sim/conductor.py",
	"agent_server/tests/phone/sim/tape.py",
	"agent_server/tests/phone/sim/node.py",
}

// A simulator recipe's code lives under tests/.  After a verified round,
// a change to three of its files is a change to code, beyond the default
// rescope_files of 2, and asks for a scoped round; the regression tests
// beside it, and a helper outside the code path, are still tests and do
// not count.  Before #324 every file under tests/ was a test, so a 4-file
// change to the simulator went through with no scoped round.
func TestInterrogateDrift_CodeUnderTestsCountsWhenNamedInCodePaths(t *testing.T) {
	root := driftRepo(t)
	driftWrite(t, root, ".bts/config/settings.yaml", simCodePaths)
	rows := "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n"
	tests := []string{
		"agent_server/tests/phone/sim/test_conductor.py",
		"agent_server/tests/phone/helpers.py",
	}
	for i, f := range append(append([]string{}, simFiles...), tests...) {
		rows += "| " + string(rune('1'+i)) + " | `" + f + "` | create | — | x |\n"
		driftWrite(t, root, f, "def f():\n    return 1\n")
	}
	driftWrite(t, root, filepath.Join(".bts/specs/recipes/r-sim", "wireframe.md"), rows)
	driftCommit(t, root, "base")

	seen, err := SeeCode(root, "r-sim")
	if err != nil || seen == nil || seen.Tree {
		t.Fatalf("the recipe names its files, so the round sees them: %+v %v", seen, err)
	}
	for _, f := range append(append([]string{}, simFiles...), tests...) {
		driftWrite(t, root, f, "def f():\n    return 2\n")
	}
	run := &state.InterrogateRun{Round: 1, Seen: seen}
	c, ok, err := InterrogateDrift(root, "r-sim", run)
	if err != nil || !ok {
		t.Fatalf("drift: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(c.Changed, simFilesSorted()) {
		t.Errorf("changed = %v, want the simulator's code files only, %v", c.Changed, simFilesSorted())
	}
	v, ok, err := InterrogateRescope(root, "r-sim", run)
	if err != nil || !ok || !strings.Contains(v.Block, "3 changed code files") {
		t.Errorf("three changed code files must ask for a scoped round, got %+v ok=%v err=%v", v, ok, err)
	}
}

// A fix recipe names no files, so its round sees the git tree; the rule is
// the same one.
func TestInterrogateDrift_TreeFormReadsCodePathsToo(t *testing.T) {
	root := driftRepo(t)
	driftWrite(t, root, ".bts/config/settings.yaml", simCodePaths)
	for _, f := range simFiles {
		driftWrite(t, root, f, "def f():\n    return 1\n")
	}
	driftWrite(t, root, "agent_server/tests/phone/test_call.py", "def test_call():\n    pass\n")
	driftCommit(t, root, "base")

	seen, err := SeeCode(root, "r-fix")
	if err != nil || seen == nil || !seen.Tree {
		t.Fatalf("a recipe with no files sees the tree: %+v %v", seen, err)
	}
	for _, f := range simFiles {
		driftWrite(t, root, f, "def f():\n    return 2\n")
	}
	driftWrite(t, root, "agent_server/tests/phone/test_call.py", "def test_call():\n    assert True\n")
	c, ok, err := InterrogateDrift(root, "r-fix", &state.InterrogateRun{Round: 1, Seen: seen})
	if err != nil || !ok {
		t.Fatalf("drift: ok=%v err=%v", ok, err)
	}
	if !reflect.DeepEqual(c.Changed, simFilesSorted()) {
		t.Errorf("changed = %v, want %v", c.Changed, simFilesSorted())
	}
}

func simFilesSorted() []string {
	return []string{
		"agent_server/tests/phone/sim/conductor.py",
		"agent_server/tests/phone/sim/node.py",
		"agent_server/tests/phone/sim/tape.py",
	}
}

// Under a code path only the rest of the path decides; outside one, and
// with no code paths, the path alone decides as before.
func TestPathRule_CodePaths(t *testing.T) {
	r := NewPathRule([]string{" agent_server/tests/phone/sim/ ", "web/__tests__/harness.ts"})
	want := map[string]bool{
		"agent_server/tests/phone/sim/conductor.py":       false,
		"agent_server/tests/phone/sim/deep/tape.py":       false,
		"agent_server/tests/phone/sim/test_conductor.py":  true,
		"agent_server/tests/phone/sim/conftest.py":        true,
		"agent_server/tests/phone/sim/tests/helpers.py":   true,
		"agent_server/tests/phone/sim/testdata/a.json":    true,
		"agent_server/tests/phone/helpers.py":             true,
		"agent_server/tests/phone/simulator/conductor.py": true,
		"web/__tests__/harness.ts":                        false,
		"web/__tests__/a.ts":                              true,
		"src/relay.py":                                    false,
	}
	for p, w := range want {
		if got := r.IsTest(p); got != w {
			t.Errorf("IsTest(%q) = %v, want %v", p, got, w)
		}
	}
	if !(PathRule{}).IsTest("agent_server/tests/phone/sim/conductor.py") {
		t.Error("with no code paths a file under tests/ is a test")
	}
}
