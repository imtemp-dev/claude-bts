package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #77: `bts feature pr` titled the draft "[NA] <title>" when the
// feature has no ticket, wrote no closing reference to the item's tracking
// issue, and took nothing to add to the body, so a coordinator fixed the
// title and added "Closes #n" by hand before merging.

// completedItem puts item i1 of a prSetup feature in a worktree with one
// commit and its recipe complete.
func completedItem(t *testing.T) (wt, fid, i1 string, gh *fakeGH, dir string) {
	t.Helper()
	_, main, fid, dir, items, gh := prSetup(t)
	i1 = items[0]
	wt = worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wt, fid, i1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wt, "door.txt", "door\n")
	complete(t, wt, id)
	return wt, fid, i1, gh, dir
}

func TestOpenDraftPR_TitleHasNoPlaceholderTicket(t *testing.T) {
	wt, fid, i1, gh, _ := completedItem(t)
	if _, _, err := feature.OpenDraftPR(wt, fid, i1); err != nil {
		t.Fatal(err)
	}
	if len(gh.created) != 1 || strings.Contains(gh.created[0], "[NA]") || !strings.Contains(gh.created[0], "--title door --body-file") {
		t.Fatalf("with no ticket the title is the item's alone: %v", gh.created)
	}
}

func TestOpenDraftPR_TitleNamesTheTicket(t *testing.T) {
	wt, fid, i1, gh, dir := completedItem(t)
	if _, err := feature.Mutate(dir, "test", func(f *feature.Feature) (string, error) {
		f.Ticket = "AGEN-77"
		return "ticket", nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := feature.OpenDraftPR(wt, fid, i1); err != nil {
		t.Fatal(err)
	}
	if len(gh.created) != 1 || !strings.Contains(gh.created[0], "--title [AGEN-77] door --body-file") {
		t.Fatalf("a ticket leads the title: %v", gh.created)
	}
}

func TestOpenDraftPR_ClosesAndBodyAppend(t *testing.T) {
	wt, fid, i1, gh, _ := completedItem(t)
	_, created, err := feature.OpenDraftPRWith(wt, fid, i1, feature.PROptions{Closes: []int{7, 9}, BodyAppend: "Design review: ADR-12"})
	if err != nil || !created {
		t.Fatalf("open: %v %v", created, err)
	}
	if len(gh.bodies) != 1 {
		t.Fatalf("one pull request is created: %v", gh.created)
	}
	body := gh.bodies[0]
	if !strings.HasPrefix(body, "Closes #7\nCloses #9\n\n") {
		t.Errorf("the body opens with a closing reference per tracking issue:\n%s", body)
	}
	if !strings.HasSuffix(strings.TrimSpace(body), "Design review: ADR-12") || !strings.Contains(body, "Item "+i1+" of bts feature") {
		t.Errorf("the appended text ends the body bts writes:\n%s", body)
	}
}

// The flags reach the pull request through the command.
func TestFeaturePRCmd_PassesClosesAndBodyAppend(t *testing.T) {
	wt, fid, i1, gh, _ := completedItem(t)
	t.Chdir(wt)
	resetFlags(featurePRCmd)
	rootCmd.SetArgs([]string{"feature", "pr", fid, i1, "--closes", "12", "--body-append", "Linear: ABC-1"})
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	stdout := os.Stdout
	os.Stdout = devnull
	err := rootCmd.Execute()
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	if len(gh.bodies) != 1 || !strings.HasPrefix(gh.bodies[0], "Closes #12\n") || !strings.Contains(gh.bodies[0], "Linear: ABC-1") {
		t.Fatalf("the command passes --closes and --body-append: %v", gh.bodies)
	}
}
