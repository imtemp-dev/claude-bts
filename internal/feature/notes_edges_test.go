package feature

import (
	"strings"
	"testing"
)

// bts #265: a closing keyword GitHub does not read as prose (in a code
// span, a fenced block or an HTML comment) closes nothing, so it does not
// quiet feature pr's advisory either.
func TestClosesIssue_IgnoresCodeAndComments(t *testing.T) {
	const key = "github.com/org/app"
	for body, want := range map[string]bool{
		"Closes #34":                                     true,
		"Run `Closes #34` by hand":                       false,
		"<!-- Closes #34 -->":                            false,
		"```\nCloses #34\n```":                           false,
		"~~~md\nFixes #34\n~~~":                          false,
		"<!-- draft -->\nCloses #34":                     true,
		"`code` then Closes #34":                         true,
		"```\nnot this\n```\nResolves #34 after a fence": true,
		"Closes `x` #34":                                 false,
		"Closes #34\r\n```\r\nx\r\n```":                  true,
	} {
		if got := closesIssue(body, 34, key); got != want {
			t.Errorf("closesIssue(%q) = %v, want %v", body, got, want)
		}
	}
}

// The body bts writes when it opens a pull request still closes the
// item's issue, whatever text is appended after it.
func TestClosesIssue_TheBodyBtsWritesStillCloses(t *testing.T) {
	body := withOptions("## What\n\nUses `x` and:\n\n```\ncode\n```\n", PROptions{Closes: []int{34, 12}, BodyAppend: "<!-- note -->\n`y` and an unclosed ```"})
	for _, n := range []int{34, 12} {
		if !closesIssue(body, n, "github.com/org/app") {
			t.Errorf("bts's own body closes #%d:\n%s", n, body)
		}
	}
}

// bts #265: a newer bts may hash fields this build does not know, so a
// confirmation it wrote reads as changed here.  The error says to upgrade
// rather than that the confirmation was tampered with; a feature of this
// build's schema still says it changed.
func TestReadConfirmed_NewerSchemaSaysUpgrade(t *testing.T) {
	dir, _ := newFeature(t)
	if _, err := AddItem(dir, ItemSpec{Title: ptr("door"), Type: ptr("build")}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(dir, "yes"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	f.Confirmations[0].PlanHash = "a hash this build does not compute"
	if _, err := ReadConfirmed(dir, f); err == nil || !strings.Contains(err.Error(), "was changed after the user confirmed it") {
		t.Fatalf("this build's schema: a changed confirmation: %v", err)
	}
	f.Schema = FeatureSchema + 1
	if _, err := ReadConfirmed(dir, f); err == nil || !strings.Contains(err.Error(), "upgrade bts") || strings.Contains(err.Error(), "changed after") {
		t.Fatalf("a newer schema says to upgrade: %v", err)
	}
	f.Confirmations[0].PlanHash = planHash(f.Plan())
	if _, err := ReadConfirmed(dir, f); err != nil {
		t.Fatalf("a newer feature that still reads right is read: %v", err)
	}
	// An intent changed after the confirmation is changed whatever wrote
	// the feature.
	f.Confirmations[0].IntentHash = "not the intent's hash"
	if _, err := ReadConfirmed(dir, f); err == nil || !strings.Contains(err.Error(), "was changed after the user confirmed it") {
		t.Fatalf("a changed intent on a newer schema still says it changed: %v", err)
	}
}
