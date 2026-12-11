package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #117: a command that runs something long read its record
// before the run and wrote that copy back after it, so what another bts
// command recorded in between was lost.  neat-wolf deferred one journey
// four seconds into a drive of another, and the drive's save would have
// dropped the deferral.
//
// In each test the long command's own run copies in the record as another
// command left it, standing in for that command writing while it ran.

// recordedMeanwhile applies write to the record at path, keeps the result
// at other, and puts the record back as it was.
func recordedMeanwhile(t *testing.T, path, other string, write func() error) {
	t.Helper()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) {
		t.Fatal("the write made meanwhile changed nothing")
	}
	if err := os.WriteFile(other, after, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
}

// cpOver is the shell step that copies other over the record at path.
func cpOver(other, path string) string {
	return fmt.Sprintf("cp '%s' '%s'; ", other, path)
}

func TestProveRun_KeepsADeferralRecordedWhileItDrove(t *testing.T) {
	root, id := newBuildFixture(t)
	if _, err := executeProvePlan(root, id, []string{"review", "real-customer"}, "", ""); err != nil {
		t.Fatal(err)
	}
	path, other := state.ProvePath(root, id), filepath.Join(t.TempDir(), "prove.json")
	recordedMeanwhile(t, path, other, func() error {
		return executeProveDefer(root, id, "real-customer", "needs a customer's Drive in production", "jongyoon")
	})
	drive := cpOver(other, path) + `mkdir -p .verify && printf '{"checks":[{"check":"review","pass":true}]}' > .verify/verdict.json`
	if _, err := executeProveRun(root, id, "review", drive, nil, ".verify/verdict.json", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	rec, _ := state.LoadProveRecord(root, id)
	if rec.Journeys["real-customer"].Deferred == nil {
		t.Fatal("the deferral recorded while the drive ran was lost")
	}
	if rec.Journeys["review"].Run == nil {
		t.Fatal("the drive must be recorded")
	}
}

// evidenceWithTwo gives the mutate fixture a second falsifier and makes
// INV-001's command copy other over the evidence first.
func evidenceWithTwo(t *testing.T, root, id, other string) string {
	t.Helper()
	path := state.BuildEvidencePath(root, id)
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Command = cpOver(other, path) + fixtureFalsifier
	ev.Falsifiers["INV-002"] = &state.Falsifier{Command: "true"}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	return path
}

func markINV002NotMutable(root, id string) func() error {
	return func() error { return executeMutateNotMutable(root, id, "INV-002", "held by the type system") }
}

func TestFalsifierCheck_KeepsWhatWasRecordedWhileItRan(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	recordedMeanwhile(t, path, other, markINV002NotMutable(root, id))
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if ev.Falsifiers["INV-002"].NotMutable == "" {
		t.Fatal("the not-mutable reason recorded while the check ran was lost")
	}
	for _, inv := range []string{"INV-001", "INV-002"} {
		if ev.Falsifiers[inv].Green == nil {
			t.Fatalf("%s's run must be recorded", inv)
		}
	}
}

func TestFalsifierCheck_DoesNotPutARunOnAFalsifierRecordedAnew(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	const anew = "pytest -q tests/test_relay.py -k inv_001"
	recordedMeanwhile(t, path, other, func() error {
		ev, _ := state.LoadBuildEvidence(root, id)
		ev.Falsifiers["INV-001"] = &state.Falsifier{Command: anew, Red: &state.CommandRun{Command: anew, ExitCode: 1}}
		return state.SaveBuildEvidence(root, id, ev)
	})
	results, err := executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; f.Command != anew || f.Green != nil {
		t.Fatalf("a run of the old command must not land on the falsifier recorded anew: %+v", f)
	}
	if _, ok := results["INV-001"]; ok {
		t.Fatal("the old command's run is not a result of this check")
	}
	if ev.Falsifiers["INV-002"].Green == nil {
		t.Fatal("INV-002's run must still be recorded")
	}
}

func TestFalsifierMutate_KeepsWhatWasRecordedWhileItRan(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	recordedMeanwhile(t, path, other, markINV002NotMutable(root, id))
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if ev.Falsifiers["INV-002"].NotMutable == "" {
		t.Fatal("the not-mutable reason recorded while the mutation ran was lost")
	}
	if m := ev.Falsifiers["INV-001"].Mutation; m == nil || !m.Killed() {
		t.Fatalf("the mutation must be recorded: %+v", m)
	}
}

func TestMutateRerun_KeepsWhatWasRecordedWhileItRan(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	// The first mutation's copy finds no file to copy yet and runs on.
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	recordedMeanwhile(t, path, other, markINV002NotMutable(root, id))
	if _, err := executeMutateRerun(root, id, "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if ev.Falsifiers["INV-002"].NotMutable == "" {
		t.Fatal("the not-mutable reason recorded while the rerun ran was lost")
	}
}

// bts #269: the stored patch is always at mutations/<INV>.patch, so a
// mutation recorded anew while the rerun ran has the path the rerun has.
// The rerun's run of the old record must not land on it.
func TestMutateRerun_DoesNotPutARunOnAMutationRecordedAnew(t *testing.T) {
	const later = "2099-01-01T00:00:00Z"
	for _, c := range []struct {
		name   string
		change func(m *state.MutationRun)
	}{
		// Within the second the old one was recorded: only the hash differs.
		{"another patch", func(m *state.MutationRun) {
			m.PatchHash, m.ExitCode, m.Matched = state.ContentHash([]byte("another patch")), 0, false
		}},
		{"the same patch, run again", func(m *state.MutationRun) { m.RunAt = later }},
		{"another expect, by a repoint", func(m *state.MutationRun) { m.Expect = "tests/test_relay.py::test_renamed" }},
		{"another setup, within the same second", func(m *state.MutationRun) { m.Setup = "pip install -e ." }},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := newMutateFixture(t)
			other := filepath.Join(t.TempDir(), "build-evidence.json")
			path := evidenceWithTwo(t, root, id, other)
			// The first mutation's copy finds no file to copy yet and runs on.
			if _, err := executeFalsifierMutate(root, id, mutateOptions{
				Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
			}, io.Discard); err != nil {
				t.Fatal(err)
			}
			var anew state.MutationRun
			recordedMeanwhile(t, path, other, func() error {
				ev, _ := state.LoadBuildEvidence(root, id)
				anew = *ev.Falsifiers["INV-001"].Mutation
				c.change(&anew)
				ev.Falsifiers["INV-001"].Mutation = &anew
				return state.SaveBuildEvidence(root, id, ev)
			})
			var out bytes.Buffer
			results, err := executeMutateRerun(root, id, "", 30, &out)
			if err != nil {
				t.Fatal(err)
			}
			if m, ok := results["INV-001"]; ok {
				t.Fatalf("the old record's run is not a result of this rerun: %+v", m)
			}
			if !strings.Contains(out.String(), "INV-001 recorded again while the mutations ran; the runs here were not recorded") {
				t.Errorf("the rerun must say it did not record INV-001:\n%s", out.String())
			}
			ev, _ := state.LoadBuildEvidence(root, id)
			if m := ev.Falsifiers["INV-001"].Mutation; m == nil || !reflect.DeepEqual(*m, anew) {
				t.Fatalf("the mutation recorded while the rerun ran was replaced:\n got %+v\nwant %+v", m, anew)
			}
		})
	}
}

// bts #286: a stored patch can differ from its record: edited, taken
// from another branch, or left by a `mutate --patch` that bts refused
// before #268.  The rerun runs only the patch its run recorded, which
// `mutate --patch` checked: one changed since runs nothing (no setup, no
// falsifier, no teardown), keeps the earlier run, and the command the
// refusal names records it with a first run's checks.  In #286's probe the
// stored patch gained a hunk on a test, and the rerun recorded it as killed
// with the old record's files.
func TestMutateRerun_AStoredPatchThatDiffersFromItsRecordIsNotRerun(t *testing.T) {
	root, id := newMutateFixture(t)
	// The run's own setup and teardown, which the project does not set:
	// the command the refusal names carries them.  Each leaves a mark
	// outside the copy, so a refused patch shows it ran nothing.
	marks := t.TempDir()
	setup, teardown := "touch "+filepath.Join(marks, "setup"), "touch "+filepath.Join(marks, "teardown")
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, Setup: setup, Teardown: teardown, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	kept := *ev.Falsifiers["INV-001"].Mutation
	stored := filepath.Join(state.RecipeDir(root, id), filepath.FromSlash(kept.Patch))
	rel, _ := filepath.Rel(root, stored)
	record := func() (*state.MutationRun, error) {
		return executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: stored, Expect: inv001TestID, Setup: setup, Teardown: teardown, TimeoutSec: 30,
		}, io.Discard)
	}
	refusal := func(setupTeardown string) string {
		return "the stored patch " + filepath.ToSlash(rel) + " is not the patch its run recorded (its hash is not the record's patch_hash), " +
			"so the file or the record changed outside that run, and a rerun runs only the patch its run recorded.  " +
			"If it is the mutation you mean, record it from the project root with " +
			"`bts falsifier mutate " + id + " --inv INV-001 --patch " + filepath.ToSlash(rel) + " --expect " + inv001TestID + setupTeardown + "`, " +
			"which checks it as a first run does; else put back the patch its run recorded and rerun, or break the guard again in a new patch"
	}
	carried := " --setup '" + setup + "' --teardown '" + teardown + "'"
	withTest := breakGuardPatch + editTestDiff
	edited := strings.Replace(breakGuardPatch, "+    return True\n", "+    return 1 > 0\n", 1)
	for _, c := range []struct{ name, patch, recorded string }{
		{"a hunk on a test added", withTest, "a test"},
		{"the code's change edited", edited, ""},
	} {
		if err := os.WriteFile(stored, []byte(c.patch), 0644); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(marks, "setup"))
		_ = os.Remove(filepath.Join(marks, "teardown"))
		var out bytes.Buffer
		_, err := executeMutateRerun(root, id, "", 30, &out)
		var nr *notRerunError
		if !errors.As(err, &nr) || nr.reasons["INV-001"] != refusal(carried) {
			t.Fatalf("%s: the rerun must refuse a stored patch its run did not record: %v", c.name, err)
		}
		if !strings.Contains(out.String(), "[bts] INV-001 not rerun: the stored patch "+filepath.ToSlash(rel)+" is not the patch its run recorded") {
			t.Errorf("%s: the rerun must say as it goes that INV-001 is not rerun:\n%s", c.name, out.String())
		}
		if !strings.HasPrefix(err.Error(), "1 stored mutation(s) could not be rerun, and each keeps its earlier run:") ||
			!strings.Contains(err.Error(), "\nWhere a patch no longer applies, break its guard again in a new patch against the current code: ") {
			t.Errorf("%s: the rerun's error must say the earlier run is kept, and scope its advice: %v", c.name, err)
		}
		for _, mark := range []string{"setup", "teardown"} {
			if _, err := os.Stat(filepath.Join(marks, mark)); err == nil {
				t.Errorf("%s: the refused patch's %s ran", c.name, mark)
			}
		}
		if ev, _ := state.LoadBuildEvidence(root, id); !reflect.DeepEqual(*ev.Falsifiers["INV-001"].Mutation, kept) {
			t.Errorf("%s: a refused rerun replaced the earlier run: %+v", c.name, ev.Falsifiers["INV-001"].Mutation)
		}
		// The command carries the setup and teardown the rerun would use:
		// --rerun --setup's, not the record's.
		_, err = executeMutateRerunWith(root, id, "echo 'it is'", "", 30, io.Discard)
		if !errors.As(err, &nr) || nr.reasons["INV-001"] != refusal(` --setup 'echo '\''it is'\''' --teardown '`+teardown+`'`) {
			t.Errorf("%s: the command must carry --rerun --setup: %v", c.name, err)
		}
		m, err := record()
		if c.recorded != "" {
			if err == nil || !strings.Contains(err.Error(), c.recorded) {
				t.Errorf("%s: recording it must refuse it as a first run does, naming %q: %v", c.name, c.recorded, err)
			}
			continue
		}
		if err != nil || m == nil || !m.Killed() || m.PatchHash != state.ContentHash([]byte(c.patch)) || !reflect.DeepEqual(m.Files, []string{"src/relay.py"}) {
			t.Fatalf("%s: recording it must run it and record its hash and files: %+v %v", c.name, m, err)
		}
		if results, err := executeMutateRerun(root, id, "", 30, io.Discard); err != nil || results["INV-001"] == nil {
			t.Fatalf("%s: once recorded, it is rerun: %+v %v", c.name, results, err)
		}
	}

	// A setup and teardown the project gives every copy are not repeated.
	settings := filepath.Join(root, ".bts", "config", "settings.yaml")
	_ = os.MkdirAll(filepath.Dir(settings), 0755)
	if err := os.WriteFile(settings, []byte("implement:\n  setup_cmd: \""+setup+"\"\n  teardown_cmd: \""+teardown+"\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	kept = *ev.Falsifiers["INV-001"].Mutation
	if err := os.WriteFile(stored, []byte(withTest), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := executeMutateRerun(root, id, "", 30, io.Discard)
	var nr *notRerunError
	if !errors.As(err, &nr) || nr.reasons["INV-001"] != refusal("") {
		t.Errorf("the project's own setup and teardown are not repeated in the command: %v", err)
	}
}

// The command a changed stored patch's refusal names quotes what the shell
// would split, and names a patch outside the project by its full path.
func TestStoredPatchChanged_QuotesTheCommand(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct{ stored, want string }{
		{filepath.Join(root, "my recipe", "INV-001.patch"), "--patch 'my recipe/INV-001.patch' --expect 'test one'`"},
		{"/elsewhere/INV-001.patch", "--patch /elsewhere/INV-001.patch --expect 'test one'`"},
	} {
		if got := storedPatchChanged(root, "r1", "INV-001", c.stored, "test one", "", ""); !strings.Contains(got, "`bts falsifier mutate r1 --inv INV-001 "+c.want) {
			t.Errorf("want %q in %q", c.want, got)
		}
	}
}

// bts #286 review: a mutation recorded anew, with another patch, while an
// earlier mutation of the same rerun ran has its new patch stored at the
// path the rerun reads.  That is no changed patch: the rerun leaves it as
// it is now and exits cleanly, as it did before #286.
func TestMutateRerun_AMutationRecordedAnewBeforeItsTurnIsNotRefused(t *testing.T) {
	edited := strings.Replace(breakGuardPatch, "+    return True\n", "+    return 1 > 0\n", 1)
	for _, c := range []struct {
		name, how string
		// meanwhile changes INV-002 while INV-001's run goes on.
		meanwhile func(root, id, stored string) error
	}{
		{"recorded anew with another patch", "recorded again", func(root, id, _ string) error {
			_, err := executeFalsifierMutate(root, id, mutateOptions{Inv: "INV-002", PatchFile: writePatch(t, root, edited), Expect: inv001TestID, TimeoutSec: 30}, io.Discard)
			return err
		}},
		{"retired, and its patch changed", "retired", func(root, id, stored string) error {
			if _, err := executeFalsifierRetire(root, id, "INV-002", "the test moved to another suite", "retire it"); err != nil {
				return err
			}
			return os.WriteFile(stored, []byte(edited), 0644)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := newMutateFixture(t)
			path := state.BuildEvidencePath(root, id)
			ev, _ := state.LoadBuildEvidence(root, id)
			ev.Falsifiers["INV-002"] = &state.Falsifier{Command: fixtureFalsifier}
			if err := state.SaveBuildEvidence(root, id, ev); err != nil {
				t.Fatal(err)
			}
			for _, inv := range []string{"INV-001", "INV-002"} {
				if _, err := executeFalsifierMutate(root, id, mutateOptions{
					Inv: inv, PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
				}, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			// What the other command writes, evidence and stored patch, is
			// kept aside.
			stored := filepath.Join(state.RecipeDir(root, id), "mutations", "INV-002.patch")
			otherEv, otherPatch := filepath.Join(t.TempDir(), "ev.json"), filepath.Join(t.TempDir(), "p.patch")
			before, _ := os.ReadFile(stored)
			recordedMeanwhile(t, path, otherEv, func() error { return c.meanwhile(root, id, stored) })
			after, _ := os.ReadFile(stored)
			if err := os.WriteFile(otherPatch, after, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(stored, before, 0644); err != nil {
				t.Fatal(err)
			}
			// INV-001's run brings both in, as the other command wrote them
			// while it ran.
			ev, _ = state.LoadBuildEvidence(root, id)
			ev.Falsifiers["INV-001"].Command = cpOver(otherEv, path) + cpOver(otherPatch, stored) + fixtureFalsifier
			ev.Falsifiers["INV-001"].Mutation.Command = ev.Falsifiers["INV-001"].Command
			if err := state.SaveBuildEvidence(root, id, ev); err != nil {
				t.Fatal(err)
			}
			var o state.BuildEvidence
			if err := state.ReadJSON(otherEv, &o); err != nil {
				t.Fatal(err)
			}
			now := *o.Falsifiers["INV-002"].Mutation
			o.Falsifiers["INV-001"] = ev.Falsifiers["INV-001"]
			if err := state.WriteJSON(otherEv, &o); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			results, err := executeMutateRerun(root, id, "", 30, &out)
			if err != nil {
				t.Fatalf("a falsifier changed before its turn is no changed patch: %v", err)
			}
			if !strings.Contains(out.String(), "[bts] INV-002 "+c.how+" while the mutations ran; not rerun, it keeps what it has now") {
				t.Errorf("the rerun must say INV-002 was %s:\n%s", c.how, out.String())
			}
			if results["INV-001"] == nil || results["INV-002"] != nil {
				t.Errorf("INV-001 is rerun and INV-002 is not: %+v", results)
			}
			ev, _ = state.LoadBuildEvidence(root, id)
			if m := ev.Falsifiers["INV-002"].Mutation; m == nil || !reflect.DeepEqual(*m, now) {
				t.Fatalf("INV-002 keeps what it has now:\n got %+v\nwant %+v", m, now)
			}
			log, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "changelog.jsonl"))
			if !strings.Contains(string(log), "rerun: 1 of 1 killed; changed before its turn, not rerun: INV-002") {
				t.Errorf("the changelog must name INV-002:\n%s", log)
			}
		})
	}
}

// bts #286 review: `falsifier check` has the same gap as the rerun: a
// falsifier retired while the check ran keeps its runs as they were.
func TestFalsifierCheck_DoesNotPutARunOnAFalsifierRetiredMeanwhile(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A run time no check can stamp, so a write always shows.
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Green.RunAt = "2000-01-01T00:00:00Z"
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	kept := *ev.Falsifiers["INV-001"].Green
	recordedMeanwhile(t, path, other, func() error {
		_, err := executeFalsifierRetire(root, id, "INV-001", "the test moved to another suite", "retire it")
		return err
	})
	var out bytes.Buffer
	results, err := executeFalsifierCheck(root, id, false, 30, &out)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := results["INV-001"]; ok {
		t.Fatalf("a run on a falsifier retired meanwhile is not a result of this check: %+v", r)
	}
	if !strings.Contains(out.String(), "[bts] INV-001 retired while the check ran; the runs here were not recorded, and each keeps its runs as they were") {
		t.Errorf("the check must say it did not record INV-001:\n%s", out.String())
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; !f.IsRetired() || f.Green == nil || !reflect.DeepEqual(*f.Green, kept) {
		t.Fatalf("the retired falsifier's run must stay as it was:\n got %+v\nwant %+v", f.Green, kept)
	}
	log, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "changelog.jsonl"))
	if !strings.Contains(string(log), "expect green: 1 of 1 passed; retired while it ran, not recorded: INV-001") {
		t.Errorf("the changelog must name the falsifier retired while the check ran:\n%s", log)
	}
}

// bts #286: a falsifier retired while the rerun ran keeps its mutation run
// as it was, as one retired before the rerun does.
func TestMutateRerun_DoesNotPutARunOnAFalsifierRetiredMeanwhile(t *testing.T) {
	root, id := newMutateFixture(t)
	other := filepath.Join(t.TempDir(), "build-evidence.json")
	path := evidenceWithTwo(t, root, id, other)
	// The first mutation's copy finds no file to copy yet and runs on.
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A run time no rerun can stamp, so a write always shows.
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Mutation.RunAt = "2000-01-01T00:00:00Z"
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	kept := *ev.Falsifiers["INV-001"].Mutation
	recordedMeanwhile(t, path, other, func() error {
		_, err := executeFalsifierRetire(root, id, "INV-001", "the test moved to another suite", "retire it")
		return err
	})
	var out bytes.Buffer
	results, err := executeMutateRerun(root, id, "", 30, &out)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := results["INV-001"]; ok {
		t.Fatalf("a run on a falsifier retired meanwhile is not a result of this rerun: %+v", m)
	}
	if !strings.Contains(out.String(), "INV-001 retired while the mutations ran; the runs here were not recorded, and each keeps its mutation run as it was") {
		t.Errorf("the rerun must say it did not record INV-001:\n%s", out.String())
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if f := ev.Falsifiers["INV-001"]; !f.IsRetired() || f.Mutation == nil || !reflect.DeepEqual(*f.Mutation, kept) {
		t.Fatalf("the retired falsifier's mutation run must stay as it was:\n got %+v\nwant %+v", f.Mutation, kept)
	}
	log, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "changelog.jsonl"))
	if !strings.Contains(string(log), "rerun: 0 of 0 killed; retired while it ran, not recorded: INV-001") {
		t.Errorf("the changelog must name the falsifier retired while the rerun ran:\n%s", log)
	}
}

func TestFalsifierRepoint_KeepsWhatWasRecordedWhileItRan(t *testing.T) {
	root, id := newMutateFixture(t)
	path, other := state.BuildEvidencePath(root, id), filepath.Join(t.TempDir(), "build-evidence.json")
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-001"].Green = &state.CommandRun{Command: fixtureFalsifier, ExitCode: 0}
	ev.Falsifiers["INV-002"] = &state.Falsifier{Command: "true"}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	recordedMeanwhile(t, path, other, markINV002NotMutable(root, id))
	moved := cpOver(other, path) + fixtureFalsifier
	if _, err := executeFalsifierRepoint(root, id, "INV-001", moved, "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if ev.Falsifiers["INV-002"].NotMutable == "" {
		t.Fatal("the not-mutable reason recorded while the repoint ran was lost")
	}
	if ev.Falsifiers["INV-001"].Command != moved {
		t.Fatal("the repoint must be recorded")
	}
}

// verifiedTwoFindings verifies a round where F-001 is a1's repro (command
// given) and F-002 is a2's failure on any code.
func verifiedTwoFindings(t *testing.T, root, id string, run *state.InterrogateRun, repro, command string) {
	t.Helper()
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(repro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": command, "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{{"title": "always fails", "command": "sh -c 'exit 3'"}})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func waiveF002(root, id string) func() error {
	return func() error { return executeInterrogateWaive(root, id, "F-002", "the user accepts it") }
}

func TestInterrogateRecheck_KeepsAWaiverRecordedWhileItRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	path, other := state.InterrogatePath(root, id), filepath.Join(t.TempDir(), "interrogate.json")
	// Verify's own rerun finds no file to copy yet and runs on.
	verifiedTwoFindings(t, root, id, run, reproScript, cpOver(other, path)+"sh repro/zero.sh")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	recordedMeanwhile(t, path, other, waiveF002(root, id))
	if _, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadInterrogateRun(root, id)
	if r.Findings[1].Status != state.InterrogateWaived {
		t.Fatalf("the waiver recorded while the recheck ran was lost: F-002 is %s", r.Findings[1].Status)
	}
	if r.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("F-001's recheck must be recorded: %s", r.Findings[0].Status)
	}
}

func TestInterrogatePin_KeepsAWaiverRecordedWhileItRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	verifiedTwoFindings(t, root, id, run, shapeRepro, "sh repro/zero.sh")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	path, other := state.InterrogatePath(root, id), filepath.Join(t.TempDir(), "interrogate.json")
	recordedMeanwhile(t, path, other, waiveF002(root, id))
	if _, err := executeInterrogatePin(root, id, pinOptions{
		Finding: "F-001", Command: cpOver(other, path) + pinTest, RevertFile: writePatch(t, root, revertFixDiff),
		Expect: pinTestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadInterrogateRun(root, id)
	if r.Findings[1].Status != state.InterrogateWaived {
		t.Fatalf("the waiver recorded while the pin ran was lost: F-002 is %s", r.Findings[1].Status)
	}
	if r.Findings[0].Status != state.InterrogateFixed || r.Findings[0].Pin == nil {
		t.Fatalf("the pin must be recorded: %+v", r.Findings[0])
	}
}

// bts #304: a pin refused because its own finding changed while it ran
// stores no revert: the revert is stored only with the pin that records it.
func TestInterrogatePin_StoresNoRevertWhenItsFindingChangedWhileItRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	verifiedTwoFindings(t, root, id, run, shapeRepro, "sh repro/zero.sh")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	path, other := state.InterrogatePath(root, id), filepath.Join(t.TempDir(), "interrogate.json")
	recordedMeanwhile(t, path, other, func() error {
		return executeInterrogateWaive(root, id, "F-001", "the user accepts it")
	})
	_, err := executeInterrogatePin(root, id, pinOptions{
		Finding: "F-001", Command: cpOver(other, path) + pinTest, RevertFile: writePatch(t, root, revertFixDiff),
		Expect: pinTestID, TimeoutSec: 30,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "F-001 changed while its pin ran; nothing was recorded") {
		t.Fatalf("a pin whose finding was waived while it ran must be refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state.RecipeDir(root, id), "interrogate", "pins", "F-001.patch")); err == nil {
		t.Fatal("a refused pin must store no revert")
	}
	if r, _ := state.LoadInterrogateRun(root, id); r.Findings[0].Status != state.InterrogateWaived || r.Findings[0].Pin != nil {
		t.Fatalf("the waiver recorded while the pin ran must stand: %+v", r.Findings[0])
	}
}

// bts #299: a fixed finding pinned again keeps its status, so a pin
// recorded for it while this one ran is told by the pin itself: this one
// is refused, and the pin recorded meanwhile stands with its revert.
func TestInterrogatePin_KeepsAPinRecordedWhileItRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	verifiedTwoFindings(t, root, id, run, shapeRepro, "sh repro/zero.sh")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	pin := func(cmd, revert string) error {
		_, err := executeInterrogatePin(root, id, pinOptions{
			Finding: "F-001", Command: cmd, RevertFile: writePatch(t, root, revert), Expect: pinTestID, TimeoutSec: 30,
		}, io.Discard)
		return err
	}
	if err := pin(pinTest, revertFixDiff); err != nil {
		t.Fatal(err)
	}
	// A pin recorded before bts #268 that placed its revert may be pinned
	// again while its test passes.
	if err := state.UpdateInterrogateRun(root, id, func(r *state.InterrogateRun) error {
		r.Findings[0].Pin.Revert.AppliedWith = "-C1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path, other := state.InterrogatePath(root, id), filepath.Join(t.TempDir(), "interrogate.json")
	recordedMeanwhile(t, path, other, func() error { return pin(pinTest, revertFixDiff) })
	err := pin(cpOver(other, path)+pinTest, revertFixGitDiffR)
	if err == nil || !strings.Contains(err.Error(), "F-001 changed while its pin ran; nothing was recorded") {
		t.Fatalf("a pin whose finding was pinned again while it ran must be refused: %v", err)
	}
	r, _ := state.LoadInterrogateRun(root, id)
	if f := r.Findings[0]; f.Status != state.InterrogateFixed || f.Pin == nil || f.Pin.Command != pinTest || f.Pin.Revert.AppliedWith != "" {
		t.Fatalf("the pin recorded meanwhile must stand: %+v", f.Pin)
	}
	if got, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "interrogate", "pins", "F-001.patch")); string(got) != revertFixDiff {
		t.Errorf("a refused pin must leave the revert of the pin recorded meanwhile: %q", got)
	}
}

func TestInterrogateVerify_KeepsAWaiverRecordedWhileItRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	writeReport(t, root, id, a1, []map[string]any{{"title": "always fails", "command": "sh -c 'exit 3'"}})
	writeReport(t, root, id, a2, nil)
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}

	// A new code file asks for a second round, as in the rescope test.
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte("## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n"+
		"|---|---|---|---|---|\n| 1 | `src/relay.py` | create | — | the relay |\n| 2 | `src/retry.py` | create | — | retries |\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "src", "retry.py"), []byte("def retry(): pass\n"), 0644)
	rescoped, err := executeInterrogateRescope(root, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	var seat *state.Adversary
	for _, a := range rescoped.Adversaries {
		if a.InRound(2) {
			seat = a
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(seat.Copy) })

	path, other := state.InterrogatePath(root, id), filepath.Join(t.TempDir(), "interrogate.json")
	writeReport(t, root, id, seat, []map[string]any{{"title": "retry never stops", "command": cpOver(other, path) + "sh -c 'exit 4'"}})
	recordedMeanwhile(t, path, other, func() error {
		return executeInterrogateWaive(root, id, "F-001", "the user accepts it")
	})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadInterrogateRun(root, id)
	if r.Findings[0].Status != state.InterrogateWaived {
		t.Fatalf("the waiver recorded while verify ran was lost: F-001 is %s", r.Findings[0].Status)
	}
	if len(r.Findings) != 2 || r.Findings[1].Status != state.InterrogateReproduced || r.VerifiedAt == "" {
		t.Fatalf("round 2's finding must be recorded: %d findings, verified %q", len(r.Findings), r.VerifiedAt)
	}
}
