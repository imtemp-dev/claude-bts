package cli

import (
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #54 (trial problem #195), through `bts recipe log`: a fix recipe's
// full pass on fix-spec.md left only resolvable minors, their fix was
// checked by a confirm round, and rule 3 then refused FIX DONE because
// only a full pass moved fix-spec.md's verified revision.
func TestRecipeLog_FixSpecConfirmRoundClearsRule3(t *testing.T) {
	id := "r-054-fix"
	root := newRecipeFixture(t, id, "implement", 0, 0, nil)
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Type = "fix"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	writeRecipeFile(t, root, id, "fix-spec.md", "# Fix spec\n\nroot cause\n")

	v := writeRecipeFile(t, root, id, "verification.md", confirmBlock(0, 0, 1,
		`{"severity": "minor_resolvable", "title": "the repro names no command", "anchor": "Repro"}`, ""))
	runRecipeLog(t, root, id, "--from-verification", v, "--doc", "fix-spec.md", "--scope", "full", "--dimension", "verify")

	writeRecipeFile(t, root, id, "fix-spec.md", "# Fix spec\n\nroot cause, repro command named\n")
	fid := state.FindingID("fix-spec.md", "the repro names no command")
	v = writeRecipeFile(t, root, id, "verification.md", confirmBlock(0, 0, 0, "", `"`+fid+`"`))
	out := runRecipeLog(t, root, id, "--from-verification", v, "--doc", "fix-spec.md", "--scope", "confirm", "--dimension", "verify")

	entries, _ := state.ReadVerifyLog(root, id)
	if len(entries) != 2 || entries[1].Scope != "confirm" {
		t.Fatalf("the confirm round records, got %d entries:\n%s", len(entries), out)
	}
	if dirty, _ := state.DirtyVerifiedDocs(root, id); len(dirty) != 0 {
		t.Fatalf("a clean confirm round absorbs the fix to fix-spec.md, so FIX DONE's rule 3 passes; got dirty %v", dirty)
	}
}
