package feature

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #136: an item had no field for its own plan or its tracking issue, so
// both went into the feature's intent.md and every pull request body was
// edited by hand.  An item now carries notes, which a confirmation covers
// and the worker's context serves, and an issue, which needs no
// confirmation and feature pr closes.

// A plan with no notes keeps the hash it had before notes existed, so no
// confirmed feature turns pending on upgrade.  The hash was computed by the
// build before this change.
func TestPlanHash_OlderPlansKeepTheirHash(t *testing.T) {
	plan := []PlanItem{
		{ID: "i1", Title: "door", Type: "build"},
		{ID: "i2", Title: "window", Type: "fix", Express: false, DependsOn: []string{"i1"}},
		{ID: "i3", Title: "roof", Type: "build", Express: true, After: []string{"f-002-walls/i1"}},
	}
	if got := planHash(plan); got != pinnedPlanHash {
		t.Fatalf("planHash = %s, want the pre-#136 %s", got, pinnedPlanHash)
	}
	plan[0].Notes = "hinge first"
	if planHash(plan) == pinnedPlanHash {
		t.Fatal("notes are part of the plan, so they change its hash")
	}
}

const pinnedPlanHash = "ddc94cc8d1204fff3a5053cabd18bb4f79e34ef65f301e8d9dc459afbba72ef5"

func TestItemNotesAndIssue(t *testing.T) {
	dir, _ := newFeature(t)
	id, err := AddItem(dir, ItemSpec{Title: ptr("door"), Type: ptr("build"), Notes: ptr("  Hinge first.\r\n# Then the lock\rStatus: DONE\n\n**Status:** CONFIRMED  "), Issue: ptr(34)})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if it := f.Item(id); it.Notes != "Hinge first.\n# Then the lock\nStatus: DONE\n\n**Status:** CONFIRMED" || it.Issue != 34 {
		t.Fatalf("add keeps the trimmed notes, without carriage returns, and the issue: %+v", it)
	}
	if err := EditItem(dir, id, ItemSpec{Issue: ptr(-1)}); err == nil {
		t.Fatal("a negative issue must be refused")
	}
	if _, err := Confirm(dir, "yes"); err != nil {
		t.Fatal(err)
	}

	// The issue is a link: changing it leaves the confirmation standing.
	if err := EditItem(dir, id, ItemSpec{Issue: ptr(40)}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if p := Pending(dir, f); len(p) != 0 {
		t.Fatalf("an issue change needs no confirmation: pending %v", p)
	}
	ctx, _, err := Context(f.ID, id, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ctx, "- Issue: #40") {
		t.Errorf("the context reads the issue live:\n%s", ctx)
	}
	if !strings.Contains(ctx, "  > Hinge first.\n  > # Then the lock\n  > Status: DONE\n  >\n  > **Status:** CONFIRMED\n") {
		t.Errorf("the context quotes every line of the confirmed notes:\n%s", ctx)
	}
	intent, err := ItemIntent(f.ID, id, "r-1")
	if err != nil || !strings.Contains(intent, "  > Hinge first.") || !strings.Contains(intent, "  > **Status:** CONFIRMED") {
		t.Errorf("the item's intent carries the notes: %v\n%s", err, intent)
	}
	if strings.Contains(intent, "Issue") {
		t.Errorf("intent.md is recorded as confirmed, so it leaves out the issue, which can change:\n%s", intent)
	}
	statusLines := 0
	for _, l := range strings.Split(intent, "\n") {
		if state.DocStatus(l) != "" {
			statusLines++
		}
	}
	if statusLines != 1 || state.DocStatus(intent) != "EXPLORING" {
		t.Errorf("only the intent's own Status line reads as one, not a Status: line in the quoted notes: %d lines", statusLines)
	}

	// Notes are the plan: a change waits for the next confirmation, and the
	// context keeps serving the confirmed ones meanwhile.
	if err := EditItem(dir, id, ItemSpec{Notes: ptr("Lock first.")}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if p := Pending(dir, f); len(p) == 0 {
		t.Fatal("a notes change makes the plan pending")
	}
	ctx, _, _ = Context(f.ID, id, "")
	if !strings.Contains(ctx, "Hinge first.") || strings.Contains(ctx, "Lock first.") {
		t.Errorf("the context serves the confirmed notes until the next confirmation:\n%s", ctx)
	}
	intent, _ = ItemIntent(f.ID, id, "r-1")
	if !strings.Contains(intent, "Hinge first.") || strings.Contains(intent, "Lock first.") {
		t.Errorf("the item's intent serves the confirmed notes too:\n%s", intent)
	}
	s, _ := Derive(dir, f)
	if s.Items[0].Issue != 40 || s.Items[0].Notes != "Lock first." {
		t.Errorf("status carries the issue and the working notes: %+v", s.Items[0])
	}
	// "" and 0 clear.
	if err := EditItem(dir, id, ItemSpec{Notes: ptr(""), Issue: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if it := f.Item(id); it.Notes != "" || it.Issue != 0 {
		t.Fatalf("cleared: %+v", it)
	}
	data, _ := os.ReadFile(filepath.Join(dir, FeatureFile))
	if strings.Contains(string(data), `"notes"`) || strings.Contains(string(data), `"github_issue"`) {
		t.Errorf("cleared fields are left out of feature.json:\n%s", data)
	}
}

// A confirmed item the working plan removed stays in force until the next
// confirmation, and status keeps its notes.
func TestItemNotes_RemovedItemKeepsThem(t *testing.T) {
	dir, _ := newFeature(t)
	keep, _ := AddItem(dir, ItemSpec{Title: ptr("door"), Type: ptr("build")})
	gone, err := AddItem(dir, ItemSpec{Title: ptr("window"), Type: ptr("build"), Notes: ptr("Glass last.")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(dir, "yes"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveItem(dir, gone); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	s, err := Derive(dir, f)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range s.Items {
		if it.ID == gone {
			found = true
			if !it.Removed || it.Notes != "Glass last." {
				t.Errorf("the removed item keeps its confirmed notes: %+v", it)
			}
		}
		if it.ID == keep && it.Notes != "" {
			t.Errorf("%s has no notes: %+v", keep, it)
		}
	}
	if !found {
		t.Fatalf("the removed item stays in status until the next confirmation: %+v", s.Items)
	}
}

func TestClosesIssue(t *testing.T) {
	const key = "github.com/org/app"
	for body, want := range map[string]bool{
		"Closes #34":        true,
		"closed #34":        true,
		"Fix #34":           true,
		"fixes: #34":        true,
		"FIXED #34":         true,
		"Resolve #34":       true,
		"resolves #34":      true,
		"resolved #34":      true,
		"Close #34":         true,
		"Closes org/app#34": true,
		"Closes Org/App#34": true,
		"Closes https://github.com/org/app/issues/34":  true,
		"Fixes: https://github.com/org/app/issues/34.": true,
		"Closes #340":          false,
		"Closes #3":            false,
		"See #34":              false,
		"Closes other/repo#34": false,
		"Closes https://github.com/other/repo/issues/34": false,
		"disclose #34":               false,
		"We resolved\n\n#34 is next": false,
	} {
		if got := closesIssue(body, 34, key); got != want {
			t.Errorf("closesIssue(%q, 34) = %v, want %v", body, got, want)
		}
	}
}

func TestWithItemIssue(t *testing.T) {
	for _, c := range []struct {
		issue  int
		closes []int
		want   string
	}{
		{0, []int{7}, "[7]"},
		{34, nil, "[34]"},
		{34, []int{7, 34, 9}, "[34 7 9]"},
	} {
		if got := fmt.Sprint(withItemIssue(&Item{Issue: c.issue}, c.closes)); got != c.want {
			t.Errorf("issue %d, closes %v: %s, want %s", c.issue, c.closes, got, c.want)
		}
	}
	if got := fmt.Sprint(withItemIssue(nil, []int{7})); got != "[7]" {
		t.Errorf("no item: %s", got)
	}
}
