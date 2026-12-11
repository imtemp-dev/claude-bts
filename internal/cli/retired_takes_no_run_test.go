package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #304: a retired falsifier's runs stay as they were (bts #28), so a
// first `falsifier mutate --patch` or `--not-mutable` refuses it, naming
// how to put it back, and one retired while the mutation ran records
// nothing and stores no patch.
func TestFalsifierMutate_ARetiredFalsifierTakesNoRun(t *testing.T) {
	root, id := newMutateFixture(t)
	stored := filepath.Join(state.RecipeDir(root, id), "mutations", "INV-001.patch")
	if _, err := executeFalsifierRetire(root, id, "INV-001", "the test moved to another suite", "retire it"); err != nil {
		t.Fatal(err)
	}
	want := "INV-001's falsifier is retired (the test moved to another suite): the gates skip it and its runs stay as they were, so nothing was recorded.  " +
		"If its test holds the invariant again, put it back with `bts falsifier retire " + id + " --inv INV-001 --undo --reason \"<why>\"`, " +
		"or, where the test moved, with `bts falsifier repoint " + id + " --inv INV-001 --cmd \"<test command>\"`; then run this again"
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err == nil || err.Error() != want {
		t.Errorf("a mutation of a retired falsifier must be refused: %v", err)
	}
	if err := executeMutateNotMutable(root, id, "INV-001", "held by the type system"); err == nil || err.Error() != want {
		t.Errorf("a not-mutable reason on a retired falsifier must be refused: %v", err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; f.Mutation != nil || f.NotMutable != "" {
		t.Fatalf("nothing may be recorded on a retired falsifier: %+v", f)
	}
	if _, err := os.Stat(stored); err == nil {
		t.Fatal("no patch may be stored for a retired falsifier")
	}

	// Retired while the mutation ran.
	if _, err := executeFalsifierUnretire(root, id, "INV-001", "the test is back"); err != nil {
		t.Fatal(err)
	}
	path, other := state.BuildEvidencePath(root, id), filepath.Join(t.TempDir(), "build-evidence.json")
	ev, _ = state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = cpOver(other, path) + fixtureFalsifier
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	recordedMeanwhile(t, path, other, func() error {
		_, err := executeFalsifierRetire(root, id, "INV-001", "the test moved again", "retire it")
		return err
	})
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	wantMeanwhile := "INV-001 was retired while the mutation ran (the test moved again); nothing was recorded, its patch was not stored, and it keeps its mutation run as it was.  " +
		"To count it again, put it back with `bts falsifier retire " + id + " --inv INV-001 --undo --reason \"<why>\"`, then run the mutation again"
	if err == nil || err.Error() != wantMeanwhile {
		t.Fatalf("a mutation of a falsifier retired while it ran must record nothing, and say so as a refusal, not a failure to save: %v", err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; !f.IsRetired() || f.Mutation != nil {
		t.Fatalf("the retirement stands and nothing is recorded: %+v", f)
	}
	if _, err := os.Stat(stored); err == nil {
		t.Fatal("no patch may be stored for a falsifier retired while its mutation ran")
	}
}

// A refusal under the evidence update reads as a refusal; a write that
// fails reads as a failure to save (bts #304).  A blank --not-mutable
// reason is refused: it would drop the mutation run and record no reason.
func TestFalsifierMutate_ARefusalIsNotAFailureToSave(t *testing.T) {
	root, id := newMutateFixture(t)
	stored := filepath.Join(state.RecipeDir(root, id), "mutations", "INV-001.patch")
	path, other := state.BuildEvidencePath(root, id), filepath.Join(t.TempDir(), "build-evidence.json")
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = cpOver(other, path) + fixtureFalsifier
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	mutate := func() error {
		_, err := executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
		}, io.Discard)
		return err
	}
	// Recorded anew while the mutation ran.
	recordedMeanwhile(t, path, other, func() error {
		return state.UpdateBuildEvidence(root, id, func(ev *state.BuildEvidence) error {
			ev.Falsifiers["INV-001"].Command = fixtureFalsifier
			return nil
		})
	})
	if err := mutate(); err == nil || err.Error() != "INV-001's falsifier was recorded again while the mutation ran; run the mutation again" {
		t.Errorf("a falsifier recorded anew while the mutation ran is refused, as a refusal: %v", err)
	}
	if _, err := os.Stat(stored); err == nil {
		t.Error("a refused mutation stores no patch")
	}

	// The patch cannot be stored: a failure to save, said so.
	_ = os.Remove(other)
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "mutations"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := mutate(); err == nil || !strings.HasPrefix(err.Error(), "save build evidence: ") {
		t.Errorf("a patch that cannot be stored is a failure to save: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation != nil {
		t.Errorf("nothing is recorded when the patch cannot be stored: %+v", ev.Falsifiers["INV-001"].Mutation)
	}

	if err := executeMutateNotMutable(root, id, "INV-001", "  "); err == nil || err.Error() != "--not-mutable needs a reason: why the invariant has no code guard to break" {
		t.Errorf("a blank not-mutable reason is refused: %v", err)
	}
}
