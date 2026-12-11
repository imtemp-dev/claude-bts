package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #186: `bts recipe log --phase` and `bts doctor` read the records a
// step leaves (review.md, deviation.md, the verify log), while the
// completion gates also accept an override of the step.  Under one, they
// warned or erred about a step the gates had let the recipe finish
// without.  They read the override view, so they agree with the gates.

// stderrOf runs fn and returns what it wrote to stderr.
func stderrOf(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { os.Stderr = saved }()
	fn()
	_ = w.Close()
	return <-done
}

// overrideView is the recipe's override view, as doctor reads it.
func overrideView(t *testing.T, root string, r *state.RecipeState) engine.OverrideView {
	t.Helper()
	v, err := engine.RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// issuesNaming returns the issues whose message names s, by level.
func issuesNaming(issues []doctorIssue, s string) map[string][]string {
	out := map[string][]string{}
	for _, iss := range issues {
		if strings.Contains(iss.message, s) {
			out[iss.level] = append(out[iss.level], iss.message)
		}
	}
	return out
}

// The review and the sync, each skipped under an override of its gate:
// in force while the recipe is short of IMPLEMENT DONE, and on the record
// once it passed IMPLEMENT DONE under it.
var skippedSteps = []struct{ gate, from, to, file string }{
	{"review_before_done", "review", "sync", "review.md"},
	{"sync_after_test", "sync", "status", "deviation.md"},
}

func TestOverrideAwareReaders_AStepSkippedUnderAnOverrideInForce(t *testing.T) {
	for _, step := range skippedSteps {
		t.Run(step.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, "blueprint", step.from)
			grantOnCode(t, root, id, step.gate)
			r, err := state.LoadRecipeState(root, id)
			if err != nil {
				t.Fatal(err)
			}

			logged := stderrOf(t, func() {
				if err := checkPhasePreConditions(root, r, step.to, false); err != nil {
					t.Errorf("--phase %s: %v", step.to, err)
				}
			})
			if strings.Contains(logged, "⚠") {
				t.Errorf("`recipe log --phase %s` warns though %s has an override in force: %q", step.to, step.gate, logged)
			}
			if want := "ℹ " + step.file + " not found, but " + step.gate + " is overridden (in force)"; !strings.Contains(logged, want) {
				t.Errorf("`recipe log --phase %s` must note %q, got %q", step.to, want, logged)
			}

			r.Phase = step.to
			got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, overrideView(t, root, r)), step.file)
			if len(got["error"])+len(got["warning"]) > 0 {
				t.Errorf("doctor reports %v though %s has an override in force", got, step.gate)
			}
			if want := step.file + " — missing, but " + step.gate + " is overridden (in force)"; len(got["info"]) != 1 || got["info"][0] != want {
				t.Errorf("doctor must note %q, got %v", want, got)
			}
		})
	}
}

func TestOverrideAwareReaders_AStepSkippedUnderAnOverrideIMPLEMENTDONEPassed(t *testing.T) {
	for _, step := range skippedSteps {
		t.Run(step.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, "blueprint", "status")
			grantOnCode(t, root, id, step.gate)
			recs, err := state.ReadOverrides(root, id)
			if err != nil || len(recs) != 1 {
				t.Fatalf("the grant: %+v %v", recs, err)
			}
			if err := state.LogMarkerPassed(root, id, "status", "complete", &state.MarkerRecord{
				Marker:    engine.MarkerImplementDone,
				Overrides: []state.OverrideRef{{Gate: step.gate, Doc: recs[0].Doc, DocHash: recs[0].DocHash}},
			}); err != nil {
				t.Fatal(err)
			}
			r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "complete"}
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}

			got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, overrideView(t, root, r)), step.file)
			if len(got["error"])+len(got["warning"]) > 0 {
				t.Errorf("doctor reports %v though IMPLEMENT DONE passed under an override of %s", got, step.gate)
			}
			if want := step.file + " — missing, but " + step.gate + " is overridden (passed IMPLEMENT DONE under it)"; len(got["info"]) != 1 || got["info"][0] != want {
				t.Errorf("doctor must note %q, got %v", want, got)
			}
		})
	}
}

// A grant the gate would not apply, because the code changed since it was
// granted, stands in for nothing.
func TestOverrideAwareReaders_AStaleGrantStandsInForNothing(t *testing.T) {
	for _, step := range skippedSteps {
		t.Run(step.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, "blueprint", step.from)
			grantOnCode(t, root, id, step.gate)
			if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = False\n"), 0644); err != nil {
				t.Fatal(err)
			}
			r, err := state.LoadRecipeState(root, id)
			if err != nil {
				t.Fatal(err)
			}
			logged := stderrOf(t, func() { _ = checkPhasePreConditions(root, r, step.to, false) })
			if !strings.Contains(logged, "⚠ "+step.file+" not found") {
				t.Errorf("a stale grant must leave the warning, got %q", logged)
			}
			r.Phase = step.to
			v := overrideView(t, root, r)
			if len(v.Stale) != 1 {
				t.Fatalf("the grant must be stale, got %+v", v)
			}
			got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, v), step.file)
			if len(got["error"])+len(got["warning"]) != 1 || len(got["info"]) != 0 {
				t.Errorf("a stale grant must leave the report, got %v", got)
			}
		})
	}
}

// A recipe moved to complete on the command line passed no gate, so a
// grant that stood then (here already stale: the code had changed) stands
// in for nothing.
func TestOverrideAwareReaders_AForcedCompletionExcusesNothing(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "status")
	grantOnCode(t, root, id, "review_before_done", "sync_after_test")
	if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = False\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := state.LogPhaseChangeVia(root, id, "status", "complete", state.PhaseViaCLI); err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "complete"}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	v := overrideView(t, root, r)
	if len(v.Passed) != 2 || !v.Passed[0].Forced {
		t.Fatalf("the fixture must record the grants as forced past the marker, got %+v", v.Passed)
	}
	for _, file := range []string{"review.md", "deviation.md"} {
		got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, v), file)
		if len(got["error"])+len(got["warning"]) != 1 || len(got["info"]) != 0 {
			t.Errorf("%s: no gate accepted the override, so the report must stay, got %v", file, got)
		}
	}
}

// A complete recipe set back past its marker reads its grants as standing
// again: `recipe log --phase sync` judges the grant as doctor will after
// the move, not as the history of the marker.
func TestOverrideAwareReaders_ARecipeSetBackJudgesTheGrantAfterTheMove(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "status")
	grantOnCode(t, root, id, "review_before_done")
	recs, err := state.ReadOverrides(root, id)
	if err != nil || len(recs) != 1 {
		t.Fatalf("the grant: %+v %v", recs, err)
	}
	if err := state.LogMarkerPassed(root, id, "status", "complete", &state.MarkerRecord{
		Marker:    engine.MarkerImplementDone,
		Overrides: []state.OverrideRef{{Gate: "review_before_done", Doc: recs[0].Doc, DocHash: recs[0].DocHash}},
	}); err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: id, Type: "blueprint", Phase: "complete"}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = False\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// skipped directly: moving a complete recipe back also asks for the
	// spec's confirmation, which this fixture does not record.
	logged := stderrOf(t, func() { skipped(root, r, "sync", "review.md", "review_before_done", "run /bts-review first") })
	if !strings.Contains(logged, "⚠ review.md not found") {
		t.Errorf("set back to sync, the grant is stale (the code changed), so the warning stays; got %q", logged)
	}
}

// The debug recipe's lifecycle reaches IMPLEMENT DONE, so its review is
// one review_before_done checks.
func TestOverrideAwareReaders_ADebugRecipe(t *testing.T) {
	root, id := overrideRecipe(t, "debug", "status")
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, overrideView(t, root, r)), "review.md"); len(got["error"]) != 1 {
		t.Fatalf("with no override, the missing review is an error, got %v", got)
	}
	grantOnCode(t, root, id, "review_before_done")
	got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, overrideView(t, root, r)), "review.md")
	if len(got["error"])+len(got["warning"]) != 0 || len(got["info"]) != 1 {
		t.Errorf("under an override in force, the missing review is a note, got %v", got)
	}
}

// doctor's other check of the review, "test without review", reads the
// view too: a review skipped under an override logs no review action.
func TestOverrideAwareReaders_TestWithoutReviewUnderAnOverride(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "status")
	for _, a := range []string{"implement", "test"} {
		if err := state.AppendChangelog(root, id, &state.ChangelogEntry{Action: a, Result: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(root, id)
	if got := issuesNaming(checkFlowCompliance(dir, r, overrideView(t, root, r)), "test without review"); len(got["warning"]) != 1 {
		t.Fatalf("with no override, a test with no review is a warning, got %v", got)
	}
	grantOnCode(t, root, id, "review_before_done")
	if got := issuesNaming(checkFlowCompliance(dir, r, overrideView(t, root, r)), "test without review"); len(got) != 0 {
		t.Errorf("doctor still reports %v though review_before_done has an override in force", got)
	}
}

// With no override, the missing step is reported as before.
func TestOverrideAwareReaders_AStepSkippedWithNoOverrideIsReported(t *testing.T) {
	for _, step := range skippedSteps {
		t.Run(step.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, "blueprint", step.from)
			r, err := state.LoadRecipeState(root, id)
			if err != nil {
				t.Fatal(err)
			}
			logged := stderrOf(t, func() { _ = checkPhasePreConditions(root, r, step.to, false) })
			if !strings.Contains(logged, "⚠ "+step.file+" not found") {
				t.Errorf("`recipe log --phase %s` must warn that %s is missing, got %q", step.to, step.file, logged)
			}
			r.Phase = step.to
			got := issuesNaming(checkDocuments(state.RecipeDir(root, id), r, overrideView(t, root, r)), step.file)
			if len(got["error"])+len(got["warning"]) != 1 {
				t.Errorf("doctor must report the missing %s, got %v", step.file, got)
			}
		})
	}
}

// passDoneUnderGrants copies draft.md to final.md, as the Finalize step
// does first, then ends turns with DONE, granting each gate the block
// names as the block says, until DONE passes.
func passDoneUnderGrants(t *testing.T, root, id string) {
	t.Helper()
	draft, err := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeDoc(t, root, id, "final.md", string(draft))
	for i := 0; i < 8; i++ {
		reason := specDoneBlock(t, root)
		if reason == "" {
			if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
				t.Fatalf("DONE must move the recipe to finalize, got %q", r.Phase)
			}
			return
		}
		m := footerGrantRe.FindStringSubmatch(reason)
		if m == nil {
			t.Fatalf("DONE is blocked with no grant offered: %q", reason)
		}
		args := append([]string{"recipe", "override", "grant"}, strings.Fields(m[1])...)
		args = append(args, strings.Fields(strings.ReplaceAll(m[2], "<F-...>", "F-00000001"))...)
		args = append(args, "--reason", "the user decided")
		if err := runQuiet(t, recipeOverrideGrantCmd, args...); err != nil {
			t.Fatalf("grant %v: %v", args, err)
		}
	}
	t.Fatal("DONE never passed")
}

// DONE passed under verification_not_passed with two majors open: the
// round-cap exit of #29.  doctor's verify-log check erred "0 critical, 2
// major unresolved" in every phase after it, though DONE had passed.
func TestOverrideAwareReaders_TheVerifyLogAfterDonePassedUnderAnOverride(t *testing.T) {
	root, id := specRecipeAtDone(t)
	// A design recipe: a blueprint's DONE also wants a sync-check, which
	// takes no override.
	before := &state.RecipeState{ID: id, Type: "design", Phase: "verify"}
	if err := state.SaveRecipeState(root, before); err != nil {
		t.Fatal(err)
	}
	if got := issuesNaming(checkVerifyLog(root, before, overrideView(t, root, before)), "unresolved"); len(got["error"]) != 1 {
		t.Fatalf("before DONE, with no override, the open majors are an error, got %v", got)
	}

	passDoneUnderGrants(t, root, id)
	for _, phase := range []string{"finalize", "implement", "complete"} {
		r := &state.RecipeState{ID: id, Type: "design", Phase: phase}
		got := issuesNaming(checkVerifyLog(root, r, overrideView(t, root, r)), "unresolved")
		if len(got["error"])+len(got["warning"]) > 0 {
			t.Errorf("phase %s: DONE passed under an override of verification_not_passed, yet doctor reports %v", phase, got)
		}
		want := "verify-log: 0 critical, 2 major unresolved, but verification_not_passed is overridden (passed DONE under it)"
		if len(got["info"]) != 1 || got["info"][0] != want {
			t.Errorf("phase %s: doctor must note %q, got %v", phase, want, got)
		}
	}
}

// A round DONE did not pass under stays an error: draft.md edited and
// verified again after DONE.  Another document's round after DONE is not
// one DONE judges, so doctor does not err on it (issue #203); draft.md's
// round, passed under the grant, stays a note.
func TestOverrideAwareReaders_ALaterRoundIsNotExcused(t *testing.T) {
	root, id := specRecipeAtDone(t)
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "design", Phase: "verify"}); err != nil {
		t.Fatal(err)
	}
	passDoneUnderGrants(t, root, id)
	writeDoc(t, root, id, "wireframe.md", "# Wireframe\n")
	verifyRoundOn(t, root, id, "wireframe.md", true)
	r := &state.RecipeState{ID: id, Type: "design", Phase: "finalize"}
	if got := issuesNaming(checkVerifyLog(root, r, overrideView(t, root, r)), "unresolved"); len(got["error"]) != 0 || len(got["info"]) != 1 {
		t.Errorf("another document's round is not DONE's: draft.md's excused round stays a note, got %v", got)
	}

	for _, c := range []struct{ name, doc, body string }{
		{"draft.md edited and verified again", "draft.md", "# Draft, edited after DONE\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := specRecipeAtDone(t)
			if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "design", Phase: "verify"}); err != nil {
				t.Fatal(err)
			}
			passDoneUnderGrants(t, root, id)
			writeDoc(t, root, id, c.doc, c.body)
			verifyRoundOn(t, root, id, c.doc, true)
			r := &state.RecipeState{ID: id, Type: "design", Phase: "finalize"}
			got := issuesNaming(checkVerifyLog(root, r, overrideView(t, root, r)), "unresolved")
			if len(got["error"]) != 1 || len(got["info"]) != 0 {
				t.Errorf("DONE passed under a grant on another round, so this one stays an error, got %v", got)
			}
		})
	}
}

// An override in force of verification_not_passed, before DONE, leaves
// the error: the recipe is still in its verify loop, and DONE has not
// passed.
func TestOverrideAwareReaders_TheVerifyLogUnderAnOverrideInForce(t *testing.T) {
	root, id := specRecipeAtDone(t)
	if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "")...); err != nil {
		t.Fatal(err)
	}
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	v := overrideView(t, root, r)
	if len(v.InForce) != 1 {
		t.Fatalf("the grant must be in force, got %+v", v)
	}
	if got := issuesNaming(checkVerifyLog(root, r, v), "unresolved"); len(got["error"]) != 1 {
		t.Errorf("before DONE, the open majors stay an error, got %v", got)
	}
}
