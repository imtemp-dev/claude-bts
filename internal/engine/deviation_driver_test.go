package engine

import (
	"strings"
	"testing"
)

// bts #84: every bad driver is reported in one run, and a word a writer
// reaches for names the driver it most likely means.
func TestCheckDeviationSchema_SuggestsTheDriverForEachBadOne(t *testing.T) {
	body := `## Deviations
| ID | Item | Spec Says | Code Has | Driver | Severity | Resolution |
|----|------|-----------|----------|--------|----------|------------|
| D-001 | a | x | y | scope, implement | major | spec updated |
| D-002 | b | x | y | prove | minor | spec updated |
| D-003 | c | x | y | MAJ-005, F-001 | major | spec updated |
| D-004 | d | x | y | Code-Diff, review MIN-002 | minor | spec updated |
| D-005 | e | x | y | sync | minor | spec updated |
| D-006 | f | x | y | manual | minor | spec updated |
`
	issues := CheckDeviationSchema(writeDeviation(t, body))
	details := map[string]string{}
	for _, is := range issues {
		details[is.Claim] = is.Detail
	}
	want := map[string]string{
		"driver_invalid: D-001:scope":          "did you mean `code-diff`",
		"driver_invalid: D-001:implement":      "did you mean `code-diff`",
		"driver_invalid: D-002:prove":          "did you mean `prove:<journey>`",
		"driver_invalid: D-003:MAJ-005":        "did you mean `review:MAJ-005`",
		"driver_invalid: D-003:F-001":          "did you mean `interrogate:F-001`",
		"driver_invalid: D-004:Code-Diff":      "did you mean `code-diff`",
		"driver_invalid: D-004:review MIN-002": "did you mean `review:MIN-002`",
		"driver_invalid: D-005:sync":           "did you mean `sync-check`",
	}
	for claim, hint := range want {
		d, ok := details[claim]
		if !ok {
			t.Errorf("missing %s; got %v", claim, issues)
			continue
		}
		if !strings.Contains(d, hint) {
			t.Errorf("%s: want %q in %q", claim, hint, d)
		}
	}
	// A word with no likely driver gets the vocabulary and no guess.
	manual := details["driver_invalid: D-006:manual"]
	if manual == "" || strings.Contains(manual, "did you mean") {
		t.Errorf("manual: want the vocabulary and no guess, got %q", manual)
	}
	if len(issues) != len(want)+1 {
		t.Errorf("want %d issues, got %d: %v", len(want)+1, len(issues), issues)
	}
}

// The vocabulary a message names is the one the validator accepts: the
// prove stage's drivers are in it, and the removed simulate is not.
func TestCheckDeviationSchema_MessagesNameTheCurrentVocabulary(t *testing.T) {
	body := `## Deviations
| ID | Item | Spec Says | Code Has | Driver | Severity | Resolution |
|----|------|-----------|----------|--------|----------|------------|
| D-001 | a | x | y |  | major | spec updated |
| D-002 | b | x | y | manual | major | spec updated |
`
	issues := CheckDeviationSchema(writeDeviation(t, body))
	if len(issues) != 2 {
		t.Fatalf("want driver_missing and driver_invalid, got %v", issues)
	}
	for _, is := range issues {
		for _, tok := range []string{"code-diff", "sync-check", "interrogate:<id>", "prove:<journey>", "review:<id>", "test:<name>", "midrun:<window>"} {
			if !strings.Contains(is.Detail, tok) {
				t.Errorf("%s: vocabulary lacks %s: %q", is.Claim, tok, is.Detail)
			}
		}
		if strings.Contains(is.Detail, "simulate") {
			t.Errorf("%s: names the removed simulate driver: %q", is.Claim, is.Detail)
		}
	}
}
