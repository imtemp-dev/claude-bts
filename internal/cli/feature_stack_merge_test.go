package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// buildingOnDoor: i1's draft open on me/NA-door; i2 stacked on it in wb
// with commits turn-x and turn-y, its recipe complete, no pull request yet.
func buildingOnDoor(t *testing.T) *stackFixture {
	t.Helper()
	bare, main, fid, dir, items, gh := prSetup(t)
	s := &stackFixture{bare: bare, main: main, fid: fid, dir: dir, i1: items[0], i2: items[1], gh: gh}
	s.wa = worktree(t, main, "agent/bts-worker/aaa", "master")
	id1, err := createFeatureRecipe(s.wa, fid, s.i1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wa, "door.txt", "door\n")
	complete(t, s.wa, id1)
	if _, _, err := feature.OpenDraftPR(s.wa, fid, s.i1); err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Mutate(dir, "test", func(f *feature.Feature) (string, error) {
		f.Multica = &feature.MulticaLink{Items: map[string]*feature.MulticaItem{
			s.i1: {Issue: "x1"}, s.i2: {Issue: "x2", ItemBranch: feature.ItemBranch{Base: "me/NA-door", BaseItem: s.i1}},
		}}
		return "stack", nil
	}); err != nil {
		t.Fatal(err)
	}
	gitT(t, main, "fetch", "-q", "origin")
	s.wb = worktree(t, main, "agent/bts-worker/bbb", "origin/me/NA-door")
	id2, err := createFeatureRecipe(s.wb, fid, s.i2, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wb, "turn-x.txt", "x\n")
	commitFile(t, s.wb, "turn-y.txt", "y\n")
	complete(t, s.wb, id2)
	return s
}

// bts #148: once the item under it merged, a stacked item's draft opens
// against the feature's base branch, not the merged branch.
func TestFeaturePRAfterTheParentMergedTargetsTheBase(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "--onto", "origin/master", "origin/me/NA-door")
	pr, created, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil || !created || pr.Base != "master" {
		t.Fatalf("i2's draft must target master: %+v %v %v", pr, created, err)
	}
	if !strings.Contains(s.gh.created[len(s.gh.created)-1], "--base master") {
		t.Fatalf("gh pr create: %v", s.gh.created)
	}
}

// bts #148: a branch still holding the merged item's commits is not opened
// against the base branch, where they would show again; it says to restack.
func TestFeaturePRAfterTheParentMergedAsksForARestack(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "bts feature restack") {
		t.Fatalf("an unrestacked branch must refuse and name the restack: %v", err)
	}
	if len(s.gh.created) != 1 {
		t.Fatalf("no draft must open: %v", s.gh.created)
	}
}

// bts #141: restack moves a stacked item with no pull request yet onto the
// base branch, in the worktree only, and its draft then opens on master
// with only its own commits.
func TestRestackWithoutAPR(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	rs, err := feature.Restack(s.wb, s.fid, s.i2)
	if err != nil {
		t.Fatalf("restack with no pull request: %v", err)
	}
	if rs.ToRef != "master" || len(s.gh.edits) != 0 {
		t.Fatalf("restack record %+v, gh edits %v", rs, s.gh.edits)
	}
	if got := gitT(t, s.wb, "log", "--format=%s", "origin/master..HEAD"); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("only i2's commits are left on master, got:\n%s", got)
	}
	if out := gitT(t, s.bare, "branch", "--list", "me/NA-turn"); out != "" {
		t.Fatalf("restack without a pull request pushes nothing: %s", out)
	}
	ad := filepath.Join(s.dir, feature.ItemsDir, s.i2, "a1")
	var list []feature.RestackRecord
	if err := state.ReadJSON(filepath.Join(ad, feature.RestackFile), &list); err != nil || len(list) != 1 {
		t.Fatalf("the restack must be recorded: %+v %v", list, err)
	}
	pr, created, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil || !created || pr.Base != "master" {
		t.Fatalf("i2's draft after the restack: %+v %v %v", pr, created, err)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master..me/NA-turn"); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("the pushed branch carries only i2's commits:\n%s", got)
	}
}

// bts #141: restack with no pull request still refuses before the item
// under it merged, and on a dirty worktree.
func TestRestackWithoutAPRRefuses(t *testing.T) {
	s := buildingOnDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "has not merged") {
		t.Fatalf("before the merge: %v", err)
	}
	s.mergeDoor(t)
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	gitT(t, s.wb, "reset", "-q", "HEAD~1")
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("a dirty worktree: %v", err)
	}
}

// bts #141: restack of a branch already moved off the merged item (by
// hand) is a no-op that succeeds, records nothing and changes nothing.
func TestRestackWithoutAPRAlreadyMoved(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "--onto", "origin/master", "origin/me/NA-door")
	head := gitT(t, s.wb, "rev-parse", "HEAD")
	rs, err := feature.Restack(s.wb, s.fid, s.i2)
	if err != nil || !rs.Noop {
		t.Fatalf("an already moved branch is a no-op: %+v %v", rs, err)
	}
	if got := gitT(t, s.wb, "rev-parse", "HEAD"); got != head {
		t.Fatalf("the branch must be unchanged: %s, was %s", got, head)
	}
	var list []feature.RestackRecord
	if err := state.ReadJSON(filepath.Join(s.dir, feature.ItemsDir, s.i2, "a1", feature.RestackFile), &list); err == nil && len(list) > 0 {
		t.Fatalf("a no-op records nothing: %+v", list)
	}
}

// bts #141: the item's own start decides where its commits begin when the
// head the item under it pushed is no longer on this branch's line (that
// item was itself restacked and rewritten).
func TestRestackWithoutAPRAfterTheParentWasRewritten(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	other := gitT(t, s.main, "commit-tree", "-p", "HEAD", "-m", "rewritten door", "HEAD^{tree}")
	ad := filepath.Join(s.dir, feature.ItemsDir, s.i1, "a1")
	var pr feature.PRRecord
	_ = state.ReadJSON(filepath.Join(ad, feature.PRFile), &pr)
	pr.HeadSHA = other
	_ = state.WriteJSON(filepath.Join(ad, feature.PRFile), &pr)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if got := gitT(t, s.wb, "log", "--format=%s", "origin/master..HEAD"); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("only i2's commits are left on master, got:\n%s", got)
	}
}

// bts #141 and #148: when origin cannot be fetched, restack and feature pr
// refuse rather than judge from a stale origin/master.
func TestStackAfterMergeRefusesWithoutAFetch(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	head := gitT(t, s.wb, "rev-parse", "HEAD")
	gitT(t, s.wb, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil {
		t.Fatal("restack must refuse without a fetch")
	}
	if got := gitT(t, s.wb, "rev-parse", "HEAD"); got != head {
		t.Fatalf("the branch must be unchanged: %s, was %s", got, head)
	}
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "cannot tell") {
		t.Fatalf("feature pr must refuse without a fetch: %v", err)
	}
}

// bts #141: a fix-forward with no pull request yet restacks every
// attempt's commits, not only its own.
func TestRestackWithoutAPRKeepsEveryAttempt(t *testing.T) {
	s := buildingOnDoor(t)
	idFix, err := createFeatureRecipe(s.wb, s.fid, s.i2, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	complete(t, s.wb, idFix)
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if got := gitT(t, s.wb, "log", "--format=%s", "origin/master..HEAD"); got != "add turn-z.txt\nadd turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("every attempt's commits must stay, got:\n%s", got)
	}
}

// bts #148: a fix-forward after a restack with no pull request opens its
// draft on master with every attempt's commits; the guard does not ask for
// a second restack.
func TestFeaturePRAfterARestackThenAFixForward(t *testing.T) {
	s := buildingOnDoor(t)
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	idFix, err := createFeatureRecipe(s.wb, s.fid, s.i2, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	complete(t, s.wb, idFix)
	pr, created, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil || !created || pr.Base != "master" {
		t.Fatalf("the draft after the fix-forward: %+v %v %v", pr, created, err)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master..me/NA-turn"); got != "add turn-z.txt\nadd turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("the pushed branch:\n%s", got)
	}
}

// bts #141 with #169: a push whose draft did not open, then a restack with
// no pull request, then feature pr: the restacked branch is a rebase of the
// pushed one and opens on master.
func TestFeaturePRAfterAFailedCreateAndARestack(t *testing.T) {
	s := buildingOnDoor(t)
	s.gh.failCreates = 1
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil {
		t.Fatal("the failed pr create must be reported")
	}
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	pr, created, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil || !created || pr.Base != "master" {
		t.Fatalf("feature pr after the restack: %+v %v %v", pr, created, err)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master..me/NA-turn"); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("the pushed branch:\n%s", got)
	}
}

// bts #141 with #169: a fix-forward's rebase pushed before its draft opened
// records the item's fork over every attempt, so the restack after the
// merge keeps the earlier attempt's commits.
func TestRestackAfterAFixForwardsPushedRebase(t *testing.T) {
	s := buildingOnDoor(t)
	idFix, err := createFeatureRecipe(s.wb, s.fid, s.i2, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	complete(t, s.wb, idFix)
	s.gh.failCreates = 1
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil {
		t.Fatal("the failed pr create must be reported")
	}
	commitFile(t, s.wa, "door2.txt", "door2\n")
	gitT(t, s.wa, "push", "-q", "origin", "HEAD:refs/heads/me/NA-door")
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "origin/me/NA-door")
	s.gh.failCreates = 1
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("the rebased push goes through and the create fails again: %v", err)
	}
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if got := gitT(t, s.wb, "log", "--format=%s", "origin/master..HEAD"); got != "add turn-z.txt\nadd turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("every attempt's commits must stay, got:\n%s", got)
	}
}
