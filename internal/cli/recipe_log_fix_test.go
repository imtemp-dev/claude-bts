package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #58: a fix recipe's Step 6 records each round on fix-spec.md as
// verify only, and FIX DONE never reads a round's dimensions.  So the
// round is not told it cannot count toward completion or to run audit
// too; the round cap is still reported, and a clean round converges.
func TestRecipeLog_FixRecipeIsNotToldItsVerifyRoundCannotCount(t *testing.T) {
	root := newRecipeFixture(t, "r-f01", "verify", 0, 0, nil)
	rs, err := state.LoadRecipeState(root, "r-f01")
	if err != nil {
		t.Fatal(err)
	}
	rs.Type = "fix"
	if err := state.SaveRecipeState(root, rs); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 3\n  max_rounds: 6\n")
	spec := filepath.Join(root, ".bts", "specs", "recipes", "r-f01", "fix-spec.md")
	if err := os.WriteFile(spec, []byte("# Fix spec\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// /bts-verify writes the round's output here, as in a real run.
	if err := os.WriteFile(filepath.Join(filepath.Dir(spec), "verification.md"), []byte("# Verification\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Step 6 as the fix skill writes it.
	step6 := []string{"--doc", ".bts/specs/recipes/r-f01/fix-spec.md", "--dimension", "verify", "--scope", "full"}
	found := runRecipeLog(t, root, append([]string{"r-f01", "--iteration", "1", "--critical", "1", "--major", "0", "--minor-resolvable", "0"}, step6...)...)
	clean := runRecipeLog(t, root, append([]string{"r-f01", "--iteration", "2", "--critical", "0", "--major", "0", "--minor-resolvable", "0"}, step6...)...)

	for name, out := range map[string]string{"a round with findings": found, "a clean round": clean} {
		for _, wrong := range []string{"cannot count toward completion", "qualifying", "Completion needs every dimension", "Run verify and audit"} {
			if strings.Contains(out, wrong) {
				t.Errorf("%s on fix-spec.md: FIX DONE reads no dimensions, yet the output says %q:\n%s", name, wrong, out)
			}
		}
	}
	entries, err := state.ReadVerifyLog(root, "r-f01")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 rounds logged, got %d", len(entries))
	}
	if got := entries[1].Status; got != "converged" {
		t.Errorf("a clean full verify round is the fix recipe's whole bar: status %q, want converged", got)
	}
	// The round cap still applies to every round (`Rounds: N/6` on stdout).
	if entries[1].RoundCap != 6 {
		t.Errorf("round_cap = %d, want 6", entries[1].RoundCap)
	}
}

// The blueprint's rule stands: a blueprint round on one dimension is still
// told it cannot count.
func TestRecipeLog_BlueprintVerifyOnlyRoundStillReportsTheCost(t *testing.T) {
	root := newRecipeFixture(t, "r-f02", "draft", 0, 0, nil)
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 3\n  max_rounds: 6\n")
	out := runRecipeLog(t, root, "r-f02", "--iteration", "1", "--critical", "0",
		"--doc", "draft.md", "--scope", "full", "--dimension", "verify")
	if !strings.Contains(out, "Completion needs every dimension") || !strings.Contains(out, "cannot count toward") {
		t.Errorf("a blueprint verify-only round keeps both notes, got:\n%s", out)
	}
}
