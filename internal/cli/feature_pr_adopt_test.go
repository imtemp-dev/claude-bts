package cli

import (
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #50 (trial problem #191): an item continued a teammate's open draft
// pull request, on a branch named agent/<ticket>.  `bts feature pr` renamed
// any agent/ branch, and any branch without the store's prefix, before it
// looked for an open pull request, so it pushed a new branch and opened a
// second draft.  An open pull request on the worktree's branch is the
// item's: it keeps its branch and its base, and nothing is created.
func TestOpenDraftPRAdoptsTheOpenPullRequestOnItsBranch(t *testing.T) {
	for _, teammate := range []string{"agent/TICKET-123-ask-pane", "pat/TICKET-123-ask-pane"} {
		t.Run(teammate, func(t *testing.T) {
			bare, main, fid, _, items, gh := prSetup(t)
			i1 := items[0]

			// The teammate's branch on origin, with an open draft into release.
			gitT(t, main, "checkout", "-q", "-b", "teammate")
			commitFile(t, main, "pane.txt", "pane\n")
			gitT(t, main, "push", "-q", "origin", "teammate:refs/heads/"+teammate)
			gitT(t, main, "checkout", "-q", "master")
			gitT(t, main, "fetch", "-q", "origin")
			const url = "https://github.com/org/app/pull/42"
			gh.byHead[teammate] = url
			gh.baseOf = map[string]string{teammate: "release"}

			wt := worktree(t, main, teammate, "origin/"+teammate)
			id, err := createFeatureRecipe(wt, fid, i1, "", "")
			if err != nil {
				t.Fatal(err)
			}
			commitFile(t, wt, "door.txt", "door\n")
			complete(t, wt, id)

			pr, created, err := feature.OpenDraftPR(wt, fid, i1)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			if created || len(gh.created) != 0 {
				t.Errorf("the open pull request is the item's; none is created: created=%v %v", created, gh.created)
			}
			if pr.URL != url || pr.Branch != teammate || pr.Base != "release" {
				t.Errorf("pr.json records the teammate's pull request, its branch and its base: %+v", pr)
			}
			if got := gitT(t, wt, "branch", "--show-current"); got != teammate {
				t.Errorf("the branch keeps its name, got %s", got)
			}
			if gitT(t, bare, "rev-parse", "refs/heads/"+teammate) != gitT(t, wt, "rev-parse", "HEAD") {
				t.Error("the item's commits are pushed to the teammate's branch")
			}
			if refs := gitT(t, bare, "for-each-ref", "--format=%(refname)", "refs/heads/me/"); refs != "" {
				t.Errorf("no branch of the store's prefix is pushed: %s", refs)
			}

			// A later run pushes to the recorded pull request.
			commitFile(t, wt, "door.txt", "door, reviewed\n")
			if again, created, err := feature.OpenDraftPR(wt, fid, i1); err != nil || created || again.URL != url || again.Branch != teammate {
				t.Fatalf("a second run pushes to the same pull request: %+v %v %v", again, created, err)
			}
		})
	}
}
