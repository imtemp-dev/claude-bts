package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/review"
)

// reviewPageFixture is a recipe with a scope.md review page attached, on
// the local surface or on claude.ai.
func reviewPageFixture(t *testing.T, local bool) review.Subject {
	t.Helper()
	root := newRecipeFixture(t, "r-rs1", "scoping", 0, 0, nil)
	sub := review.RecipeSubject(root, "r-rs1")
	if err := os.WriteFile(filepath.Join(sub.Dir, "scope.md"), []byte("# Scope\n\n### Status: DRAFT\n\n## In Scope\n\n1. One.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, k := range review.KitFiles {
		p := filepath.Join(root, k)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		_ = os.WriteFile(p, []byte("/* kit */"), 0644)
	}
	if _, err := review.PageBrief(sub, "scope"); err != nil {
		t.Fatal(err)
	}
	var err error
	if local {
		_, err = review.AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/r-rs1/", "scope")
	} else {
		_, err = review.Attach(sub, "https://claude.ai/artifact/x", "scope")
	}
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

// bts #208: the user pressed Confirm on a local page while no session ran
// `bts review wait`, and `bts review status` printed only the page and the
// versions.  A round sent from the page that no session has taken is now
// listed, with how long ago it was sent and the command that takes it.
func TestReviewStatus_ShowsARoundNoSessionTook(t *testing.T) {
	sub := reviewPageFixture(t, true)
	sent := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	_ = review.PutDoc(sub, "notes", "n-1", map[string]interface{}{"label": "scope", "text": "CONFIRM", "kind": "confirm", "status": "submitted", "round": 1})
	_ = review.PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "ids": []string{"n-1"}, "count": 1, "status": "submitted", "kind": "confirm", "submitted": sent})

	var out strings.Builder
	if err := writeReviewStatus(&out, sub); err != nil {
		t.Fatal(err)
	}
	want := "round 1 confirm, sent from the page 3h0m ago (" + sent + "), not taken: `bts review import r-rs1` takes it"
	if !strings.Contains(out.String(), want) {
		t.Errorf("status must show the round no session took, want %q in:\n%s", want, out.String())
	}

	if _, err := review.Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := writeReviewStatus(&out, sub); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "not taken") || !strings.Contains(out.String(), "round 1 confirm, open") {
		t.Errorf("a round taken reads as the session's own, not as not taken:\n%s", out.String())
	}
}

// bts cannot read a claude.ai page's data, so status says where the rounds
// are rather than reading as if none were sent.
func TestReviewStatus_SaysWhereAClaudeAIPagesRoundsAre(t *testing.T) {
	sub := reviewPageFixture(t, false)
	var out strings.Builder
	if err := writeReviewStatus(&out, sub); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "rounds sent from the page are not visible to bts: read the page's rounds whose status is submitted (ArtifactData query)") {
		t.Errorf("status must say where the page's rounds are:\n%s", out.String())
	}
}
