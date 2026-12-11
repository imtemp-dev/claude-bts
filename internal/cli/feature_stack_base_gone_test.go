package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// stackedUnopened: i1's draft (https://github.com/org/app/pull/1) from
// worktree wa on me/NA-door, and i2 stacked on it in wb with one commit and
// a completed recipe, but no draft yet.
func stackedUnopened(t *testing.T) *stackFixture {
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
	commitFile(t, s.wb, "turn.txt", "turn\n")
	complete(t, s.wb, id2)
	return s
}

// mergeDoorOnGitHub squash-merges i1's branch into master and deletes it on
// origin, as GitHub does, without the record a dispatch writes.
func (s *stackFixture) mergeDoorOnGitHub(t *testing.T) {
	t.Helper()
	gitT(t, s.main, "fetch", "-q", "origin")
	gitT(t, s.main, "checkout", "-q", "master")
	gitT(t, s.main, "merge", "-q", "--squash", "origin/me/NA-door")
	gitT(t, s.main, "commit", "-q", "-m", "door (#1)")
	gitT(t, s.main, "push", "-q", "origin", "master")
	gitT(t, s.main, "push", "-q", "origin", "--delete", "me/NA-door")
	s.gh.mergedInto = map[string]string{"https://github.com/org/app/pull/1": "master"}
}

// bts #214 item 1: the item under merged on GitHub and its branch was
// deleted, before a dispatch recorded the merge.  bts feature pr no longer
// targets the deleted branch: it reads the merge from the pull request,
// asks for the restack the merge calls for, and the restack runs, so the
// draft opens against the base branch.
func TestStack_ParentMergedBeforeItsRecordOpensAgainstTheBase(t *testing.T) {
	s := stackedUnopened(t)
	s.mergeDoorOnGitHub(t)

	_, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), "bts feature restack "+s.fid+" "+s.i2) {
		t.Fatalf("want the restack the merge calls for, got %v (created %v)", err, s.gh.created)
	}
	if len(s.gh.created) != 1 {
		t.Fatalf("no draft against the deleted branch, created %v", s.gh.created)
	}
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("the restack must read the merge from the pull request: %v", err)
	}
	pr, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Base != "master" || len(s.gh.created) != 2 || !strings.Contains(s.gh.created[1], "--base master") {
		t.Fatalf("want i2's draft against master, got %+v, created %v", pr, s.gh.created)
	}
}

// The branch is gone but the pull request under did not merge into the
// base: bts feature pr refuses in plain words, and opens nothing.
func TestStack_ParentBranchGoneWithoutAMergeIsRefused(t *testing.T) {
	s := stackedUnopened(t)
	gitT(t, s.main, "push", "-q", "origin", "--delete", "me/NA-door")

	_, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), "me/NA-door") || !strings.Contains(err.Error(), "is gone from origin") {
		t.Fatalf("want a refusal naming the gone branch, got %v", err)
	}
	if len(s.gh.created) != 1 {
		t.Fatalf("no draft, created %v", s.gh.created)
	}
}
