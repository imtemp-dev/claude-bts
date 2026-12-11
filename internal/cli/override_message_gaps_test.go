package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// grantFindings is a grant of a findings gate on doc ("" leaves --doc out).
func grantFindings(id, gate, doc string) []string {
	a := []string{"recipe", "override", "grant", id, "--gate", gate, "--finding", "F-00000001", "--reason", "the user decided"}
	if doc != "" {
		a = append(a, "--doc", doc)
	}
	return a
}

// Issue #200, item 1: a round of a document outside the recipe's
// directory.  The block's footer names --doc draft.md, and grant resolved
// that name in the recipe's directory and refused; only --doc
// docs/draft.md worked.  The name is read where the round read it.
func TestOverrideGrant_ARoundOutsideTheRecipeDirectoryTakesTheFootersName(t *testing.T) {
	for _, doc := range []string{"draft.md", ""} {
		t.Run("--doc "+doc, func(t *testing.T) {
			root, id := overrideRecipe(t, "blueprint", "verify")
			if err := os.MkdirAll(filepath.Join(root, "docs"), 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "docs", "draft.md")
			if err := os.WriteFile(path, []byte("# Draft, outside the recipe\n"), 0644); err != nil {
				t.Fatal(err)
			}
			h, _, _ := state.FileContentHash(path)
			writeVerifyLogEntries(t, root, id, state.VerifyLogEntry{
				Iteration: 1, Doc: "draft.md", DocPath: "docs/draft.md", DocHash: h, Major: 2, FullPass: true,
				Dimensions: []string{"audit", "simulate", "verify"}, Status: "continue",
			})
			if err := runQuiet(t, recipeOverrideGrantCmd, grantFindings(id, "verification_not_passed", doc)...); err != nil {
				t.Fatalf("grant with the footer's --doc must be accepted: %v", err)
			}
			if recs, _ := state.ReadOverrides(root, id); len(recs) != 1 || recs[0].Doc != "draft.md" || recs[0].DocHash != h {
				t.Fatalf("the grant must be pinned to docs/draft.md as the round read it (%s), got %+v", h, recs)
			}
		})
	}
}

// Issue #200, item 3: the revert shape of #193.  A delta round read edited
// text and the document was then reverted to its last full pass: putting
// the delta round's text back lands on rule 3, so the way out named is a
// full round, not a restore.
func TestOverrideGrant_TheRevertShapeNamesOnlyAFullRound(t *testing.T) {
	root, id := specRecipe(t)
	writeDoc(t, root, id, "draft.md", "# Draft A\n")
	verifyRoundOn(t, root, id, "draft.md", true)
	writeDoc(t, root, id, "draft.md", "# Draft B\n")
	verifyRoundOn(t, root, id, "draft.md", false)
	writeDoc(t, root, id, "draft.md", "# Draft A\n")

	err := runQuiet(t, recipeOverrideGrantCmd, grantFindings(id, "verification_not_passed", "")...)
	if err == nil || !strings.Contains(err.Error(), "Run a full verify round on the current text") || strings.Contains(err.Error(), "Restore") {
		t.Fatalf("restoring round 2's text is a dead end, so only the full round is named; got %v", err)
	}
	if reason := specDoneBlock(t, root); !strings.Contains(reason, "Run a full verify round on the current text") || strings.Contains(reason, "Restore the text") {
		t.Errorf("the DONE block names the same way out:\n%s", reason)
	}
}

// Issue #200's review, 200-S3: a round of a document at the project root
// records the path "draft.md", which grant resolved in the recipe's
// directory, so the footer's --doc draft.md and no --doc both read the
// recipe's copy (or nothing) and were refused.
func TestOverrideGrant_ARoundAtTheProjectRootTakesTheFootersName(t *testing.T) {
	for _, copyInRecipe := range []bool{true, false} {
		for _, doc := range []string{"draft.md", ""} {
			name := "--doc " + doc
			if copyInRecipe {
				name += ", a copy in the recipe's directory"
			}
			t.Run(name, func(t *testing.T) {
				root, id := overrideRecipe(t, "blueprint", "verify")
				if !copyInRecipe {
					if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
						t.Fatal(err)
					}
				}
				path := filepath.Join(root, "draft.md")
				if err := os.WriteFile(path, []byte("# Draft, at the project root\n"), 0644); err != nil {
					t.Fatal(err)
				}
				h, _, _ := state.FileContentHash(path)
				writeVerifyLogEntries(t, root, id, state.VerifyLogEntry{
					Iteration: 1, Doc: "draft.md", DocPath: "draft.md", DocHash: h, Major: 2, FullPass: true,
					Dimensions: []string{"audit", "simulate", "verify"}, Status: "continue",
				})
				if err := runQuiet(t, recipeOverrideGrantCmd, grantFindings(id, "verification_not_passed", doc)...); err != nil {
					t.Fatalf("grant with the footer's --doc must be accepted: %v", err)
				}
				if recs, _ := state.ReadOverrides(root, id); len(recs) != 1 || recs[0].Doc != "draft.md" || recs[0].DocHash != h {
					t.Fatalf("the grant must be pinned to draft.md at the project root as the round read it (%s), got %+v", h, recs)
				}
			})
		}
	}
}

// Issue #200's review, 200-N2: the refusal of a --doc path to other text
// named the document by that path ("a revision of notes/draft.md"), which
// is not the document the gate judges.
func TestOverrideGrant_TheRefusalOfAPathNamesTheDocument(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	verifyRoundOn(t, root, id, "draft.md", true)
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes", "draft.md"), []byte("# Another draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := runQuiet(t, recipeOverrideGrantCmd, grantFindings(id, "verification_not_passed", filepath.Join("notes", "draft.md"))...)
	if err == nil || !strings.Contains(err.Error(), "judges a revision of draft.md other than the file --doc names") {
		t.Fatalf("the refusal names the document the gate judges; got %v", err)
	}
}

// revokeAfterEdit records a full round on draft.md, then grant, edits
// draft.md, and revokes the gate's override, returning what revoke
// printed.  grant appends the record to revoke.
func revokeAfterEdit(t *testing.T, grant func(root, id, h string)) string {
	t.Helper()
	root, id := overrideRecipe(t, "blueprint", "verify")
	writeDoc(t, root, id, "draft.md", "# Draft A\n")
	h := verifyRoundOn(t, root, id, "draft.md", true)
	grant(root, id, h)
	writeDoc(t, root, id, "draft.md", "# Draft A, edited since\n")
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "verification_not_passed", "--doc", "draft.md", "--reason", "the user changed their mind")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// appendGrant appends an override record of verification_not_passed on
// draft.md at hash, "" for one with no pin, as an older ledger has.
func appendGrant(t *testing.T, root, id, hash string) {
	t.Helper()
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "verification_not_passed", Doc: "draft.md", DocHash: hash, Findings: []string{"F-00000001"}, Reason: "the user decided",
	}); err != nil {
		t.Fatal(err)
	}
}

// Issue #200, item 4, and its review (200-B1, 200-S2): a grant stale only
// because the document changed since the round would apply again with the
// round's text back.  Revoking it said "nothing changes"; then it said it
// "applies again once the text the round read is back" and, in the same
// sentence, that revoked it will not; for a grant with no pin it said it
// applies again and that nothing changes.  It says once what the
// revocation takes away, from the verdict, which revoke does not work out
// again.
func TestOverrideRevoke_AGrantTheRoundsTextWouldReviveSaysSo(t *testing.T) {
	for name, grant := range map[string]func(root, id, h string){
		"pinned to the round's text": func(root, id, h string) { appendGrant(t, root, id, h) },
		"with no pin":                func(root, id, _ string) { appendGrant(t, root, id, "") },
	} {
		t.Run(name, func(t *testing.T) {
			out := revokeAfterEdit(t, grant)
			if !strings.Contains(out, "changed since") || !strings.Contains(out, "would have applied again with that text back; revoked, it will not") ||
				strings.Contains(out, "applies again once") || strings.Contains(out, "nothing changes") {
				t.Fatalf("the revocation takes away a grant the round's text would revive, and says so once:\n%s", out)
			}
		})
	}
	// A grant on another revision did not apply and would not with the
	// round's text back: the revocation changes nothing.
	out := revokeAfterEdit(t, func(root, id, _ string) { appendGrant(t, root, id, "sha256:other") })
	if !strings.Contains(out, "nothing changes") || strings.Contains(out, "with that text back") {
		t.Fatalf("a grant on another revision was never going to apply, so nothing changes:\n%s", out)
	}
}

// Issue #200's review, 200-B1: override list says which grants the
// round's text would revive, in the reason it prints, and promises no
// revival in the revert shape, where rule 3 blocks DONE with that text
// back (200-S1).
func TestOverrideList_SaysWhichGrantTheRoundsTextWouldRevive(t *testing.T) {
	list := func(t *testing.T, root, id string) string {
		t.Helper()
		out, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id, "--all")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("revivable", func(t *testing.T) {
		root, id := overrideRecipe(t, "blueprint", "verify")
		h := verifyRoundOn(t, root, id, "draft.md", true)
		appendGrant(t, root, id, h)
		writeDoc(t, root, id, "draft.md", "# Draft, edited since\n")
		if out := list(t, root, id); !strings.Contains(out, "it applies again once the text the round read is back") {
			t.Fatalf("the grant the round's text would revive says so:\n%s", out)
		}
	})
	t.Run("the revert shape", func(t *testing.T) {
		root, id := overrideRecipe(t, "blueprint", "verify")
		writeDoc(t, root, id, "draft.md", "# Draft A\n")
		verifyRoundOn(t, root, id, "draft.md", true)
		writeDoc(t, root, id, "draft.md", "# Draft B\n")
		b := verifyRoundOn(t, root, id, "draft.md", false)
		appendGrant(t, root, id, b)
		writeDoc(t, root, id, "draft.md", "# Draft A\n")
		out := list(t, root, id)
		if strings.Contains(out, "applies again") || !strings.Contains(out, "full verify round") {
			t.Fatalf("with round 2's text back rule 3 blocks DONE, so the list names the full round and no revival:\n%s", out)
		}
	})
}
