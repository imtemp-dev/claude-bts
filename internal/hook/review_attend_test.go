package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #208 gaps 2 and 3: a round a session took and then left unanswered
// (the session stopped or died) read as a session at work everywhere, so
// nothing named it again.  The hooks keep a turn marker per session, and
// a round taken by a session not in a turn is named like one never taken.

// The marker follows the session: a tool call puts it in a turn, a stop
// takes it out, its end marks it ended; written before any handler runs.
func TestDispatch_KeepsTheSessionTurnMarker(t *testing.T) {
	root := setupPreCompactRoot(t)
	reg := NewRegistry()
	for _, c := range []struct {
		event string
		known bool
		turn  bool
	}{
		{string(EventPreToolUse), true, true},
		{string(EventStop), true, false},
		{string(EventUserPromptSubmit), true, true},
		{string(EventSessionEnd), true, false},
	} {
		// The event name as `bts hook <event>` sets it.
		if _, err := reg.Dispatch(&HookInput{CWD: root, SessionID: "s-9", HookEventName: c.event}); err != nil {
			t.Fatal(err)
		}
		known, turn := state.SessionTurn(root, "s-9")
		if known != c.known || turn != c.turn {
			t.Errorf("after %s: known %v turn %v, want %v %v", c.event, known, turn, c.known, c.turn)
		}
	}
}

func pickRound(t *testing.T, sub review.Subject) {
	t.Helper()
	p := filepath.Join(review.DataPath(sub), "rounds", "r-1.json")
	data, _ := json.Marshal(map[string]any{"round": 1, "kind": "round", "status": "picked", "submitted": "2026-12-10T23:15:37Z", "count": 1})
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatal(err)
	}
}

// A session that took a round and ends its turn without answering it is
// told to answer it; at its stop its marker reads idle.
func TestStop_ARoundThisSessionTookAndLeftIsNamed(t *testing.T) {
	root, _, sub := localReviewRecipe(t)
	sendRound(t, sub, 1, "round")
	pickRound(t, sub)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	review.MarkTaken(sub)
	if err := review.TouchWaiting(sub); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRegistry().Dispatch(&HookInput{CWD: root, SessionID: "s-1", HookEventName: string(EventStop)}); err != nil {
		t.Fatal(err)
	}
	got := stopBlock(t, root)
	if !strings.Contains(got, "round 1 (taken, not answered)") || !strings.Contains(got, "bts review import r-001-test") {
		t.Fatalf("the stop must name the round taken and not answered, got %q", got)
	}
}

// The next prompt in any session names a round whose taker stopped; one
// whose taker is in a turn is that session's work and is not named.
func TestUserPromptSubmit_NamesARoundWhoseTakerStopped(t *testing.T) {
	root, _, sub := localReviewRecipe(t)
	sendRound(t, sub, 1, "round")
	pickRound(t, sub)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	review.MarkTaken(sub)

	state.MarkSessionTurn(root, "s-1", true)
	if line := pendingRoundsLine(sub); line != "" {
		t.Fatalf("the taker is in a turn: nothing to name, got %q", line)
	}
	state.MarkSessionTurn(root, "s-1", false)
	if line := pendingRoundsLine(sub); !strings.Contains(line, "round 1 (taken, not answered)") {
		t.Fatalf("the taker stopped: the round is named, got %q", line)
	}
}
