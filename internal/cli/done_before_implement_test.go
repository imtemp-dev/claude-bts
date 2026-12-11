package cli

// Regression tests for bts #29, part b: a recipe whose lifecycle has the
// DONE marker enters an implement phase only once DONE has moved it to
// finalize, or with --force.  On silver-parrot a capped debug recipe
// copied draft.md to final.md and logged --phase implement, and the move
// went through ("Phase → implement"): DONE's gates and the overrides that
// would have carried it were skipped.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// doneFixture is a recipe of the given type in phase with its spec
// confirmed, so DONE is the only gate a move into implement can meet.
func doneFixture(t *testing.T, id, typ, phase string) string {
	t.Helper()
	root, _ := specFixture(t, id, typ, phase)
	specConfirmed(t, root, id)
	return root
}

// lastPhaseEntry is the recipe's last phase change in its changelog.
func lastPhaseEntry(t *testing.T, root, id string) state.ChangelogEntry {
	t.Helper()
	entries, err := state.ReadChangelog(root, id)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Action == "phase" {
			return entries[i]
		}
	}
	t.Fatal("no phase change in the changelog")
	return state.ChangelogEntry{}
}

// Every type whose lifecycle has DONE waits for it at the move into any
// implement phase.  The refusal says DONE is missing and names --force;
// --force moves the recipe, warns, and leaves the move in the changelog as
// a phase set on the command line, which status reads as DONE passed
// without its gate.
func TestDoneGate_HoldsImplementUntilDone(t *testing.T) {
	for _, tc := range []struct{ typ, phase string }{
		{"blueprint", "verify"},
		{"debug", "draft"},
		{"build", "falsify"},
		{"", "verify"},
		{"design", "verify"},
		{"analyze", "draft"},
		// A type bts does not know gets every marker, DONE among them.
		{"weird", "verify"},
		// A recipe that records no phase has passed nothing.
		{"blueprint", ""},
	} {
		t.Run("type="+tc.typ+",phase="+tc.phase, func(t *testing.T) {
			id := "r-done-" + tc.typ + "-" + tc.phase
			if tc.typ == "" {
				id = "r-done-untyped"
			}
			root := doneFixture(t, id, tc.typ, tc.phase)
			// A grant that stood when the recipe moved past DONE: status
			// shows how the recipe passed it.
			if err := state.AppendOverride(root, id, &state.OverrideRecord{
				Gate: "verification_not_passed", Reason: "the user's call", Doc: "draft.md",
			}); err != nil {
				t.Fatal(err)
			}

			out := runRecipeLog(t, root, id, "--phase", "implement")
			if !strings.Contains(out, id+" has not passed DONE") || !strings.Contains(out, "--force") {
				t.Fatalf("the refusal must say DONE has not passed and name --force, got:\n%s", out)
			}
			// --force is the agent's flag: the refusal puts the user first.
			if !strings.Contains(out, "ask the user first, and on their word run this command again with --force") {
				t.Errorf("the refusal must have the user decide the forced move:\n%s", out)
			}
			// The way on says how DONE gets read, and what --force leaves.
			// A recipe with no phase is seen by neither the stop hook nor
			// `bts recipe finish`: its phase is set first.
			readNote := "`bts recipe finish " + id + "` runs the same gates now"
			if tc.phase == "" {
				readNote = "It records no phase, so neither the stop hook nor `bts recipe finish` sees it"
			}
			if !strings.Contains(out, readNote) || !strings.Contains(out, "/bts-implement still checks that the spec's review passed") {
				t.Errorf("the refusal must say how DONE is read (%q) and what --force does not pass:\n%s", readNote, out)
			}
			if strings.Contains(out, "<bts>") {
				t.Errorf("the refusal prints a literal marker (#204):\n%s", out)
			}
			if got := phaseOf(t, root, id); got != tc.phase {
				t.Fatalf("the phase must not move before DONE, now %q", got)
			}
			// Skipping implement for a later implement phase is the same move.
			for _, later := range []string{"test", "review", "sync", "status"} {
				if _ = runRecipeLog(t, root, id, "--phase", later); phaseOf(t, root, id) != tc.phase {
					t.Fatalf("entering %s before DONE must be held too", later)
				}
			}

			out = runRecipeLog(t, root, id, "--phase", "implement", "--force")
			if got := phaseOf(t, root, id); got != "implement" {
				t.Fatalf("--force must move the recipe, phase %q:\n%s", got, out)
			}
			if !strings.Contains(out, "moved from "+phaseLabel(tc.phase)+" to 'implement' past DONE without its gate (--force)") {
				t.Errorf("a forced move must say DONE was skipped, from where, got:\n%s", out)
			}
			move := tc.phase + " → implement"
			if tc.phase == "" {
				move = "(new) → implement"
			}
			if e := lastPhaseEntry(t, root, id); e.Result != move || e.Via != state.PhaseViaCLI {
				t.Errorf("changelog = %q via %q, want %q via %q", e.Result, e.Via, move, state.PhaseViaCLI)
			}
			t.Chdir(root)
			status, err := runOutput(t, recipeStatusCmd, "recipe", "status")
			if err != nil {
				t.Fatal(err)
			}
			if want := "DONE:         moved past without its gate (" + move + ", set on the command line)"; !strings.Contains(status, want) {
				t.Errorf("status must show the move past DONE, want %q in:\n%s", want, status)
			}
			if tc.typ == "build" {
				return // a build recipe's DONE has no overridable gate to list
			}
			r, _ := state.LoadRecipeState(root, id)
			view, err := engine.RecipeOverrides(root, r)
			if err != nil {
				t.Fatal(err)
			}
			forced := false
			for _, p := range view.Passed {
				forced = forced || p.Gate == "verification_not_passed" && p.Forced
			}
			if !forced {
				t.Errorf("status must read the move as DONE passed without its gate, passed = %+v", view.Passed)
			}
		})
	}
}

// A fix recipe's lifecycle has no DONE: it enters implement from its spec
// phase by design, as it did before.
func TestDoneGate_LeavesFixAlone(t *testing.T) {
	id := "r-done-fix"
	root := doneFixture(t, id, "fix", "verify")
	if out := runRecipeLog(t, root, id, "--phase", "implement"); phaseOf(t, root, id) != "implement" {
		t.Fatalf("a fix recipe must enter implement from its spec phase:\n%s", out)
	}
}

// DONE is passed in finalize, where the stop hook moves the recipe, and
// in the phases after it: a recipe there moves into and between the
// implement phases as before.  A cancelled recipe whose changelog records
// no phase change does not show it passed DONE, so it is held.
func TestDoneGate_PassedPhasesMoveOn(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"finalize", "implement"},
		{"implement", "test"},
		{"test", "review"},
		{"complete", "implement"},
	} {
		id := "r-done-from-" + tc.from
		root := doneFixture(t, id, "blueprint", tc.from)
		if out := runRecipeLog(t, root, id, "--phase", tc.to); phaseOf(t, root, id) != tc.to {
			t.Errorf("%s -> %s must move, phase %q:\n%s", tc.from, tc.to, phaseOf(t, root, id), out)
		}
	}
	id := "r-done-cancelled"
	root := doneFixture(t, id, "blueprint", "cancelled")
	if out := runRecipeLog(t, root, id, "--phase", "implement"); phaseOf(t, root, id) != "cancelled" || !strings.Contains(out, "has not passed DONE") ||
		!strings.Contains(out, "its changelog records no phase change") || strings.Contains(out, "Go on with the recipe's steps to its Finalize step") {
		t.Errorf("a cancelled recipe with no record must be held, told what is not known, phase %q:\n%s", phaseOf(t, root, id), out)
	}
}

// DONE comes before the spec's confirmation in the recipe's order, so a
// recipe short of both is told about DONE first.  --force passes DONE
// only: the user's confirmation still holds the move.
func TestDoneGate_ComesBeforeTheSpecConfirmation(t *testing.T) {
	id := "r-done-order"
	root, _ := specFixture(t, id, "blueprint", "verify")
	out := runRecipeLog(t, root, id, "--phase", "implement")
	if !strings.Contains(out, "has not passed DONE") || strings.Contains(out, "is not confirmed") {
		t.Fatalf("want DONE's refusal alone first, got:\n%s", out)
	}
	out = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	if !strings.Contains(out, "final.md of "+id+" is not confirmed") || phaseOf(t, root, id) != "verify" {
		t.Fatalf("--force must not pass the spec confirmation, phase %q:\n%s", phaseOf(t, root, id), out)
	}
	// The forced move's note is printed once the move is made, not before a
	// gate that refuses it.
	if strings.Contains(out, "past DONE") {
		t.Errorf("a refused move says it went past DONE:\n%s", out)
	}
}

// A cancelled recipe is judged by the phase it was cancelled in.  One
// cancelled in its spec loop is refused, told how to take it up again, and
// a forced move out of cancelled reads as a move past DONE without its
// gate.  One cancelled after DONE moves back into the implement phases as
// it did before.
func TestDoneGate_ACancelledRecipeIsJudgedByWhereItWasCancelled(t *testing.T) {
	cancel := func(t *testing.T, root, id, from string) {
		t.Helper()
		if err := state.LogPhaseChangeVia(root, id, from, "cancelled", state.PhaseViaCLI); err != nil {
			t.Fatal(err)
		}
		r, _ := state.LoadRecipeState(root, id)
		r.Phase = "cancelled"
		if err := state.SaveRecipeState(root, r); err != nil {
			t.Fatal(err)
		}
	}

	id := "r-done-cancelled-early"
	root := doneFixture(t, id, "blueprint", "verify")
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "verification_not_passed", Reason: "the user's call", Doc: "draft.md",
	}); err != nil {
		t.Fatal(err)
	}
	cancel(t, root, id, "verify")
	out := runRecipeLog(t, root, id, "--phase", "implement")
	if phaseOf(t, root, id) != "cancelled" || !strings.Contains(out, "It was cancelled in phase 'verify', before DONE") ||
		!strings.Contains(out, "`bts recipe log "+id+" --phase verify`") {
		t.Fatalf("want the refusal naming where it was cancelled, phase %q:\n%s", phaseOf(t, root, id), out)
	}
	if strings.Contains(out, "Go on with the recipe's steps to its Finalize step") {
		t.Errorf("a cancelled recipe has no step to go on with:\n%s", out)
	}
	out = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	if phaseOf(t, root, id) != "implement" || !strings.Contains(out, "past DONE without its gate (--force)") {
		t.Fatalf("--force must move it with the note, phase %q:\n%s", phaseOf(t, root, id), out)
	}
	r, _ := state.LoadRecipeState(root, id)
	view, err := engine.RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := view.PassedUnder("verification_not_passed"); !ok || !p.Forced {
		t.Errorf("the grant that stood must read as forced past DONE, got %+v (found %v)", p, ok)
	}
	if got := engine.DoneMovedPast(root, r); got != "cancelled → implement, set on the command line" {
		t.Errorf("DoneMovedPast = %q", got)
	}
	// Cancelled again from implement: the forced move out of the first
	// cancel is still read from where that cancel was made.
	cancel(t, root, id, "implement")
	r, _ = state.LoadRecipeState(root, id)
	view, _ = engine.RecipeOverrides(root, r)
	if p, ok := view.PassedUnder("verification_not_passed"); !ok || !p.Forced {
		t.Errorf("after a second cancel the grant must still read as forced past DONE, got %+v (found %v)", p, ok)
	}

	// A cancel written before `bts recipe cancel` logged one (v0.21.0):
	// the changelog's last phase is where it was cancelled.  This recipe
	// passed DONE through the gate, so it moves back without --force and
	// reads as passed through the gate.
	id = "r-done-cancelled-unlogged"
	root = doneFixture(t, id, "blueprint", "verify")
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "verification_not_passed", Reason: "the user's call", Doc: "draft.md",
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.LogMarkerPassed(root, id, "verify", "finalize", &state.MarkerRecord{
		Marker: engine.MarkerDone, Overrides: []state.OverrideRef{{Gate: "verification_not_passed", Doc: "draft.md"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(root, id, "finalize", "implement", state.PhaseViaCLI); err != nil {
		t.Fatal(err)
	}
	r, _ = state.LoadRecipeState(root, id)
	r.Phase = "cancelled"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if out := runRecipeLog(t, root, id, "--phase", "implement"); phaseOf(t, root, id) != "implement" || strings.Contains(out, "DONE") {
		t.Fatalf("a recipe cancelled after DONE, with no record of the cancel, must move back, phase %q:\n%s", phaseOf(t, root, id), out)
	}
	r, _ = state.LoadRecipeState(root, id)
	view, _ = engine.RecipeOverrides(root, r)
	if p, ok := view.PassedUnder("verification_not_passed"); !ok || p.Forced || !p.Recorded {
		t.Errorf("the gate's pass must stay the record, got %+v (found %v)", p, ok)
	}
	if got := engine.DoneMovedPast(root, r); got != "" {
		t.Errorf("DoneMovedPast = %q, want none: DONE's gate passed it", got)
	}

	id = "r-done-cancelled-late"
	root = doneFixture(t, id, "blueprint", "test")
	cancel(t, root, id, "test")
	out = runRecipeLog(t, root, id, "--phase", "test")
	if phaseOf(t, root, id) != "test" || strings.Contains(out, "DONE") {
		t.Errorf("a recipe cancelled after DONE moves back without a word on DONE, phase %q:\n%s", phaseOf(t, root, id), out)
	}
}

// doctor's open majors after a stopped loop are an error until DONE
// passes under an override of verification_not_passed.  A recipe forced
// past DONE passed no gate, so the grants that stood then excuse nothing.
func TestDoneGate_DoctorKeepsTheErrorAfterAForcedMove(t *testing.T) {
	id := "r-done-doctor"
	root, printed := capRecipe(t, id, "debug", "full")
	specConfirmed(t, root, id)
	followRemedyGrantsOnly(t, root, id, printed)
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	if phaseOf(t, root, id) != "implement" {
		t.Fatalf("the fixture's forced move did not happen")
	}
	r, _ := state.LoadRecipeState(root, id)
	view, err := engine.RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	got := issuesNaming(checkVerifyLog(state.RecipeDir(root, id), id, view), "unresolved")
	if len(got["error"]) != 1 || len(got["info"]) != 0 {
		t.Errorf("a forced move past DONE must leave doctor's error, got %v", got)
	}
}

// #29's own path: a debug recipe at the round cap, draft.md copied to
// final.md, then --phase implement.  The move is refused, and the refusal
// prints the remedy `bts recipe log` printed at the cap, the order that
// finishes with the findings open.  Followed as the refusal prints it,
// the order reaches DONE, and from finalize the move goes through.
func TestDoneGate_ACappedRecipeIsToldTheRoundCapRemedy(t *testing.T) {
	for _, typ := range []string{"debug", "blueprint", ""} {
		t.Run("type="+typ, func(t *testing.T) {
			id := "r-done-cap-" + typ
			root, printed := capRecipe(t, id, typ, "full")
			specConfirmed(t, root, id)
			draft, err := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "draft.md"))
			if err != nil {
				t.Fatal(err)
			}
			writeRecipeFile(t, root, id, "final.md", string(draft))

			out := runRecipeLog(t, root, id, "--phase", "implement")
			if got := phaseOf(t, root, id); got != "verify" {
				t.Fatalf("a capped recipe must not enter implement before DONE, phase %q", got)
			}
			r, _ := state.LoadRecipeState(root, id)
			stop, ok := engine.ReadLoopStop(root, r)
			if !ok {
				t.Fatal("the fixture's loop is not stopped")
			}
			if !strings.Contains(out, stop.Remedy()) {
				t.Fatalf("the refusal must print the round-cap remedy:\n%s\nwant within it:\n%s", out, stop.Remedy())
			}
			if !strings.Contains(out, "--force") || !strings.Contains(out, "`bts recipe finish "+id+"` runs the same gates now") {
				t.Errorf("the refusal must name --force and how DONE is read:\n%s", out)
			}
			// The order is the cap report's: the final.md copied by hand is
			// step 2's to check, and the grants are the ones printed at the
			// cap.
			if got, want := grantedGates(t, out), grantedGates(t, printed); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("the refusal grants %v, the cap report %v", got, want)
			}

			// Follow the order as the refusal printed it.
			if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "final.md")); err != nil {
				t.Fatal(err)
			}
			r, _ = state.LoadRecipeState(root, id)
			stop, _ = engine.ReadLoopStop(root, r)
			followRemedy(t, root, id, stop.Remedy(), "")
			if reason := markDone(t, root); reason != "" {
				t.Fatalf("DONE blocked after the order the refusal printed:\n%s", reason)
			}
			if out := runRecipeLog(t, root, id, "--phase", "implement"); phaseOf(t, root, id) != "implement" {
				t.Fatalf("after DONE the move must go through, phase %q:\n%s", phaseOf(t, root, id), out)
			}
			// DONE's gate passed it: status says nothing of a move past it.
			status, err := runOutput(t, recipeStatusCmd, "recipe", "status")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(status, "moved past without its gate") {
				t.Errorf("status reads a pass through DONE's gate as a move past it:\n%s", status)
			}
		})
	}
}

// Once the owner raises the cap above the rounds recorded, the loop may run
// its next round, so the refusal prints no remedy for a stop that is over,
// for a build recipe as for the others.
func TestDoneGate_ARaisedCapPrintsNoRemedy(t *testing.T) {
	for _, typ := range []string{"blueprint", "build"} {
		id := "r-done-raised-" + typ
		root, _ := capRecipe(t, id, typ, "full")
		specConfirmed(t, root, id)
		writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 5\n")
		out := runRecipeLog(t, root, id, "--phase", "implement")
		if phaseOf(t, root, id) != "verify" || !strings.Contains(out, "has not passed DONE") {
			t.Fatalf("%s: want the refusal, phase %q:\n%s", typ, phaseOf(t, root, id), out)
		}
		if strings.Contains(out, "Its verify loop stopped") || strings.Contains(out, "Its review stopped") ||
			strings.Contains(out, "bts recipe override grant") {
			t.Errorf("%s: a raised cap still prints the stop's remedy:\n%s", typ, out)
		}
		if !strings.Contains(out, "Go on with the recipe's steps") {
			t.Errorf("%s: want the way on with the loop running again:\n%s", typ, out)
		}
	}
}

// #29's path with the order done: final.md written and the grants made,
// then the phase forced instead of the marker.  DONE can still pass
// through its gate afterwards (the stop hook decides a marker by its
// text), and that pass is then the record: status shows no move past
// DONE, the grants read as passed under it, and doctor notes the open
// majors instead of erring.
func TestDoneGate_DONEThroughTheGateAfterAForcedMoveIsTheRecord(t *testing.T) {
	id := "r-done-forced-then-gate"
	root, printed := capRecipe(t, id, "debug", "full")
	specConfirmed(t, root, id)
	followRemedy(t, root, id, printed, "")
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	if phaseOf(t, root, id) != "implement" {
		t.Fatal("the fixture's forced move did not happen")
	}
	if r, _ := state.LoadRecipeState(root, id); engine.DoneMovedPast(root, r) == "" {
		t.Fatal("the forced move must show before DONE passes")
	}
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the order:\n%s", reason)
	}
	r, _ := state.LoadRecipeState(root, id)
	if r.Phase != "finalize" {
		t.Fatalf("DONE did not move the recipe to finalize, phase %q", r.Phase)
	}
	if got := engine.DoneMovedPast(root, r); got != "" {
		t.Errorf("DoneMovedPast = %q, want none: DONE's gate passed it", got)
	}
	view, err := engine.RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := view.PassedUnder("verification_not_passed"); !ok || p.Forced || !p.Recorded {
		t.Errorf("the grant must read as passed under DONE's gate, got %+v (found %v)", p, ok)
	}
	got := issuesNaming(checkVerifyLog(state.RecipeDir(root, id), id, view), "unresolved")
	if len(got["error"]) != 0 || len(got["info"]) != 1 {
		t.Errorf("DONE passed through its gate: doctor must note the open majors, got %v", got)
	}
}

// Status shows a move past DONE only while the recipe is past it, and says
// how it was made: set back into the spec loop it shows none; reconcile,
// which runs no gate, is named.
func TestDoneGate_StatusShowsHowDONEWasMovedPast(t *testing.T) {
	id := "r-done-setback"
	root := doneFixture(t, id, "blueprint", "verify")
	_ = runRecipeLog(t, root, id, "--phase", "implement", "--force")
	_ = runRecipeLog(t, root, id, "--phase", "verify")
	status, err := runOutput(t, recipeStatusCmd, "recipe", "status")
	if err != nil {
		t.Fatal(err)
	}
	if phaseOf(t, root, id) != "verify" || strings.Contains(status, "moved past without its gate") {
		t.Errorf("set back into the spec loop, status must show no move past DONE, phase %q:\n%s", phaseOf(t, root, id), status)
	}

	id = "r-done-reconciled"
	root = newRecipeFixture(t, id, "simulate", 0.0, 0, []state.VerifyLogEntry{
		{Iteration: 3, Critical: 0, Major: 0, Status: "converged"},
	})
	if _, err := reconcileRecipe(root, id, reconcileOpts{}); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	if got, want := engine.DoneMovedPast(root, r), "simulate → finalize, by bts recipe reconcile, which runs no gate"; got != want {
		t.Errorf("DoneMovedPast = %q, want %q", got, want)
	}
}

// At the budget the remedy the refusal prints is the budget's: hold the
// question, grant nothing before the user answers.
func TestDoneGate_ABudgetStopIsToldToAskFirst(t *testing.T) {
	id := "r-done-budget"
	root := newRecipeFixture(t, id, "verify", 0, 0, nil)
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 2\n  max_rounds: 0\n")
	writeRecipeFile(t, root, id, "draft.md", "# Draft\n\n## Overview\n\nRevision 1.\n")
	runRecipeLog(t, root, id, "--action", "draft", "--output", "draft.md")
	for i := 1; i <= 3 && lastStatus(t, root, id) != "failed"; i++ {
		capRound(t, root, id, "full", fmt.Sprintf("b%d", i))
	}
	specConfirmed(t, root, id)
	out := runRecipeLog(t, root, id, "--phase", "implement")
	if !strings.Contains(out, "grant nothing before they answer") || !strings.Contains(out, "bts recipe decision hold "+id) {
		t.Fatalf("the refusal must print the budget's remedy:\n%s", out)
	}
	if strings.Contains(out, "granted these overrides yourself") {
		t.Errorf("at the budget the user decides:\n%s", out)
	}
}

// lastStatus is the verify log's last round status, "" with no round.
func lastStatus(t *testing.T, root, id string) string {
	t.Helper()
	es, _ := state.ReadVerifyLog(root, id)
	if len(es) == 0 {
		return ""
	}
	return es[len(es)-1].Status
}

// A build recipe's loop capped on draft.md, which its DONE does not read.
// Its refusal must not send it back to "start implementing", the move it
// refuses (#219); it prints the stop's order, which goes on with the
// recipe's steps (a cap on final.md's review has its own order, with
// build_review_clean's grant, #209), and the way DONE gets read.
func TestDoneGate_ACappedBuildRecipeIsNotSentToImplement(t *testing.T) {
	id := "r-done-cap-build"
	root, _ := capRecipe(t, id, "build", "full")
	specConfirmed(t, root, id)
	out := runRecipeLog(t, root, id, "--phase", "implement")
	if phaseOf(t, root, id) != "verify" || !strings.Contains(out, "has not passed DONE") || !strings.Contains(out, "--force") {
		t.Fatalf("want the refusal with --force, phase %q:\n%s", phaseOf(t, root, id), out)
	}
	if strings.Contains(out, "start implementing") {
		t.Errorf("the refusal sends a build recipe to the move it refuses:\n%s", out)
	}
	if !strings.Contains(out, "Its verify loop stopped.  The way on:") || !strings.Contains(out, "go on with the recipe's steps to its completion marker") {
		t.Errorf("the refusal must print the stop's order:\n%s", out)
	}
	if !strings.Contains(out, "reads the DONE marker when the turn ends; `bts recipe finish "+id+"`") {
		t.Errorf("the refusal must name the way DONE gets read:\n%s", out)
	}
}
