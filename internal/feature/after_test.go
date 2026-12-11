package feature

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #158: an item could depend only on its own feature's items, so one
// that builds on another active feature's work was listed ready too early.
// <feature>/<item> in --depends-on now names another feature's item, which
// must merge into the base branch first.

// twoFeatures makes f-001 (items i1, i2) and f-002 (items i1, i2) in one
// store, same repository and base branch.
func twoFeatures(t *testing.T) (a, b string, fa, fb *Feature) {
	t.Helper()
	a, fa = newFeature(t)
	for _, title := range []string{"screens", "more screens"} {
		if _, err := AddItem(a, ItemSpec{Title: ptr(title), Type: ptr("build")}); err != nil {
			t.Fatal(err)
		}
	}
	b, fb, _, err := Create(CreateOptions{Title: "Drill video", Repo: &Repo{Key: "github.com/org/app"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, IntentFile), []byte("# Intent\n\nVideos.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"library", "player"} {
		if _, err := AddItem(b, ItemSpec{Title: ptr(title), Type: ptr("build")}); err != nil {
			t.Fatal(err)
		}
	}
	return a, b, fa, fb
}

func TestAfter_EditTakesAnotherFeaturesItem(t *testing.T) {
	a, b, fa, fb := twoFeatures(t)
	short := strings.Join(strings.SplitN(fa.ID, "-", 3)[:2], "-")
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{"i2", short + "/i1", fb.ID + "/i1"}}); err == nil {
		t.Fatal("an item cannot wait for itself through its own feature's id")
	}
	if err := EditItem(b, "i2", ItemSpec{DependsOn: &[]string{short + "/i1"}}); err != nil {
		t.Fatalf("f-NNN/<item> names another feature's item: %v", err)
	}
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{fa.ID + "/i2", strings.Split(fb.ID, "-")[0] + "-" + strings.Split(fb.ID, "-")[1] + "/i2"}}); err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	if it := g.Item("i1"); strings.Join(it.DependsOn, ",") != "i2" || strings.Join(it.After, ",") != fa.ID+"/i2" {
		t.Fatalf("an own-feature ref is a dependency, another feature's is kept by full id: %+v", it)
	}
	if it := g.Item("i2"); strings.Join(it.After, ",") != fa.ID+"/i1" || len(it.DependsOn) != 0 {
		t.Fatalf("i2 waits for %s/i1: %+v", fa.ID, it)
	}
	for _, bad := range []string{short + "-wrong-slug/i1", short + "/i9", "f-099/i1"} {
		if err := EditItem(b, "i2", ItemSpec{DependsOn: &[]string{bad}}); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
	// A list without another feature's items clears them.
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{"i2"}}); err != nil {
		t.Fatal(err)
	}
	if g, _ := Load(b); len(g.Item("i1").After) != 0 {
		t.Errorf("--depends-on replaces both lists: %+v", g.Item("i1"))
	}
	// A loop across the two features is refused.
	if err := EditItem(a, "i1", ItemSpec{DependsOn: &[]string{fb.ID + "/i2"}}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Errorf("a loop across features must be refused: %v", err)
	}
	// An item another feature waits for is not removed: ids are reused.
	if err := RemoveItem(a, "i1"); err == nil || !strings.Contains(err.Error(), fb.ID+"/i2") {
		t.Errorf("removing an item another feature waits for must be refused: %v", err)
	}
}

func TestAfter_OtherRepositoryOrBaseIsRefused(t *testing.T) {
	_, b, _, _ := twoFeatures(t)
	_, other, _, err := Create(CreateOptions{Title: "Elsewhere", Repo: &Repo{Key: "github.com/org/other"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{other.ID + "/i1"}}); err == nil || !strings.Contains(err.Error(), "github.com/org/other") {
		t.Errorf("another repository's feature must be refused: %v", err)
	}
	_, devel, _, err := Create(CreateOptions{Title: "On develop", Repo: &Repo{Key: "github.com/org/app"}, Base: "develop"})
	if err != nil {
		t.Fatal(err)
	}
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{devel.ID + "/i1"}}); err == nil || !strings.Contains(err.Error(), "develop") {
		t.Errorf("a feature on another base must be refused: %v", err)
	}
}

// An item that waits for another feature's item is not ready until that
// item merged into the base branch, done or not; dispatch says what it
// waits for, then starts it on the base branch once the merge is recorded.
func TestAfter_HoldsUntilTheOtherItemMerged(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	a, b, fa, _ := twoFeatures(t)
	ref := fa.ID + "/i1"
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(b, "go"); err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	ready, s, err := Next(b, g)
	if err != nil || len(ready) != 1 || ready[0].ID != "i2" {
		t.Fatalf("i1 waits for %s: ready %v, %v", ref, ready, err)
	}
	if d := s.Delivery; d == nil || !strings.Contains(strings.Join(d.Lines, "\n"), "waits for "+ref+", another feature's, to merge into main") {
		t.Errorf("the delivery shape names the wait: %v", d)
	}

	// Done in its feature but not merged: still held.
	writeAttempt(t, a, "i1", 1, "complete", "done", "gate")
	acts, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	g, _ = Load(b)
	if fo.startedFor(g, "i1") != nil || !strings.Contains(actionText(acts), "i1: waits: "+ref+" has not merged into main") {
		t.Fatalf("a done, unmerged item holds its dependent, and dispatch says so:\n%s", actionText(acts))
	}

	// Its feature records the merge into main: the next dispatch starts i1
	// on main, never stacked on the other feature's branch.
	if _, err := Mutate(a, "test", func(f *Feature) (string, error) {
		f.Orca = &OrcaLink{Items: map[string]*OrcaItem{"i1": {Dispatch: "x", ItemBranch: ItemBranch{Base: "main", Merged: &MergeRecord{SHA: "m", Into: "main"}}}}}
		return "merged", nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	g, _ = Load(b)
	if st := fo.startedFor(g, "i1"); st == nil || flag(st, "--base-branch") != "main" {
		t.Fatalf("i1 starts on main once %s merged: %q", ref, fo.starts)
	}
}

// Another feature closed without dispatching after its merge never records
// it: this feature's dispatch reads the pull request itself.
func TestAfter_DispatchReadsTheOtherPullRequest(t *testing.T) {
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
	url := writePR(t, a, "i1", 1, "feat-a1", "main")
	fm.prStates[url] = "MERGED"
	acts, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	if g.AfterMerged[ref] == nil || fo.startedFor(g, "i1") == nil || !strings.Contains(actionText(acts), ref+" merged into main") {
		t.Fatalf("the merge read from its pull request frees i1: %+v\n%s", g.AfterMerged, actionText(acts))
	}
}

// What will not merge holds the item, with the reason; a feature that
// cannot be read holds it too, and does not fail this one.
func TestAfter_WhatWillNotMergeHoldsWithAReason(t *testing.T) {
	a, b, fa, _ := twoFeatures(t)
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{fa.ID + "/i1"}}); err != nil {
		t.Fatal(err)
	}
	if err := EditItem(b, "i2", ItemSpec{DependsOn: &[]string{fa.ID + "/i2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(b, "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := Mutate(a, "test", func(f *Feature) (string, error) {
		f.Item("i2").Decision = &Decision{Kind: "skip", Answer: "not now"}
		return "skipped", nil
	}); err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	ready, s, err := Next(b, g)
	if err != nil || len(ready) != 0 {
		t.Fatalf("a skipped item there does not count as met here: %v %v", ready, err)
	}
	if a := s.item("i2").After; len(a) != 1 || a[0].Met || !strings.Contains(a[0].Why, "skipped") {
		t.Errorf("status names why it waits: %+v", a)
	}
	if err := os.Remove(filepath.Join(a, FeatureFile)); err != nil {
		t.Fatal(err)
	}
	if _, s, err := Next(b, g); err != nil || s.item("i1").After[0].Met {
		t.Fatalf("an unreadable feature holds its dependents without failing this one: %v", err)
	}
}

// A plan with no after keeps the hash it had: confirmations made before
// this field existed stay valid.
func TestAfter_PlanHashUnchangedWithout(t *testing.T) {
	plan := []PlanItem{{ID: "i1", Title: "t", Type: "build", DependsOn: []string{"i0"}}}
	if planHash(plan) != hashBytes([]byte(`[{"id":"i1","title":"t","type":"build","depends_on":["i0"]}]`)) {
		t.Error("a plan without after must hash as before")
	}
}

// A loop closed by a local edit, through another item's after, is refused
// too.
func TestAfter_ALocalEditCannotCloseALoop(t *testing.T) {
	a, b, fa, fb := twoFeatures(t)
	if err := EditItem(a, "i1", ItemSpec{DependsOn: &[]string{fb.ID + "/i2"}}); err != nil {
		t.Fatal(err)
	}
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{fa.ID + "/i1"}}); err != nil {
		t.Fatal(err)
	}
	if err := EditItem(b, "i2", ItemSpec{DependsOn: &[]string{"i1"}}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("b/i2 → b/i1 → a/i1 → b/i2 must be refused: %v", err)
	}
}

// The claim holds the item as next does; a cancelled feature holds it with
// the reason; a pull request that cannot be read is said, not silent.
func TestAfter_ClaimCancelAndAFailedRead(t *testing.T) {
	fm := newFakeMultica(t)
	newFakeOrca(t)
	a, b, fa, fb := twoFeatures(t)
	ref := fa.ID + "/i1"
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(b, "go"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".bts", "specs", "recipes"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginClaim(ClaimRequest{FeatureID: fb.ID, ItemID: "i1", Root: root}); err == nil || !strings.Contains(err.Error(), "waits for "+ref) {
		t.Fatalf("the claim must hold i1 until %s merged: %v", ref, err)
	}

	writeAttempt(t, a, "i1", 1, "complete", "done", "gate")
	url := writePR(t, a, "i1", 1, "feat-a1", "main")
	fm.ghErr = map[string]error{url: os.ErrDeadlineExceeded}
	acts, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actionText(acts), "could not read "+ref+"'s pull request") {
		t.Errorf("a failed read must be said:\n%s", actionText(acts))
	}
	// A note alone changes nothing: dispatching again does not save.
	before, _ := Load(b)
	if _, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := Load(b); after.Rev != before.Rev {
		t.Errorf("a dispatch whose only news is a failed read must not save: rev %d -> %d", before.Rev, after.Rev)
	}

	if err := Close(a, "cancelled", "dropped"); err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	if _, s, _ := Next(b, g); !strings.Contains(s.item("i1").After[0].Why, "cancelled") {
		t.Errorf("a cancelled feature holds its dependents with the reason: %+v", s.item("i1").After)
	}
}

// Under max_active, status marks the ready items that wait for a slot as
// queued: an item held by another feature's item is not one of them.
func TestAfter_MaxActiveDoesNotQueueAHeldItem(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	_, b, fa, _ := twoFeatures(t)
	ref := fa.ID + "/i1"
	if err := EditItem(b, "i1", ItemSpec{DependsOn: &[]string{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(b, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(b, 1); err != nil {
		t.Fatal(err)
	}
	acts, err := DispatchOrca(b, OrcaDispatchOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := Load(b)
	if fo.startedFor(g, "i1") != nil || fo.startedFor(g, "i2") == nil || len(fo.starts) != 1 {
		t.Fatalf("only i2 starts; i1 waits for %s: %q\n%s", ref, fo.starts, actionText(acts))
	}
	s, err := Derive(b, g)
	if err != nil {
		t.Fatal(err)
	}
	if err := MarkQueued(b, g, s); err != nil {
		t.Fatal(err)
	}
	if w := s.item("i1").Waits; strings.Contains(w, "queued") {
		t.Fatalf("i1 waits for %s, not for a slot: %q", ref, w)
	}
}
