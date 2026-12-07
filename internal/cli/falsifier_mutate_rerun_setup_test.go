package cli

import (
	"io"
	"testing"
)

// bts #81: --rerun takes --setup.  It wins over each run's stored setup,
// as --setup does on a first run, so the remedy the error names works on
// a rerun too.
func TestFalsifierMutateRerun_SetupFlagWins(t *testing.T) {
	root, id := newMutateFixture(t)
	setFalsifier(t, root, id, `test -f .deps || { echo "Error: Cannot find module 'jest'"; exit 1; }; `+fixtureFalsifier)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err == nil {
		t.Fatal("without the dependency the first run cannot be a kill")
	}
	results, err := executeMutateRerun(root, id, "touch .deps", 30, io.Discard)
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	m := results["INV-001"]
	if !m.Killed() || m.Setup != "touch .deps" {
		t.Fatalf("with --setup the rerun reaches the guard: %+v", m)
	}
	if m.MissingDependency != "" {
		t.Errorf("the rerun reached the guard; no dependency is missing: %q", m.MissingDependency)
	}
}
