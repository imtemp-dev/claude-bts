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

// bts #28: a falsifier whose test is gone for good had no way out.
// `bts falsifier retire` records why; the checks skip it and name it, and
// `--undo`, a repoint that passes or a new record puts it back.

// retireFixture is the issue's case: a completed change recipe whose
// carried INV-002 lost its test (its command selects none), beside an
// introduced INV-001 that still passes.
func retireFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = newBuildFixture(t)
	writeCarriedDomain(t, root, id)
	setPhase(t, root, id, "falsify")
	if _, err := executeFalsifierRed(root, id, "INV-001", "test -f impl.ok", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierRed(root, id, "INV-002", "exit 0", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "impl.ok"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	setPhase(t, root, id, "complete")
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-002"].Command = jestNoTest // the test was removed after completion
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	return root, id
}

func changelogHas(t *testing.T, root, id, want string) bool {
	t.Helper()
	entries, err := state.ReadChangelog(root, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Result, want) {
			return true
		}
	}
	return false
}

func TestFalsifierRetire(t *testing.T) {
	root, id := retireFixture(t)

	if _, err := executeFalsifierRetire(root, id, "INV-002", "  ", ""); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatalf("a retirement needs a reason, got %v", err)
	}
	if _, err := executeFalsifierRetire(root, id, "INV-009", "gone", ""); err == nil || !strings.Contains(err.Error(), "no falsifier is recorded") {
		t.Fatalf("an invariant with no recorded falsifier has none to retire, got %v", err)
	}

	// Complete: the reason alone.
	ret, err := executeFalsifierRetire(root, id, "INV-002", "the cursor API was removed in r-031", "")
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	f := ev.Falsifiers["INV-002"]
	if f.Retired == nil || f.Retired.Reason != "the cursor API was removed in r-031" || f.Retired.Phase != "complete" ||
		f.Retired.Command != jestNoTest || f.Retired.At == "" || ret.Reason != f.Retired.Reason {
		t.Fatalf("the retirement records its reason, the phase, the command and when: %+v", f.Retired)
	}
	if f.Green == nil || f.Green.Command != "exit 0" {
		t.Errorf("the runs recorded before stay as history: %+v", f.Green)
	}
	if !changelogHas(t, root, id, "INV-002 retired: the cursor API was removed in r-031") {
		t.Error("a retirement writes a changelog entry")
	}
	if _, err := executeFalsifierRetire(root, id, "INV-002", "again", ""); err == nil || !strings.Contains(err.Error(), "already retired") {
		t.Fatalf("a retired falsifier is not retired twice, got %v", err)
	}

	// check skips it; without the retirement it reads as a run that ran no test.
	var out bytes.Buffer
	results, err := executeFalsifierCheck(root, id, false, 30, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, ran := results["INV-002"]; ran || results["INV-001"] == nil || !results["INV-001"].Passed() {
		t.Fatalf("check runs INV-001 and skips the retired INV-002: %+v", results)
	}
	if !strings.Contains(out.String(), "INV-002 retired (the cursor API was removed in r-031), not run") {
		t.Errorf("check names the retired falsifier: %s", out.String())
	}
	if !changelogHas(t, root, id, "retired, not run: INV-002") {
		t.Error("the check's changelog entry names the retired falsifier")
	}

	// --undo puts it back.
	if _, err := executeFalsifierUnretire(root, id, "INV-001", "back"); err == nil || !strings.Contains(err.Error(), "not retired") {
		t.Fatalf("undo on a falsifier that is not retired is refused, got %v", err)
	}
	if _, err := executeFalsifierUnretire(root, id, "INV-002", ""); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatalf("undo needs a reason, got %v", err)
	}
	if was, err := executeFalsifierUnretire(root, id, "INV-002", "the API is back"); err != nil || was.Reason != "the cursor API was removed in r-031" {
		t.Fatalf("undo returns the retirement it cleared: %+v, %v", was, err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-002"].Retired != nil {
		t.Fatal("undo clears the retirement")
	}
	if !changelogHas(t, root, id, "INV-002 retirement undone: the API is back") {
		t.Error("an undo writes a changelog entry")
	}

	// A repoint that passes puts it back: the test came back under a new name.
	if _, err := executeFalsifierRetire(root, id, "INV-002", "gone", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierRepoint(root, id, "INV-002", "exit 0", "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-002"].Retired != nil {
		t.Fatal("a repoint that passes clears the retirement")
	}
	if !changelogHas(t, root, id, "INV-002 repointed exit=0; retirement cleared") {
		t.Error("the repoint's changelog entry says the retirement was cleared")
	}

	// So does recording a carried invariant's test anew.
	if _, err := executeFalsifierRetire(root, id, "INV-002", "gone", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierRed(root, id, "INV-002", "exit 0", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-002"].Retired != nil {
		t.Fatal("a carried falsifier recorded anew is not retired")
	}
}

// Before the recipe completes, the confirmed spec promises the invariant:
// retiring its falsifier is the user's decision.
func TestFalsifierRetire_BeforeCompleteNeedsTheUsersWords(t *testing.T) {
	root, id := retireFixture(t)
	setPhase(t, root, id, "test")

	_, err := executeFalsifierRetire(root, id, "INV-001", "the relay is out of scope now", "")
	if err == nil || !strings.Contains(err.Error(), "--answer") || !strings.Contains(err.Error(), "repoint") {
		t.Fatalf("before complete a retirement needs --answer, and the refusal names repoint: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Retired != nil {
		t.Fatal("a refused retirement changes nothing")
	}
	if _, err := executeFalsifierRetire(root, id, "INV-001", "the relay is out of scope now", "yes, drop the relay"); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if r := ev.Falsifiers["INV-001"].Retired; r == nil || r.Answer != "yes, drop the relay" || r.Phase != "test" {
		t.Fatalf("the retirement keeps the user's words and the phase: %+v", r)
	}
}

func TestMutateRerun_SkipsARetiredFalsifier(t *testing.T) {
	root, id := retireFixture(t)
	ev, _ := state.LoadBuildEvidence(root, id)
	// Its stored patch is gone with the code it broke; a rerun would fail
	// to read it.
	ev.Falsifiers["INV-001"].Mutation = &state.MutationRun{Patch: "mutations/INV-001.patch", Command: "test -f impl.ok", Expect: "x"}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierRetire(root, id, "INV-001", "the relay was removed", ""); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	results, err := executeMutateRerun(root, id, "", 30, &out)
	if err != nil || len(results) != 0 {
		t.Fatalf("a rerun skips the retired falsifier: %+v, %v", results, err)
	}
	if !strings.Contains(out.String(), "INV-001 retired (the relay was removed), not rerun") {
		t.Errorf("the rerun names the retired falsifier: %s", out.String())
	}
}

func TestRecipeStatusAndDoctor_ShowRetiredAndNoTestRuns(t *testing.T) {
	root, id := retireFixture(t)
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	issues := checkFalsifierRecords(root, id)
	if len(issues) != 1 || !strings.Contains(issues[0].message, "INV-002's latest run ran no test") || !strings.Contains(issues[0].fix, "retire") {
		t.Fatalf("doctor warns of a falsifier whose latest run ran no test, and names repoint and retire: %+v", issues)
	}

	if _, err := executeFalsifierRetire(root, id, "INV-002", "the cursor API\nwas removed", ""); err != nil {
		t.Fatal(err)
	}
	issues = checkFalsifierRecords(root, id)
	if len(issues) != 1 || issues[0].level != "warning" || !strings.Contains(issues[0].message, "falsifier retired: INV-002 (the cursor API was removed)") {
		t.Fatalf("doctor shows a retired falsifier, and only as retired: %+v", issues)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if got := retiredSummary(ev); got != "INV-002 (the cursor API was removed)" {
		t.Errorf("recipe status names the retired falsifier: %q", got)
	}
}

// bts #299: doctor names, in one warning per recipe, the mutation runs that
// placed their patch with less context before bts #268, as gate
// falsifiers_able_to_fail does while the recipe is active; a retired
// falsifier or one recorded as not mutable is not counted.
func TestDoctor_NamesMutationRunsThatPlacedTheirPatch(t *testing.T) {
	root, id := newBuildFixture(t)
	placed := func() *state.MutationRun { return &state.MutationRun{Command: "t", ExitCode: 1, AppliedWith: "-C1"} }
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t", Mutation: placed()},
		"INV-002": {Command: "t", Mutation: &state.MutationRun{Command: "t", ExitCode: 1}},
		"INV-003": {Command: "t", Mutation: placed()},
		"INV-004": {Command: "t", Mutation: placed(), Retired: &state.Retirement{Reason: "gone"}},
		"INV-005": {Command: "t", Mutation: placed(), NotMutable: "held by the type system"},
	}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	want := doctorIssue{
		level:   "warning",
		section: "verification",
		message: "the mutation run for INV-001, INV-003 placed its patch with less context (git apply -C1 or -C0, before bts #268), " +
			"so it may have broken other lines than the guard, and its kill shows nothing about the falsifier",
		fix: "`bts falsifier mutate " + id + " --rerun`, which reruns every stored mutation of the recipe and applies each patch only as written, so it may refuse these; " +
			"where it refuses one, break the guard again in a new patch with `bts falsifier mutate " + id + " --inv <id> --patch <file> --expect \"<its test id>\"`, " +
			"or record `--not-mutable \"<reason>\"` if no code guard is left",
	}
	issues := checkFalsifierRecords(root, id)
	if len(issues) != 2 || !strings.HasPrefix(issues[0].message, "falsifier retired: INV-004") || issues[1] != want {
		t.Fatalf("doctor must name the placed mutation runs in one warning, after the retired one:\n%+v", issues)
	}
}
