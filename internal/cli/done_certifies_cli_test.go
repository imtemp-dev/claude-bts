package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A stopped loop's order writes final.md with the open findings under its
// Known Uncertainties (bts #29).  The final.md gate (#194) gives that
// order, not a plain copy, which would drop the open findings: with no
// final.md, and with one written from other text.
func TestRoundCapRemedy_TheFinalMdGateGivesTheOrder(t *testing.T) {
	id := "r-cap-final"
	root, printed := capRecipe(t, id, "blueprint", "full")
	followRemedyGrantsOnly(t, root, id, printed)

	reason := markDone(t, root)
	if !strings.Contains(reason, "DONE is held by final_is_verified_draft") || !strings.Contains(reason, "Copy draft.md to final.md, then add each open finding") {
		t.Fatalf("no final.md at a stopped loop: want the order's step 2, got:\n%s", reason)
	}
	writeRecipeFile(t, root, id, "final.md", "# Other text\n")
	reason = markDone(t, root)
	if !strings.Contains(reason, "DONE is held by final_is_verified_draft") || !strings.Contains(reason, "so it was written from other text: delete it") {
		t.Fatalf("final.md from other text at a stopped loop: want the order's step 2, got:\n%s", reason)
	}
	writeFinal(t, root, id)
	if reason := markDone(t, root); strings.Contains(reason, "final_is_verified_draft") {
		t.Fatalf("the order's final.md passes the gate, got:\n%s", reason)
	}
}

// The precheck reads a verified document that is gone as missing, with
// the way back, not as an edit to re-verify (review S4).
func TestPrecheck_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	if os.Getenv("BTS_TEST_MISSING_CHILD") == "1" {
		root, id := specRecipe(t)
		writeDoc(t, root, id, "draft.md", "# Draft\n")
		verifyRoundOn(t, root, id, "draft.md", true)
		if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		fmt.Println("PRECHECK-START")
		_ = recipeAssessPrecheckCmd.RunE(recipeAssessPrecheckCmd, []string{id})
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPrecheck_ADeletedVerifiedDocumentIsNamedMissing$")
	cmd.Env = append(os.Environ(), "BTS_TEST_MISSING_CHILD=1")
	out, _ := cmd.CombinedOutput()
	_, precheck, ok := strings.Cut(string(out), "PRECHECK-START")
	if !ok {
		t.Fatalf("the child did not reach the precheck:\n%s", out)
	}
	if !strings.Contains(precheck, "UNDECIDED: draft.md is missing from") || !strings.Contains(precheck, "Put draft.md back") ||
		strings.Contains(precheck, "rule 3 requires /bts-verify") {
		t.Errorf("the precheck must name draft.md missing with the way back:\n%s", precheck)
	}
}
