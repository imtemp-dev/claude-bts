package feature

import (
	"strings"
	"testing"
)

// bts #141: a stacked item still building, with no pull request yet, is
// asked to restack once the item under it merges; a restarted worker for it
// then starts on the base branch, not the merged branch.
func TestDispatchOrca_RestacksAnItemWithNoPRAndRestartsItOnTheBase(t *testing.T) {
	fm := newFakeMultica(t) // its gh answers the pull request reads
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i2, 1, "", "", "") // building, no pull request

	fm.prStates[u1] = "MERGED"
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.sends) != 1 || flag(fo.sends[0], "--to") != "dispatch:"+f.Orca.Items[i2].Dispatch ||
		!strings.Contains(flag(fo.sends[0], "--body"), "bts feature restack "+f.ID+" "+i2) {
		t.Fatalf("i2's worker must be asked to restack though it has no pull request: %q", fo.sends)
	}

	writeAttempt(t, dir, i2, 1, "build", "cancelled", "")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if len(fo.starts) != 3 || flag(fo.starts[2], "--base-branch") != "main" {
		t.Fatalf("i2's restart must start on main: %q", fo.starts)
	}
	// bts #214 item 3: the record stays stacked, as under Multica: if Orca
	// gave the restart the old worktree, restack still runs there and
	// feature pr still checks for the merged item's old commits.
	if b := f.Orca.Items[i2]; b.BaseItem != i1 || b.Base != "b1" {
		t.Fatalf("i2's restart keeps its stacked record: %+v", b.ItemBranch)
	}
}

// bts #214 item 3: a stacked item cancelled before the item under it
// merged restarts on the base branch with its stacked record kept, and
// the worker that claims it there is not asked to restack.
func TestDispatchOrca_ARestartOnTheBaseIsNotAskedToRestack(t *testing.T) {
	fm := newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	if _, err := DispatchOrca(dir, opts); err != nil { // i2 stacks on b1
		t.Fatal(err)
	}
	writeAttempt(t, dir, i2, 1, "build", "cancelled", "") // cancelled before the merge
	fm.prStates[u1] = "MERGED"
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 3 || flag(fo.starts[2], "--base-branch") != "main" {
		t.Fatalf("i2's restart must start on main: %q", fo.starts)
	}
	if b := f.Orca.Items[i2]; b.BaseItem != i1 || b.RestackFor != i1 {
		t.Fatalf("the restart keeps its stacked record, with the restack settled: %+v", b.ItemBranch)
	}
	writeAttempt(t, dir, i2, 2, "", "", "") // the new worker claims, on main
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	if len(fo.sends) != 0 {
		t.Fatalf("a worker started on main is not asked to restack: %q", fo.sends)
	}
}

// bts #141: the same under Multica.
func TestDispatchMultica_RestacksAnItemWithNoPR(t *testing.T) {
	fm := newFakeMultica(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	_, _ = Confirm(dir, "go")
	_, _, _ = Publish(dir, "mgr", "wrk")
	_, _ = Dispatch(dir)
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	_, _ = Dispatch(dir) // i2 stacks on b1
	writeAttempt(t, dir, i2, 1, "", "", "")
	fm.prStates[u1] = "MERGED"
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	if c2 := fm.byItem(i2); len(c2.Comments) != 1 || !strings.Contains(c2.Comments[0], "bts feature restack") {
		t.Fatalf("i2 must be asked to restack though it has no pull request: %v", c2.Comments)
	}

	writeAttempt(t, dir, i2, 1, "build", "cancelled", "")
	if _, err := Dispatch(dir); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if b := f.Multica.Items[i2]; b.BaseItem != i1 {
		t.Fatalf("the record stays stacked, for a rerun that resumes the old worktree: %+v", b.ItemBranch)
	}
	if d := fm.byItem(i2).Description; strings.Contains(d, "--ref b1") || !strings.Contains(d, "main") {
		t.Fatalf("i2's brief must start it on main:\n%s", d)
	}
}
