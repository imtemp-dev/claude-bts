package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// roundSubjectFixture makes a recipe directory with draft.md in it, and
// docs/draft.md at the project root, and returns the root and the hashes
// of the two files.
func roundSubjectFixture(t *testing.T) (root, id, hRecipe, hDocs string) {
	t.Helper()
	root, id = t.TempDir(), "r-001-round"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, "docs")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	hRecipe = writeHashed(t, filepath.Join(dir, "draft.md"), "# the recipe's draft\n")
	hDocs = writeHashed(t, filepath.Join(root, "docs", "draft.md"), "# the draft the round read\n")
	return root, id, hRecipe, hDocs
}

func writeHashed(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	h, ok, err := state.FileContentHash(path)
	if err != nil || !ok {
		t.Fatalf("hash %s: %v %v", path, ok, err)
	}
	return h
}

// Issue #193: no grant applies to a round whose document is no longer the
// text it read, and the document is read where the round read it: a
// document outside the recipe's directory, which rule 3 reads at its
// recorded path too.
func TestRoundSubject_JudgesTheDocumentWhereTheRoundReadIt(t *testing.T) {
	root, id, _, hDocs := roundSubjectFixture(t)
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocPath: "docs/draft.md", DocHash: hDocs}

	if s := RoundSubject(root, id, e); s.None || s.Changed || s.Rev != hDocs {
		t.Fatalf("docs/draft.md is the text the round read, whatever the recipe's draft.md says: got %+v", s)
	}
	writeHashed(t, filepath.Join(root, "docs", "draft.md"), "# edited after the round\n")
	s := RoundSubject(root, id, e)
	if !s.None || !s.Changed || s.Doc != "draft.md" || s.Rev != hDocs {
		t.Fatalf("docs/draft.md changed since the round read it, so no grant applies: got %+v", s)
	}
}

// A round that recorded no revision is judged at the recipe's draft.md as
// it is, where grant pins it, even when the round recorded the path its
// --doc resolved to: `bts recipe log` records that path, and no revision,
// when nothing was there (revision_recorded_before_final).
func TestRoundSubject_AnUnpinnedRoundIsJudgedAtTheRecipesDocument(t *testing.T) {
	root, id, hRecipe, _ := roundSubjectFixture(t)
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocPath: "specs/draft.md"}
	if s := RoundSubject(root, id, e); s.None || s.Changed || s.Rev != hRecipe {
		t.Fatalf("an unpinned round is judged at the recipe's draft.md now (%s), got %+v", hRecipe, s)
	}
}

// A document that cannot be read is judged on the round as recorded, as
// rule 3 judges it: missing documents belong to other gates.
func TestRoundSubject_AMissingDocumentIsJudgedOnTheRound(t *testing.T) {
	root, id, _, _ := roundSubjectFixture(t)
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "gone.md", DocHash: "sha256:g"}
	if s := RoundSubject(root, id, e); s.None || s.Changed || s.Rev != "sha256:g" {
		t.Fatalf("gone.md cannot be read, so the gate judges the round's revision: got %+v", s)
	}
}
