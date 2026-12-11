package cli

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// buildReviewRecipe is a build recipe ready for DONE but for its review of
// final.md: the skeleton built and both invariants red on the code as it
// is, final.md written, and verify.max_rounds=3.
func buildReviewRecipe(t *testing.T) (root, id string) {
	t.Helper()
	root, id = newBuildFixture(t)
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Type, r.Phase = "build", "falsify"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 3\n")
	writeRecipeFile(t, root, id, "final.md", "# Build spec\n")
	hash, err := engine.CodeHash(root, id)
	if err != nil || hash == "" {
		t.Fatalf("code hash: %q, %v", hash, err)
	}
	ev := &state.BuildEvidence{Skeleton: &state.CommandRun{Command: "true", CodeHash: hash}, Falsifiers: map[string]*state.Falsifier{}}
	for _, inv := range []string{"INV-001", "INV-002"} {
		ev.Falsifiers[inv] = &state.Falsifier{Command: "false", Red: &state.CommandRun{Command: "false", ExitCode: 1, CodeHash: hash}}
	}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	return root, id
}

// reviewFinal records a review round of final.md as bts-recipe-build step
// 11 does, two majors found, and returns what `bts recipe log` printed.
func reviewFinal(t *testing.T, root, id, scope string, i int) string {
	t.Helper()
	v := writeRecipeFile(t, root, id, "verification.md", capBlock(fmt.Sprintf("final r%d", i)))
	return runRecipeLog(t, root, id, "--from-verification", v, "--doc", "final.md", "--scope", scope, "--dimension", "verify")
}

var printedReviewGrant = regexp.MustCompile(`bts recipe override grant (\S+) --gate build_review_clean((?: --finding \S+)+) --reason "([^"]*)"`)

// Issue #209's review, 209-B2 and S1, end to end: the round that reaches
// the cap prints the order and not the delta note that says to review
// again; the precheck prints the same order; the grant it prints runs as
// printed, after which the precheck finalizes and DONE passes; and doctor
// then reads the open majors as excused, not as an error.
func TestBuildReview_TheCappedRoundsReadersAgreeEndToEnd(t *testing.T) {
	root, id := buildReviewRecipe(t)
	_ = reviewFinal(t, root, id, "full", 1)
	second := reviewFinal(t, root, id, "delta", 2)
	if !strings.Contains(second, "review final.md again at full scope") {
		t.Errorf("a delta round the loop goes on from keeps the gate's note:\n%s", second)
	}
	third := reviewFinal(t, root, id, "delta", 3)
	if !strings.Contains(third, "[ROUND CAP]") || !printedReviewGrant.MatchString(third) {
		t.Fatalf("the third round reaches the cap and prints the grant:\n%s", third)
	}
	if strings.Contains(third, "review final.md again") {
		t.Errorf("the capped round prints the order alone, not the note that says to review again:\n%s", third)
	}

	r, _ := state.LoadRecipeState(root, id)
	var out bytes.Buffer
	if code := precheckBuild(&out, io.Discard, root, r, ""); code != 10 || !printedReviewGrant.MatchString(out.String()) {
		t.Fatalf("the precheck prints the stop's order with its grant, exit %d:\n%s", code, out.String())
	}

	m := printedReviewGrant.FindStringSubmatch(third)
	args := []string{"recipe", "override", "grant", m[1], "--gate", "build_review_clean"}
	args = append(args, strings.Fields(m[2])...)
	args = append(args, "--reason", m[3])
	t.Chdir(root)
	if err := runQuiet(t, recipeOverrideGrantCmd, args...); err != nil {
		t.Fatalf("the printed grant runs as printed: %v", err)
	}
	out.Reset()
	if code := precheckBuild(&out, io.Discard, root, r, ""); code != 0 {
		t.Fatalf("under the grant the precheck finalizes, exit %d:\n%s", code, out.String())
	}
	if res, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"}); err != nil || res.Decision == "block" {
		t.Fatalf("under the grant DONE passes: %v\n%s", err, res.Reason)
	}
	r, _ = state.LoadRecipeState(root, id)
	if r.Phase != "finalize" {
		t.Fatalf("DONE moves the recipe to finalize, got %s", r.Phase)
	}
	got := issuesNaming(checkVerifyLog(state.RecipeDir(root, id), id, overrideView(t, root, r)), "unresolved")
	if len(got["error"]) != 0 || len(got["info"]) != 1 || !strings.Contains(got["info"][0], "build_review_clean is overridden") {
		t.Errorf("past DONE under the grant the open majors are excused, got %v", got)
	}
}

// 209-S2: grant refuses an override of build_review_clean while final.md's
// review runs on, where no gate would read it.
func TestBuildReview_GrantIsRefusedBeforeTheReviewStops(t *testing.T) {
	root, id := buildReviewRecipe(t)
	_ = reviewFinal(t, root, id, "full", 1)
	t.Chdir(root)
	err := runQuiet(t, recipeOverrideGrantCmd, "recipe", "override", "grant", id, "--gate", "build_review_clean",
		"--no-findings", "--reason", "x")
	if err == nil || !strings.Contains(err.Error(), "final.md's review is not stopped") {
		t.Fatalf("a review still running takes no grant, got %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
		t.Errorf("nothing is recorded, got %+v", recs)
	}
}
