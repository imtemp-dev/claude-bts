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

	cp := "`cp docs/draft.md .bts/specs/recipes/" + id + "/final.md`, from the project root"

	if got := CheckFinalIsVerifiedDraft(root, id, nil); got != "" {
		t.Errorf("no round: nothing to compare, got %q", got)
	}
	if got := CheckFinalIsVerifiedDraft(root, id, &state.VerifyLogEntry{Iteration: 1}); got != "" {
		t.Errorf("a round that names no document is an unscoped legacy log, not held, got %q", got)
	}

	got := CheckFinalIsVerifiedDraft(root, id, round)
	for _, want := range []string{"final.md is missing", "verify round 3 read in draft.md", "copy it with " + cp} {
		if !strings.Contains(got, want) {
			t.Errorf("no final.md: want %q in %q", want, got)
		}
	}

	// The recipe directory's draft.md is not the text the round read.
	write("# the recipe's draft\n")
	got = CheckFinalIsVerifiedDraft(root, id, round)
	for _, want := range []string{
		"final.md differs from draft.md outside its '## Known Uncertainties'",
		`the first line that differs: final.md has "# the recipe's draft", draft.md has "# the draft the round read"`,
		"verify round 3", "Copy it again with " + cp,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("final.md from other text: want %q in %q", want, got)
		}
	}

	write("# the draft the round read\n")
	if got := CheckFinalIsVerifiedDraft(root, id, round); got != "" {
		t.Errorf("a copy of the text the round read passes, got %q", got)
	}
	for _, ku := range []string{"## Known Uncertainties", "## Known Uncertainties:", "## known  uncertainties", "  ## Known Uncertainties"} {
		write("# the draft the round read\n\n" + ku + "\n\n### U-001: open\nWhy-deferred: the cap stopped the loop.\n\n```sh\n# settle it\ngo test ./...\n```\n")
		if got := CheckFinalIsVerifiedDraft(root, id, round); got != "" {
			t.Errorf("a copy that differs only under %q passes, got %q", ku, got)
		}
	}

	// Review S1: a new top-level section written under the heading is
	// outside it, however the heading is written.
	for name, tail := range map[string]string{
		"an H1":            "# Replacement spec\n\n### Two writers\n",
		"a setext H2":      "Rollout\n-------\n\nAll at once.\n",
		"a setext H1":      "Rollout\n=======\n\nAll at once.\n",
		"an indented H2":   "   ## Rollout\n\nAll at once.\n",
		"an H2 after code": "```\n## not a heading\n```\n\n## Rollout\n\nAll at once.\n",
	} {
		write("# the draft the round read\n\n## Known Uncertainties\n\n### U-001: open\n\n" + tail)
		if got := CheckFinalIsVerifiedDraft(root, id, round); !strings.Contains(got, "final.md differs from draft.md") {
			t.Errorf("%s under Known Uncertainties is outside it, got %q", name, got)
		}
	}

	// Review B2: a round that names its document and recorded no
	// revision is held too, compared with the document as it is now: a
	// grant of revision_recorded_before_final must not switch this off.
	noRev := &state.VerifyLogEntry{Iteration: 4, Doc: "draft.md"}
	write("# other text\n")
	if got := CheckFinalIsVerifiedDraft(root, id, noRev); !strings.Contains(got, "final.md differs from draft.md") ||
		!strings.Contains(got, "`cp .bts/specs/recipes/"+id+"/draft.md .bts/specs/recipes/"+id+"/final.md`") {
		t.Errorf("a round with no revision compares final.md with the recipe's draft.md, got %q", got)
	}
	write("# the recipe's draft\n")
	if got := CheckFinalIsVerifiedDraft(root, id, noRev); got != "" {
		t.Errorf("a copy of the recipe's draft.md passes, got %q", got)
	}
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
		t.Fatal(err)
	}
	if got := CheckFinalIsVerifiedDraft(root, id, noRev); !strings.Contains(got, "draft.md is missing from .bts/specs/recipes/"+id+"/draft.md") {
		t.Errorf("the document to compare with is gone, got %q", got)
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
	if s := verifiedDocSubject(root, id, "api.md"); s.Rev != hSpec || s.Path != "docs/api.md" {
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
		"Put draft.md back as its rounds verified it, from the project root: `cp " + filepath.ToSlash(snap) + " .bts/specs/recipes/" + id + "/draft.md" + restoreLog(id, "draft.md") + "`.",
		"Put api.md back as its rounds verified it (from git if it is tracked, from the project root: `git checkout HEAD -- docs/api.md" + restoreLog(id, "api.md") + "`",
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

// A build recipe's final.md whose clean delta round moved the verified
// text past its last full pass: the snapshot holds the full pass's text,
// which is not what rule 3 counts as verified, so the way back names no
// `cp` of it.
func TestRestoreMissingDocs_ADeltaChainMovesTheVerifiedText(t *testing.T) {
	root, id := t.TempDir(), "r-001-delta"
	dir := state.RecipeDir(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "build", Phase: "falsify"}); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(dir, "final.md")
	full := writeHashed(t, final, "v1\n")
	if err := state.SaveVerifySnapshot(root, id, final); err != nil {
		t.Fatal(err)
	}
	delta := writeHashed(t, final, "v2\n")
	for _, e := range []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, DocHash: full, Status: "continue"},
		{Iteration: 2, Doc: "final.md", DocHash: delta, Status: "continue"},
	} {
		if err := state.AppendVerifyLog(root, id, &e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	if got := RestoreMissingDocs(root, id, []string{"final.md"}); strings.Contains(got, "cp ") || !strings.Contains(got, "write it again") {
		t.Errorf("the snapshot holds v1, rule 3 counts v2: no cp, got %q", got)
	}
}
