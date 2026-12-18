package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #304: a rerun checks the patch its run recorded as `mutate --patch`
// checks a first run's.  Once the file it breaks leaves the recipe's code
// files, the patch is not rerun, as a first run would refuse it, and the
// earlier run is kept; once the file is back, the rerun records the files
// the patch changes now, not the ones its record carried.  INV-002's patch,
// on a file still listed, is rerun past INV-001's refusal.
func TestMutateRerun_APatchAFirstRunWouldRefuseIsNotRerun(t *testing.T) {
	root, id := newMutateFixture(t)
	wireframe := addFlagInvariant(t, root, id)
	marks := t.TempDir()
	setup, teardown := "touch "+filepath.Join(marks, "setup"), "touch "+filepath.Join(marks, "teardown")
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, Setup: setup, Teardown: teardown, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(marks, "setup"))
	_ = os.Remove(filepath.Join(marks, "teardown"))
	ev, _ := state.LoadBuildEvidence(root, id)
	kept := *ev.Falsifiers["INV-001"].Mutation
	rel, err := filepath.Rel(root, filepath.Join(state.RecipeDir(root, id), filepath.FromSlash(kept.Patch)))
	if err != nil {
		t.Fatal(err)
	}
	stored := filepath.ToSlash(rel)

	// The wireframe's row moves to another file: src/relay.py is no longer
	// one of the recipe's code files.
	listed, err := os.ReadFile(wireframe)
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(string(listed), "`src/relay.py`", "`src/gate.py`", 1)
	if moved == string(listed) {
		t.Fatal("the fixture's wireframe does not list src/relay.py")
	}
	if err := os.WriteFile(wireframe, []byte(moved), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rerun, err := executeMutateRerun(root, id, "", 30, &out)
	if m := rerun["INV-002"]; m == nil || !m.Killed() {
		t.Errorf("INV-002's patch, on a listed file, is rerun past INV-001's refusal: %+v", rerun)
	} else if ev, _ := state.LoadBuildEvidence(root, id); !reflect.DeepEqual(ev.Falsifiers["INV-002"].Mutation, m) {
		t.Errorf("INV-002's rerun is recorded: %+v", ev.Falsifiers["INV-002"].Mutation)
	}
	want := "the stored patch " + stored + " is the one its run recorded, but a first run would no longer take it: " +
		"the patch changes none of the recipe's code files or the files it changed since its start (what it changed is unknown here: the recipe has no recorded start) (src/relay.py); break the guard where the code enforces the invariant.  " +
		"The recipe's code files, or what bts reads as a test, changed since that run.  " +
		"Break the guard again in a new patch against a code file the recipe lists (its tasks, else its wireframe's File Structure rows) or changed since its start, from the project root: " +
		"`bts falsifier mutate " + id + " --inv INV-001 --patch <file> --expect " + inv001TestID + " --setup '" + setup + "' --teardown '" + teardown + "'`; " +
		"if the guard now lives in a file the recipe neither lists nor changed, add that file to its tasks first; " +
		"or record `--not-mutable \"<reason>\"` if no code guard is left"
	var nr *notRerunError
	if !errors.As(err, &nr) || nr.reasons["INV-001"] != want {
		t.Fatalf("a patch a first run would refuse must not be rerun:\n got: %v\nwant: %s", err, want)
	}
	if !strings.Contains(out.String(), "[bts] INV-001 not rerun: the stored patch "+stored+" is the one its run recorded, but a first run would no longer take it") {
		t.Errorf("the rerun must say as it goes that INV-001 is not rerun:\n%s", out.String())
	}
	for _, mark := range []string{"setup", "teardown"} {
		if _, err := os.Stat(filepath.Join(marks, mark)); err == nil {
			t.Errorf("the refused patch's %s ran", mark)
		}
	}
	if ev, _ := state.LoadBuildEvidence(root, id); !reflect.DeepEqual(*ev.Falsifiers["INV-001"].Mutation, kept) {
		t.Errorf("a refused rerun replaced the earlier run: %+v", ev.Falsifiers["INV-001"].Mutation)
	}

	// The row is back, and the record carries no files: the rerun records
	// the files the patch changes now.
	if err := os.WriteFile(wireframe, listed, 0644); err != nil {
		t.Fatal(err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Mutation.Files = nil
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if err != nil || results["INV-001"] == nil || !results["INV-001"].Killed() {
		t.Fatalf("a patch a first run takes is rerun: %+v %v", results, err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); !reflect.DeepEqual(ev.Falsifiers["INV-001"].Mutation.Files, []string{"src/relay.py"}) {
		t.Errorf("the rerun must record the files the patch changes now: %+v", ev.Falsifiers["INV-001"].Mutation.Files)
	}
}

// A falsifier retired after the rerun loaded the evidence, before its turn,
// whose patch a first run would now refuse, is told as retired meanwhile:
// it is not sent to a `mutate --patch` that refuses a retired falsifier.
func TestMutateRerun_AFalsifierRetiredBeforeItsTurnIsNotReadAsARefusedPatch(t *testing.T) {
	root, id := newMutateFixture(t)
	wireframe := addFlagInvariant(t, root, id)
	// INV-001's run, which comes first, stands in for a retire of INV-002
	// while it runs.
	path, other := state.BuildEvidencePath(root, id), filepath.Join(t.TempDir(), "build-evidence.json")
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = cpOver(other, path) + fixtureFalsifier
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	recordedMeanwhile(t, path, other, func() error {
		_, err := executeFalsifierRetire(root, id, "INV-002", "the flag was removed", "retire it")
		return err
	})
	// src/flag.py leaves the recipe's code files with the flag.
	listed, err := os.ReadFile(wireframe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wireframe, []byte(strings.Replace(string(listed), flagRow, "", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	results, err := executeMutateRerun(root, id, "", 30, &out)
	if err != nil || results["INV-001"] == nil {
		t.Fatalf("INV-001 is rerun and nothing is refused: %+v %v", results, err)
	}
	if !strings.Contains(out.String(), "[bts] INV-002 retired while the mutations ran; not rerun, it keeps what it has now\n") || strings.Contains(out.String(), "INV-002 not rerun") {
		t.Errorf("INV-002, retired before its turn, is told so:\n%s", out.String())
	}
}

// flagRow is the wireframe row addFlagInvariant adds.
const flagRow = "| 2 | `src/flag.py` | create | — | the flag |\n"

// addFlagInvariant gives the mutate fixture a second code file, src/flag.py,
// listed in its wireframe, and INV-002 a falsifier on it with a mutation
// run, killed.  It returns the wireframe's path.
func addFlagInvariant(t *testing.T, root, id string) string {
	t.Helper()
	const (
		flagFalsifier = `grep -q 'ENABLED = True' src/flag.py || { echo 'FAILED tests/test_flag.py::test_inv_002'; exit 1; }`
		flagTestID    = "tests/test_flag.py::test_inv_002"
		flagPatch     = "--- a/src/flag.py\n+++ b/src/flag.py\n@@ -1 +1 @@\n-ENABLED = True\n+ENABLED = False\n"
	)
	if err := os.WriteFile(filepath.Join(root, "src", "flag.py"), []byte("ENABLED = True\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wireframe := filepath.Join(state.RecipeDir(root, id), "wireframe.md")
	rows, err := os.ReadFile(wireframe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wireframe, append(rows, []byte(flagRow)...), 0644); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-002"] = &state.Falsifier{Command: flagFalsifier}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	if m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-002", PatchFile: writePatch(t, root, flagPatch), Expect: flagTestID, TimeoutSec: 30,
	}, io.Discard); err != nil || !m.Killed() {
		t.Fatalf("INV-002's mutation: %+v %v", m, err)
	}
	return wireframe
}
