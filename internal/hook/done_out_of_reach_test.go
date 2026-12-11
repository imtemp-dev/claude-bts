package hook

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #218 (review R-B1): a recipe moved past DONE without its gate and
// left in finalize is not active, so the session-start hint sent it to
// /bts-implement, which refuses it, and a DONE marker reached nothing.
// The hint names the way back into its spec loop, and a DONE marker with
// no recipe active is refused with it.  A recipe DONE's gate passed keeps
// the hint to implement, and its DONE is not refused.
func TestFinalizeMovedPastDone_HintAndMarkerNameTheWayBack(t *testing.T) {
	root, id := setupImplementRoot(t)
	setPhase(t, root, id, "finalize")
	for _, m := range [][3]string{{"(new)", "verify", ""}, {"verify", "finalize", state.PhaseViaCLI}} {
		if err := state.LogPhaseChangeVia(root, id, m[0], m[1], m[2]); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := state.LoadRecipeState(root, id)
	back := "bts recipe log " + id + " --phase verify"
	if hint := nextStepHint(root, r); !strings.Contains(hint, "Run `"+back+"`") || strings.Contains(hint, "Run /bts-implement") {
		t.Errorf("the hint does not name the way back: %q", hint)
	}
	done := func(msg string) *HookOutput {
		t.Helper()
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: msg})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := done("<bts>DONE</bts>"); out.Decision != "block" || !strings.Contains(out.Reason, "run `"+back+"`") {
		t.Errorf("DONE with no recipe active: want the way back, got %q %q", out.Decision, out.Reason)
	}
	if out := done("Done for now."); out.Decision == "block" {
		t.Errorf("a turn with no marker ends: %q", out.Reason)
	}

	// The same recipe passed by DONE's gate: implement is its next step.
	if err := state.LogPhaseChangeVia(root, id, "verify", "finalize", state.PhaseViaGate); err != nil {
		t.Fatal(err)
	}
	if hint := nextStepHint(root, r); !strings.Contains(hint, "Run /bts-implement "+id) {
		t.Errorf("a recipe DONE's gate passed: want /bts-implement, got %q", hint)
	}
	if out := done("<bts>DONE</bts>"); out.Decision == "block" {
		t.Errorf("DONE with no recipe moved past: nothing to refuse, got %q", out.Reason)
	}
}
