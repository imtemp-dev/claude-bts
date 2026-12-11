package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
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

	// An issue set once the pull request is open is not written: feature
	// pr names it, so it can be added by hand.
	pr, created, err := feature.OpenDraftPR(wt, fid, i1)
	if err != nil || created {
		t.Fatalf("the second run pushes to the open pull request: %v %v", created, err)
	}
	if n := feature.MissingIssue(fid, i1, pr); n != 0 {
		t.Fatalf("#34 is in the body bts wrote, so nothing is missing: %d", n)
	}
	if err := feature.EditItem(dir, i1, feature.ItemSpec{Issue: ptrInt(50), Notes: ptrStr("Hinge first.\nThen the lock.")}); err != nil {
		t.Fatal(err)
	}
	if n := feature.MissingIssue(fid, i1, pr); n != 50 {
		t.Fatalf("an issue set after the pull request opened is missing from its body: %d", n)
	}
	if len(gh.bodies) != 1 {
		t.Fatalf("no second body is written: %q", gh.bodies)
	}

	// Status shows the issue and the notes the user confirms.
	resetFlags(featureStatusCmd)
	rootCmd.SetArgs([]string{"feature", "status", fid})
	t.Cleanup(func() { resetFlags(featureStatusCmd) })
	out := captureStdout(t, func() { err = rootCmd.Execute() })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "closes #50") || !strings.Contains(out, "notes: Hinge first.\n") || !strings.Contains(out, "notes: Then the lock.\n") {
		t.Errorf("status shows the item's issue and every line of its notes:\n%s", out)
	}

	// The records a worker writes stay at schema 4, so a worker on a
	// schema 4 build keeps syncing (bts #136).
	claims, _ := filepath.Glob(filepath.Join(dir, feature.ItemsDir, i1, "a*", "*.json"))
	if len(claims) == 0 {
		t.Fatal("no attempt records")
	}
	for _, p := range claims {
		var rec struct {
			Schema int `json:"schema"`
		}
		if err := state.ReadJSON(p, &rec); err == nil && rec.Schema != feature.RecordSchema {
			t.Errorf("%s: schema %d, want %d", filepath.Base(p), rec.Schema, feature.RecordSchema)
		}
	}
}

func ptrInt(v int) *int       { return &v }
func ptrStr(v string) *string { return &v }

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
