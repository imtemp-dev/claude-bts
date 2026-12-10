package template

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// Issue #185: the resume tables of /bts-implement and of the implement
// protocol read only the records, so a resumed session was sent back to
// the review or the sync the user had decided to finish without, which
// the stop hook and the session-start hint already counted as done.  And
// the spec gate read only the last verify entry, so a recipe whose DONE
// passed under the round cap's overrides read as "Spec not verified".
// Each reads `bts recipe status` now.  These tests pin the wording, not
// what a session does with it; TestRecipeStatus_PrintsWhatTheImplementSkillReads
// (internal/cli) holds the status side of the same lines.

func readRule(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("templates", ".claude", "rules", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// flat joins a text's words with single spaces, so a phrase is found
// wherever the template wraps it.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// resumeSteps maps each gate an override can carry the implement stage
// past to the step it stands for.  falsifiers_green has no step: the
// Completion step reruns the falsifiers, and its bullet names the gate.
var resumeSteps = map[string]string{
	"falsifiers_able_to_fail": "Step 5.2",
	"interrogate_clean":       "Step 5.4",
	"app_proven":              "Step 5.45",
	"review_before_done":      "Step 5.5",
	"sync_after_test":         "Step 6",
}

// resumeGates are the overridable IMPLEMENT DONE gates pinned to the code,
// from the gate registry, so a new one fails here until the resume rule
// names its step.
func resumeGates(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, g := range engine.OverridableGates() {
		if !engine.GatePinsCode(g.ID) || !slices.Contains(g.Markers, engine.MarkerImplementDone) || g.ID == "falsifiers_green" {
			continue
		}
		if _, ok := resumeSteps[g.ID]; !ok {
			t.Errorf("%s takes an override on the code at IMPLEMENT DONE, and the resume rule names no step for it", g.ID)
		}
		out = append(out, g.ID)
	}
	if len(out) == 0 {
		t.Fatal("the gate registry lists no overridable IMPLEMENT DONE gate pinned to the code")
	}
	return out
}

// prereqItem returns the part of bts-implement's Prerequisites from start
// up to next.
func prereqItem(t *testing.T, start, next string) string {
	t.Helper()
	prereq := section(readSkill(t, "bts-implement"), "Prerequisites")
	i := strings.Index(prereq, start)
	if i < 0 {
		t.Fatalf("bts-implement's Prerequisites have no %q", start)
	}
	rest := prereq[i:]
	if j := strings.Index(rest, next); j > 0 {
		rest = rest[:j]
	}
	return rest
}

func TestImplementResume_SkipsEachStepAnOverrideCovers(t *testing.T) {
	rule := prereqItem(t, "3. Check recipe phase", "4. **Load design context**")
	if !strings.Contains(flat(rule), "counts as done when that output lists the step's gate under `Overrides:`") {
		t.Error("bts-implement's phase check does not count a step done when `bts recipe status` lists its gate under `Overrides:`, so a resumed session redoes a step an override covers")
	}
	lines := strings.Split(rule, "\n")
	for _, g := range resumeGates(t) {
		found := false
		for _, l := range lines {
			if strings.Contains(l, "`"+g+"`") && strings.Contains(l, resumeSteps[g]+";") {
				found = true
			}
		}
		if !found {
			t.Errorf("the phase check does not name %s with %s, the step its override covers", g, resumeSteps[g])
		}
	}
	for want, why := range map[string]string{
		"wherever the steps reach it": "skips an overridden step only on entry, not after an earlier step ran",
		"status no longer lists it":   "skips a step whose override an earlier step's code change made stale",
		"A row that leads to a skipped step goes on to the next step in order": "does not say where a row that leads to a skipped step goes",
	} {
		if !strings.Contains(flat(rule), want) {
			t.Errorf("the phase check %s", why)
		}
	}

	resume := section(readRule(t, "bts-implement-protocol.md"), "Phase Lifecycle and Resume")
	if !strings.Contains(resume, "`Overrides:`") {
		t.Error("the protocol's resume list does not read `Overrides:` from `bts recipe status`")
	}
	for _, g := range resumeGates(t) {
		if !strings.Contains(resume, g) {
			t.Errorf("the protocol's resume list does not name %s", g)
		}
	}
}

// No override passes uncertainties_resolved, so skipping the review must
// not skip Step 5.7: the phase test row that reads review.md goes to
// Step 6, and with the review overridden it fires on every early finish.
func TestImplementResume_KeepsStep57WhenTheReviewIsSkipped(t *testing.T) {
	rule := flat(prereqItem(t, "3. Check recipe phase", "4. **Load design context**"))
	if !strings.Contains(rule, "No override covers Step 5.7 (`uncertainties_resolved`)") ||
		!strings.Contains(rule, "resolve each Known Uncertainty that lacks its line before Step 6") {
		t.Error("the phase check lets a skipped review skip Step 5.7, which no override covers")
	}
	resume := flat(section(readRule(t, "bts-implement-protocol.md"), "Phase Lifecycle and Resume"))
	if !strings.Contains(resume, "which no override passes (`uncertainties_resolved`)") {
		t.Error("the protocol's resume list does not say Step 5.7 takes no override")
	}
}

// The steps a resumed session reaches after the phase check say the same:
// Step 6's "Always run sync", and the Completion checklist's review.md
// and deviation.md, would otherwise send it back.
func TestImplementSteps_ReadTheOverridesTheResumeRuleReads(t *testing.T) {
	skill := readSkill(t, "bts-implement")
	sync := flat(section(skill, "Step 6: Sync"))
	if !strings.Contains(sync, "`sync_after_test` under `Overrides:`, go to Step 7") {
		t.Error("Step 6 runs the sync the user decided to finish without")
	}
	completion := section(skill, "Completion")
	if i := strings.Index(completion, "\n### "); i >= 0 {
		completion = completion[:i]
	}
	completion = flat(completion)
	if !strings.Contains(completion, "under `Overrides:` is for a step the user decided to finish without: skip it") {
		t.Error("the Completion checklist does not skip a check whose gate is overridden")
	}
	for _, g := range []string{"review_before_done", "sync_after_test"} {
		if !strings.Contains(completion, "`"+g+"`") {
			t.Errorf("the Completion checklist does not name %s beside its record", g)
		}
	}
}

func TestImplementSpecGate_ReadsWhatDONEPassedUnder(t *testing.T) {
	gate := flat(prereqItem(t, "2. Verify spec quality gate", "2a."))
	for _, want := range []string{"`Passed under:`", "verification_not_passed", "convergence_budget",
		// DONE passed before the hook recorded what it applied: it counts.
		`"(not recorded whether applied)" counts`,
		// A recipe moved past DONE on the command line passed no gate.
		`"(moved past without its gate)" does not`} {
		if !strings.Contains(gate, want) {
			t.Errorf("the spec gate does not read %q, so a recipe that passed DONE under the round cap's overrides reads as not verified", want)
		}
	}
}

// Issue #204: the stop hook takes a completion marker from the last
// message's prose, so text that tells a session what `bts recipe status`
// prints, or which gate an override passes, names the marker plainly, as
// status does ("at DONE").
func TestImplementOverrideText_NamesNoLiteralMarker(t *testing.T) {
	keys := []string{"Overrides:", "Passed under:"}
	for g := range resumeSteps {
		keys = append(keys, g)
	}
	skill := readSkill(t, "bts-implement")
	// Up to § When the user decides to finish early, which names every
	// gate beside the marker a session prints on purpose.
	completion := section(skill, "Completion")
	if i := strings.Index(completion, "\n### "); i >= 0 {
		completion = completion[:i]
	}
	item := regexp.MustCompile(`^\s*$|^\s*(- |\d+a?\. )`)
	for name, text := range map[string]string{
		"bts-implement § Prerequisites":                       section(skill, "Prerequisites"),
		"bts-implement § Step 6":                              section(skill, "Step 6: Sync"),
		"bts-implement § Completion":                          completion,
		"bts-implement-protocol § Phase Lifecycle and Resume": section(readRule(t, "bts-implement-protocol.md"), "Phase Lifecycle and Resume"),
	} {
		if text == "" {
			t.Fatalf("%s is gone", name)
		}
		var block []string
		check := func() {
			b := strings.Join(block, "\n")
			for _, k := range keys {
				if strings.Contains(b, k) && strings.Contains(b, "<bts>") {
					t.Errorf("%s names %s beside a literal marker:\n%s", name, k, b)
					break
				}
			}
			block = nil
		}
		for _, line := range strings.Split(text, "\n") {
			if item.MatchString(line) {
				check()
			}
			block = append(block, line)
		}
		check()
	}
}
