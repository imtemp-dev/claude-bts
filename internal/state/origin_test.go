package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #316: a recipe records the worktree that works it, and a worktree
// leaves alone an open recipe that came into it from another one.

func TestWorktreeID(t *testing.T) {
	root := t.TempDir()
	if id := WorktreeID(root); id != "" {
		t.Fatalf("a worktree where nothing was stamped has no id: %q", id)
	}
	id, err := EnsureWorktreeID(root)
	if err != nil || len(id) != 16 {
		t.Fatalf("the id made: %q, %v", id, err)
	}
	again, err := EnsureWorktreeID(root)
	if err != nil || again != id || WorktreeID(root) != id {
		t.Fatalf("the id stays: %q, %q, %v", again, WorktreeID(root), err)
	}
	other, _ := EnsureWorktreeID(t.TempDir())
	if other == id {
		t.Fatalf("two worktrees got one id: %q", id)
	}
	r := &RecipeState{ID: "r-001-x"}
	if err := StampOrigin(root, r); err != nil || r.Origin != id {
		t.Fatalf("the stamp is this worktree's id: %q, %v", r.Origin, err)
	}
}

// Runs that make the id at once all get the one id, never an empty one, and
// an empty file left from before is replaced.
func TestEnsureWorktreeID_AtOnceAndAfterAnEmptyFile(t *testing.T) {
	for trial := 0; trial < 20; trial++ {
		root := t.TempDir()
		ids := make(chan string, 8)
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func() {
				id, err := EnsureWorktreeID(root)
				ids <- id
				errs <- err
			}()
		}
		var first string
		for i := 0; i < 8; i++ {
			id, err := <-ids, <-errs
			if err != nil || id == "" {
				t.Fatalf("trial %d: %q, %v", trial, id, err)
			}
			if first == "" {
				first = id
			} else if id != first {
				t.Fatalf("trial %d: two ids, %q and %q", trial, first, id)
			}
		}
		if WorktreeID(root) != first {
			t.Fatalf("trial %d: the file holds %q, the runs got %q", trial, WorktreeID(root), first)
		}
	}
	root := t.TempDir()
	_ = os.MkdirAll(LocalPath(root), 0755)
	if err := os.WriteFile(worktreeIDPath(root), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if WorktreeID(root) != "" {
		t.Fatal("an empty file is no id")
	}
	if id, err := EnsureWorktreeID(root); err != nil || id == "" || WorktreeID(root) != id {
		t.Fatalf("an empty file is replaced: %q, %v", id, err)
	}
}

// A worktree id that cannot be read leaves every recipe this worktree's,
// as before origins, rather than every stamped one merged in.
func TestArrived_AnUnreadableWorktreeID(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(worktreeIDPath(root), 0755); err != nil { // a directory: reading it fails
		t.Fatal(err)
	}
	if Arrived(root, &RecipeState{ID: "r-001-x", Origin: "0123456789abcdef"}) {
		t.Fatal("an unreadable id makes a stamped recipe this worktree's")
	}
}

func TestUnfinished(t *testing.T) {
	for _, c := range []struct {
		typ, phase string
		want       bool
	}{
		{"build", "implement", true}, {"blueprint", "finalize", true}, {"fix", "draft", true},
		{"design", "finalize", false}, {"analyze", "finalize", false}, {"design", "verify", true},
		{"build", "complete", false}, {"build", "cancelled", false}, {"build", "", false},
	} {
		if got := Unfinished(&RecipeState{Type: c.typ, Phase: c.phase}); got != c.want {
			t.Errorf("%s in %q: %v, want %v", c.typ, c.phase, got, c.want)
		}
	}
}

func TestAdoptOwnRecipes(t *testing.T) {
	root := t.TempDir()
	here, _ := EnsureWorktreeID(root)
	elsewhere := "0123456789abcdef"
	saveAt(t, root, "r-001-mine", "implement", elsewhere, "sess-me")
	saveAt(t, root, "r-002-theirs", "implement", elsewhere, "sess-them")
	saveAt(t, root, "r-003-mine-done", "complete", elsewhere, "sess-me")
	saveAt(t, root, "r-004-mine-here", "implement", here, "sess-me")
	saveAt(t, root, "r-005-nobodys", "implement", elsewhere, "")
	if got := AdoptOwnRecipes(root, ""); len(got) != 0 {
		t.Fatalf("no session adopts nothing, an unowned recipe included: %v", got)
	}
	if got := AdoptOwnRecipes(root, "sess-me"); strings.Join(got, ",") != "r-001-mine,r-003-mine-done" {
		t.Fatalf("the session adopts its own merged-in recipes, finished or not, and only those: %v", got)
	}
	for id, want := range map[string]string{"r-001-mine": here, "r-002-theirs": elsewhere, "r-003-mine-done": here, "r-004-mine-here": here, "r-005-nobodys": elsewhere} {
		if r, _ := LoadRecipeState(root, id); r.Origin != want {
			t.Errorf("%s: origin %q, want %q", id, r.Origin, want)
		}
	}
}

// claimFor writes the store's claim of r's item attempt, naming worktree.
func claimFor(t *testing.T, r *RecipeState, worktree string) {
	t.Helper()
	r.Feature, r.FeatureItem, r.FeatureAttempt, r.FeatureDir = "f-001", "i1", 1, t.TempDir()
	if err := WriteJSON(FeatureClaimPath(r), map[string]string{"worktree": worktree, "branch": "item-i1"}); err != nil {
		t.Fatal(err)
	}
}

// A recipe whose recorded feature directory is gone is looked up by its
// feature's id, as feature.attemptDir does (the store was moved), and the
// attempt found is taken only when its claim names the recipe: a recipe
// from another store may share its feature's number with an unrelated
// feature here (bts #316).
func TestFeatureClaimPath_FindsTheFeatureByIDForThisRecipeOnly(t *testing.T) {
	old := featureDirFinder
	t.Cleanup(func() { featureDirFinder = old })
	found := t.TempDir()
	SetFeatureDirFinder(func(id string) (string, error) {
		if id != "f-001" {
			return "", errors.New("no such feature")
		}
		return found, nil
	})
	r := &RecipeState{ID: "r-001-x", Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 1, FeatureDir: filepath.Join(t.TempDir(), "gone")}
	recorded := filepath.Join(r.FeatureDir, "items", "i1", "a1", "claim.json")
	if got := FeatureClaimPath(r); got != recorded {
		t.Fatalf("no attempt where the finder looks: the recorded path, got %s", got)
	}
	there := filepath.Join(found, "items", "i1", "a1", "claim.json")
	for _, c := range []map[string]string{
		{"feature": "f-001", "recipe_id": "r-009-theirs"},  // another recipe
		{"feature": "f-001-other", "recipe_id": "r-001-x"}, // another feature of the same number, its recipe of the same id
	} {
		c["worktree"] = "/elsewhere"
		if err := WriteJSON(there, c); err != nil {
			t.Fatal(err)
		}
		if got := FeatureClaimPath(r); got != recorded {
			t.Fatalf("%v is not this recipe's attempt: %s", c, got)
		}
	}
	if err := WriteJSON(there, map[string]string{"feature": "f-001", "recipe_id": "r-001-x", "worktree": "/elsewhere"}); err != nil {
		t.Fatal(err)
	}
	if got := FeatureClaimPath(r); got != there {
		t.Fatalf("this recipe's attempt in the moved store: %s", got)
	}
	if err := os.MkdirAll(filepath.Dir(recorded), 0755); err != nil {
		t.Fatal(err)
	}
	if got := FeatureClaimPath(r); got != recorded {
		t.Fatalf("a recorded directory that is there is read first: %s", got)
	}
}

func TestArrived(t *testing.T) {
	root := t.TempDir()
	here, _ := EnsureWorktreeID(root)
	fresh := t.TempDir() // a worktree with no id yet

	r := &RecipeState{ID: "r-001-x", Origin: here}
	if Arrived(root, r) {
		t.Error("a recipe stamped here is this worktree's")
	}
	if !Arrived(fresh, r) {
		t.Error("a recipe stamped elsewhere, in a worktree with no id yet, arrived")
	}
	if r.Origin = "0123456789abcdef"; !Arrived(root, r) {
		t.Error("a recipe stamped by another worktree arrived")
	}

	// Before origins: this worktree's, unless its feature claim names
	// another worktree.
	r.Origin = ""
	if Arrived(root, r) {
		t.Error("an unstamped recipe bound to no feature is this worktree's")
	}
	claimFor(t, r, root)
	if Arrived(root, r) {
		t.Error("an unstamped recipe whose claim names this worktree is its own")
	}
	if link := filepath.Join(t.TempDir(), "link"); os.Symlink(root, link) == nil {
		claimFor(t, r, link)
		if Arrived(root, r) {
			t.Error("a claim naming this worktree through a symlink names it")
		}
	}
	claimFor(t, r, fresh)
	if !Arrived(root, r) {
		t.Error("an unstamped recipe whose claim names another worktree arrived")
	}
	if c := FeatureClaimOf(r); c.Worktree != fresh || c.Branch != "item-i1" {
		t.Errorf("the claim read: %+v", c)
	}
	_ = os.Remove(FeatureClaimPath(r))
	if Arrived(root, r) {
		t.Error("an unstamped recipe whose claim cannot be read is this worktree's")
	}
	// The stamp decides over the claim.
	claimFor(t, r, fresh)
	if r.Origin = here; Arrived(root, r) {
		t.Error("a recipe stamped here is this worktree's, whatever its claim says")
	}
}

// saveAt writes a recipe in phase, stamped by origin ("" for none).
func saveAt(t *testing.T, root, id, phase, origin, owner string) {
	t.Helper()
	if err := SaveRecipeState(root, &RecipeState{ID: id, Type: "build", Phase: phase, Origin: origin, OwnerSession: owner}); err != nil {
		t.Fatal(err)
	}
}

func recipeIDs(rs []*RecipeState) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return strings.Join(out, ",")
}

func TestRecipesInProgress_LeavesOutArrivedRecipes(t *testing.T) {
	root := t.TempDir()
	here, _ := EnsureWorktreeID(root)
	elsewhere := "0123456789abcdef"
	saveAt(t, root, "r-001-main", "implement", elsewhere, "sess-main")
	saveAt(t, root, "r-002-own", "implement", here, "")
	saveAt(t, root, "r-003-main-spec", "finalize", elsewhere, "")
	saveAt(t, root, "r-004-own-spec", "finalize", here, "")
	saveAt(t, root, "r-005-legacy", "test", "", "")
	saveAt(t, root, "r-006-main-done", "complete", elsewhere, "")
	if err := SaveRecipeState(root, &RecipeState{ID: "r-007-main-design", Type: "design", Phase: "finalize", Origin: elsewhere}); err != nil {
		t.Fatal(err)
	}

	open, err := RecipesInProgress(root)
	if err != nil || recipeIDs(open) != "r-002-own,r-005-legacy" {
		t.Fatalf("this worktree's recipes in progress: %s, %v", recipeIDs(open), err)
	}
	if a, _ := GetActiveRecipe(root); a == nil || a.ID != "r-002-own" {
		t.Fatalf("the active recipe is this worktree's first: %+v", a)
	}
	if f, _ := GetFinalizedRecipe(root); f == nil || f.ID != "r-004-own-spec" {
		t.Fatalf("the finalized recipe is this worktree's: %+v", f)
	}
	if got := recipeIDs(RecipesArrived(root)); got != "r-001-main,r-003-main-spec" {
		t.Fatalf("the open recipes that arrived: %s", got)
	}

	// The session that owns an arrived recipe works it here: a lost
	// .bts/local gave the worktree a new id.
	if r, _ := ActiveRecipeFor(root, "sess-main"); r == nil || r.ID != "r-001-main" {
		t.Fatalf("its owner resolves the arrived recipe: %+v", r)
	}
	if r, _ := ActiveRecipeFor(root, "sess-other"); r == nil || r.ID != "r-002-own" {
		t.Fatalf("another session resolves this worktree's: %+v", r)
	}
	if r, _ := ActiveRecipeFor(root, ""); r == nil || r.ID != "r-002-own" {
		t.Fatalf("no session resolves this worktree's: %+v", r)
	}

	// Only arrived recipes open: nothing is active.
	saveAt(t, root, "r-002-own", "complete", here, "")
	saveAt(t, root, "r-005-legacy", "cancelled", "", "")
	if r, _ := ActiveRecipeFor(root, "sess-other"); r != nil {
		t.Fatalf("an arrived recipe is no session's but its owner's: %+v", r)
	}
	if a, _ := GetActiveRecipe(root); a != nil {
		t.Fatalf("an arrived recipe is not active: %+v", a)
	}
}

func TestCheckWorkedHere(t *testing.T) {
	root := t.TempDir()
	here, _ := EnsureWorktreeID(root)
	own := &RecipeState{ID: "r-001-own", Origin: here}
	if err := CheckWorkedHere(root, own, ""); err != nil {
		t.Fatalf("this worktree's recipe: %v", err)
	}
	arrived := &RecipeState{ID: "r-002-main", Type: "build", Phase: "implement", Origin: "0123456789abcdef", OwnerSession: "sess-main"}
	if err := SaveRecipeState(root, arrived); err != nil {
		t.Fatal(err)
	}
	var ae *ArrivedError
	for _, sid := range []string{"", "sess-other"} {
		err := CheckWorkedHere(root, arrived, sid)
		if !errors.As(err, &ae) || ae.ID != "r-002-main" || ae.Here ||
			!strings.Contains(err.Error(), "came into this worktree from another one") ||
			!strings.Contains(err.Error(), "Finish or cancel it in the worktree that works it; only if that worktree is gone, or this worktree's .bts/local was deleted") ||
			!strings.Contains(err.Error(), "bts recipe claim r-002-main") {
			t.Fatalf("session %q: an arrived recipe is refused, naming the takeover: %v", sid, err)
		}
	}
	if r, _ := LoadRecipeState(root, "r-002-main"); r.Origin != "0123456789abcdef" {
		t.Fatalf("a refusal records nothing: %q", r.Origin)
	}
	// Its owner session works it here: this worktree's record of it was
	// lost, and is made again, on disk too, so what the owner does next
	// reaches the feature store.
	if err := CheckWorkedHere(root, arrived, "sess-main"); err != nil {
		t.Fatalf("its owner session works it here: %v", err)
	}
	if r, _ := LoadRecipeState(root, "r-002-main"); arrived.Origin != here || r.Origin != here || Arrived(root, r) {
		t.Fatalf("the owner's recipe is recorded as this worktree's: %q, on disk %q", arrived.Origin, r.Origin)
	}

	// A finalized spec is offered to be implemented here.
	spec := &RecipeState{ID: "r-003-spec", Type: "blueprint", Phase: "finalize", Origin: "0123456789abcdef"}
	if err := CheckWorkedHere(root, spec, ""); err == nil || !strings.Contains(err.Error(), "Its spec is finalized: implement it in the worktree that made it, or, to implement it here instead") ||
		!strings.Contains(err.Error(), "bts recipe claim r-003-spec") {
		t.Fatalf("a finalized spec: refused, offering the takeover to implement it: %v", err)
	}
	// One whose item claim names this worktree, its attempt open, is most
	// likely its own, its record here lost: taken back, not worked
	// elsewhere.
	item := &RecipeState{ID: "r-004-item", Type: "build", Phase: "implement", Origin: "0123456789abcdef"}
	claimFor(t, item, root) // binds it to the item, with a store of its own
	if err := SaveRecipeState(root, item); err != nil {
		t.Fatal(err)
	}
	err := CheckWorkedHere(root, item, "")
	if !errors.As(err, &ae) || !ae.Here || !Lost(root, item) || strings.Contains(err.Error(), "came into this worktree") ||
		!strings.Contains(err.Error(), "take it back with `bts recipe claim r-004-item`, as a command of its own, then run this again") {
		t.Fatalf("a claim naming this worktree: refused, offering to take it back: %v", err)
	}
	if r := LostRecipe(root); r == nil || r.ID != "r-004-item" {
		t.Fatalf("the lost recipe holds the worktree: %v", r)
	}

	// Its attempt ended in the store: a stale copy, which nothing takes
	// over or back, and which holds nothing.
	manifest := filepath.Join(filepath.Dir(FeatureClaimPath(item)), "snapshot", "manifest.json")
	for out, want := range map[string]string{
		"cancelled": "Its item's attempt a1 was cancelled in the feature store, so this copy is stale and nothing takes it over: the item is open for a new attempt (`bts recipe create --feature f-001 --item i1`)",
		"done":      "Its item's attempt a1 ended done in the feature store, so this copy is stale and nothing takes it over",
	} {
		if err := WriteJSON(manifest, map[string]any{"outcome": out}); err != nil {
			t.Fatal(err)
		}
		err := CheckWorkedHere(root, item, "")
		if !errors.As(err, &ae) || ae.Here || Lost(root, item) || LostRecipe(root) != nil ||
			!strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "bts recipe claim") {
			t.Fatalf("%s: a stale copy, offered no takeover: %v", out, err)
		}
	}
	// A later attempt of the item worked here: the cancelled copy points
	// at it, not at a new attempt.
	later := &RecipeState{ID: "r-005-again", Type: "build", Phase: "implement", Origin: here,
		Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 2, FeatureDir: item.FeatureDir}
	if err := SaveRecipeState(root, later); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(manifest, map[string]any{"outcome": "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "recipe r-005-again works item i1 here anew (attempt a2), so this copy is stale") ||
		strings.Contains(way, "bts recipe create") {
		t.Fatalf("a cancelled copy beside a later attempt: %s", way)
	}
	// That attempt ended too: the copy says so, not that it is worked.
	later.Phase = "complete"
	if err := SaveRecipeState(root, later); err != nil {
		t.Fatal(err)
	}
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "recipe r-005-again took item i1 up anew here (attempt a2, now in phase complete), so this copy is stale") ||
		strings.Contains(way, "works item") || strings.Contains(way, "bts recipe create") {
		t.Fatalf("a cancelled copy beside a later attempt that ended: %s", way)
	}
	// Of two later attempts, the latest is named: it is the one at work.
	third := &RecipeState{ID: "r-007-third", Type: "build", Phase: "implement", Origin: here,
		Feature: "f-001", FeatureItem: "i1", FeatureAttempt: 3, FeatureDir: item.FeatureDir}
	if err := SaveRecipeState(root, third); err != nil {
		t.Fatal(err)
	}
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "recipe r-007-third works item i1 here anew (attempt a3)") {
		t.Fatalf("a cancelled copy beside two later attempts: %s", way)
	}
	if err := os.RemoveAll(RecipeDir(root, "r-007-third")); err != nil {
		t.Fatal(err)
	}
	// A later attempt that came in from another worktree is not this
	// worktree's: the item is open, as far as this copy can tell.
	later.Phase, later.Origin = "implement", "fedcba9876543210"
	if err := SaveRecipeState(root, later); err != nil {
		t.Fatal(err)
	}
	if way := ArrivedWayOn(root, item); strings.Contains(way, "r-005-again") || !strings.Contains(way, "`bts recipe create --feature f-001 --item i1`") {
		t.Fatalf("a cancelled copy beside another worktree's later attempt: %s", way)
	}
	if err := os.RemoveAll(RecipeDir(root, "r-005-again")); err != nil {
		t.Fatal(err)
	}

	// A finished one needs nothing.  Its item is named where a command
	// takes one only when the claim names this worktree: from another,
	// that command would carry this worktree's head (bts #316).  A
	// cancelled one opens no pull request, so nothing is named.
	item.Phase = "cancelled"
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "It is finished (phase cancelled), so there is nothing to take over") ||
		strings.Contains(way, "bts feature pr") || strings.Contains(way, "bts recipe claim") {
		t.Fatalf("a cancelled recipe of this worktree: %s", way)
	}
	item.Phase = "complete"
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "It is finished (phase complete), so there is nothing to take over") ||
		!strings.Contains(way, "`bts feature pr f-001 i1`") || strings.Contains(way, "bts recipe claim") {
		t.Fatalf("a finished recipe of this worktree: %s", way)
	}
	// Finished, it is not lost, even before the store records its end: a
	// write is refused without "run this again", since nothing is to be
	// taken back first.
	if err := os.RemoveAll(filepath.Dir(manifest)); err != nil {
		t.Fatal(err)
	}
	if err := CheckWorkedHere(root, item, ""); !errors.As(err, &ae) || ae.Here || Lost(root, item) || strings.Contains(err.Error(), "run this again") {
		t.Fatalf("a finished recipe whose claim names this worktree: lost %v, %v", Lost(root, item), err)
	}
	claimFor(t, item, t.TempDir())
	if ClaimNamesHere(root, item) {
		t.Fatal("a claim naming another worktree does not name this one")
	}
	if way := ArrivedWayOn(root, item); !strings.Contains(way, "It is finished (phase complete), so there is nothing to take over") ||
		strings.Contains(way, "bts feature pr") || strings.Contains(way, "bts recipe claim") {
		t.Fatalf("another worktree's finished recipe: %s", way)
	}
	// A design ends at finalize: finished too, not a spec to take over.
	design := &RecipeState{ID: "r-006-design", Type: "design", Phase: "finalize", Origin: "0123456789abcdef"}
	if way := ArrivedWayOn(root, design); !strings.Contains(way, "It is finished (phase finalize)") || strings.Contains(way, "bts recipe claim") {
		t.Fatalf("a finished design: %s", way)
	}
}
