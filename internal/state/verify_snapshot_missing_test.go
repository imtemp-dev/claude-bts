package state

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// verifiedDocs writes each doc with its text, at the recipe directory or
// at the project path given after a "|", and records one full pass on
// each that read it.
func verifiedDocs(t *testing.T, docs map[string]string) (root, recipeID string) {
	t.Helper()
	root, recipeID = t.TempDir(), "r-001-missing"
	if err := os.MkdirAll(RecipeDir(root, recipeID), 0755); err != nil {
		t.Fatal(err)
	}
	i := 0
	for doc, text := range docs {
		i++
		at, rel := filepath.Join(RecipeDir(root, recipeID), doc), ""
		if b, p, ok := strings.Cut(doc, "|"); ok {
			doc, rel, at = b, p, filepath.Join(root, p)
		}
		if err := os.MkdirAll(filepath.Dir(at), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		h, _, err := FileContentHash(at)
		if err != nil {
			t.Fatal(err)
		}
		if err := AppendVerifyLog(root, recipeID, &VerifyLogEntry{
			Iteration: i, Doc: doc, DocPath: rel, DocHash: h, FullPass: true, Status: "converged",
		}); err != nil {
			t.Fatal(err)
		}
	}
	return root, recipeID
}

// Issue #199: rule 3 skipped a verified document that is gone, so DONE
// passed with it deleted.  A missing document differs from the text its
// rounds verified, and is said to be missing, not changed.
func TestDirtyVerifiedDocs_ADeletedDocumentIsDirtyAndMissing(t *testing.T) {
	root, id := verifiedDocs(t, map[string]string{"draft.md": "# Draft\n", "wireframe.md": "# Wireframe\n"})
	if dirty, err := DirtyVerifiedDocs(root, id); err != nil || len(dirty) != 0 {
		t.Fatalf("nothing changed yet: %v %v", dirty, err)
	}
	if err := os.Remove(filepath.Join(RecipeDir(root, id), "draft.md")); err != nil {
		t.Fatal(err)
	}
	dirty, err := DirtyVerifiedDocs(root, id)
	if err != nil || !slices.Equal(dirty, []string{"draft.md"}) {
		t.Fatalf("a deleted verified document is dirty: %v %v", dirty, err)
	}
	if got := MissingVerifiedDocs(root, id, []string{"wireframe.md", "draft.md", "never-verified.md"}); !slices.Equal(got, []string{"draft.md"}) {
		t.Errorf("only the verified document that is gone is missing, got %v", got)
	}
	want := "draft.md is missing from .bts/specs/recipes/" + id + "/draft.md, where its last verification read it"
	if got := DescribeDirty(root, id, dirty); got != want {
		t.Errorf("DescribeDirty = %q, want %q", got, want)
	}
}

// A directory put where a verified document was is not that document:
// `mkdir` is not a way past rule 3.
func TestDirtyVerifiedDocs_ADirectoryInPlaceOfTheDocumentIsMissing(t *testing.T) {
	root, id := verifiedDocs(t, map[string]string{"wireframe.md": "# Wireframe\n"})
	at := filepath.Join(RecipeDir(root, id), "wireframe.md")
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(at, 0755); err != nil {
		t.Fatal(err)
	}
	if dirty, err := DirtyVerifiedDocs(root, id); err != nil || !slices.Equal(dirty, []string{"wireframe.md"}) {
		t.Fatalf("a directory in place of wireframe.md is dirty: %v %v", dirty, err)
	}
	if got := MissingVerifiedDocs(root, id, []string{"wireframe.md"}); !slices.Equal(got, []string{"wireframe.md"}) {
		t.Errorf("and missing, got %v", got)
	}
}

// Issue #199 review B1: a full pass logged with a --doc path that does
// not resolve records the path and no revision.  Rule 3 read the earlier
// pass's revision at that path, found nothing, and called the intact
// document missing.  The path is the one the revision was read at.
func TestDirtyVerifiedDocs_APathWithNoRevisionDoesNotMoveTheDocument(t *testing.T) {
	root, id := verifiedDocs(t, map[string]string{"draft.md": "# Draft\n"})
	if err := AppendVerifyLog(root, id, &VerifyLogEntry{
		Iteration: 2, Doc: "draft.md", DocPath: ".bts/specs/recipes/r-typo/draft.md", FullPass: true, Status: "converged",
	}); err != nil {
		t.Fatal(err)
	}
	if dirty, err := DirtyVerifiedDocs(root, id); err != nil || len(dirty) != 0 {
		t.Fatalf("draft.md is intact where its revision was read: %v %v", dirty, err)
	}
	if got := VerifiedDocPath(root, id, "draft.md"); got != ".bts/specs/recipes/"+id+"/draft.md" {
		t.Errorf("VerifiedDocPath = %s, want the recipe directory's draft.md", got)
	}
}

// A changed document and a missing one are each named for what happened
// to them, and several missing ones together.
func TestDescribeDirty_SaysChangedAndMissingApart(t *testing.T) {
	root, id := verifiedDocs(t, map[string]string{"draft.md": "# Draft\n", "a.md": "# A\n", "b.md": "# B\n"})
	dir := RecipeDir(root, id)
	if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte("# Draft, edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"a.md", "b.md"} {
		if err := os.Remove(filepath.Join(dir, d)); err != nil {
			t.Fatal(err)
		}
	}
	dirty, err := DirtyVerifiedDocs(root, id)
	if err != nil || !slices.Equal(dirty, []string{"a.md", "b.md", "draft.md"}) {
		t.Fatalf("dirty = %v %v", dirty, err)
	}
	want := "draft.md changed after its last verification; a.md, b.md are missing from where their last verification read them (" +
		".bts/specs/recipes/" + id + "/a.md, .bts/specs/recipes/" + id + "/b.md)"
	if got := DescribeDirty(root, id, dirty); got != want {
		t.Errorf("DescribeDirty =\n %q\nwant\n %q", got, want)
	}
}

// A document a round read outside the recipe directory is missing where
// the round read it, not at the recipe directory's fallback.
func TestMissingVerifiedDocs_LooksWhereTheRoundReadIt(t *testing.T) {
	root, id := verifiedDocs(t, map[string]string{"api-spec.md|docs/api-spec.md": "# API\n"})
	if got := MissingVerifiedDocs(root, id, []string{"api-spec.md"}); len(got) != 0 {
		t.Fatalf("docs/api-spec.md is there, got missing %v", got)
	}
	if err := os.Remove(filepath.Join(root, "docs", "api-spec.md")); err != nil {
		t.Fatal(err)
	}
	if got := MissingVerifiedDocs(root, id, []string{"api-spec.md"}); !slices.Equal(got, []string{"api-spec.md"}) {
		t.Errorf("docs/api-spec.md is gone, got missing %v", got)
	}
	if dirty, err := DirtyVerifiedDocs(root, id); err != nil || !slices.Equal(dirty, []string{"api-spec.md"}) {
		t.Errorf("rule 3 holds it there too: %v %v", dirty, err)
	}
}
