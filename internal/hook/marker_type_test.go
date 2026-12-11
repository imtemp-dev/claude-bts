package hook

import (
	"slices"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// typedRecipe is setupStopRoot's recipe with type typ in phase.
func typedRecipe(t *testing.T, typ, phase string) (root, id string) {
	t.Helper()
	root, id = setupStopRoot(t)
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Type, r.Phase = typ, phase
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	return root, id
}

// Issue #180: the stop hook decided any completion marker for any recipe
// type, so a fix recipe's DONE ran the spec gates of a recipe it is not.
// Each type completes with its own markers only (engine.RecipeMarkers, as
// bts-recipe-protocol.md § Completion lists them); another is refused,
// with nothing checked or completed, naming the type's markers.  A design
// recipe reaches IMPLEMENT DONE, as the owner decided.
func TestStop_AMarkerIsDecidedOnlyForItsRecipesType(t *testing.T) {
	types := []string{"blueprint", "build", "design", "analyze", "fix", "debug"}
	for _, typ := range types {
		if !engine.RecipeTypes[typ] {
			t.Fatalf("%s is not a recipe type", typ)
		}
	}
	if len(types) != len(engine.RecipeTypes) {
		t.Fatalf("the test names %d types, RecipeTypes has %d", len(types), len(engine.RecipeTypes))
	}
	for _, typ := range types {
		for _, marker := range []string{engine.MarkerDone, engine.MarkerImplementDone, engine.MarkerFixDone} {
			t.Run(typ+"/"+marker, func(t *testing.T) {
				root, id := typedRecipe(t, typ, "verify")
				out := stopWith(t, root, markerTag(marker))
				name := marker
				if typ == "build" && marker == engine.MarkerDone {
					name = engine.MarkerBuildDone
				}
				refused := strings.Contains(out.Reason, "marker does not complete")
				if want := !slices.Contains(engine.RecipeMarkers(typ), name); refused != want {
					t.Fatalf("refused=%v, want %v: %s", refused, want, out.Reason)
				}
				if !refused {
					return
				}
				if out.Decision != "block" || !strings.Contains(out.Reason, "nothing was completed") {
					t.Errorf("a refused marker blocks the turn and says nothing was completed: %+v", out)
				}
				// The type is named with its article each time it is named
				// (#219 item 2's defect: "a analyze recipe").
				kind := engine.RecipeKind(typ)
				if !strings.Contains(out.Reason, "does not complete "+kind) || !strings.Contains(out.Reason, kind+" completes with") {
					t.Errorf("the refusal names the type as %q both times: %s", kind, out.Reason)
				}
				for _, m := range engine.RecipeMarkers(typ) {
					if !strings.Contains(out.Reason, engine.MarkerLabel(m)) {
						t.Errorf("the refusal names the type's marker %s: %s", engine.MarkerLabel(m), out.Reason)
					}
				}
				if p := phaseOf(t, root, id); p != "verify" {
					t.Errorf("nothing moves: phase %s", p)
				}
			})
		}
	}
	if !slices.Contains(engine.RecipeMarkers("design"), engine.MarkerImplementDone) {
		t.Error("a design recipe reaches IMPLEMENT DONE")
	}
}

// A recipe past DONE, which its gate passed, is not sent through the spec
// gates again by a stray DONE marker (#233's note on #180): refused, with
// the next marker its phase has.  A recipe at finalize is not active
// (state.GetActiveRecipe), so no marker reaches it: nothing is decided,
// refused or moved.
func TestStop_DONEPastTheSpecLoopIsRefused(t *testing.T) {
	for _, c := range []struct{ typ, phase, want string }{
		{"blueprint", "sync", "Its next marker is IMPLEMENT DONE"},
		{"build", "implement", "Its next marker is IMPLEMENT DONE"},
		{"design", "test", "Its next marker is IMPLEMENT DONE"},
		// An analysis has no implement phase; one set there by hand
		// has no marker left.
		{"analyze", "implement", "No marker completes anything for it now"},
	} {
		t.Run(c.typ+"/"+c.phase, func(t *testing.T) {
			root, id := typedRecipe(t, c.typ, c.phase)
			out := stopWith(t, root, markerTag(engine.MarkerDone))
			if out.Decision != "block" || !strings.Contains(out.Reason, "past DONE") || !strings.Contains(out.Reason, c.want) {
				t.Fatalf("want the refusal saying %q, got %+v", c.want, out)
			}
			if p := phaseOf(t, root, id); p != c.phase {
				t.Errorf("nothing moves: phase %s", p)
			}
		})
	}
	root, id := typedRecipe(t, "blueprint", "finalize")
	if out := stopWith(t, root, markerTag(engine.MarkerDone)); out.Decision == "block" || out.Reason != "" {
		t.Errorf("no marker reaches a recipe at finalize: %+v", out)
	}
	if p := phaseOf(t, root, id); p != "finalize" {
		t.Errorf("nothing moves: phase %s", p)
	}
}

// IMPLEMENT DONE before DONE has passed completed a recipe whose spec no
// gate checked: handleImplementDone reads the implement records, not the
// phase, so a recipe in verify with them on disk went to complete (the
// review's P180-3; the gap is older than #180).  It is refused while the
// recipe is in its spec loop, with nothing checked or moved, for each type
// that reaches IMPLEMENT DONE.
func TestStop_ImplementDoneBeforeDONEIsRefused(t *testing.T) {
	for _, typ := range []string{"blueprint", "build", "design", "debug"} {
		for _, phase := range []string{"draft", "verify"} {
			t.Run(typ+"/"+phase, func(t *testing.T) {
				root, id := setupImplementRoot(t)
				writeTaskFile(t, root, "package a\n")
				recordImplHash(t, root, id)
				r, err := state.LoadRecipeState(root, id)
				if err != nil {
					t.Fatal(err)
				}
				r.Type, r.Phase = typ, phase
				if err := state.SaveRecipeState(root, r); err != nil {
					t.Fatal(err)
				}
				out := stopWith(t, root, markerTag(engine.MarkerImplementDone))
				if out.Decision != "block" || !strings.Contains(out.Reason, "before DONE") ||
					!strings.Contains(out.Reason, "nothing was completed") || !strings.Contains(out.Reason, "/bts-implement "+id) {
					t.Fatalf("want the refusal before DONE, got %+v", out)
				}
				if p := phaseOf(t, root, id); p != phase {
					t.Errorf("nothing moves: phase %s", p)
				}
			})
		}
	}
	// The same records in an implement phase complete the recipe, so the
	// refusal above is the phase's, not a missing record's.
	root, id := setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	recordImplHash(t, root, id)
	if out := stopWith(t, root, markerTag(engine.MarkerImplementDone)); out.Decision == "block" {
		t.Fatalf("the fixture completes from implement: %s", out.Reason)
	}
	if p := phaseOf(t, root, id); p != "complete" {
		t.Errorf("the fixture completes from implement: phase %s", p)
	}
}
