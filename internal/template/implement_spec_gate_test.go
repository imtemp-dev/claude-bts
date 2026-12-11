package template

import (
	"regexp"
	"strings"
	"testing"
)

// Issue #207 item 1: `bts recipe status` without an id shows the active
// recipe, so with another recipe active in the checkout /bts-implement
// read that one's type, phase and overrides, and its spec gate failed
// closed.  Every read after Prerequisite 0, which finds the id, names it.
func TestImplementSkill_ReadsStatusForItsOwnRecipe(t *testing.T) {
	bare := regexp.MustCompile("`bts recipe status`|bts recipe status\\s*\\n")
	skill := readSkill(t, "bts-implement")
	prereq0 := prereqItem(t, "0. **Resolve recipe ID**", "1. Verify final.md exists")
	rest := strings.Replace(skill, prereq0, "", 1)
	if !strings.Contains(prereq0, "`bts recipe status`") {
		t.Error("Prerequisite 0 no longer finds the active recipe with `bts recipe status`")
	}
	for _, m := range bare.FindAllString(rest, -1) {
		t.Errorf("bts-implement reads %q with no recipe id after Prerequisite 0 found it", m)
	}
	resume := section(readRule(t, "bts-implement-protocol.md"), "Phase Lifecycle and Resume")
	if bare.MatchString(resume) {
		t.Error("the protocol's resume list reads `bts recipe status` with no recipe id")
	}
}

// Issue #207 items 2-4 and #218 item 2: the spec gate reads the round the
// hook judged, by its counts; says what it cannot tell apart; and a move
// past DONE that no gate made does not meet it.
func TestImplementSpecGate_ReadsTheRoundDONEJudged(t *testing.T) {
	gate := flat(prereqItem(t, "2. Verify spec quality gate", "2a."))
	for want, why := range map[string]string{
		"the last entry whose `doc` is `draft.md`, else the log's last entry": "reads the whole log's last entry, not the spec document's own round the hook judges (item 4)",
		`a status other than "failed"`:                                        `asks for status "converged", which a clean continue round DONE passes does not have (item 2)`,
		`a clean "continue" round`:                                            "does not say a clean continue round meets it (item 2)",
		"bts cannot tell the two apart, so this check counts it too":          `does not say a hand move recorded before "via" reads as "(not recorded whether applied)" (item 3)`,
		"a move past DONE that no gate made does not meet the bar":            "counts a forced move past DONE (#218 item 2)",
		"`DONE: moved past without its gate`":                                 "does not name the status line that shows a forced move",
		"Do not write tasks.json before it passes":                            "lets a session decompose tasks after a forced move",
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("the spec gate %s: want %q", why, want)
		}
	}
	if strings.Contains(gate, `(status "converged";`) {
		t.Error(`the spec gate still asks for status "converged"`)
	}
}

// Issue #218 item 3: routing had no row for a phase before finalize, so a
// session went on to Step 1 and wrote tasks.json before the move into
// implement refused it.
func TestImplementRouting_StopsInTheSpecLoop(t *testing.T) {
	rule := flat(prereqItem(t, "3. Check recipe phase", "4. **Load design context**"))
	routing := rule[strings.Index(rule, "Then route by phase:"):]
	spec := strings.Index(routing, "a spec-loop phase")
	final := strings.Index(routing, `If phase is "finalize"`)
	if spec < 0 || final < 0 || spec > final {
		t.Fatal("routing has no spec-loop row before the finalize row")
	}
	if row := routing[spec:final]; !strings.Contains(row, "Do not write tasks.json") || !strings.Contains(row, "before DONE") {
		t.Errorf("the spec-loop row does not stop before tasks.json: %q", row)
	}
}

// Issue #207 items 5-8: the wording around the sync and Step 5.7.
func TestImplementWording_SyncAndStep57(t *testing.T) {
	skill := readSkill(t, "bts-implement")
	review := flat(section(skill, "Step 5.5: Review"))
	if strings.Contains(review, "proceed directly to Step 6") || !strings.Contains(review, "go on to Step 5.7") {
		t.Error("Step 5.5 sends a review with nothing to fix past Step 5.7 (item 7)")
	}
	protocol := flat(readRule(t, "bts-implement-protocol.md"))
	if !strings.Contains(protocol, "IMPLEMENT DONE passes `sync_after_test` under the override") {
		t.Error("Execution Rule 5 does not say the sync gate takes an override (item 6)")
	}
	if strings.Contains(protocol, "check deviation.md, skip if it exists") ||
		!strings.Contains(protocol, "run sync (bts-implement Step 6) even when deviation.md exists") {
		t.Error("the resume list's phase=sync row contradicts Step 6's \"Always run sync\" (item 5)")
	}
	status := flat(readSkill(t, "bts-status"))
	if !strings.Contains(status, "| `synced` | deviation.md exists, or the user decided to finish without the sync") ||
		!strings.Contains(status, "`sync_after_test` under `Overrides:` or `Passed under:`") {
		t.Error("bts-status's `synced` row does not count a sync the user decided to finish without (item 8)")
	}
}
