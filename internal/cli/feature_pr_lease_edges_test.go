package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #214 item 4: the edges of feature pr's leased push (#169).

// expireReflog drops every reflog entry of the worktree, as git gc does
// to old ones.
func expireReflog(t *testing.T, wt string) {
	t.Helper()
	gitT(t, wt, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	if out := gitT(t, wt, "reflog"); out != "" {
		t.Fatalf("the reflog must be empty:\n%s", out)
	}
}

// restacks reads the item's recorded rebases in attempt a<n>.
func restacks(t *testing.T, fid string, n int) []feature.RestackRecord {
	t.Helper()
	dir, err := feature.Find(fid)
	if err != nil {
		t.Fatal(err)
	}
	var list []feature.RestackRecord
	_ = state.ReadJSON(filepath.Join(dir, feature.ItemsDir, "i1", "a"+string(rune('0'+n)), feature.RestackFile), &list)
	return list
}

// The worktree whose attempt recorded the pushed head pushed it, whatever
// its reflog still holds: an expired reflog does not refuse the rebase,
// and the fork moves.
func TestFeaturePRWithAnExpiredReflogPushesFromTheWorktreeThatPushed(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	gitT(t, wa, "fetch", "-q", "origin")
	gitT(t, wa, "rebase", "-q", "origin/master")
	expireReflog(t, wa)
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("bts's records show this worktree pushed the head; the rebase pushes: %v", err)
	}
	if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
		t.Fatalf("origin's branch %s, the rebased head %s", got, head)
	}
	list := restacks(t, fid, 1)
	if master := gitT(t, wa, "rev-parse", "origin/master"); len(list) == 0 || list[len(list)-1].NewFork != master {
		t.Fatalf("the rebase moved the item onto origin/master %s: %+v", master[:7], list)
	}
}

// A worktree that never held the head another attempt pushed is refused
// with its reflog gone too: the record names where that head was pushed.
func TestFeaturePRRefusesAStaleWorktreeWithAnExpiredReflog(t *testing.T) {
	bare, main, fid, wa := openedDoor(t)
	wc := worktree(t, main, "agent/bts-worker/ccc", "origin/me/NA-door")
	id, err := createFeatureRecipe(wc, fid, "i1", "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wc, "fix.txt"), []byte("fix\n"), 0644)
	gitT(t, wc, "add", "fix.txt")
	gitT(t, wc, "commit", "-q", "--amend", "--no-edit")
	complete(t, wc, id)
	if _, _, err := feature.OpenDraftPR(wc, fid, "i1"); err != nil {
		t.Fatalf("the amend from its own worktree: %v", err)
	}
	amended := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")

	id3, err := createFeatureRecipe(wa, fid, "i1", "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wa, "late.txt", "late\n")
	complete(t, wa, id3)
	expireReflog(t, wa)
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err == nil || !strings.Contains(err.Error(), "never held") {
		t.Fatalf("the stale worktree must refuse: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != amended {
		t.Fatalf("the amended commit must stay on origin: %s, was %s", got, amended)
	}
}

// A worker that merged the base branch into its item branch, pushed, and
// later rebased the item onto the base: the item's commits now begin at
// the new base, so the fork bts records moves there.  The merged base
// commits are not the item's, and do not hold the fork where it was,
// whichever side of the merge they are on.
func TestFeaturePRMergeThenRebaseMovesTheFork(t *testing.T) {
	for name, merge := range map[string]func(t *testing.T, wa string){
		"base into the item": func(t *testing.T, wa string) {
			gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-edit", "origin/master")
		},
		"item into the base": func(t *testing.T, wa string) {
			item := gitT(t, wa, "rev-parse", "HEAD")
			gitT(t, wa, "reset", "-q", "--hard", "origin/master")
			gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-ff", "--no-edit", item)
		},
	} {
		t.Run(name, func(t *testing.T) {
			bare, main, fid, wa := openedDoor(t)
			gitT(t, wa, "fetch", "-q", "origin")
			merge(t, wa)
			if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
				t.Fatalf("the merge pushes as a fast-forward: %v", err)
			}
			gitT(t, main, "checkout", "-q", "master")
			commitFile(t, main, "later.txt", "later\n")
			gitT(t, main, "push", "-q", "origin", "master")
			gitT(t, wa, "fetch", "-q", "origin")
			gitT(t, wa, "rebase", "-q", "origin/master")
			if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
				t.Fatalf("the rebase after the merge is a rebase: %v", err)
			}
			if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
				t.Fatalf("origin's branch %s, the rebased head %s", got, head)
			}
			list := restacks(t, fid, 1)
			if master := gitT(t, wa, "rev-parse", "origin/master"); len(list) == 0 || list[len(list)-1].NewFork != master {
				t.Fatalf("the item's commits begin at origin/master %s now: %+v", master[:7], list)
			}
		})
	}
}

// A second worktree holding the same attempt's recipe (a fix-forward's
// restored copy, a tracked .bts/specs) did not push the head the record
// holds: the record names the worktree that did, so the stale one is
// refused and the amend stays.
func TestFeaturePRRefusesTheSameAttemptFromAnotherWorktree(t *testing.T) {
	bare, main, fid, wa := openedDoor(t)
	gitT(t, main, "fetch", "-q", "origin")
	wx := worktree(t, main, "agent/bts-worker/xxx", "origin/me/NA-door")
	if out, err := exec.Command("cp", "-R", filepath.Join(wa, ".bts", "specs", "recipes")+"/.", filepath.Join(wx, ".bts", "specs", "recipes")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(wa, "door.txt"), []byte("door, amended\n"), 0644)
	gitT(t, wa, "add", "door.txt")
	gitT(t, wa, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("the amend from wa: %v", err)
	}
	amended := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")
	commitFile(t, wx, "late.txt", "late\n")
	if _, _, err := feature.OpenDraftPR(wx, fid, "i1"); err == nil || !strings.Contains(err.Error(), "never held") {
		t.Fatalf("the worktree that did not push the amend must refuse: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != amended {
		t.Fatalf("the amend stays on origin: %s, was %s", got, amended)
	}
}

// The other way round: the copy pushes an amend first (its reflog held
// the opened head), and the worktree the claim names never held that
// amend.  Only the record's PushedFrom tells them apart.
func TestFeaturePRRefusesTheClaimsWorktreeAfterTheCopyPushed(t *testing.T) {
	bare, main, fid, wa := openedDoor(t)
	gitT(t, main, "fetch", "-q", "origin")
	wx := worktree(t, main, "agent/bts-worker/xxx", "origin/me/NA-door")
	if out, err := exec.Command("cp", "-R", filepath.Join(wa, ".bts", "specs", "recipes")+"/.", filepath.Join(wx, ".bts", "specs", "recipes")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(wx, "door.txt"), []byte("door, amended in wx\n"), 0644)
	gitT(t, wx, "add", "door.txt")
	gitT(t, wx, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(wx, fid, "i1"); err != nil {
		t.Fatalf("wx held the opened head (its reflog), so its amend pushes: %v", err)
	}
	amended := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")
	_ = os.WriteFile(filepath.Join(wa, "door.txt"), []byte("door, amended in wa\n"), 0644)
	gitT(t, wa, "add", "door.txt")
	gitT(t, wa, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err == nil || !strings.Contains(err.Error(), "never held") {
		t.Fatalf("wa never held wx's amend, so it must refuse: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != amended {
		t.Fatalf("wx's amend stays on origin: %s, was %s", got, amended)
	}
}

// The base merged in and rebased onto by URL leaves origin/<base> stale;
// pushItem fetches it, so the merged base commits are known as the base's
// and the fork moves.
func TestFeaturePRFetchesTheBaseBeforeReadingTheFork(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	other := filepath.Join(t.TempDir(), "other")
	if out, err := exec.Command("git", "clone", "-q", bare, other).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	commitFile(t, other, "ext1.txt", "ext1\n")
	gitT(t, other, "push", "-q", "origin", "master")
	stale := gitT(t, wa, "rev-parse", "refs/remotes/origin/master")
	gitT(t, wa, "fetch", "-q", bare, "master")
	gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-edit", "FETCH_HEAD")
	if got := gitT(t, wa, "rev-parse", "refs/remotes/origin/master"); got != stale {
		t.Fatal("setup: the tracking ref must stay stale")
	}
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("the merge push: %v", err)
	}
	commitFile(t, other, "ext2.txt", "ext2\n")
	gitT(t, other, "push", "-q", "origin", "master")
	gitT(t, wa, "fetch", "-q", bare, "master")
	gitT(t, wa, "rebase", "-q", "FETCH_HEAD")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("the rebase push: %v", err)
	}
	master := gitT(t, bare, "rev-parse", "refs/heads/master")
	if list := restacks(t, fid, 1); len(list) == 0 || list[len(list)-1].NewFork != master {
		t.Fatalf("the fork moves to master %s: %+v", master[:7], list)
	}
}

// A restack whose retarget failed in one worktree, retried from another
// attempt's worktree, copies the record without a push there: a later
// feature pr from that worktree does not count as having pushed it.
func TestFeaturePRAfterARetargetRetryFromAnotherWorktree(t *testing.T) {
	s := stackedPair(t)
	gitT(t, s.main, "fetch", "-q", "origin")
	wc := worktree(t, s.main, "agent/bts-worker/ccc", "origin/me/NA-turn")
	s.mergeDoor(t)
	s.gh.failEdits = 1
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil {
		t.Fatal("the failed retarget is reported")
	}
	idFix, err := createFeatureRecipe(wc, s.fid, s.i2, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wc, "turn-z.txt", "z\n")
	complete(t, wc, idFix)
	_, _ = feature.Restack(wc, s.fid, s.i2)
	before := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn")
	if _, _, err := feature.OpenDraftPR(wc, s.fid, s.i2); err == nil {
		t.Fatal("wc never held the restacked head, so the push must refuse")
	}
	if got := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn"); got != before {
		t.Fatalf("the restacked branch stays: %s, was %s", got, before)
	}
	if strings.Contains(s.remoteLog(t), "add door.txt") {
		t.Fatalf("the restack is not undone:\n%s", s.remoteLog(t))
	}
}

// After the item was merged into the base (the base as first parent), an
// amend keeps the item's commits from before the merge, so the fork does
// not move, and a rewrite that drops one is refused.
func TestFeaturePRItemIntoBaseThenAmend(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	gitT(t, wa, "fetch", "-q", "origin")
	item := gitT(t, wa, "rev-parse", "HEAD")
	gitT(t, wa, "reset", "-q", "--hard", "origin/master")
	gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-ff", "--no-edit", item)
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("the merge pushes as a fast-forward: %v", err)
	}
	commitFile(t, wa, "frame.txt", "frame\n")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("a commit after the merge: %v", err)
	}
	_ = os.WriteFile(filepath.Join(wa, "frame.txt"), []byte("frame, fixed\n"), 0644)
	gitT(t, wa, "add", "frame.txt")
	gitT(t, wa, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("the amend: %v", err)
	}
	if list := restacks(t, fid, 1); len(list) != 0 {
		t.Fatalf("the amend keeps door's commit, so the fork stays: %+v", list)
	}
	frame := gitT(t, wa, "rev-parse", "HEAD")
	before := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")
	gitT(t, wa, "reset", "-q", "--hard", "origin/master")
	gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "cherry-pick", frame)
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err == nil || !strings.Contains(err.Error(), "add door.txt") {
		t.Fatalf("a rewrite without door's commit must refuse, naming it: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != before {
		t.Fatalf("origin keeps door's commit: %s, was %s", got, before)
	}
}

// A stacked item merged into its updated parent (the parent's branch as
// first parent), then amended, keeps every one of its commits through the
// restack after the parent merges.
func TestRestackAfterAStackedItemIntoBaseAndAnAmend(t *testing.T) {
	s := stackedPair(t)
	commitFile(t, s.wa, "door2.txt", "door, reviewed\n")
	if _, _, err := feature.OpenDraftPR(s.wa, s.fid, s.i1); err != nil {
		t.Fatal(err)
	}
	gitT(t, s.wb, "fetch", "-q", "origin")
	item := gitT(t, s.wb, "rev-parse", "HEAD")
	gitT(t, s.wb, "reset", "-q", "--hard", "origin/me/NA-door")
	gitT(t, s.wb, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-ff", "--no-edit", item)
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("the merge push: %v", err)
	}
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(s.wb, "turn-z.txt"), []byte("z, fixed\n"), 0644)
	gitT(t, s.wb, "add", "turn-z.txt")
	gitT(t, s.wb, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("the amend: %v", err)
	}
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	files := gitT(t, s.bare, "ls-tree", "--name-only", "me/NA-turn")
	for _, f := range []string{"turn-x.txt", "turn-y.txt", "turn-z.txt"} {
		if !strings.Contains(files, f) {
			t.Errorf("the restack keeps %s:\n%s", f, files)
		}
	}
}

// A fix-forward in the worktree that opened the pull request, and a push
// after a failed create, both pushed from here: an expired reflog does not
// refuse their rebase.
func TestFeaturePRExpiredReflogSameWorktreeFixForwardAndFailedCreate(t *testing.T) {
	t.Run("fix-forward", func(t *testing.T) {
		bare, _, fid, wa := openedDoor(t)
		id, err := createFeatureRecipe(wa, fid, "i1", "fix", "")
		if err != nil {
			t.Fatal(err)
		}
		commitFile(t, wa, "fix.txt", "fix\n")
		complete(t, wa, id)
		gitT(t, wa, "fetch", "-q", "origin")
		gitT(t, wa, "rebase", "-q", "origin/master")
		expireReflog(t, wa)
		if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
			t.Fatalf("the fix-forward's rebase pushes: %v", err)
		}
		if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
			t.Fatalf("origin %s, head %s", got, head)
		}
	})
	t.Run("failed create", func(t *testing.T) {
		bare, main, fid, _, items, gh := prSetup(t)
		wa := worktree(t, main, "agent/bts-worker/aaa", "master")
		id, err := createFeatureRecipe(wa, fid, items[0], "", "")
		if err != nil {
			t.Fatal(err)
		}
		commitFile(t, wa, "door.txt", "door\n")
		complete(t, wa, id)
		gh.failCreates = 1
		if _, _, err := feature.OpenDraftPR(wa, fid, items[0]); err == nil {
			t.Fatal("the failed pr create must be reported")
		}
		gitT(t, main, "checkout", "-q", "master")
		commitFile(t, main, "sibling.txt", "sibling\n")
		gitT(t, main, "push", "-q", "origin", "master")
		gitT(t, wa, "fetch", "-q", "origin")
		gitT(t, wa, "rebase", "-q", "origin/master")
		expireReflog(t, wa)
		if _, _, err := feature.OpenDraftPR(wa, fid, items[0]); err != nil {
			t.Fatalf("the rebase after a failed create pushes: %v", err)
		}
		if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
			t.Fatalf("origin %s, head %s", got, head)
		}
	})
}

// An amend of the item's last commit keeps the item's earlier commits, so
// the fork stays where it was and no rebase is recorded.
func TestFeaturePRAmendKeepsTheFork(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	commitFile(t, wa, "frame.txt", "frame\n")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("a second commit pushes as a fast-forward: %v", err)
	}
	_ = os.WriteFile(filepath.Join(wa, "frame.txt"), []byte("frame, fixed\n"), 0644)
	gitT(t, wa, "add", "frame.txt")
	gitT(t, wa, "commit", "-q", "--amend", "--no-edit")
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err != nil {
		t.Fatalf("an amend of the last commit is a rebase: %v", err)
	}
	if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
		t.Fatalf("origin's branch %s, the amended head %s", got, head)
	}
	if list := restacks(t, fid, 1); len(list) != 0 {
		t.Fatalf("the fork did not move, so no rebase is recorded: %+v", list)
	}
}
