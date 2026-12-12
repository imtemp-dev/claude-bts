package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #294: a recipe merged in unfinished from another worktree sorts
// before the session's own.  Each hook that carries the session acts on
// the recipe the session owns, not as an observer of the one sorted first.

func TestStop_GatesTheSessionsOwnRecipe(t *testing.T) {
	root, id := withForeign(t, ownerSID, observerSID)
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" || phaseOf(t, root, id) != "complete" {
		t.Fatalf("the owner's marker completes its own recipe: %q %q, phase %s", out.Decision, out.Reason, phaseOf(t, root, id))
	}
	if p := phaseOf(t, root, foreignID); p != "implement" {
		t.Fatalf("the recipe sorted first moved to %s", p)
	}
	// The other session's marker completes the one it owns.
	out, _ = NewStopHandler().Handle(&HookInput{CWD: root, SessionID: observerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if out.Decision == "block" || phaseOf(t, root, foreignID) != "complete" {
		t.Fatalf("the other owner's marker completes its recipe: %q %q", out.Decision, out.Reason)
	}
}

func TestSessionStart_OwnerIsNotTheForeignObserver(t *testing.T) {
	root, id := withForeign(t, ownerSID, observerSID)
	out, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, Source: "startup"})
	if err != nil {
		t.Fatal(err)
	}
	if out.HookSpecificOutput == nil {
		t.Fatal("no session-start context")
	}
	ctx := out.HookSpecificOutput.AdditionalContext
	if strings.Contains(ctx, "is worked by session") || !strings.Contains(ctx, id) {
		t.Fatalf("the owner resumes its own recipe, not as the foreign one's observer:\n%s", ctx)
	}
}

func TestSessionEndAndPreCompact_SaveTheSessionsRecipe(t *testing.T) {
	root, id := withForeign(t, ownerSID, observerSID)
	if _, err := NewSessionEndHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID}); err != nil {
		t.Fatal(err)
	}
	if ws, err := state.LoadWorkState(root); err != nil || ws.RecipeID != id {
		t.Fatalf("session end saves the work state of %s: %+v %v", id, ws, err)
	}
	_ = os.Remove(state.WorkStatePath(root))
	if _, err := NewPreCompactHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID}); err != nil {
		t.Fatal(err)
	}
	if ws, err := state.LoadWorkState(root); err != nil || ws.RecipeID != id {
		t.Fatalf("pre-compact saves the work state of %s: %+v %v", id, ws, err)
	}
	if m, err := state.ConsumeCompactMarker(root); err != nil || m == nil || m.RecipeID != id {
		t.Fatalf("the compact marker names %s: %+v %v", id, m, err)
	}
}

func TestOwnership_TheOwnersEventsNameItsRecipe(t *testing.T) {
	root, id := withForeign(t, ownerSID, observerSID)
	_, _ = NewPostToolUseHandler().Handle(ranBash(root, ownerSID, "ls", ""))
	_, _ = NewSubagentStartHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, AgentID: "a1"})
	events, _ := metrics.ReadAllEvents(root)
	n := 0
	for _, e := range events {
		if e.SessionID != ownerSID {
			continue
		}
		n++
		if e.RecipeID != id || e.Observer {
			t.Errorf("an owner event belongs to %s: %+v", id, e)
		}
	}
	if n != 2 {
		t.Fatalf("want the owner's two events, got %d", n)
	}
}

// The owner's spec phase keeps its write protection, and its review page
// its reminder.
func TestOwnership_TheOwnersSpecPhaseIsItsOwn(t *testing.T) {
	root, id := withForeign(t, ownerSID, observerSID)
	setPhase(t, root, id, "verify")
	out, err := NewPreToolUseHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, ToolName: "Edit",
		ToolInput: map[string]interface{}{"file_path": filepath.Join(root, "src", "x.go")}})
	if err != nil {
		t.Fatal(err)
	}
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.AdditionalContext == "" {
		t.Fatalf("the owner's code write in a spec phase is called out: %+v", out.HookSpecificOutput)
	}

	setPhase(t, root, id, "scoping")
	if _, err := review.Attach(review.RecipeSubject(root, id), "https://claude.ai/artifact/x", "intent"); err != nil {
		t.Fatal(err)
	}
	out, err = NewUserPromptSubmitHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, HookEventName: string(EventUserPromptSubmit)})
	if err != nil {
		t.Fatal(err)
	}
	if out.HookSpecificOutput == nil || !strings.Contains(out.HookSpecificOutput.AdditionalContext, "Recipe "+id+" has a review page") {
		t.Fatalf("the owner is reminded of its review page: %+v", out.HookSpecificOutput)
	}
}
