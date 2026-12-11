package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// doctorRecipe is a recipe of type typ in phase, with each round of log
// recorded as given.
func doctorRecipe(t *testing.T, typ, phase string, log ...state.VerifyLogEntry) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-203"
	if err := os.MkdirAll(state.RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: phase}); err != nil {
		t.Fatal(err)
	}
	for i := range log {
		if err := state.AppendVerifyLog(root, id, &log[i]); err != nil {
			t.Fatal(err)
		}
	}
	return root, id
}

// Issue #203, part 1: doctor read the log's last line, while each
// completion gate reads its own round: draft.md's for the spec types,
// final.md's review for a build recipe, none for a fix recipe.  Another
// document's round with majors, logged last, made doctor err for good.
// A build recipe's DONE holds on the first delta round after final.md's
// last full pass that found a major, whatever the deltas after it found
// (issue #203's review).
func TestCheckVerifyLog_ReadsTheRoundTheGateJudges(t *testing.T) {
	major := func(doc string) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: 2, Doc: doc, Major: 2, FullPass: true, Status: "continue"}
	}
	clean := func(doc string) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: 1, Doc: doc, FullPass: true, Status: "converged"}
	}
	round := func(i, majors int, full bool) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: i, Doc: "final.md", Major: majors, FullPass: full, Status: "continue"}
	}
	for _, c := range []struct {
		name, typ, mode string
		log             []state.VerifyLogEntry
		errs            bool
	}{
		{"a design's clean draft.md, then a wireframe.md round with majors", "design", "", []state.VerifyLogEntry{clean("draft.md"), major("wireframe.md")}, false},
		{"a blueprint's draft.md with majors, then a clean wireframe.md round", "blueprint", "", []state.VerifyLogEntry{major("draft.md"), clean("wireframe.md")}, true},
		{"a build recipe's clean final.md review, then a domain.md round with majors", "build", "", []state.VerifyLogEntry{clean("final.md"), major("domain.md")}, false},
		{"a build recipe's final.md review with majors", "build", "", []state.VerifyLogEntry{major("final.md")}, true},
		{"a build recipe's clean full review, a delta with a major, then a clean delta", "build", "",
			[]state.VerifyLogEntry{round(1, 0, true), round(2, 1, false), round(3, 0, false)}, true},
		{"a build recipe's full review with a major, then a clean delta", "build", "",
			[]state.VerifyLogEntry{round(1, 1, true), round(2, 0, false)}, false},
		{"a build recipe's delta with a major, then a clean full review", "build", "",
			[]state.VerifyLogEntry{round(1, 0, true), round(2, 1, false), round(3, 0, true)}, false},
		// An express recipe's DONE runs `bts verify` on final.md
		// (build_verify_clean) and reads no round's findings.
		{"an express build recipe's final.md round with majors", "build", state.ModeExpress, []state.VerifyLogEntry{major("final.md")}, false},
		{"a fix recipe's fix-spec.md with majors: FIX DONE reads no round's findings", "fix", "", []state.VerifyLogEntry{major("fix-spec.md")}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := doctorRecipe(t, c.typ, "verify", c.log...)
			r, err := state.LoadRecipeState(root, id)
			if err != nil {
				t.Fatal(err)
			}
			if c.mode != "" {
				r.Mode = c.mode
				if err := state.SaveRecipeState(root, r); err != nil {
					t.Fatal(err)
				}
			}
			got := issuesNaming(checkVerifyLog(root, r, engine.OverrideView{}), "unresolved")
			if errs := len(got["error"]) > 0; errs != c.errs {
				t.Errorf("doctor errs %v, want %v: %v", errs, c.errs, got)
			}
		})
	}
}

// A build recipe that passed DONE under build_review_clean, granted on the
// text final.md's last round read, is excused the majors of the earlier
// delta that holds the gate: the grant is pinned to the round the gate
// judges, not to the delta (issue #203's review).
func TestCheckVerifyLog_ABuildGrantExcusesTheDeltaThatHoldsTheGate(t *testing.T) {
	root, id := doctorRecipe(t, "build", "implement",
		state.VerifyLogEntry{Iteration: 1, Doc: "final.md", DocHash: "h1", FullPass: true, Status: "continue"},
		state.VerifyLogEntry{Iteration: 2, Doc: "final.md", DocHash: "h2", Major: 1, Status: "continue"},
		state.VerifyLogEntry{Iteration: 3, Doc: "final.md", DocHash: "h3", Major: 1, Status: "failed",
			FailedBy: state.FailedByRoundCap, RoundCap: 3})
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	grant := func(hash string) engine.OverrideView {
		return engine.OverrideView{Passed: []engine.PassedOverride{{
			OverrideRecord: state.OverrideRecord{Gate: "build_review_clean", Doc: "final.md", DocHash: hash, Reason: "cap"},
			Marker:         "DONE", Recorded: true,
		}}}
	}
	got := issuesNaming(checkVerifyLog(root, r, grant("h3")), "unresolved")
	if len(got["error"]) != 0 || len(got["info"]) != 1 || !strings.Contains(got["info"][0], "0 critical, 1 major") {
		t.Errorf("DONE passed under the grant on round 3's text: want a note on round 2's major, got %v", got)
	}
	if got := issuesNaming(checkVerifyLog(root, r, grant("h2")), "unresolved"); len(got["error"]) != 1 {
		t.Errorf("a grant on another revision than the judged round's excuses nothing, got %v", got)
	}
}

// The error on the judged round takes the stop's summary as its fix only
// when the stop is that round's.  A design whose draft.md round has majors
// and runs on, with wireframe.md's round stopped at the cap logged last,
// keeps "fix and re-verify" on draft.md's error and names wireframe.md's
// stop beside it.  A build recipe stopped on final.md's last round has its
// error on an earlier delta, and the gate's block there is the stop's
// order (issue #203's review).
func TestRecipeVerifyIssues_TheStopsSummaryIsTheFixOnlyForItsOwnRound(t *testing.T) {
	stopped := func(doc string, i int) state.VerifyLogEntry {
		return state.VerifyLogEntry{Iteration: i, Doc: doc, DocHash: "h" + doc, Major: 1, FullPass: true, Status: "failed",
			FailedBy: state.FailedByRoundCap, RoundCap: 3}
	}
	read := func(t *testing.T, root, id string) ([]doctorIssue, engine.LoopStop) {
		t.Helper()
		writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_rounds: 3\n")
		r, err := state.LoadRecipeState(root, id)
		if err != nil {
			t.Fatal(err)
		}
		stop, ok := engine.ReadLoopStop(root, r)
		if !ok || stop.Lifted != "" {
			t.Fatalf("the fixture's loop is not stopped: %v %+v", ok, stop)
		}
		return recipeVerifyIssues(root, r, engine.OverrideView{}), stop
	}

	t.Run("a design stopped on wireframe.md", func(t *testing.T) {
		root, id := doctorRecipe(t, "design", "verify",
			state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", Major: 2, FullPass: true, Status: "continue"},
			stopped("wireframe.md", 3))
		issues, stop := read(t, root, id)
		kept, warned := false, false
		for _, is := range issues {
			kept = kept || (is.level == "error" && strings.Contains(is.message, "0 critical, 2 major") && is.fix == verifyFixHint)
			warned = warned || (strings.Contains(is.message, "stopped itself on round 3 of wireframe.md") && is.fix == stop.Summary())
		}
		if !kept || !warned {
			t.Errorf("draft.md's error keeps its fix %v, wireframe.md's stop is named beside it %v: %+v", kept, warned, issues)
		}
	})

	t.Run("a build recipe stopped on final.md's last delta", func(t *testing.T) {
		root, id := doctorRecipe(t, "build", "verify",
			state.VerifyLogEntry{Iteration: 1, Doc: "final.md", DocHash: "h1", FullPass: true, Status: "continue"},
			state.VerifyLogEntry{Iteration: 2, Doc: "final.md", DocHash: "h2", Major: 2, Status: "continue"},
			state.VerifyLogEntry{Iteration: 3, Doc: "final.md", DocHash: "h3", Major: 1, Status: "failed",
				FailedBy: state.FailedByRoundCap, RoundCap: 3})
		issues, stop := read(t, root, id)
		if len(issues) != 1 || issues[0].level != "error" || !strings.Contains(issues[0].message, "0 critical, 2 major") ||
			issues[0].fix != stop.Summary() {
			t.Errorf("want one error on round 2's majors with the stop's summary as its fix, got %+v", issues)
		}
	})
}

// JudgedRound is the round ReadLoopStop reads the stop from, wherever
// that round failed: one rule for doctor and the stop (issue #203's
// review).
func TestJudgedRound_IsTheRoundTheStopIsReadFrom(t *testing.T) {
	for _, c := range []struct {
		typ, mode, doc string
		judged         bool
	}{
		{"", "", "draft.md", true}, {"analyze", "", "draft.md", true}, {"design", "", "draft.md", true},
		{"blueprint", "", "draft.md", true}, {"debug", "", "draft.md", true}, {"unknown", "", "draft.md", true},
		{"build", "", "final.md", true}, {"build", state.ModeExpress, "final.md", false}, {"fix", "", "fix-spec.md", false},
	} {
		t.Run(c.typ+c.mode, func(t *testing.T) {
			root, id := doctorRecipe(t, c.typ, "verify",
				state.VerifyLogEntry{Iteration: 3, Doc: c.doc, DocHash: "h", Major: 1, FullPass: true, Status: "failed",
					FailedBy: state.FailedByRoundCap, RoundCap: 3},
				state.VerifyLogEntry{Iteration: 1, Doc: "other.md", FullPass: true, Status: "converged"})
			writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_rounds: 3\n")
			r, _ := state.LoadRecipeState(root, id)
			r.Mode = c.mode
			judged, findings := engine.JudgedRound(root, r)
			if (judged != nil) != c.judged {
				t.Fatalf("JudgedRound = %+v, want a round %v", judged, c.judged)
			}
			stop, ok := engine.ReadLoopStop(root, r)
			if !c.judged {
				if findings != nil || ok {
					t.Errorf("no round judged: findings %+v, stop %v on %+v", findings, ok, stop.Round)
				}
				return
			}
			if findings == nil || findings.Doc != judged.Doc || findings.Iteration != judged.Iteration {
				t.Errorf("findings = %+v, want the judged round", findings)
			}
			if !ok || stop.Round.Doc != judged.Doc || stop.Round.Iteration != judged.Iteration {
				t.Errorf("ReadLoopStop = %v on %s/%d, want JudgedRound's %s/%d", ok, stop.Round.Doc, stop.Round.Iteration, judged.Doc, judged.Iteration)
			}
		})
	}
}

// The loop's stop is read from final.md's last round, not from the delta
// that holds DONE: after the convergence budget stopped a delta round and
// the user chose another review, a clean delta after it leaves the loop
// running, and doctor's error on the stopped delta keeps "fix and
// re-verify", since the gate asks for a full pass.
func TestReadLoopStop_ABuildRecipesStopIsOnItsLastRound(t *testing.T) {
	root, id := doctorRecipe(t, "build", "verify",
		state.VerifyLogEntry{Iteration: 1, Doc: "final.md", DocHash: "h1", FullPass: true, Status: "continue"},
		state.VerifyLogEntry{Iteration: 2, Doc: "final.md", DocHash: "h2", Major: 1, Status: "failed", FailedBy: state.FailedByConvergence},
		state.VerifyLogEntry{Iteration: 3, Doc: "final.md", DocHash: "h3", Status: "continue"})
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if stop, ok := engine.ReadLoopStop(root, r); ok {
		t.Errorf("a clean delta after the budget's stop: the loop is not stopped, got the stop on round %d", stop.Round.Iteration)
	}
	issues := recipeVerifyIssues(root, r, engine.OverrideView{})
	if len(issues) != 1 || issues[0].level != "error" || issues[0].fix != verifyFixHint {
		t.Errorf("want one error on round 2's major with its own fix, got %+v", issues)
	}
}

// Issue #203, part 2: a fix recipe was told review.md and deviation.md
// are missing, though FIX DONE checks neither and a fix recipe has no sync
// step; the other types still are.  Doctor's flow check agrees, and a
// fix recipe moved to sync or status is told it has no such phase.
func TestDoctorAndRecipeLog_AFixRecipeIsNotToldReviewOrDeviationIsMissing(t *testing.T) {
	for _, c := range []struct {
		typ  string
		told bool
	}{{"fix", false}, {"debug", true}} {
		t.Run(c.typ, func(t *testing.T) {
			root, id := doctorRecipe(t, c.typ, "sync")
			dir := state.RecipeDir(root, id)
			if err := os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "changelog.jsonl"),
				[]byte("{\"action\":\"implement\"}\n{\"action\":\"test\"}\n"), 0644); err != nil {
				t.Fatal(err)
			}
			r, _ := state.LoadRecipeState(root, id)
			told := false
			for _, is := range checkDocuments(dir, r, engine.OverrideView{}) {
				told = told || strings.Contains(is.message, "review.md")
			}
			if told != c.told {
				t.Errorf("doctor names a missing review.md: %v, want %v", told, c.told)
			}
			flow := false
			for _, is := range checkFlowCompliance(dir, r, engine.OverrideView{}) {
				flow = flow || strings.Contains(is.message, "test without review")
			}
			if flow != c.told {
				t.Errorf("doctor's flow check names a test without review: %v, want %v", flow, c.told)
			}

			r.Phase = "review"
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}
			out := runRecipeLog(t, root, id, "--phase", "sync")
			if got := strings.Contains(out, "review.md"); got != c.told {
				t.Errorf("--phase sync names a missing review.md: %v, want %v:\n%s", got, c.told, out)
			}
			if got := strings.Contains(out, "a fix recipe has no sync phase"); got == c.told {
				t.Errorf("--phase sync says a fix recipe has no sync phase: %v, want %v:\n%s", got, !c.told, out)
			}
			out = runRecipeLog(t, root, id, "--phase", "status")
			if got := strings.Contains(out, "deviation.md"); got != c.told {
				t.Errorf("--phase status names a missing deviation.md: %v, want %v:\n%s", got, c.told, out)
			}
			if got := strings.Contains(out, "a fix recipe has no status phase"); got == c.told {
				t.Errorf("--phase status says a fix recipe has no status phase: %v, want %v:\n%s", got, !c.told, out)
			}
		})
	}
}
