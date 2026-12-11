package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #194: final.md is the text the round read, apart from its Known
// Uncertainties, compared with the document where the round read it.
func TestCheckFinalIsVerifiedDraft(t *testing.T) {
	root, id, _, hDocs := roundSubjectFixture(t)
	round := &state.VerifyLogEntry{Iteration: 3, Doc: "draft.md", DocPath: "docs/draft.md", DocHash: hDocs}
	final := filepath.Join(state.RecipeDir(root, id), "final.md")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(final, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	if got := CheckFinalIsVerifiedDraft(root, id, nil); got != "" {
		t.Errorf("no round: nothing to compare, got %q", got)
	}
	if got := CheckFinalIsVerifiedDraft(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md"}); got != "" {
		t.Errorf("a round with no revision is legacy, not held, got %q", got)
	}

	got := CheckFinalIsVerifiedDraft(root, id, round)
	for _, want := range []string{"final.md is missing", "verify round 3 read in draft.md", "copy docs/draft.md to final.md"} {
		if !strings.Contains(got, want) {
			t.Errorf("no final.md: want %q in %q", want, got)
		}
	}

	// The recipe directory's draft.md is not the text the round read.
	write("# the recipe's draft\n")
	got = CheckFinalIsVerifiedDraft(root, id, round)
	for _, want := range []string{"final.md differs from draft.md outside its '## Known Uncertainties'", "verify round 3", "Copy docs/draft.md to final.md again"} {
		if !strings.Contains(got, want) {
			t.Errorf("final.md from other text: want %q in %q", want, got)
		}
	}

	write("# the draft the round read\n")
	if got := CheckFinalIsVerifiedDraft(root, id, round); got != "" {
		t.Errorf("a copy of the text the round read passes, got %q", got)
	}
	write("# the draft the round read\n\n## Known Uncertainties\n\n### U-001: open\nWhy-deferred: the cap stopped the loop.\n")
	if got := CheckFinalIsVerifiedDraft(root, id, round); got != "" {
		t.Errorf("a copy that differs only under Known Uncertainties passes, got %q", got)
	}
}

// Issue #199: the way back for a verified document that is gone is its
// verified text: the snapshot when it holds that text, else git or a new
// round, at the path the round read it.
func TestRestoreMissingDocs(t *testing.T) {
	root, id := t.TempDir(), "r-001-restore"
	dir := state.RecipeDir(root, id)
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(dir, "draft.md")
	spec := filepath.Join(root, "docs", "api.md")
	hDraft := writeHashed(t, draft, "# Draft\n")
	hSpec := writeHashed(t, spec, "# API\n")
	if err := state.SaveVerifySnapshot(root, id, draft); err != nil {
		t.Fatal(err)
	}
	for i, e := range []state.VerifyLogEntry{
		{Doc: "draft.md", DocHash: hDraft},
		{Doc: "api.md", DocPath: "docs/api.md", DocHash: hSpec},
	} {
		e.Iteration, e.FullPass, e.Status = i+1, true, "converged"
		if err := state.AppendVerifyLog(root, id, &e); err != nil {
			t.Fatal(err)
		}
	}

	if got := RestoreMissingDocs(root, id, []string{"draft.md", "api.md"}); got != "" {
		t.Fatalf("nothing is missing, got %q", got)
	}
	if s := VerifiedDocSubject(root, id, "api.md"); s.Rev != hSpec || s.Path != "docs/api.md" {
		t.Errorf("api.md is verified at %s where its round read it, got %+v", hSpec, s)
	}

	for _, p := range []string{draft, spec} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	got := RestoreMissingDocs(root, id, []string{"draft.md", "api.md"})
	snap, _ := filepath.Rel(root, state.VerifySnapshotPath(root, id, "draft.md"))
	for _, want := range []string{
		"Put draft.md back as its rounds verified it, from the project root: `cp " + filepath.ToSlash(snap) + " .bts/specs/recipes/" + id + "/draft.md`.",
		"Put api.md back as its rounds verified it (from git if it is tracked: `git checkout HEAD -- docs/api.md`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}

	// A snapshot of other text is not the way back.
	if err := os.WriteFile(state.VerifySnapshotPath(root, id, "draft.md"), []byte("# other\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := RestoreMissingDocs(root, id, []string{"draft.md"}); strings.Contains(got, "cp ") || !strings.Contains(got, "git checkout HEAD -- .bts/specs/recipes/"+id+"/draft.md") {
		t.Errorf("a snapshot that is not the verified text names no cp, got %q", got)
	}
}
