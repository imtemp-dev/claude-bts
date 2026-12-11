package state

import (
	"os"
	"path/filepath"
	"testing"
)

// bts #54 (trial problem #195): a fix recipe's verify loop ended as the
// protocol says, a clean full pass, the minors fixed, a confirm round that
// confirmed them, which was round verify.max_rounds.  Only a full pass
// moved fix-spec.md's verified revision, so rule 3 refused FIX DONE after
// the merge, and no round was left to clear it.  A clean confirm or delta
// chain after a full pass absorbs a fix to a fix recipe's fix-spec.md, as
// it does to a build recipe's final.md.

func recipeWithDoc(t *testing.T, typ, doc, content string) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-054"
	if err := os.MkdirAll(RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecipeState(root, &RecipeState{ID: id, Type: typ, Phase: "sync"}); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, root, id, doc, content)
	return root, id
}

func writeDoc(t *testing.T, root, id, doc, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(RecipeDir(root, id), doc), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func dirtyDocs(t *testing.T, root, id string) []string {
	t.Helper()
	dirty, err := DirtyVerifiedDocs(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return dirty
}

func TestDirtyVerifiedDocs_ConfirmRoundAbsorbsAFixSpecFix(t *testing.T) {
	for _, scope := range []string{"confirm", "delta"} {
		t.Run(scope, func(t *testing.T) {
			root, id := recipeWithDoc(t, "fix", "fix-spec.md", "round 5\n")
			logRound(t, root, id, VerifyLogEntry{Iteration: 5, Doc: "fix-spec.md", FullPass: true, Scope: "full",
				MinorResolvable: 6, DocHash: ContentHash([]byte("round 5\n"))})
			writeDoc(t, root, id, "fix-spec.md", "round 5, minors fixed\n")
			logRound(t, root, id, VerifyLogEntry{Iteration: 6, Doc: "fix-spec.md", Scope: scope,
				DocHash: ContentHash([]byte("round 5, minors fixed\n"))})

			if dirty := dirtyDocs(t, root, id); len(dirty) != 0 {
				t.Fatalf("a clean %s round after a full pass absorbs the fix: got dirty %v", scope, dirty)
			}
			writeDoc(t, root, id, "fix-spec.md", "edited after round 6\n")
			if dirty := dirtyDocs(t, root, id); len(dirty) != 1 {
				t.Fatalf("an edit after the absorbing round is still rule 3: got %v", dirty)
			}
		})
	}
}

// A delta round that finds a major says the fix reached further than the
// sections it changed: only a full pass answers that.
func TestDirtyVerifiedDocs_FixSpecDeltaWithAMajorDoesNotAbsorb(t *testing.T) {
	root, id := recipeWithDoc(t, "fix", "fix-spec.md", "full\n")
	logRound(t, root, id, VerifyLogEntry{Iteration: 1, Doc: "fix-spec.md", FullPass: true, DocHash: ContentHash([]byte("full\n"))})
	writeDoc(t, root, id, "fix-spec.md", "fixed\n")
	logRound(t, root, id, VerifyLogEntry{Iteration: 2, Doc: "fix-spec.md", Scope: "delta", Major: 1, DocHash: ContentHash([]byte("fixed\n"))})

	if dirty := dirtyDocs(t, root, id); len(dirty) != 1 || dirty[0] != "fix-spec.md" {
		t.Fatalf("a delta that found a major does not absorb: got %v", dirty)
	}
}

// VerifiedRevision is the revision rule 3 compares with: a clean chain's
// last delta for a fix recipe's fix-spec.md, the last full pass for any
// other document, and none before a full pass.  The round-cap remedy
// offers to restore a round's text only when it is this revision.
func TestVerifiedRevision_IsTheRevisionRuleThreeCounts(t *testing.T) {
	full, fixed := ContentHash([]byte("round 5\n")), ContentHash([]byte("round 5, minors fixed\n"))
	for _, c := range []struct {
		typ, doc, want string
	}{{"fix", "fix-spec.md", fixed}, {"blueprint", "draft.md", full}} {
		t.Run(c.typ+"/"+c.doc, func(t *testing.T) {
			root, id := recipeWithDoc(t, c.typ, c.doc, "round 5\n")
			if got := VerifiedRevision(root, id, nil, c.doc); got != "" {
				t.Errorf("before any full pass: %q, want none", got)
			}
			entries := []VerifyLogEntry{
				{Iteration: 5, Doc: c.doc, FullPass: true, Scope: "full", MinorResolvable: 6, DocHash: full},
				{Iteration: 6, Doc: c.doc, Scope: "delta", DocHash: fixed},
			}
			if got := VerifiedRevision(root, id, entries, c.doc); got != c.want {
				t.Errorf("VerifiedRevision = %q, want %q", got, c.want)
			}
		})
	}
}

// Every other document keeps rule 3 as written.
func TestDirtyVerifiedDocs_OtherDocumentsNeedAFullPass(t *testing.T) {
	for _, c := range []struct{ typ, doc string }{{"blueprint", "draft.md"}, {"fix", "diagnosis.md"}, {"blueprint", "fix-spec.md"}} {
		t.Run(c.typ+"/"+c.doc, func(t *testing.T) {
			root, id := recipeWithDoc(t, c.typ, c.doc, "full\n")
			logRound(t, root, id, VerifyLogEntry{Iteration: 1, Doc: c.doc, FullPass: true, DocHash: ContentHash([]byte("full\n"))})
			writeDoc(t, root, id, c.doc, "fixed\n")
			logRound(t, root, id, VerifyLogEntry{Iteration: 2, Doc: c.doc, Scope: "confirm", DocHash: ContentHash([]byte("fixed\n"))})

			if dirty := dirtyDocs(t, root, id); len(dirty) != 1 {
				t.Fatalf("only a full pass moves %s's verified revision in a %s recipe: got %v", c.doc, c.typ, dirty)
			}
		})
	}
}
