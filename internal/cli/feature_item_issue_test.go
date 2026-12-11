package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #136: `bts feature item edit --issue` sets the issue the item's pull
// request closes, with no new confirmation, and `bts feature pr` adds it
// to --closes once.
func TestFeaturePR_ClosesTheItemsIssue(t *testing.T) {
	wt, fid, i1, gh, dir := completedItem(t)
	t.Chdir(wt)
	t.Cleanup(func() {
		resetFlags(featureItemEditCmd)
		resetFlags(featurePRCmd)
		rootCmd.SetArgs(nil)
	})
	resetFlags(featureItemEditCmd)
	rootCmd.SetArgs([]string{"feature", "item", "edit", fid, i1, "--issue", "34"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	f, _ := feature.Load(dir)
	if it := f.Item(i1); it == nil || it.Issue != 34 {
		t.Fatalf("item edit --issue: %+v", it)
	}
	if p := feature.Pending(dir, f); len(p) != 0 {
		t.Fatalf("an issue needs no confirmation: pending %v", p)
	}
	resetFlags(featurePRCmd)
	rootCmd.SetArgs([]string{"feature", "pr", fid, i1, "--closes", "12,34"})
	var err error
	captureStdout(t, func() { err = rootCmd.Execute() })
	if err != nil {
		t.Fatal(err)
	}
	if len(gh.bodies) != 1 || !strings.HasPrefix(gh.bodies[0], "Closes #34\nCloses #12\n\n") {
		t.Fatalf("the item's issue closes first, once, beside --closes: %q", gh.bodies)
	}
}

// --notes on item add reaches the plan through the command.
func TestFeatureItemAdd_TakesNotes(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "Global ask", Repo: &feature.Repo{Key: "github.com/org/app"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resetFlags(featureItemAddCmd); rootCmd.SetArgs(nil) })
	resetFlags(featureItemAddCmd)
	rootCmd.SetArgs([]string{"feature", "item", "add", f.ID, "--title", "door", "--type", "build", "--notes", "Hinge first.", "--issue", "7"})
	captureStdout(t, func() { err = rootCmd.Execute() })
	if err != nil {
		t.Fatal(err)
	}
	g, _ := feature.Load(dir)
	if len(g.Items) != 1 || g.Items[0].Notes != "Hinge first." || g.Items[0].Issue != 7 {
		t.Fatalf("item add --notes --issue: %+v", g.Items)
	}
}
