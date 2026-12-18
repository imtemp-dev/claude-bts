package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #208 gaps 2 and 3: a round a session took and left unanswered was
// invisible to `bts review status` and doctor, and neither said what
// happens to a round sent now.  Both read review.Attend.

func takenRoundFixture(t *testing.T) review.Subject {
	t.Helper()
	sub := reviewPageFixture(t, true)
	_ = review.PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "count": 1, "status": "picked", "kind": "round", "submitted": "2026-12-10T23:15:37Z"})
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	review.MarkTaken(sub)
	return sub
}

func TestReviewStatus_NamesARoundWhoseTakerStopped(t *testing.T) {
	sub := takenRoundFixture(t)
	state.MarkSessionTurn(sub.Root, "s-1", true)
	var out strings.Builder
	if err := writeReviewStatus(&out, sub); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "a round sent now: the session answering a round it took takes it when it finishes") {
		t.Errorf("the taker is in a turn, got:\n%s", out.String())
	}

	state.MarkSessionTurn(sub.Root, "s-1", false)
	out.Reset()
	if err := writeReviewStatus(&out, sub); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"round 1 taken, but the session that took it is not in a turn: `bts review import r-rs1` takes it again",
		"a round sent now: nothing takes it until a session runs `bts review wait` or `bts review import`",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in:\n%s", want, out.String())
		}
	}
}

func TestDoctor_ReportsAnUnattendedReviewRound(t *testing.T) {
	sub := takenRoundFixture(t)
	state.MarkSessionTurn(sub.Root, "s-1", true)
	if got := checkReviewRounds(sub.Root, "r-rs1"); len(got) != 0 {
		t.Fatalf("the taker is in a turn: no issue, got %+v", got)
	}
	state.MarkSessionTurn(sub.Root, "s-1", false)
	got := checkReviewRounds(sub.Root, "r-rs1")
	if len(got) != 1 || got[0].fix != "bts review import r-rs1" || !strings.Contains(got[0].message, "round 1") {
		t.Fatalf("the taker stopped: one issue naming round 1, got %+v", got)
	}
}
