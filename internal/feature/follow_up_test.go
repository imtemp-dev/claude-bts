package feature

import (
	"strings"
	"testing"
)

// bts #305: a follow-up's record holds the merge of the pull request it
// follows.  Dispatch records the item's merge from it, though the item's
// newest pull request is the open follow-up, and the item stacked on it
// starts on the base branch.
func TestFollowUp_DispatchRecordsTheItemsMerge(t *testing.T) {
	fm := newFakeMultica(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	_, _ = Confirm(dir, "go")
	_, _, _ = Publish(dir, "mgr", "wrk")
	_, _ = Dispatch(dir)
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := "https://github.com/org/app/pull/1"
	follow := &PRRecord{Schema: Schema, URL: "https://github.com/org/app/pull/9", Branch: "b1-follow-up", Base: "main", HeadSHA: "h2",
		FollowUpOf: &PRRecord{Schema: Schema, URL: u1, Branch: "b1", Base: "main", HeadSHA: "h", Merged: &MergeRecord{SHA: "m1", At: "t", Into: "main"}}}
	if err := writeJSONFile(dir, i1, 1, PRFile, follow); err != nil {
		t.Fatal(err)
	}
	fm.prStates[follow.URL] = "OPEN" // the follow-up is open; its own state says nothing of the merge
	acts, err := Dispatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if into := mergedInto(t, dir, i1); into != "main" {
		t.Fatalf("the item's merge is recorded from the follow-up's record: %q\n%v", into, acts)
	}
	if c2 := fm.byItem(i2); c2.Status != "todo" || !strings.Contains(c2.Description, "--ref main") {
		t.Fatalf("the item stacked on it starts on main: %s\n%s", c2.Status, c2.Description)
	}
}

// Another feature's item whose pull request merged and was followed up:
// this feature's dispatch reads the merge from the follow-up's record, and
// the item waiting for it starts.
func TestFollowUp_AnotherFeaturesItemCountsAsMerged(t *testing.T) {
	fm := newFakeMultica(t)
	fo := newFakeOrca(t)
	a, b, fa, _ := twoFeatures(t)
	ref := fa.ID + "/i1"
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(b, "go"); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, a, "i1", 1, "complete", "done", "gate")
	follow := &PRRecord{Schema: Schema, URL: "https://github.com/org/app/pull/9", Branch: "feat-a1-follow-up", Base: "main", HeadSHA: "h2",
		FollowUpOf: &PRRecord{Schema: Schema, URL: "https://github.com/org/app/pull/1", Branch: "feat-a1", Base: "main", HeadSHA: "h", Merged: &MergeRecord{SHA: "m1", At: "t", Into: "main"}}}
	if err := writeJSONFile(a, "i1", 1, PRFile, follow); err != nil {
		t.Fatal(err)
	}
	fm.prStates[follow.URL] = "OPEN"
	acts, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	if g.AfterMerged[ref] == nil || fo.startedFor(g, "i1") == nil {
		t.Fatalf("the merge read from the follow-up's record frees i1: %+v\n%s", g.AfterMerged, actionText(acts))
	}
}

// A chain of follow-ups: the item's merge is the oldest, when its work
// first reached the base branch.
func TestFollowUp_PriorMergeIsTheOldest(t *testing.T) {
	first := &MergeRecord{SHA: "m1", Into: "main"}
	second := &MergeRecord{SHA: "m2", Into: "main"}
	p := &PRRecord{URL: "3", FollowUpOf: &PRRecord{URL: "2", Merged: second, FollowUpOf: &PRRecord{URL: "1", Merged: first}}}
	if m := p.priorMerge(); m != first {
		t.Errorf("the oldest merge: %+v", m)
	}
	if m := (&PRRecord{URL: "1", Merged: first}).priorMerge(); m != nil {
		t.Errorf("a pull request that follows none has no prior merge, its own Merged aside: %+v", m)
	}
	var none *PRRecord
	if none.priorMerge() != nil {
		t.Error("nil has none")
	}
}
