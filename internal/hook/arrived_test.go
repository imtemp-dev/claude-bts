package hook

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #316: an open recipe that came into this worktree from another one,
// with a merge or a rebase, is that worktree's.  The hooks leave it alone.

const elsewhere = "0123456789abcdef" // another worktree's id

// arrive makes recipe id one that came in from another worktree.
func arrive(t *testing.T, root, id string) {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Origin = elsewhere
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
}

// The recipe that sorts first came in from another worktree, and no
// session owns either: the marker completes this worktree's own.
func TestStop_GatesThisWorktreesRecipePastAnArrivedOne(t *testing.T) {
	root, id := setupImplementRoot(t)
	addImplementRecipe(t, root, foreignID)
	arrive(t, root, foreignID)
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" || phaseOf(t, root, id) != "complete" {
		t.Fatalf("the marker completes this worktree's recipe: %q %q, phase %s", out.Decision, out.Reason, phaseOf(t, root, id))
	}
	if p := phaseOf(t, root, foreignID); p != "implement" {
		t.Fatalf("the arrived recipe moved to %s", p)
	}
}

// With only arrived recipes open, a marker is refused, not passed as if no
// recipe ran; a turn with no marker ends as before.
func TestStop_AMarkerWithOnlyArrivedRecipesOpenIsRefused(t *testing.T) {
	root, id := setupImplementRoot(t)
	arrive(t, root, id)
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision != "block" || !strings.Contains(out.Reason, "r-001-impl (phase implement) read as merged in from another worktree") ||
		!strings.Contains(out.Reason, "completed nothing") || !strings.Contains(out.Reason, "r-001-impl: Finish or cancel it in the worktree that works it; only if that worktree is gone") ||
		!strings.Contains(out.Reason, "`bts recipe claim r-001-impl`") {
		t.Fatalf("the marker is refused, naming the arrived recipe and its way on: %q %q", out.Decision, out.Reason)
	}
	if p := phaseOf(t, root, id); p != "implement" {
		t.Fatalf("the arrived recipe moved to %s", p)
	}
	out, _ = NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "done for now"})
	if out.Decision == "block" {
		t.Fatalf("a turn with no marker is not held: %q", out.Reason)
	}

	// A finished design of this worktree leaves the marker refused; a
	// finalized spec still to be implemented is open work, and the marker
	// goes on as it did before.
	for _, c := range []struct {
		typ   string
		block bool
	}{{"design", true}, {"blueprint", false}} {
		spec := &state.RecipeState{ID: "r-000-spec", Type: c.typ, Phase: "finalize"}
		if err := state.SaveRecipeState(root, spec); err != nil {
			t.Fatal(err)
		}
		out, _ = NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
		if (out.Decision == "block") != c.block {
			t.Fatalf("with this worktree's %s at finalize: blocked %v, want %v: %q", c.typ, out.Decision == "block", c.block, out.Reason)
		}
	}
}

// Its owner session works it here, so its marker runs the gate.
func TestStop_TheOwnerOfAnArrivedRecipeCompletesIt(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	arrive(t, root, id)
	out, _ := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, LastAssistantMessage: "<bts>IMPLEMENT DONE</bts>"})
	if out.Decision == "block" || phaseOf(t, root, id) != "complete" {
		t.Fatalf("the owner's marker completes it: %q %q", out.Decision, out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); state.Arrived(root, r) {
		t.Fatalf("the turn end records it as this worktree's again: %q", r.Origin)
	}
}

func TestSessionStart_NamesArrivedRecipes(t *testing.T) {
	root, id := setupImplementRoot(t)
	addImplementRecipe(t, root, foreignID)
	r, _ := state.LoadRecipeState(root, foreignID)
	r.Origin, r.Feature, r.FeatureItem, r.FeatureAttempt, r.FeatureDir = elsewhere, "f-001", "i1", 1, t.TempDir()
	_ = state.SaveRecipeState(root, r)
	if err := state.WriteJSON(state.FeatureClaimPath(r), map[string]string{"worktree": t.TempDir(), "branch": "item-i1"}); err != nil {
		t.Fatal(err)
	}
	out, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, Source: "startup"})
	if err != nil || out.HookSpecificOutput == nil {
		t.Fatalf("%+v, %v", out, err)
	}
	ctx := out.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "Recipe "+foreignID+" (phase implement) (item i1, branch item-i1) came into this worktree from another one") ||
		!strings.Contains(ctx, "this session does not work it. Finish or cancel it in the worktree that works it") {
		t.Fatalf("the arrived recipe is named, with its branch:\n%s", ctx)
	}
	if !strings.Contains(ctx, "only if that worktree is gone, or this worktree's .bts/local was deleted, and this one is to finish it, take it over with `bts recipe claim "+foreignID+"`") ||
		strings.Contains(ctx, "is worked by session") {
		t.Fatalf("a takeover is offered only for a worktree that is gone, and the session is no observer:\n%s", ctx)
	}
	if !strings.Contains(ctx, id) {
		t.Fatalf("the session gets its own recipe's context:\n%s", ctx)
	}
}

// Each arrived recipe gets its own way on: one whose item claim names this
// worktree is taken back, a finalized spec may be implemented here, and a
// stale copy of an attempt that ended in the store is only waited out.
func TestSessionStart_TheWayOnForEachArrivedRecipe(t *testing.T) {
	root, _ := setupImplementRoot(t)
	store := t.TempDir()
	put := func(id, typ, phase, item, claimed string) *state.RecipeState {
		t.Helper()
		r := &state.RecipeState{ID: id, Type: typ, Phase: phase, Origin: elsewhere,
			Feature: "f-001", FeatureItem: item, FeatureAttempt: 1, FeatureDir: store}
		if err := state.SaveRecipeState(root, r); err != nil {
			t.Fatal(err)
		}
		if err := state.WriteJSON(state.FeatureClaimPath(r), map[string]string{"worktree": claimed, "branch": "item-" + item}); err != nil {
			t.Fatal(err)
		}
		return r
	}
	put("r-002-lost", "build", "implement", "i2", root)
	put("r-003-spec", "blueprint", "finalize", "i3", t.TempDir())
	end := func(r *state.RecipeState, outcome string) {
		t.Helper()
		manifest := filepath.Join(filepath.Dir(state.FeatureClaimPath(r)), feature.SnapshotDir, feature.ManifestFile)
		if err := state.WriteJSON(manifest, map[string]any{"schema": 1, "recipe_id": r.ID, "phase": "cancelled", "outcome": outcome}); err != nil {
			t.Fatal(err)
		}
	}
	end(put("r-004-stale", "build", "implement", "i4", t.TempDir()), "cancelled")
	// Its own worktree's copy, its cancel thrown away (`git reset --hard`
	// and `git clean -fdx`): stale too, not taken back.
	end(put("r-005-discarded", "build", "implement", "i5", root), "cancelled")
	out, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: "sess-new", Source: "startup"})
	if err != nil || out.HookSpecificOutput == nil {
		t.Fatalf("%+v, %v", out, err)
	}
	ctx := out.HookSpecificOutput.AdditionalContext
	for _, want := range []string{
		"Recipe r-002-lost (phase implement) reads as merged in from another worktree",
		"take it back with `bts recipe claim r-002-lost`",
		"Its spec is finalized: implement it in the worktree that made it, or, to implement it here instead, take it over with `bts recipe claim r-003-spec`",
		"Recipe r-004-stale (phase implement) (item i4, branch item-i4) came into this worktree",
		"Its item's attempt a1 was cancelled in the feature store, so this copy is stale and nothing takes it over: the item is open for a new attempt (`bts recipe create --feature f-001 --item i4`)",
		"Recipe r-005-discarded (phase implement) (item i5, branch item-i5) came into this worktree",
		"(`bts recipe create --feature f-001 --item i5`)",
	} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("missing %q:\n%s", want, ctx)
		}
	}
	for _, not := range []string{"bts recipe claim r-004-stale", "bts recipe claim r-005-discarded", "r-002-lost (phase implement) (item i2, branch item-i2) came into"} {
		if strings.Contains(ctx, not) {
			t.Fatalf("a stale copy is not offered for a takeover, and a lost one is not called another worktree's: %q\n%s", not, ctx)
		}
	}
	// A refused marker: only the lost one, once taken back, ends the turn
	// with the marker again.
	why := arrivedMarkerReason(root, "<bts>IMPLEMENT DONE</bts>")
	if !strings.Contains(why, "take it back with `bts recipe claim r-002-lost`, as a command of its own; once it is taken back, end the turn with the marker again.") ||
		strings.Count(why, "end the turn with the marker again") != 1 {
		t.Fatalf("the marker's refusal, lost recipe: %s", why)
	}
}

// A lost recipe of this worktree still runs on the templates, so session
// start holds them; a stale copy of an ended attempt does not.
func TestSessionStart_ALostRecipeHoldsTheTemplates(t *testing.T) {
	root := t.TempDir()
	r := &state.RecipeState{ID: "r-001-lost", Type: "build", Phase: "implement", Origin: elsewhere,
		Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 1, FeatureDir: t.TempDir()}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(state.FeatureClaimPath(r), map[string]string{"worktree": root}); err != nil {
		t.Fatal(err)
	}
	if updated, held := autoUpdateTemplates(root); updated || !strings.Contains(held, "recipe r-001-lost is active") {
		t.Fatalf("held by the lost recipe: updated %v, %q", updated, held)
	}
	manifest := filepath.Join(filepath.Dir(state.FeatureClaimPath(r)), feature.SnapshotDir, feature.ManifestFile)
	if err := state.WriteJSON(manifest, map[string]any{"schema": 1, "outcome": "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if _, held := autoUpdateTemplates(root); held != "" {
		t.Fatalf("a stale copy holds nothing: %q", held)
	}
}

// The session that owns a recipe reading as merged in (its worktree's
// .bts/local lost) works it here: session start records it as this
// worktree's again, gives it its context, and does not call it merged in.
func TestSessionStart_TheOwnerAdoptsItsRecipe(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	arrive(t, root, id)
	out, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: ownerSID, Source: "startup"})
	if err != nil || out.HookSpecificOutput == nil {
		t.Fatalf("%+v, %v", out, err)
	}
	ctx := out.HookSpecificOutput.AdditionalContext
	if strings.Contains(ctx, "came into this worktree") || !strings.Contains(ctx, id) {
		t.Fatalf("the owner's recipe is its own:\n%s", ctx)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Origin == elsewhere || state.Arrived(root, r) {
		t.Fatalf("recorded as this worktree's again: %q", r.Origin)
	}
}

// A design or analyze recipe ends at finalize: merged in, it is neither
// named at session start nor a reason to hold a marker.
func TestArrived_AFinishedDesignRecipeIsNotOpen(t *testing.T) {
	root, _ := setupImplementRoot(t)
	r := &state.RecipeState{ID: foreignID, Type: "design", Phase: "finalize", Origin: elsewhere}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if got := arrivedNotice(root); got != "" {
		t.Fatalf("a finished design recipe is named: %q", got)
	}
	if got := arrivedMarkerReason(root, "<bts>DONE</bts>"); got != "" {
		t.Fatalf("a finished design recipe holds a marker: %q", got)
	}
}

func TestFinish_AnArrivedRecipeIsRefused(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	arrive(t, root, id)
	var ae *state.ArrivedError
	for _, sid := range []string{"", observerSID} {
		if _, err := Finish(root, id, sid); !errors.As(err, &ae) {
			t.Fatalf("session %q: refused: %v", sid, err)
		}
	}
	if p := phaseOf(t, root, id); p != "implement" {
		t.Fatalf("the refused finish moved it to %s", p)
	}
	if res, err := Finish(root, id, ownerSID); err != nil || res.To != "complete" {
		t.Fatalf("its owner session finishes it: %+v, %v", res, err)
	}
	// A finished one, from wherever it came, is refused as finished: there
	// is nothing to take over.
	for _, phase := range []string{"complete", "cancelled"} {
		r, _ := state.LoadRecipeState(root, id)
		r.Phase, r.Origin = phase, elsewhere
		_ = state.SaveRecipeState(root, r)
		if _, err := Finish(root, id, observerSID); err == nil || errors.As(err, &ae) || !strings.Contains(err.Error(), "is in phase "+phase+", not in progress") {
			t.Fatalf("%s: refused as finished: %v", phase, err)
		}
	}
}
