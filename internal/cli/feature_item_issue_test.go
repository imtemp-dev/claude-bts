package cli

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// captureStderr returns what fn wrote to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	saved := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() {
		_ = w.Close()
		os.Stderr = saved
	}()
	fn()
	_ = w.Close()
	os.Stderr = saved
	return <-done
}

// bts #136: `bts feature item edit --issue` sets the issue the item's pull
// request closes, with no new confirmation; `bts feature pr` writes it
// before --closes, once, when it opens the pull request, and on a later run
// names it when the open pull request's body does not close it.
func TestFeaturePR_ClosesTheItemsIssue(t *testing.T) {
	wt, fid, i1, gh, dir := completedItem(t)
	t.Chdir(wt)
	t.Cleanup(func() {
		resetFlags(featureItemEditCmd)
		resetFlags(featurePRCmd)
		resetFlags(featureStatusCmd)
		rootCmd.SetArgs(nil)
	})
	cobraRun := func(args ...string) (stdout, stderr string, err error) {
		resetFlags(featureItemEditCmd)
		resetFlags(featurePRCmd)
		resetFlags(featureStatusCmd)
		rootCmd.SetArgs(args)
		stderr = captureStderr(t, func() {
			stdout = captureStdout(t, func() { err = rootCmd.Execute() })
		})
		return stdout, stderr, err
	}

	_, stderr, err := cobraRun("feature", "item", "edit", fid, i1, "--issue", "34")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "already has a pull request") {
		t.Errorf("with no pull request yet there is nothing to add by hand:\n%s", stderr)
	}
	f, _ := feature.Load(dir)
	if it := f.Item(i1); it == nil || it.Issue != 34 {
		t.Fatalf("item edit --issue: %+v", it)
	}
	if p := feature.Pending(dir, f); len(p) != 0 {
		t.Fatalf("an issue needs no confirmation: pending %v", p)
	}
	if _, _, err := cobraRun("feature", "pr", fid, i1, "--closes", "12,34"); err != nil {
		t.Fatal(err)
	}
	if len(gh.bodies) != 1 || !strings.HasPrefix(gh.bodies[0], "Closes #34\nCloses #12\n\n") {
		t.Fatalf("the item's issue closes first, once, beside --closes: %q", gh.bodies)
	}

	// A second run reads the open pull request's body: #34 is there.
	_, stderr, err = cobraRun("feature", "pr", fid, i1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "does not close") || strings.Contains(stderr, "could not read") {
		t.Errorf("the body closes #34, so nothing is named:\n%s", stderr)
	}

	// An issue set once the pull request is open: item edit says the body
	// is not rewritten, and feature pr names it until the body closes it.
	_, stderr, err = cobraRun("feature", "item", "edit", fid, i1, "--issue", "50")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "already has a pull request") || !strings.Contains(stderr, `add "Closes #50"`) || !strings.Contains(stderr, "closing reference to #34") {
		t.Errorf("item edit --issue on an open pull request says it is not written:\n%s", stderr)
	}
	_, stderr, err = cobraRun("feature", "pr", fid, i1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "does not close the item's issue #50") {
		t.Errorf("feature pr names the issue the open body does not close:\n%s", stderr)
	}
	if len(gh.bodies) != 1 {
		t.Fatalf("no second pull request: %q", gh.bodies)
	}
	gh.bodies[0] += "\nFixes #50\n" // the user adds it by hand
	if _, stderr, err = cobraRun("feature", "pr", fid, i1); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr, "#50") {
		t.Errorf("once the body closes #50 by any closing keyword, nothing is named:\n%s", stderr)
	}
	gh.bodies[0] = strings.ReplaceAll(gh.bodies[0], "Fixes #50", "")
	gh.failBodies = 1
	if _, stderr, err = cobraRun("feature", "pr", fid, i1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "could not read") || !strings.Contains(stderr, "#50") {
		t.Errorf("a body that cannot be read is said so:\n%s", stderr)
	}

	// Status shows the issue, and the notes while the plan waits for a
	// confirmation that covers them: none while nothing is pending.
	if err := feature.EditItem(dir, i1, feature.ItemSpec{Notes: ptrStr("Hinge first.\nThen the lock.")}); err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "yes"); err != nil {
		t.Fatal(err)
	}
	out, _, err := cobraRun("feature", "status", fid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "issue #50") || strings.Contains(out, "notes:") {
		t.Errorf("a confirmed plan with nothing pending shows the issue and no notes:\n%s", out)
	}
	if err := feature.EditItem(dir, i1, feature.ItemSpec{Notes: ptrStr("Lock first.\nThen the hinge.")}); err != nil {
		t.Fatal(err)
	}
	out, _, err = cobraRun("feature", "status", fid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "notes: Lock first.\n") || !strings.Contains(out, "notes: Then the hinge.\n") {
		t.Errorf("status shows every line of the pending notes:\n%s", out)
	}
}

// A draft feature's status shows each item's notes: the user has yet to
// confirm them.
func TestFeatureStatus_DraftShowsNotes(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "Global ask", Repo: &feature.Repo{Key: "github.com/org/app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.AddItem(dir, feature.ItemSpec{Title: ptrStr("door"), Type: ptrStr("build"), Notes: ptrStr("Hinge first.")}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resetFlags(featureStatusCmd); rootCmd.SetArgs(nil) })
	resetFlags(featureStatusCmd)
	rootCmd.SetArgs([]string{"feature", "status", f.ID})
	out := captureStdout(t, func() { err = rootCmd.Execute() })
	if err != nil || !strings.Contains(out, "notes: Hinge first.\n") {
		t.Fatalf("a draft's status shows the notes (%v):\n%s", err, out)
	}
}

func ptrStr(v string) *string { return &v }

// --notes and --issue on item add reach the item through the command.
func TestFeatureItemAdd_TakesNotesAndIssue(t *testing.T) {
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
	if p := g.Plan(); len(p) != 1 || p[0].Notes != "Hinge first." {
		t.Fatalf("the notes are part of the plan: %+v", p)
	}
}
