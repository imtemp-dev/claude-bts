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

// Issue #200, item 4: a grant stale only because the document changed
// since the round would apply again with the round's text back.  Revoking
// it said "nothing changes"; it says what the revocation takes away.
func TestOverrideRevoke_AGrantTheRoundsTextWouldReviveSaysSo(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	writeDoc(t, root, id, "draft.md", "# Draft A\n")
	verifyRoundOn(t, root, id, "draft.md", true)
	if err := runQuiet(t, recipeOverrideGrantCmd, grantFindings(id, "verification_not_passed", "")...); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, root, id, "draft.md", "# Draft A, edited since\n")
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "verification_not_passed", "--doc", "draft.md", "--reason", "the user changed their mind")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "applies again once the text the round read is back") ||
		!strings.Contains(out, "revoked, it will not apply with that text back either") || strings.Contains(out, "nothing changes") {
		t.Fatalf("the revocation takes away a grant the round's text would revive, and says so:\n%s", out)
	}
}
