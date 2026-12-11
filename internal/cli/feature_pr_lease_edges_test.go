package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #214 item 4: the edges of feature pr's leased push (#169).

// A worktree whose reflog no longer reaches back to the head bts last
// pushed (expired, or pruned by gc) cannot show it held that head.  The
// refusal says so, rather than blaming another worktree, and names the
// way on.
func TestFeaturePRWithAnExpiredReflogSaysSo(t *testing.T) {
	bare, _, fid, wa := openedDoor(t)
	pushed := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door")
	gitT(t, wa, "fetch", "-q", "origin")
	gitT(t, wa, "rebase", "-q", "origin/master")
	gitT(t, wa, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	_, _, err := feature.OpenDraftPR(wa, fid, "i1")
	if err == nil {
		t.Fatal("with no reflog to show the worktree held the pushed head, the forced push must refuse")
	}
	if strings.Contains(err.Error(), "never held") {
		t.Errorf("an expired reflog does not show the worktree never held the head: %v", err)
	}
	if !strings.Contains(err.Error(), "cannot tell") || !strings.Contains(err.Error(), "reflog") || !strings.Contains(err.Error(), "--force-with-lease=me/NA-door:"+pushed[:7]) {
		t.Errorf("the refusal names the reflog and the leased push that goes on by hand: %v", err)
	}
	if got := gitT(t, bare, "rev-parse", "refs/heads/me/NA-door"); got != pushed {
		t.Fatalf("origin's branch is untouched: %s, was %s", got, pushed)
	}
	// The way on it names: the leased push by hand, then feature pr.
	gitT(t, wa, "push", "-q", "--force-with-lease=me/NA-door:"+pushed, "origin", "HEAD:me/NA-door")
	pr, _, err := feature.OpenDraftPR(wa, fid, "i1")
	if err != nil {
		t.Fatalf("after the leased push by hand, feature pr goes on: %v", err)
	}
	if head := gitT(t, wa, "rev-parse", "HEAD"); pr.HeadSHA != head {
		t.Fatalf("the record follows the pushed head: %s, want %s", pr.HeadSHA, head)
	}
}

// A worker that merged the base branch into its item branch, pushed, and
// later rebased the item onto the base: the item's commits now begin at
// the new base, so the fork bts records moves there.  The merged base
// commits are not the item's, and do not hold the fork where it was.
func TestFeaturePRMergeThenRebaseMovesTheFork(t *testing.T) {
	bare, main, fid, wa := openedDoor(t)
	gitT(t, wa, "fetch", "-q", "origin")
	gitT(t, wa, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-edit", "origin/master")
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
	dir, err := feature.Find(fid)
	if err != nil {
		t.Fatal(err)
	}
	var list []feature.RestackRecord
	if err := state.ReadJSON(filepath.Join(dir, feature.ItemsDir, "i1", "a1", feature.RestackFile), &list); err != nil {
		t.Fatalf("the pushed rebase is recorded: %v", err)
	}
	master := gitT(t, wa, "rev-parse", "origin/master")
	if last := list[len(list)-1]; last.NewFork != master {
		t.Fatalf("the item's commits begin at origin/master %s now, recorded fork %s", master[:7], last.NewFork)
	}
}
