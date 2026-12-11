package feature

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #202 item 3: a recipe past IMPLEMENT DONE with no deviation report
// printed no deviation line in its pull request, as if the sync step had
// not come up.  The body now says why there is none, from the record:
// an override stood in for the sync step, the recipe was moved past the
// marker on the command line, the report is gone after the gate passed,
// or the record does not say.
func TestPRBody_SaysWhyThereIsNoDeviationReport(t *testing.T) {
	hash := "sha256:" + strings.Repeat("c", 64)
	reason := "see /Users/someone/notes.md; fixes #12, cc @octocat"
	grant := func(t *testing.T, root, id string) {
		t.Helper()
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: "sync_after_test", Doc: state.CodeDoc, DocHash: hash, Reason: reason,
			Timestamp: "2026-12-01T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root, id string)
		want  string
	}{
		{
			name: "an override the marker passed under",
			setup: func(t *testing.T, root, id string) {
				grant(t, root, id)
				if err := state.AppendChangelog(root, id, &state.ChangelogEntry{
					Timestamp: "2026-12-01T00:00:05Z", Action: "phase", Result: "status → complete", Via: state.PhaseViaGate,
					Passed: &state.MarkerRecord{Marker: "IMPLEMENT DONE", Overrides: []state.OverrideRef{{Gate: "sync_after_test", Doc: state.CodeDoc, DocHash: hash}}},
				}); err != nil {
					t.Fatal(err)
				}
			},
			want: "- Deviation report: none; an override of the sync step is on the record (passed IMPLEMENT DONE under it)",
		},
		{
			name: "moved past IMPLEMENT DONE on the command line",
			setup: func(t *testing.T, root, id string) {
				if err := state.LogPhaseChangeVia(root, id, "test", "complete", state.PhaseViaCLI); err != nil {
					t.Fatal(err)
				}
			},
			want: "- Deviation report: none; the recipe was moved past IMPLEMENT DONE on the command line, without its gate, so the sync step did not run\n",
		},
		{
			name: "moved on the command line with a grant standing",
			setup: func(t *testing.T, root, id string) {
				grant(t, root, id)
				if err := state.LogPhaseChangeVia(root, id, "test", "complete", state.PhaseViaCLI); err != nil {
					t.Fatal(err)
				}
			},
			want: "on the command line, without its gate, so the sync step did not run; an override of the sync step had been granted before",
		},
		{
			name: "the gate passed and the report is gone",
			setup: func(t *testing.T, root, id string) {
				if err := state.LogMarkerPassed(root, id, "status", "complete", &state.MarkerRecord{Marker: "IMPLEMENT DONE"}); err != nil {
					t.Fatal(err)
				}
			},
			want: "- Deviation report: none; IMPLEMENT DONE passed through its gate, but the recipe's deviation.md is gone",
		},
		{
			name:  "no record of the change",
			setup: func(t *testing.T, root, id string) {},
			want:  "- Deviation report: none; how the recipe passed IMPLEMENT DONE was not recorded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			id := "r-001-skipped-sync"
			r := &state.RecipeState{ID: id, Type: "build", Phase: "complete"}
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, root, id)
			pc := &prContext{root: root, r: r, f: &Feature{ID: "f-003-x"}, plan: PlanItem{ID: "i1", Title: "x"}}
			body := prBody(pc, "")
			if !strings.Contains(body, tc.want) {
				t.Errorf("the body lacks %q:\n%s", tc.want, body)
			}
			for _, leak := range []string{"/Users/someone", "@octocat", "fixes #12", root} {
				if strings.Contains(body, leak) {
					t.Errorf("the body carries %q, which other people read:\n%s", leak, body)
				}
			}
		})
	}
}

// No deviation line where the record has nothing to say: before the sync
// step's gate, and for a deviation.md that exists but whose summary does
// not read (the gate checks only that it exists).
func TestPRBody_NoDeviationLineWithoutAReason(t *testing.T) {
	for _, tc := range []struct {
		name, phase, deviation string
	}{
		{name: "before the sync step", phase: "test"},
		{name: "a report whose summary does not read", phase: "complete", deviation: "# Deviation Report\n\n- **Deviations**: 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			id := "r-001-open"
			r := &state.RecipeState{ID: id, Type: "build", Phase: tc.phase}
			if err := state.SaveRecipeState(root, r); err != nil {
				t.Fatal(err)
			}
			if tc.deviation != "" {
				if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "deviation.md"), []byte(tc.deviation), 0644); err != nil {
					t.Fatal(err)
				}
			}
			pc := &prContext{root: root, r: r, f: &Feature{ID: "f-003-x"}, plan: PlanItem{ID: "i1", Title: "x"}}
			if body := prBody(pc, ""); strings.Contains(body, "Deviation report") {
				t.Errorf("no deviation line:\n%s", body)
			}
		})
	}
}

// bts #218 item 1: the note on a forced move past DONE is left out where
// completed_via already says it, for a recipe whose terminal phase is
// finalize.
func TestManifestDoneNote(t *testing.T) {
	for _, tc := range []struct {
		m    *Manifest
		want string
	}{
		{nil, ""},
		{&Manifest{Phase: "complete", CompletedVia: "gate"}, ""},
		{&Manifest{Phase: "complete", CompletedVia: "gate", MovedPastDone: "verify → implement, set on the command line"},
			"moved past DONE without its gate (verify → implement, set on the command line)"},
		{&Manifest{Phase: "finalize", CompletedVia: "forced", MovedPastDone: "verify → finalize, set on the command line"}, ""},
		{&Manifest{Phase: "finalize", CompletedVia: "unknown", MovedPastDone: "simulate → finalize, by bts recipe reconcile, which runs no gate"},
			"moved past DONE without its gate (simulate → finalize, by bts recipe reconcile, which runs no gate)"},
	} {
		if got := tc.m.doneNote(); got != tc.want {
			t.Errorf("doneNote(%+v) = %q, want %q", tc.m, got, tc.want)
		}
	}
}
