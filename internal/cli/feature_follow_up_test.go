package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #305: once an item's pull request merged, bts feature pr refused any
// further change, and a worker opened a follow-up pull request by hand,
// which the feature never saw.  --follow-up opens it from a new branch off
// the base branch, records the merged one inside it, and keeps the item's
// merge visible to dispatch and to the items stacked on it.

func followUp(root, fid, item string) (*feature.PRRecord, bool, error) {
	return feature.OpenDraftPRWith(root, fid, item, feature.PROptions{FollowUp: true})
}

// mergedDoor: i1 done in wa with its draft (#1, me/NA-door), squash-merged
// into master; GitHub says MERGED.  No dispatch has recorded the merge.
func mergedDoor(t *testing.T) (s *stackFixture, url string) {
	t.Helper()
	bare, main, fid, dir, items, gh := prSetup(t)
	s = &stackFixture{bare: bare, main: main, fid: fid, dir: dir, i1: items[0], i2: items[1], gh: gh}
	s.wa = worktree(t, main, "agent/bts-worker/aaa", "master")
	id1, err := createFeatureRecipe(s.wa, fid, s.i1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wa, "door.txt", "door\n")
	commitFile(t, s.wa, "door2.txt", "door2\n")
	complete(t, s.wa, id1)
	pr, _, err := feature.OpenDraftPR(s.wa, fid, s.i1)
	if err != nil {
		t.Fatal(err)
	}
	url = pr.URL
	gitT(t, main, "fetch", "-q", "origin")
	gitT(t, main, "checkout", "-q", "master")
	gitT(t, main, "merge", "-q", "--squash", "origin/me/NA-door")
	gitT(t, main, "commit", "-q", "-m", "door (#1)")
	gitT(t, main, "push", "-q", "origin", "master")
	gh.mergedInto = map[string]string{url: "master"}
	return s, url
}

// A fix-forward in a fresh worktree off origin/master: the follow-up opens
// on a new branch against master, the first attempt's record is untouched,
// dispatch still records the item's merge, and later pushes go to it.
func TestFollowUp_FromAFixForward(t *testing.T) {
	s, url := mergedDoor(t)
	gitT(t, s.main, "fetch", "-q", "origin")
	wc := worktree(t, s.main, "agent/bts-worker/ccc", "origin/master")
	id, err := createFeatureRecipe(wc, s.fid, s.i1, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wc, "drive.txt", "drive\n")
	complete(t, wc, id)
	if _, _, err := feature.OpenDraftPR(wc, s.fid, s.i1); err == nil || !strings.Contains(err.Error(), "bts feature pr --follow-up") {
		t.Fatalf("without the flag it refuses and names it: %v", err)
	}
	pr, created, err := followUp(wc, s.fid, s.i1)
	if err != nil || !created {
		t.Fatalf("the follow-up opens: %+v %v %v", pr, created, err)
	}
	if pr.Branch == "me/NA-door" || !strings.HasSuffix(pr.Branch, "-follow-up") || pr.Base != "master" || pr.FollowUpOf == nil || pr.FollowUpOf.URL != url || pr.FollowUpOf.Merged == nil {
		t.Fatalf("a new branch against master, following the merged one: %+v", pr)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master.."+pr.Branch); got != "add drive.txt" {
		t.Errorf("only the new commit is pushed: %s", got)
	}
	if !strings.HasPrefix(s.gh.bodies[1], "Follow-up to "+url+", which merged into master.") || !strings.Contains(s.gh.created[1], "(follow-up)") {
		t.Errorf("the body and title say what it follows: %q %q", s.gh.bodies[1], s.gh.created[1])
	}
	var a1 feature.PRRecord
	_ = state.ReadJSON(filepath.Join(s.dir, feature.ItemsDir, s.i1, "a1", feature.PRFile), &a1)
	if a1.URL != url || a1.FollowUpOf != nil {
		t.Errorf("the first attempt's record is untouched: %+v", a1)
	}

	// The item's pull request is now the follow-up (dispatch reading the
	// merge from it: internal/feature/follow_up_test.go).
	if st := itemState(t, s.fid, s.i1); st.PR == nil || st.PR.URL != pr.URL {
		t.Errorf("the item's pull request is the follow-up: %+v", st.PR)
	}

	// A later push, then a rebase onto a newer master, go to the follow-up.
	commitFile(t, wc, "drive2.txt", "drive2\n")
	if p, c, err := feature.OpenDraftPR(wc, s.fid, s.i1); err != nil || c || p.URL != pr.URL {
		t.Fatalf("a later push: %+v %v %v", p, c, err)
	}
	gitT(t, s.main, "checkout", "-q", "master")
	gitT(t, s.main, "pull", "-q", "origin", "master")
	commitFile(t, s.main, "sibling.txt", "sibling\n")
	gitT(t, s.main, "push", "-q", "origin", "master")
	gitT(t, wc, "fetch", "-q", "origin")
	gitT(t, wc, "rebase", "-q", "origin/master")
	if p, c, err := feature.OpenDraftPR(wc, s.fid, s.i1); err != nil || c || p.URL != pr.URL {
		t.Fatalf("a rebased push: %+v %v %v", p, c, err)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master.."+pr.Branch); got != "add drive2.txt\nadd drive.txt" {
		t.Errorf("the follow-up holds only its commits after the rebase: %s", got)
	}
	if _, _, err := followUp(wc, s.fid, s.i1); err == nil || !strings.Contains(err.Error(), "is open") {
		t.Errorf("a second follow-up while one is open is refused: %v", err)
	}
}

// From the attempt that opened the merged pull request: the merged branch
// and the old head with master merged in are refused, with nothing pushed;
// the rebase the refusal names leaves the follow-up.
func TestFollowUp_FromTheSameAttempt(t *testing.T) {
	s, url := mergedDoor(t)
	gitT(t, s.wa, "fetch", "-q", "origin")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err == nil {
		t.Fatal("a follow-up on the merged branch is refused")
	}
	// The merged branch's name, reset onto master: still refused, by name.
	keep := gitT(t, s.wa, "rev-parse", "HEAD")
	gitT(t, s.wa, "reset", "-q", "--hard", "origin/master")
	commitFile(t, s.wa, "late.txt", "late\n")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err == nil || !strings.Contains(err.Error(), "goes on a new branch") {
		t.Fatalf("the merged branch's name is refused: %v", err)
	}
	gitT(t, s.wa, "reset", "-q", "--hard", keep)
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive")
	gitT(t, s.wa, "merge", "-q", "--no-edit", "origin/master")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err == nil || !strings.Contains(err.Error(), "from before its merge") || !strings.Contains(err.Error(), "git rebase --onto origin/master") {
		t.Fatalf("the old head with master merged in is refused, naming the rebase: %v", err)
	}
	if got := gitT(t, s.bare, "branch", "--format=%(refname:short)"); strings.Contains(got, "drive") {
		t.Fatalf("nothing is pushed: %s", got)
	}
	ad := filepath.Join(s.dir, feature.ItemsDir, s.i1, "a1")
	var a1 feature.PRRecord
	_ = state.ReadJSON(filepath.Join(ad, feature.PRFile), &a1)
	gitT(t, s.wa, "rebase", "-q", "--onto", "origin/master", a1.HeadSHA)
	pr, created, err := followUp(s.wa, s.fid, s.i1)
	if err != nil || !created {
		t.Fatalf("after the rebase the follow-up opens: %+v %v %v", pr, created, err)
	}
	var now feature.PRRecord
	_ = state.ReadJSON(filepath.Join(ad, feature.PRFile), &now)
	if now.URL == url || now.FollowUpOf == nil || now.FollowUpOf.URL != url || now.FollowUpOf.Merged == nil || now.FollowUpOf.Merged.Into != "master" {
		t.Errorf("the attempt's record keeps the merged one, with its merge, inside: %+v", now)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "master.."+pr.Branch); got != "add drive.txt" {
		t.Errorf("only the new commit is pushed: %s", got)
	}
}

// A create that fails after the push leaves the merged pull request the
// item's; the retry with the flag opens the follow-up.
func TestFollowUp_FailedCreateRetries(t *testing.T) {
	s, url := mergedDoor(t)
	gitT(t, s.wa, "fetch", "-q", "origin")
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive", "origin/master")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	s.gh.failCreates = 1
	if _, _, err := followUp(s.wa, s.fid, s.i1); err == nil {
		t.Fatal("the create fails")
	}
	if st := itemState(t, s.fid, s.i1); st.PR == nil || st.PR.URL != url {
		t.Fatalf("until the follow-up has a URL the merged pull request is the item's: %+v", st.PR)
	}
	pr, created, err := followUp(s.wa, s.fid, s.i1)
	if err != nil || !created || pr.FollowUpOf == nil || pr.FollowUpOf.URL != url {
		t.Fatalf("the retry opens it: %+v %v %v", pr, created, err)
	}
}

// The #305 worker's own workaround: a pull request opened by hand on the
// new branch is adopted as the follow-up.
func TestFollowUp_AdoptsAHandOpenedOne(t *testing.T) {
	s, url := mergedDoor(t)
	gitT(t, s.wa, "fetch", "-q", "origin")
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive", "origin/master")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	gitT(t, s.wa, "push", "-q", "origin", "HEAD:refs/heads/me/NA-door-drive")
	s.gh.byHead["me/NA-door-drive"] = "https://github.com/org/app/pull/7"
	s.gh.baseOf = map[string]string{"me/NA-door-drive": "master"}
	pr, created, err := followUp(s.wa, s.fid, s.i1)
	if err != nil || created || pr.URL != "https://github.com/org/app/pull/7" || pr.FollowUpOf == nil || pr.FollowUpOf.URL != url {
		t.Fatalf("the hand-opened pull request is adopted: %+v %v %v", pr, created, err)
	}
}

// An item stacked on a merged one restacks onto master while the merged
// one's follow-up is open: the merge is read through the follow-up.
func TestFollowUp_StackedItemRestacks(t *testing.T) {
	s := stackedPair(t)
	door := s.gh.byHead["me/NA-door"]
	gitT(t, s.main, "fetch", "-q", "origin")
	gitT(t, s.main, "checkout", "-q", "master")
	gitT(t, s.main, "merge", "-q", "--squash", "origin/me/NA-door")
	gitT(t, s.main, "commit", "-q", "-m", "door (#1)")
	gitT(t, s.main, "push", "-q", "origin", "master")
	s.gh.mergedInto = map[string]string{door: "master"}
	gitT(t, s.wa, "fetch", "-q", "origin")
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive", "origin/master")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err != nil {
		t.Fatalf("i1's follow-up: %v", err)
	}
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("i2 restacks onto master through i1's follow-up: %v", err)
	}
	if got := s.remoteLog(t); got != "add turn-y.txt\nadd turn-x.txt" {
		t.Errorf("i2 holds only its commits: %s", got)
	}
}

// What --follow-up refuses: an open, closed, unreadable or elsewhere-merged
// pull request, and an item with none.
func TestFollowUp_Refusals(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	for _, c := range []struct {
		set  func()
		want string
	}{
		{func() {}, "is open: push to it with bts feature pr, without --follow-up"},
		{func() { s.gh.closed = map[string]bool{turn: true} }, "is closed"},
		{func() { s.gh.closed = nil; s.gh.mergedInto = map[string]string{turn: "me/NA-door"} }, "merged into me/NA-door, not master"},
		{func() { s.gh.failViews = 1 }, "could not be read"},
	} {
		c.set()
		if _, _, err := followUp(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("refused with %q: %v", c.want, err)
		}
	}
	b := buildingOnDoor(t)
	if _, _, err := followUp(b.wb, b.fid, b.i2); err == nil || !strings.Contains(err.Error(), "has none") {
		t.Errorf("an item with no pull request is refused: %v", err)
	}
}

func squashInto(t *testing.T, s *stackFixture, branch, subject string) {
	t.Helper()
	gitT(t, s.main, "fetch", "-q", "origin")
	gitT(t, s.main, "checkout", "-q", "master")
	gitT(t, s.main, "pull", "-q", "origin", "master")
	gitT(t, s.main, "merge", "-q", "--squash", "origin/"+branch)
	gitT(t, s.main, "commit", "-q", "-m", subject)
	gitT(t, s.main, "push", "-q", "origin", "master")
}

// A stacked item with no pull request yet that took in the newer commits
// of the item under it restacks onto master after that item merged, as it
// does without a follow-up: the follow-up's head is not what it was built
// on.
func TestFollowUp_StackedItemBuiltOnTheMergedHead(t *testing.T) {
	s := buildingOnDoor(t)
	commitFile(t, s.wa, "door3.txt", "v1\n")
	commitFile(t, s.wa, "door3.txt", "v2\n")
	if _, _, err := feature.OpenDraftPR(s.wa, s.fid, s.i1); err != nil {
		t.Fatal(err)
	}
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "origin/me/NA-door")
	door := s.gh.byHead["me/NA-door"]
	squashInto(t, s, "me/NA-door", "door (#1)")
	s.gh.mergedInto = map[string]string{door: "master"}
	gitT(t, s.wa, "fetch", "-q", "origin")
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive", "origin/master")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err != nil {
		t.Fatalf("i1's follow-up: %v", err)
	}
	gitT(t, s.wb, "fetch", "-q", "origin")
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("i2 restacks onto master: %v", err)
	}
	if got := gitT(t, s.wb, "log", "--format=%s", "origin/master..HEAD"); strings.Contains(got, "door") {
		t.Errorf("i2 replays only its own commits: %s", got)
	}
}

// A second follow-up from a fresh worktree gets a name no earlier one
// used.
func TestFollowUp_SecondFollowUpAndTheMergedBranch(t *testing.T) {
	s, url := mergedDoor(t)
	gitT(t, s.main, "fetch", "-q", "origin")
	wc := worktree(t, s.main, "agent/bts-worker/ccc", "origin/master")
	id, err := createFeatureRecipe(wc, s.fid, s.i1, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wc, "drive.txt", "drive\n")
	complete(t, wc, id)
	p2, _, err := followUp(wc, s.fid, s.i1)
	if err != nil {
		t.Fatal(err)
	}
	squashInto(t, s, p2.Branch, "door follow-up (#2)")
	s.gh.mergedInto[p2.URL] = "master"
	wd := worktree(t, s.main, "agent/bts-worker/ddd", "origin/master")
	id3, err := createFeatureRecipe(wd, s.fid, s.i1, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wd, "drive2.txt", "drive2\n")
	complete(t, wd, id3)
	p3, created, err := followUp(wd, s.fid, s.i1)
	if err != nil || !created || p3.Branch == p2.Branch || !strings.HasSuffix(p3.Branch, "-follow-up-2") {
		t.Fatalf("the second follow-up opens on a new name: %+v %v %v", p3, created, err)
	}
	if p3.FollowUpOf == nil || p3.FollowUpOf.URL != p2.URL || p3.FollowUpOf.FollowUpOf == nil || p3.FollowUpOf.FollowUpOf.URL != url {
		t.Errorf("it follows the chain: %+v", p3.FollowUpOf)
	}
}

// A later attempt's follow-up is the item's: the first attempt's worktree
// cannot open another the item would never see.
func TestFollowUp_EarlierAttemptIsRefused(t *testing.T) {
	s, _ := mergedDoor(t)
	gitT(t, s.main, "fetch", "-q", "origin")
	wc := worktree(t, s.main, "me/NA-door-fix", "origin/master")
	id, err := createFeatureRecipe(wc, s.fid, s.i1, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wc, "fix.txt", "fix\n")
	complete(t, wc, id)
	p2, _, err := followUp(wc, s.fid, s.i1)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.mergedInto[p2.URL] = "master" // even once it merged
	gitT(t, s.wa, "fetch", "-q", "origin")
	gitT(t, s.wa, "switch", "-q", "-c", "me/NA-door-drive", "origin/master")
	commitFile(t, s.wa, "drive.txt", "drive\n")
	if _, _, err := followUp(s.wa, s.fid, s.i1); err == nil || !strings.Contains(err.Error(), "later attempt's") {
		t.Errorf("the first attempt's worktree is refused: %v", err)
	}
	if st := itemState(t, s.fid, s.i1); st.PR == nil || st.PR.URL != p2.URL {
		t.Errorf("the item's pull request is still the later attempt's: %+v", st.PR)
	}
}
