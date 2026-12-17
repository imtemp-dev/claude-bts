package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #155: `bts recipe finish` runs the Stop hook's completion
// gate without ending the session.

func lastPhaseEntry(t *testing.T, root, id string) state.ChangelogEntry {
	t.Helper()
	entries, err := state.ReadChangelog(root, id)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Action == "phase" {
			return entries[i]
		}
	}
	t.Fatal("no phase entry")
	return state.ChangelogEntry{}
}

func TestFinish_CompletesThroughTheGate(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	res, err := Finish(root, id, ownerSID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Blocked != "" || res.Marker != engine.MarkerImplementDone || res.From != "implement" || res.To != "complete" {
		t.Fatalf("the gate passes and completes the recipe: %+v", res)
	}
	if e := lastPhaseEntry(t, root, id); e.Via != state.PhaseViaGate || !strings.HasSuffix(e.Result, "→ complete") {
		t.Fatalf("the phase change is recorded as via the gate: %+v", e)
	}
}

// The refusal is the Stop hook's, word for word, and changes nothing.
func TestFinish_RefusesWithTheHooksReason(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	_ = os.Remove(filepath.Join(state.RecipeDir(root, id), "review.md"))

	res, err := Finish(root, id, ownerSID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Blocked == "" || res.To != "implement" {
		t.Fatalf("a failing gate refuses and leaves the phase: %+v", res)
	}
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision != "block" || out.Reason != res.Blocked {
		t.Fatalf("finish and the hook must give one reason:\nfinish: %s\nhook:   %s", res.Blocked, out.Reason)
	}
}

func TestFinish_AnotherSessionCannotComplete(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	res, err := Finish(root, id, observerSID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Blocked, "does not own") || res.To != "implement" {
		t.Fatalf("another session's finish is refused, as its marker is: %+v", res)
	}
}

// Only a recipe of this worktree, named by its id: a path that leads to
// one is not its name.
func TestFinish_OnlyARecipeOfThisWorktree(t *testing.T) {
	root, id := setupImplementRoot(t)
	for _, name := range []string{"r-999-other", "x/../" + id, "..", "."} {
		if _, err := Finish(root, name, ownerSID); err == nil || !strings.Contains(err.Error(), "no recipe") {
			t.Errorf("finish %q: want no recipe, got %v", name, err)
		}
	}
	if p := phaseOf(t, root, id); p != "implement" {
		t.Fatalf("nothing moved, phase is %s", p)
	}
}

// bts #294: a recipe merged in unfinished from another worktree sorts
// before the session's own.  finish gates the recipe it is named.

const (
	thirdSID  = "cccccccc-3333-4333-8333-333333333333"
	foreignID = "r-000-foreign"
)

// withForeign is setupImplementRoot's recipe, owned by own, beside a
// recipe whose gate passes too, sorts before it and is owned by foreign.
func withForeign(t *testing.T, own, foreign string) (root, id string) {
	t.Helper()
	root, id = setupImplementRoot(t)
	setOwner(t, root, id, own)
	addImplementRecipe(t, root, foreignID)
	setOwner(t, root, foreignID, foreign)
	return root, id
}

func TestFinish_OwnerFinishesItsRecipePastAForeignOne(t *testing.T) {
	for _, foreign := range []string{observerSID, ownerSID} { // another session's, and a second of its own
		root, id := withForeign(t, ownerSID, foreign)
		res, err := Finish(root, id, ownerSID)
		if err != nil {
			t.Fatal(err)
		}
		if res.Blocked != "" || res.From != "implement" || res.To != "complete" {
			t.Fatalf("foreign owned by %s: the named recipe completes: %+v", shortSession(foreign), res)
		}
		if p := phaseOf(t, root, foreignID); p != "implement" {
			t.Fatalf("foreign owned by %s: the recipe sorted first moved to %s", shortSession(foreign), p)
		}
	}
}

// The observer's refusal names the recipe it was given and its owner.
func TestFinish_OwnedByAnotherSessionNamesTheNamedRecipe(t *testing.T) {
	root, id := withForeign(t, thirdSID, observerSID)
	res, err := Finish(root, id, ownerSID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Blocked, "does not own recipe "+id+"; session "+thirdSID[:8]) || res.To != "implement" {
		t.Fatalf("the refusal names %s and its owner: %+v", id, res)
	}
	if p := phaseOf(t, root, foreignID); p != "implement" {
		t.Fatalf("the recipe sorted first moved to %s", p)
	}
}

// With more than one recipe in progress, a recipe no session owns, or a
// finish with no session, is refused: nothing says which is this
// session's.
func TestFinish_AmbiguousWhenNothingTiesItToTheSession(t *testing.T) {
	for _, c := range []struct{ name, own, foreign, session string }{
		{"unowned", "", observerSID, ownerSID},
		{"no session", ownerSID, observerSID, ""},
		{"neither", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := withForeign(t, c.own, c.foreign)
			_, err := Finish(root, id, c.session)
			want := []string{
				"2 recipes are in progress in this worktree",
				foreignID + " (owner " + shortSession(c.foreign) + ")",
				id + " (owner " + shortSession(c.own) + ")",
				"nothing ties " + id + " to this session",
				"run `bts recipe claim " + id + "` in the session that works it",
			}
			if c.own != "" && c.session == "" {
				// A claim would change nothing: the owner is known.
				want[4] = "this run has no session id (CLAUDE_CODE_SESSION_ID is unset), and session " + c.own[:8] + " works " + id +
					": finish it from that session"
			}
			for _, w := range want {
				if err == nil || !strings.Contains(err.Error(), w) {
					t.Fatalf("want %q in the refusal: %v", w, err)
				}
			}
			for _, r := range []string{id, foreignID} {
				if p := phaseOf(t, root, r); p != "implement" {
					t.Fatalf("%s moved to %s", r, p)
				}
			}
		})
	}
}

// The one recipe in progress finishes as before, whoever runs it.
func TestFinish_TheOnlyRecipeInProgressFinishes(t *testing.T) {
	for _, c := range []struct{ name, own, session string }{
		{"unowned", "", ownerSID},
		{"unowned, no session", "", ""},
		{"owned, no session", observerSID, ""},
		{"a finished one beside it", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := setupImplementRoot(t)
			setOwner(t, root, id, c.own)
			if c.name == "a finished one beside it" {
				addImplementRecipe(t, root, foreignID)
				setPhase(t, root, foreignID, "complete")
			}
			res, err := Finish(root, id, c.session)
			if err != nil || res.To != "complete" {
				t.Fatalf("the only recipe in progress completes: %+v %v", res, err)
			}
		})
	}
}

// A recipe not in progress takes no marker; one moved past DONE without
// its gate is told the way back.
func TestFinish_ARecipeNotInProgress(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	for _, phase := range []string{"complete", "cancelled", "finalize"} {
		setPhase(t, root, id, phase)
		if _, err := Finish(root, id, ownerSID); err == nil || !strings.Contains(err.Error(), id+" is in phase "+phase+", not in progress") {
			t.Errorf("%s: want not in progress, got %v", phase, err)
		}
	}
	setPhase(t, root, id, "")
	if _, err := Finish(root, id, ownerSID); err == nil || !strings.Contains(err.Error(), id+" records no phase, so it is not in progress: set the phase") {
		t.Errorf("no phase: want the way to set one, got %v", err)
	}
	setPhase(t, root, id, "finalize")
	for _, m := range [][3]string{{"(new)", "verify", ""}, {"verify", "finalize", state.PhaseViaCLI}} {
		if err := state.LogPhaseChangeVia(root, id, m[0], m[1], m[2]); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Finish(root, id, ownerSID)
	if err == nil || !strings.Contains(err.Error(), "run `bts recipe log "+id+" --phase verify`, then finish it") {
		t.Fatalf("a recipe moved past DONE is told the way back: %v", err)
	}
	if p := phaseOf(t, root, id); p != "finalize" {
		t.Fatalf("nothing moved, phase is %s", p)
	}
}

// A build recipe's spec loop finishes with DONE, through the build spec
// gate, and the session goes on to implement it.
func TestFinish_BuildSpecDone(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Critical: 0, Major: 0, Status: "continue"},
	})
	res, err := Finish(root, id, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Marker != engine.MarkerDone || res.Blocked != "" || res.To != "finalize" {
		t.Fatalf("the build spec finalizes: %+v", res)
	}
}

func TestFinishMarker(t *testing.T) {
	for _, c := range []struct {
		typ, phase, want string
	}{
		{"fix", "implement", engine.MarkerFixDone},
		{"fix", "research", engine.MarkerFixDone},
		{"build", "test", engine.MarkerImplementDone},
		{"blueprint", "status", engine.MarkerImplementDone},
		{"build", "falsify", engine.MarkerDone},
		{"blueprint", "verify", engine.MarkerDone},
	} {
		if got := FinishMarker(&state.RecipeState{Type: c.typ, Phase: c.phase}); got != c.want {
			t.Errorf("%s in %s: %s, want %s", c.typ, c.phase, got, c.want)
		}
	}
}
