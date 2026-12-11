package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Gates of the build recipe. Each returns "" when it passes and otherwise
// a reason written for the agent that has to act on it. They read only
// what `bts check build` and `bts falsifier` recorded, plus the code hash
// recomputed now, so a run that no longer describes the code on disk does
// not count.

// CheckSkeletonBuilds is gate skeleton_builds: the last recorded build of
// the skeleton passed, on the code as it is now.
func CheckSkeletonBuilds(ev *state.BuildEvidence, currentHash, recipeID string) string {
	run := ev.Skeleton
	switch {
	case run == nil:
		return fmt.Sprintf("No skeleton build is recorded. Write the skeleton, then run `bts check build %s --cmd \"<typecheck or build command>\"`.", recipeID)
	case run.TimedOut:
		// It never finished, so it says nothing about the skeleton (bts #191).
		return fmt.Sprintf("The last skeleton build timed out (killed while still running, exit %d). Rerun `bts check build %s --cmd %q`, with a larger --timeout if it needs one.", run.ExitCode, recipeID, run.Command)
	case !run.Passed():
		return fmt.Sprintf("The last skeleton build failed (exit %d). Fix the skeleton until `bts check build %s --cmd %q` passes.", run.ExitCode, recipeID, run.Command)
	case currentHash != "" && run.CodeHash != currentHash:
		return fmt.Sprintf("The skeleton changed after its last build. Run `bts check build %s --cmd %q` again.", recipeID, run.Command)
	}
	return ""
}

// CheckFalsifiersRed is gate falsifiers_red: every invariant in domain.md
// that this recipe introduces has a falsifier that was run on the skeleton
// as it is now and failed. Carried invariants are not passed in: their
// tests pass already, and CheckCarriedGreen holds them (trial problem #41).
func CheckFalsifiersRed(ev *state.BuildEvidence, invariants []string, currentHash, recipeID string) string {
	var missing, stale, notRed, noTest, retired []string
	for _, id := range invariants {
		f := ev.Falsifiers[id]
		switch {
		case f.IsRetired():
			retired = append(retired, id)
		case f == nil || f.Red == nil:
			missing = append(missing, id)
		case f.Red.NoTests != "":
			// pytest's exit 5 is not a test failing (bts #28).
			noTest = append(noTest, id)
		case f.Red.Passed():
			notRed = append(notRed, id)
		case currentHash != "" && f.Red.CodeHash != currentHash:
			stale = append(stale, id)
		}
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("no falsifier recorded for %s: write a test for each and record it with `bts falsifier run %s --inv <id> --cmd \"<test command>\"`", strings.Join(missing, ", "), recipeID))
	}
	if len(noTest) > 0 {
		parts = append(parts, fmt.Sprintf("%s ran no test on the skeleton: its command selects none, so it fails for no invariant's reason; "+
			"point it at the test alone and record it again with `bts falsifier run %s --inv <id> --cmd \"<test command>\"`", strings.Join(noTest, ", "), recipeID))
	}
	if len(notRed) > 0 {
		parts = append(parts, fmt.Sprintf("%s passed on the skeleton, so it does not test the invariant yet", strings.Join(notRed, ", ")))
	}
	if len(stale) > 0 {
		parts = append(parts, fmt.Sprintf("the skeleton changed after %s ran: run `bts falsifier check %s --red`", strings.Join(stale, ", "), recipeID))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Falsifiers are not all red on the current skeleton: " + strings.Join(parts, "; ") + "." + retiredNote(retired)
}

// retiredNote names the invariants a gate skipped as retired, so that a
// retirement never goes unseen in a gate's message (bts #28).
// itOrThey is the pronoun for a list of invariant ids.
func itOrThey(ids []string) string {
	if len(ids) == 1 {
		return "it"
	}
	return "they"
}

func retiredNote(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return fmt.Sprintf(" Retired, so not checked: %s.", strings.Join(ids, ", "))
}

// RetiredInvariants returns the ids of the retired falsifiers, sorted.
func RetiredInvariants(ev *state.BuildEvidence) []string {
	var ids []string
	if ev == nil {
		return ids
	}
	for _, id := range FalsifierIDs(ev) {
		if ev.Falsifiers[id].IsRetired() {
			ids = append(ids, id)
		}
	}
	return ids
}

// CheckCarriedGreen is the carried half of gate falsifiers_red: every
// invariant domain.md marks `[carried]` has its existing test recorded
// passing on the skeleton as it is now. A carried invariant is one the
// code already keeps, so its test is green before the change and must
// stay green through it; requiring it red, as for a new invariant, made
// every such test unrecordable (trial problem #41). The skeleton leaves
// existing bodies alone, so a carried test that fails on it means the
// skeleton broke what the change must keep.
func CheckCarriedGreen(ev *state.BuildEvidence, carried []string, currentHash, recipeID string) string {
	var missing, failing, timedOut, stale, noTest, retired []string
	for _, id := range carried {
		f := ev.Falsifiers[id]
		switch {
		case f.IsRetired():
			retired = append(retired, id)
		case f == nil || f.Command == "":
			missing = append(missing, id)
		case f.Green != nil && f.Green.NoTests != "":
			// jest's exit 0 with every test skipped is not a pass (bts #28).
			noTest = append(noTest, id)
		case f.Green != nil && f.Green.TimedOut:
			// It never finished, so it says nothing about the skeleton (bts #191).
			timedOut = append(timedOut, id)
		case f.Green == nil || !f.Green.Passed():
			failing = append(failing, id)
		case currentHash != "" && f.Green.CodeHash != currentHash:
			stale = append(stale, id)
		}
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("no passing test recorded for %s: record each one's existing test with `bts falsifier run %s --inv <id> --cmd \"<test command>\"`", strings.Join(missing, ", "), recipeID))
	}
	if len(noTest) > 0 {
		parts = append(parts, fmt.Sprintf("%s ran no test: its command selects none, so its pass shows nothing; "+
			"record the existing test that holds it with `bts falsifier run %s --inv <id> --cmd \"<test command>\"`", strings.Join(noTest, ", "), recipeID))
	}
	if len(failing) > 0 {
		parts = append(parts, fmt.Sprintf("%s failed on the skeleton, so the skeleton broke what the change must keep: restore the existing behaviour, then run `bts falsifier check %s --red`", strings.Join(failing, ", "), recipeID))
	}
	if len(timedOut) > 0 {
		parts = append(parts, fmt.Sprintf("%s timed out on the skeleton (killed while still running), so %s did not pass: rerun `bts falsifier check %s --red`, with a larger --timeout if it needs one", strings.Join(timedOut, ", "), itOrThey(timedOut), recipeID))
	}
	if len(stale) > 0 {
		parts = append(parts, fmt.Sprintf("the skeleton changed after %s last passed: run `bts falsifier check %s --red`", strings.Join(stale, ", "), recipeID))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Carried invariants are not all green on the current skeleton: " + strings.Join(parts, "; ") + "." + retiredNote(retired)
}

// CheckFalsifiersGreen is gate falsifiers_green: every invariant's
// falsifier passed on the code as it is now. Carried invariants are
// included: the change must leave them passing (trial problem #41).  A
// run the timeout killed is named as one, not as a test that is not
// passing: it never finished (bts #191).
func CheckFalsifiersGreen(ev *state.BuildEvidence, invariants []string, currentHash, recipeID string) string {
	var missing, failing, timedOut, stale, noTest, retired []string
	for _, id := range invariants {
		f := ev.Falsifiers[id]
		switch {
		case f.IsRetired():
			retired = append(retired, id)
		case f == nil || f.Command == "":
			missing = append(missing, id)
		case f.Green != nil && f.Green.NoTests != "":
			// A test removed or renamed after it was recorded leaves a
			// command that selects nothing and exits 0 (bts #28).
			noTest = append(noTest, id)
		case f.Green != nil && f.Green.TimedOut:
			timedOut = append(timedOut, id)
		case f.Green == nil || !f.Green.Passed():
			failing = append(failing, id)
		case currentHash != "" && f.Green.CodeHash != currentHash:
			stale = append(stale, id)
		}
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("no falsifier recorded for %s", strings.Join(missing, ", ")))
	}
	if len(noTest) > 0 {
		parts = append(parts, fmt.Sprintf("%s ran no test, so its command no longer selects the invariant's test (renamed, moved or removed): "+
			"point it at the test that holds it with `bts falsifier repoint %s --inv <id> --cmd \"<test command>\"`", strings.Join(noTest, ", "), recipeID))
	}
	if len(failing) > 0 {
		parts = append(parts, fmt.Sprintf("%s not passing", strings.Join(failing, ", ")))
	}
	rerun := fmt.Sprintf("Run `bts falsifier check %s`", recipeID)
	if len(timedOut) > 0 {
		parts = append(parts, fmt.Sprintf("%s timed out (killed while still running), so %s did not pass", strings.Join(timedOut, ", "), itOrThey(timedOut)))
		rerun += ", with a larger --timeout if it needs one"
	}
	if len(stale) > 0 {
		parts = append(parts, fmt.Sprintf("the code changed after %s last passed", strings.Join(stale, ", ")))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("Falsifiers are not all green on the current code: %s. %s.", strings.Join(parts, "; "), rerun) + retiredNote(retired)
}

// CheckFalsifiersAbleToFail is gate falsifiers_able_to_fail: every
// invariant's falsifier has been seen failing, for the invariant's own
// reason, on a copy of the current code with the invariant's guard broken
// (`bts falsifier mutate`), or the invariant is recorded as having no code
// guard to break. It returns "" when the gate is met. Carried invariants
// are not passed in: their guard is existing code this change keeps, not
// one it wrote, and falsifiers_green already requires their tests to pass
// on the change (trial problem #41).
func CheckFalsifiersAbleToFail(ev *state.BuildEvidence, invariants []string, currentHash, recipeID string) string {
	gaps, retired := FalsifierProofGaps(ev, invariants, currentHash)
	if len(gaps) == 0 {
		return ""
	}
	return fmt.Sprintf("Falsifiers are not shown able to fail: %s. Break each invariant's guard in a patch and run "+
		"`bts falsifier mutate %s --inv <id> --patch <file> --expect \"<its test id>\"`; after a code or command change run "+
		"`bts falsifier mutate %s --rerun`; an invariant with no code guard is recorded with --not-mutable \"<reason>\".",
		strings.Join(gaps, "; "), recipeID, recipeID) + retiredNote(retired)
}

// FalsifierProofGaps is what gate falsifiers_able_to_fail finds missing,
// one clause per kind, and the retired invariants it skips.  An empty
// currentHash checks no freshness: the session hint sends a recipe back to
// Step 5.2 for any gap but a run the code changed after, which the
// Completion step reruns (bts #299).
func FalsifierProofGaps(ev *state.BuildEvidence, invariants []string, currentHash string) (gaps, retired []string) {
	var unproven, moved, timedOut, survived, placed, stale []string
	for _, id := range invariants {
		f := ev.Falsifiers[id]
		switch {
		case f.IsRetired():
			retired = append(retired, id)
		case f != nil && strings.TrimSpace(f.NotMutable) != "":
			continue
		case f == nil || f.Mutation == nil:
			unproven = append(unproven, id)
		case f.Mutation.Command != "" && f.Mutation.Command != f.Command:
			// The run proved the command it ran; a renamed test's new
			// command is not proven by it (trial problem #76).
			moved = append(moved, id)
		case f.Mutation.TimedOut:
			// It never finished, so it shows nothing about the falsifier
			// (bts #224).
			timedOut = append(timedOut, id)
		case !f.Mutation.Killed():
			survived = append(survived, id)
		case f.Mutation.Placed():
			// Placed with less context before bts #268, wherever git first
			// matched: it may have broken other lines than the guard.
			placed = append(placed, id)
		case currentHash != "" && f.Mutation.BaseHash != currentHash:
			stale = append(stale, id)
		}
	}
	var parts []string
	if len(unproven) > 0 {
		parts = append(parts, fmt.Sprintf("no mutation run for %s", strings.Join(unproven, ", ")))
	}
	if len(moved) > 0 {
		parts = append(parts, fmt.Sprintf("the falsifier's command changed after the mutation runs for %s", strings.Join(moved, ", ")))
	}
	if len(timedOut) > 0 {
		parts = append(parts, fmt.Sprintf("the mutation run for %s %s, so it shows nothing yet: rerun it with a larger --timeout if it needs one", strings.Join(timedOut, ", "), state.TimedOutText))
	}
	if len(survived) > 0 {
		parts = append(parts, fmt.Sprintf("the falsifier did not fail in its own test with the guard broken for %s, so it does not test that invariant yet: "+
			"make its test assert the invariant's outcome and run `bts falsifier check`, then mutate it again", strings.Join(survived, ", ")))
	}
	if len(placed) > 0 {
		parts = append(parts, fmt.Sprintf("the mutation run for %s placed its patch with less context (git apply -C1 or -C0, before bts #268), "+
			"so it may have broken other lines than the guard: rerun it, and where the rerun refuses the patch, break the guard again in a new one", strings.Join(placed, ", ")))
	}
	if len(stale) > 0 {
		parts = append(parts, fmt.Sprintf("the code changed after the mutation runs for %s", strings.Join(stale, ", ")))
	}
	return parts, retired
}

// FalsifierIDs returns the recorded invariant ids in sorted order.
func FalsifierIDs(ev *state.BuildEvidence) []string {
	ids := make([]string, 0, len(ev.Falsifiers))
	for id := range ev.Falsifiers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
