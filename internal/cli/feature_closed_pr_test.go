package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #249: GitHub closes a stacked item's pull request when its base
// branch is deleted outside the merge flow.  bts feature restack then
// rebased, force-pushed and failed to retarget it, and every retry failed
// on the retarget; bts feature pr pushed to it and reported it as open.
// Both read the item's own pull request first and refuse a closed or
// merged one in plain words, before anything is pushed.

func fileBytes(t *testing.T, p string) string {
	t.Helper()
	b, _ := os.ReadFile(p)
	return string(b)
}

func TestRestack_RefusesAClosedPullRequestBeforePushing(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.mergeDoor(t)
	gitT(t, s.bare, "branch", "-D", "me/NA-door") // the base branch deleted
	s.gh.closed = map[string]bool{turn: true}
	before := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn")
	ad := filepath.Join(s.dir, feature.ItemsDir, s.i2, "a1")
	prBefore, restackBefore := fileBytes(t, filepath.Join(ad, feature.PRFile)), fileBytes(t, filepath.Join(ad, feature.RestackFile))

	_, err := feature.Restack(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), "is closed on GitHub") || !strings.Contains(err.Error(), "me/NA-door is no longer on origin") || !strings.Contains(err.Error(), "put me/NA-door back on origin and reopen it") {
		t.Fatalf("a closed pull request is refused in plain words, naming its gone base: %v", err)
	}
	if strings.Contains(err.Error(), "retargeting the pull request") {
		t.Errorf("the refusal is not a retarget error: %v", err)
	}
	if got := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn"); got != before {
		t.Errorf("nothing is pushed to a closed pull request's branch: %s, was %s", got, before)
	}
	if fileBytes(t, filepath.Join(ad, feature.PRFile)) != prBefore || fileBytes(t, filepath.Join(ad, feature.RestackFile)) != restackBefore {
		t.Error("the records are unchanged")
	}
	if len(s.gh.edits) != 0 {
		t.Errorf("no retarget is tried: %v", s.gh.edits)
	}
}

// GitHub retargeted the pull request to master when its parent merged,
// and someone closed it later: the cause is not the record's stale base.
func TestRestack_ClosedAfterGitHubRetargetedIt(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.mergeDoor(t)
	gitT(t, s.bare, "branch", "-D", "me/NA-door")
	s.gh.closed = map[string]bool{turn: true}
	s.gh.baseOfURL = map[string]string{turn: "master"}
	_, err := feature.Restack(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), "is closed on GitHub") {
		t.Fatalf("refused: %v", err)
	}
	if strings.Contains(err.Error(), "me/NA-door") {
		t.Errorf("GitHub's base is master; the record's stale base is not blamed: %v", err)
	}
	if !strings.Contains(err.Error(), "The user can reopen it") {
		t.Errorf("the way on names who acts: %v", err)
	}
}

// A retarget that failed before the pull request was closed: the retry
// says it is closed, not that the retarget failed again.
func TestRestack_RetryOnAClosedPullRequestSaysSo(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.mergeDoor(t)
	s.gh.failEdits = 1
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "retargeting") {
		t.Fatalf("the first retarget fails: %v", err)
	}
	s.gh.closed = map[string]bool{turn: true}
	_, err := feature.Restack(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), "is closed on GitHub") {
		t.Fatalf("the retry names the closed pull request: %v", err)
	}
	if strings.Contains(err.Error(), "no longer on origin") {
		t.Errorf("with its base branch still on origin no cause is claimed: %v", err)
	}
}

func TestFeaturePR_RefusesAClosedPullRequest(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.gh.closed = map[string]bool{turn: true}
	before := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn")
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "is closed on GitHub") {
		t.Fatalf("feature pr refuses a closed pull request: %v", err)
	}
	if got := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn"); got != before {
		t.Errorf("nothing is pushed: %s, was %s", got, before)
	}
}

func TestFeaturePR_RefusesAMergedPullRequest(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.gh.mergedInto = map[string]string{turn: "me/NA-door"}
	before := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn")
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "has merged") {
		t.Fatalf("feature pr refuses a merged pull request: %v", err)
	}
	if got := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn"); got != before {
		t.Errorf("nothing is pushed: %s, was %s", got, before)
	}
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "has merged") {
		t.Fatalf("restack refuses a merged pull request: %v", err)
	}
}

// A pull request that cannot be read is not pushed to; the next run goes on.
func TestFeaturePR_UnreadablePullRequestIsNotPushedTo(t *testing.T) {
	s := stackedPair(t)
	before := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn")
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	s.gh.failViews = 1
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("an unreadable pull request is refused: %v", err)
	}
	if got := gitT(t, s.bare, "rev-parse", "refs/heads/me/NA-turn"); got != before {
		t.Errorf("nothing is pushed: %s, was %s", got, before)
	}
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("the next run pushes: %v", err)
	}
}
