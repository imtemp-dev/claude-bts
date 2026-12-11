package cli

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// finishStdout runs fn with stdout read into a string.
func finishStdout(t *testing.T, fn func()) string {
	t.Helper()
	saved := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stdout = saved
	return <-done
}

// The line a finish prints when the gate passes names the marker without
// its tags, so a session that pastes it back completes nothing (#204).
func TestRecipeFinish_PassedLineNamesTheMarkerWithoutItsTags(t *testing.T) {
	for _, c := range []struct{ marker, want string }{
		{engine.MarkerDone, "[bts] DONE passed for r-1: phase verify → finalize\n"},
		{engine.MarkerImplementDone, "[bts] IMPLEMENT DONE passed for r-1: phase verify → finalize\n"},
		{engine.MarkerFixDone, "[bts] FIX DONE passed for r-1: phase verify → finalize\n"},
	} {
		if got := finishLine(&hook.FinishResult{Marker: c.marker, From: "verify", To: "finalize"}, "r-1"); got != c.want {
			t.Errorf("%s: %q, want %q", c.marker, got, c.want)
		}
	}
}

// Trial problem #155: the command exits non-zero when the gate refuses, and
// reads the session from CLAUDE_CODE_SESSION_ID.
func TestRecipeFinishCommand(t *testing.T) {
	root, id := newTestRunFixture(t) // a blueprint in phase test, with no tasks.json
	t.Chdir(root)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if err := recipeFinishCmd.RunE(recipeFinishCmd, []string{id}); !errors.Is(err, errFinishBlocked) {
		t.Fatalf("a refused gate exits non-zero: %v", err)
	}

	r, _ := state.LoadRecipeState(root, id)
	r.OwnerSession = "aaaaaaaa-1111-4111-8111-111111111111"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "bbbbbbbb-2222-4222-8222-222222222222")
	out := finishStdout(t, func() {
		if err := recipeFinishCmd.RunE(recipeFinishCmd, []string{id}); !errors.Is(err, errFinishBlocked) {
			t.Fatalf("another session's finish is refused: %v", err)
		}
	})
	if !strings.Contains(out, "does not own") {
		t.Fatalf("the refusal names the owner rule:\n%s", out)
	}
	// Pasted back, the output must complete nothing (issue #204).
	if strings.Contains(out, "bts>") || !strings.Contains(out, "[bts] IMPLEMENT DONE refused for "+id) ||
		!strings.Contains(out, "its IMPLEMENT DONE marker was not applied") {
		t.Fatalf("the refusal names the marker without its tags:\n%s", out)
	}
	if after, _ := state.LoadRecipeState(root, id); after.Phase != "test" {
		t.Fatalf("nothing changed: phase %s", after.Phase)
	}
}
