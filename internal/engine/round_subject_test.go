package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// A document deleted after its round is not the text the round read, so
// no grant on that round applies (issue #199): before, it was judged on
// the round as recorded, and DONE passed under grants with the document
// gone.  A document that is there and cannot be read is still judged on
// the round, as rule 3 judges it: a tooling failure is no veto.
func TestRoundSubject_AMissingDocumentIsNotTheRoundsText(t *testing.T) {
	root, id, _, _ := roundSubjectFixture(t)
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "gone.md", DocHash: "sha256:g"}
	s := RoundSubject(root, id, e)
	if !s.None || !s.Changed || !s.Missing || !strings.Contains(s.Why, "gone.md is missing") {
		t.Fatalf("gone.md was deleted, so no grant on the round applies: got %+v", s)
	}
	// The refusal says to put it back or write it again, not to verify
	// or discard edits of text that is not there.
	_, err := OverridePinFor(root, id, "verification_not_passed", s)
	var refusal *PinRefusal
	if !errors.As(err, &refusal) || !strings.Contains(refusal.Remedy, "Write gone.md again, run a full verify round on it") ||
		strings.Contains(refusal.Remedy, "current text") {
		t.Errorf("the refusal must say to put gone.md back or write it again, got %v", err)
	}

	// Read where the round read it: a round with a path is missing there.
	e = &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocPath: "docs/gone/draft.md", DocHash: "sha256:g"}
	if s := RoundSubject(root, id, e); !s.Missing || !strings.Contains(s.Why, "missing from docs/gone/draft.md") {
		t.Fatalf("draft.md is gone from docs/gone/draft.md where the round read it: got %+v", s)
	}

	// A directory in its place is not the document either.
	if err := os.Mkdir(filepath.Join(state.RecipeDir(root, id), "dir.md"), 0755); err != nil {
		t.Fatal(err)
	}
	e = &state.VerifyLogEntry{Iteration: 1, Doc: "dir.md", DocHash: "sha256:d"}
	if s := RoundSubject(root, id, e); !s.Missing || !s.Changed {
		t.Fatalf("a directory in place of dir.md is missing: got %+v", s)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no read permission")
	}
	unreadable := filepath.Join(state.RecipeDir(root, id), "unreadable.md")
	if err := os.WriteFile(unreadable, []byte("x"), 0); err != nil {
		t.Fatal(err)
	}
	e = &state.VerifyLogEntry{Iteration: 1, Doc: "unreadable.md", DocHash: "sha256:u"}
	if s := RoundSubject(root, id, e); s.None || s.Changed || s.Rev != "sha256:u" {
		t.Fatalf("unreadable.md is there and cannot be read, so the gate judges the round's revision: got %+v", s)
	}
}
