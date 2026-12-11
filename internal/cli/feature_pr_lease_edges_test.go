package cli

import (
	"os"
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
