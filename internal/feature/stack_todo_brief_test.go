package feature

import (
	"strings"
	"testing"
)

// todoStacked: i2 stacked on i1's branch b1 and set to todo, with no
// attempt, and i1's pull request merged into main.
func todoStacked(t *testing.T) (fm *fakeMultica, dir, i1, i2 string, c2 *fakeIssue) {
	t.Helper()
	fm = newFakeMultica(t)
	dir, _ = newFeature(t)
	i1, _ = AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ = AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	_, _ = Confirm(dir, "go")
	_, _, _ = Publish(dir, "mgr", "wrk")
	_, _ = Dispatch(dir)
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	_, _ = Dispatch(dir) // i2 stacks on b1, todo, no attempt
	c2 = fm.byItem(i2)
	if c2.Status != "todo" || !strings.Contains(c2.Description, "--ref b1") {
		t.Fatalf("the fixture's i2 is todo on b1: %s\n%s", c2.Status, c2.Description)
	}
	fm.prStates[u1] = "MERGED"
	return fm, dir, i1, i2, c2
}

// bts #214 item 2: an item stacked on another and set to todo, which no
// worker has begun when the item under merges, kept a brief naming the
// merged branch: it was planned, not claimable, so neither dispatch case
// rewrote it.  Its brief now names the base branch, once, even with its
// run queued (moving it to todo started it).  The record stays stacked,
// so a run already on the old brief can still restack and feature pr
// still checks; with a run active, the restack ask stays open for it.
func TestDispatchMultica_ATodoItemNotBegunMovesToTheBase(t *testing.T) {
	fm, dir, i1, i2, c2 := todoStacked(t)
	fm.active = map[string]int{c2.ID: 1}
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	if d := fm.byItem(i2).Description; strings.Contains(d, "--ref b1") || !strings.Contains(d, "--ref main") {
		t.Fatalf("i2's brief must start it on main once i1 merged:\n%s", d)
	}
	f, _ := Load(dir)
	if b := f.Multica.Items[i2]; b.BaseItem != i1 || b.RestackFor != "" {
		t.Fatalf("the record stays stacked, and with a run active the restack ask stays open: %+v", b.ItemBranch)
	}

	updates := func() int {
		n := 0
		for _, c := range fm.calls {
			if strings.HasPrefix(c, "issue update "+c2.ID) {
				n++
			}
		}
		return n
	}
	before := updates()
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	if after := updates(); after != before {
		t.Fatalf("the brief is rewritten once, not on every dispatch: %d updates, then %d", before, after)
	}
}

// With no run active when the brief moves, no worker can have begun on the
// old base: the worker that then claims on main is not asked to restack.
func TestDispatchMultica_AWorkerStartedOnTheBaseIsNotAskedToRestack(t *testing.T) {
	fm, dir, i1, i2, c2 := todoStacked(t)
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if b := f.Multica.Items[i2]; b.BaseItem != i1 || b.RestackFor != i1 {
		t.Fatalf("the record stays stacked, with the restack settled: %+v", b.ItemBranch)
	}
	writeAttempt(t, dir, i2, 1, "", "", "") // its worker claims, on main
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	if cs := fm.byItem(i2).Comments; len(cs) != 0 {
		t.Fatalf("a worker started on main is not asked to restack (issue %s): %v", c2.Key, cs)
	}
}
