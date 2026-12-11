package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// openedDoor: i1's draft open from worktree wa on me/NA-door, then a
// sibling's commit merged into master.
func openedDoor(t *testing.T) (bare, main, fid, wa string) {
	t.Helper()
	bare, main, fid, _, items, _ := prSetup(t)
	wa = worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wa, "door.txt", "door\n")
	complete(t, wa, id)
	if pr, _, err := feature.OpenDraftPR(wa, fid, items[0]); err != nil || pr.Branch != "me/NA-door" {
		t.Fatalf("open: %+v %v", pr, err)
	}
	gitT(t, main, "checkout", "-q", "master")
	commitFile(t, main, "sibling.txt", "sibling\n")
	gitT(t, main, "push", "-q", "origin", "master")
	return bare, main, fid, wa
}

// bts #169: after the worker rebases its item branch on the base branch,
// feature pr pushes it, leased on the head bts last pushed.
func TestFeaturePRPushesARebasedBranch(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	gitT(t, wa, "fetch", "-q", "origin")
	gitT(t, wa, "rebase", "-q", "origin/master")
	pr, created, err := feature.OpenDraftPR(wa, fid, "i1")
	if err != nil || created {
		t.Fatalf("a rebased branch must push to its open pull request: %+v %v %v", pr, created, err)
	}
	head := gitT(t, wa, "rev-parse", "HEAD")
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != head {
		t.Fatalf("origin's branch %s, the rebased head %s", got, head)
	}
	if pr.HeadSHA != head {
		t.Fatalf("the record's head %s, pushed %s", pr.HeadSHA, head)
	}
}

// bts #169: the lease refuses when origin's branch has commits bts did not
// push, and leaves them there.
func TestFeaturePRRefusesToOverwriteCommitsItDidNotPush(t *testing.T) {
	bare, main, fid, wa := openedDoor(t)
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, main, "worktree", "add", "-q", "-b", "other", other, "origin/me/NA-door")
	_ = os.WriteFile(filepath.Join(other, "theirs.txt"), []byte("theirs\n"), 0644)
	gitT(t, other, "add", "theirs.txt")
	gitT(t, other, "commit", "-q", "-m", "theirs")
	gitT(t, other, "push", "-q", "origin", "HEAD:refs/heads/me/NA-door")
	theirs := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")

	gitT(t, wa, "fetch", "-q", "origin")
	gitT(t, wa, "rebase", "-q", "origin/master")
	_, _, err := feature.OpenDraftPR(wa, fid, "i1")
	if err == nil || !strings.Contains(err.Error(), "did not push") {
		t.Fatalf("the push must refuse over commits bts did not push: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != theirs {
		t.Fatalf("origin's branch must keep their commit: %s, was %s", got, theirs)
	}
}

// bts #169: only a rebase is forced.  A branch that lost one of the pull
// request's commits (a reset, a copy from before another push) is refused
// and origin keeps them.
func TestFeaturePRForcesOnlyARebase(t *testing.T) {
	for name, rewrite := range map[string]func(t *testing.T, wa string){
		"reset": func(t *testing.T, wa string) {
			gitT(t, wa, "reset", "-q", "--hard", "HEAD~1")
			commitFile(t, wa, "other.txt", "other\n")
		},
		"other branch": func(t *testing.T, wa string) {
			gitT(t, wa, "switch", "-q", "-c", "elsewhere", "origin/master")
			commitFile(t, wa, "other.txt", "other\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			bare, _, fid, wa := openedDoor(t)
			pushed := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")
			gitT(t, wa, "fetch", "-q", "origin")
			rewrite(t, wa)
			if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err == nil || !strings.Contains(err.Error(), "not a rebase") || !strings.Contains(err.Error(), "add door.txt") {
				t.Fatalf("a branch without door's commit must refuse, naming it: %v", err)
			}
			if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != pushed {
				t.Fatalf("the pull request's branch must be untouched: %s, was %s", got, pushed)
			}
		})
	}
}

// bts #169: a rebase that resolved a conflict, pushed from a fix-forward's
// fresh worktree still on its agent/ branch, is a rebase.
func TestFeaturePRForcesAConflictedRebaseFromAnotherWorktree(t *testing.T) {
	bare, main, fid, _ := openedDoor(t)
	gitT(t, main, "checkout", "-q", "master")
	commitFile(t, main, "door.txt", "door on master\n")
	gitT(t, main, "push", "-q", "origin", "master")
	wc := worktree(t, main, "agent/bts-worker/ccc", "origin/me/NA-door")
	id, err := createFeatureRecipe(wc, fid, "i1", "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wc, "fix.txt", "fix\n")
	complete(t, wc, id)
	gitT(t, wc, "fetch", "-q", "origin")
	if out, err := exec.Command("git", "-C", wc, "rebase", "origin/master").CombinedOutput(); err == nil {
		t.Fatalf("the rebase must conflict on door.txt:\n%s", out)
	}
	_ = os.WriteFile(filepath.Join(wc, "door.txt"), []byte("door, merged\n"), 0644)
	gitT(t, wc, "add", "door.txt")
	gitT(t, wc, "-c", "core.editor=true", "rebase", "--continue")
	if _, _, err := feature.OpenDraftPR(wc, fid, "i1"); err != nil {
		t.Fatalf("a conflicted rebase is a rebase: %v", err)
	}
	if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wc, "rev-parse", "HEAD"); got != head {
		t.Fatalf("origin's branch %s, the rebased head %s", got, head)
	}
}

// bts #169: a rebase bts pushed moves the fork a later restack replays
// from, so the restack after the item underneath merges carries only the
// item's own commits.
func TestRestackAfterAPushedRebaseReplaysOnlyTheItem(t *testing.T) {
	s := stackedPair(t)
	commitFile(t, s.wa, "door.txt", "door, reviewed\n")
	if _, _, err := feature.OpenDraftPR(s.wa, s.fid, s.i1); err != nil {
		t.Fatal(err)
	}
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "origin/me/NA-door")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("the rebase onto i1's reviewed branch: %v", err)
	}
	s.mergeDoor(t)
	gitT(t, s.main, "checkout", "-q", "master")
	commitFile(t, s.main, "door.txt", "door, later\n")
	gitT(t, s.main, "push", "-q", "origin", "master")
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if got := s.remoteLog(t); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Fatalf("only i2's commits are left on master, got:\n%s", got)
	}
}

// bts #169: a push whose pull request did not open is leased on too, so a
// rebase before the retry still pushes.
func TestFeaturePRPushesARebaseAfterAFailedCreate(t *testing.T) {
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
	pr, created, err := feature.OpenDraftPR(wa, fid, items[0])
	if err != nil || !created {
		t.Fatalf("the retry pushes the rebased branch and opens the draft: %+v %v %v", pr, created, err)
	}
	if got, head := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"), gitT(t, wa, "rev-parse", "HEAD"); got != head {
		t.Fatalf("origin's branch %s, the rebased head %s", got, head)
	}
}

// bts #169: a worktree that never held the head bts last pushed (another
// attempt amended and pushed from elsewhere) cannot force over it, even
// when its commits look like copies of the amended ones.
func TestFeaturePRRefusesAStaleWorktree(t *testing.T) {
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
	if _, _, err := feature.OpenDraftPR(wa, fid, "i1"); err == nil || !strings.Contains(err.Error(), "never held") {
		t.Fatalf("the stale worktree must refuse: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != amended {
		t.Fatalf("the amended commit must stay on origin: %s, was %s", got, amended)
	}
}
