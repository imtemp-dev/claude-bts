package feature

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// stderrOf is what f writes to os.Stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = wr
	defer func() { os.Stderr = saved }()
	f()
	_ = wr.Close()
	out, _ := io.ReadAll(rd)
	return string(out)
}

// state.FeatureClaimPath and state.FeatureAttemptOutcome, which state reads
// without importing this package, read the claim attemptDir and ClaimFile
// name, and the manifest of the snapshot currentSnapshot finds.
func TestFeatureClaimPathIsTheStoresClaim(t *testing.T) {
	r := &state.RecipeState{Feature: "f-001", FeatureItem: "i3", FeatureAttempt: 2, FeatureDir: t.TempDir()}
	ad, _ := attemptDir(r)
	if got, want := state.FeatureClaimPath(r), filepath.Join(ad, ClaimFile); got != want {
		t.Fatalf("state reads %s, the store keeps %s", got, want)
	}
	if out := state.FeatureAttemptOutcome(r); out != "" {
		t.Fatalf("no snapshot: %q", out)
	}
	// Mid-swap only previous snapshots are left: the newest is current.
	for i, out := range []string{"cancelled", "done"} {
		prev := filepath.Join(ad, ".prev-"+string(rune('1'+i)))
		if err := state.WriteJSON(filepath.Join(prev, ManifestFile), Manifest{Schema: 1, Outcome: out}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := state.FeatureAttemptOutcome(r), "done"; got != want || filepath.Base(currentSnapshot(ad)) != ".prev-2" {
		t.Fatalf("mid-swap: state reads %q, want %q (current %s)", got, want, currentSnapshot(ad))
	}
	if err := state.WriteJSON(filepath.Join(ad, SnapshotDir, ManifestFile), Manifest{Schema: 1, Outcome: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	if got := state.FeatureAttemptOutcome(r); got != "cancelled" || currentSnapshot(ad) != filepath.Join(ad, SnapshotDir) {
		t.Fatalf("the snapshot: state reads %q (current %s)", got, currentSnapshot(ad))
	}
	// The current snapshot's manifest decides even when it cannot be read.
	if err := os.WriteFile(filepath.Join(ad, SnapshotDir, ManifestFile), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := state.FeatureAttemptOutcome(r); got != "" {
		t.Fatalf("an unreadable current manifest: state reads %q", got)
	}
}

// The store moved: the recipe's recorded FeatureDir is gone, and state
// finds the attempt by the feature's id, as attemptDir does.
func TestFeatureClaimPath_AMovedStore(t *testing.T) {
	dir, f := newFeature(t)
	r := &state.RecipeState{ID: "r-001-door", Feature: f.ID, FeatureItem: "i1", FeatureAttempt: 1, FeatureDir: dir}
	ad := filepath.Join(dir, ItemsDir, "i1", "a1")
	if err := state.WriteJSON(filepath.Join(ad, ClaimFile), Claim{Schema: Schema, Feature: f.ID, RecipeID: r.ID, Worktree: "/w"}); err != nil {
		t.Fatal(err)
	}
	if err := state.WriteJSON(filepath.Join(ad, SnapshotDir, ManifestFile), Manifest{Schema: 1, Outcome: "done"}); err != nil {
		t.Fatal(err)
	}
	old := os.Getenv(StoreEnv)
	moved := filepath.Join(t.TempDir(), "store")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	t.Setenv(StoreEnv, moved)
	ad, ok := attemptDir(r)
	if !ok || !strings.HasPrefix(ad, moved) {
		t.Fatalf("attemptDir finds the moved attempt: %s %v", ad, ok)
	}
	if got, want := state.FeatureClaimPath(r), filepath.Join(ad, ClaimFile); got != want {
		t.Fatalf("state reads %s, the store keeps %s", got, want)
	}
	if got := state.FeatureAttemptOutcome(r); got != "done" {
		t.Fatalf("the moved attempt's end: %q", got)
	}
}

// A recipe from another store (a teammate's, another machine's, or from
// before a store reset) names a feature by a number this store gave an
// unrelated feature, and may even share its own id with that feature's
// recipe, since recipes are numbered per worktree.  state reads nothing
// of that feature for it: not its claim, which would make the recipe this
// worktree's own lost one, and not its end, which would make it a stale
// copy.  Sync, once the recipe is taken over here, refuses the unrelated
// attempt instead of writing to it (bts #316).
func TestFeatureClaimPath_AnotherStoresFeatureOfTheSameNumber(t *testing.T) {
	for _, localRecipe := range []string{"r-001-door", "r-014-mate"} {
		dir, f := newFeature(t)
		i1, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
		root := t.TempDir()
		ad := filepath.Join(dir, ItemsDir, i1, "a1")
		if err := state.WriteJSON(filepath.Join(ad, ClaimFile), Claim{Schema: Schema, Feature: f.ID, RecipeID: localRecipe, Worktree: root}); err != nil {
			t.Fatal(err)
		}
		manifest := filepath.Join(ad, SnapshotDir, ManifestFile)
		if err := state.WriteJSON(manifest, Manifest{Schema: 1, Outcome: "done"}); err != nil {
			t.Fatal(err)
		}
		num, _, _ := strings.Cut(strings.TrimPrefix(f.ID, "f-"), "-")
		other := "f-" + num + "-their-thing" // the same number, another feature
		theirs := &state.RecipeState{ID: "r-014-mate", Type: "build", Phase: "implement", Origin: "0123456789abcdef",
			Feature: other, FeatureItem: i1, FeatureAttempt: 1, FeatureDir: filepath.Join("/elsewhere", ".bts", "features", other)}
		if found, err := Find(theirs.Feature); err != nil || found != dir {
			t.Fatalf("the lookup by number finds this store's feature: %s %v", found, err)
		}
		if got, want := state.FeatureClaimPath(theirs), filepath.Join(theirs.FeatureDir, ItemsDir, i1, "a1", ClaimFile); got != want {
			t.Fatalf("%s here: their recipe reads %s, not its own recorded place", localRecipe, got)
		}
		if state.ClaimNamesHere(root, theirs) || state.Lost(root, theirs) || state.FeatureAttemptOutcome(theirs) != "" {
			t.Fatalf("%s here: another store's recipe reads this store's unrelated attempt", localRecipe)
		}
		if way := state.ArrivedWayOn(root, theirs); !strings.Contains(way, "Finish or cancel it in the worktree that works it") {
			t.Fatalf("%s here: their recipe's way on: %s", localRecipe, way)
		}
		// Taken over here, it syncs nothing into the unrelated attempt.
		here, _ := state.EnsureWorktreeID(root)
		theirs.Origin = here
		if err := state.SaveRecipeState(root, theirs); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(manifest)
		if err := Sync(root, theirs.ID); err == nil || !strings.Contains(err.Error(), "belongs to recipe "+localRecipe+" of feature "+f.ID) {
			t.Fatalf("%s here: sync of their recipe: %v", localRecipe, err)
		}
		if after, _ := os.ReadFile(manifest); string(after) != string(before) {
			t.Fatalf("%s here: the unrelated attempt was written", localRecipe)
		}
	}
}

// bts #316: worktree A claims i1 and its branch is merged into main while
// the recipe is still in implement; worktree B is cut from main.  B leaves
// A's recipe alone: it can claim another item, its syncs and its cancel do
// not reach i1's attempt, and i1 stays claimed.
func TestArrivedRecipe_LeftAloneByTheWorktreeItWasMergedInto(t *testing.T) {
	for _, stamped := range []bool{true, false} { // stamped by create, and a recipe from before origins
		dir, _ := newFeature(t)
		i1, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
		i2, _ := AddItem(dir, ItemSpec{Title: ptr("b"), Type: ptr("build")})
		f, _ := Load(dir)
		if _, err := Confirm(dir, "go"); err != nil {
			t.Fatal(err)
		}
		main := gitRepo(t, "")
		_ = os.MkdirAll(filepath.Join(main, ".bts", "specs", "recipes"), 0755)
		_ = os.WriteFile(filepath.Join(main, ".gitignore"), []byte(".bts/local/\n"), 0644)
		_ = os.WriteFile(filepath.Join(main, ".bts", "specs", "keep"), []byte("x"), 0644)
		g := func(d string, a ...string) {
			run(t, d, append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t"}, a...)...)
		}
		g(main, "add", "-A")
		g(main, "commit", "-q", "-m", "bts")
		wtA := filepath.Join(t.TempDir(), "A")
		g(main, "worktree", "add", "-q", "-b", "itemA", wtA)
		c, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i1, Root: wtA})
		if err != nil {
			t.Fatal(err)
		}
		r := &state.RecipeState{ID: "r-001-a", Type: "build", Topic: "a", Phase: "implement", OwnerSession: "sess-A"}
		c.Bind(r)
		if stamped {
			if err := state.StampOrigin(wtA, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := state.SaveRecipeState(wtA, r); err != nil {
			t.Fatal(err)
		}
		if err := c.Write(wtA, r.ID, ""); err != nil {
			t.Fatal(err)
		}
		if err := Sync(wtA, r.ID); err != nil {
			t.Fatal(err)
		}
		manifest := func() Manifest {
			var m Manifest
			_ = state.ReadJSON(filepath.Join(c.AttemptDir, SnapshotDir, ManifestFile), &m)
			return m
		}
		if m := manifest(); m.Branch != "itemA" {
			t.Fatalf("stamped %v: A's sync records its branch: %+v", stamped, m)
		}
		g(wtA, "add", "-A")
		g(wtA, "commit", "-q", "-m", "wip recipe a")
		g(main, "merge", "-q", "itemA")
		wtB := filepath.Join(t.TempDir(), "B")
		g(main, "worktree", "add", "-q", "-b", "itemB", wtB)

		rb, err := state.LoadRecipeState(wtB, r.ID)
		if err != nil || !state.Arrived(wtB, rb) {
			t.Fatalf("stamped %v: A's recipe arrived in B: %+v, %v", stamped, rb, err)
		}
		if _, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i2, Root: wtB}); err != nil {
			t.Fatalf("stamped %v: B claims another item past A's recipe: %v", stamped, err)
		}
		if synced, err := SyncPending(wtB); err != nil || len(synced) != 0 || manifest().Branch != "itemA" {
			t.Fatalf("stamped %v: B syncs nothing of A's: %v, %v, branch %s", stamped, synced, err, manifest().Branch)
		}
		rb.Phase = "cancelled"
		_ = state.SaveRecipeState(wtB, rb)
		var ae *ArrivedError
		if err := Sync(wtB, r.ID); !errors.As(err, &ae) || !strings.Contains(err.Error(), "nothing was synced") ||
			!strings.Contains(err.Error(), "It is finished (phase cancelled), so there is nothing to take over") ||
			strings.Contains(err.Error(), "bts feature pr") || manifest().Outcome != "" || manifest().Branch != "itemA" {
			t.Fatalf("stamped %v: a cancel in B does not reach the store, and the sync says why: %v, %+v", stamped, err, manifest())
		}
		// The phase move's warning gives no retry, which would be refused
		// the same way.
		if warn := stderrOf(t, func() { OnPhaseChange(wtB, r.ID, "implement", "cancelled") }); !strings.Contains(warn, "nothing was synced") ||
			strings.Contains(warn, "retries") || strings.Contains(warn, "bts feature harvest") {
			t.Fatalf("stamped %v: the warning: %q", stamped, warn)
		}
		if _, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i1, Root: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "item "+i1+" is held by attempt a1 (recipe r-001-a in "+wtA+")") {
			t.Fatalf("stamped %v: i1 is still A's to work: %v", stamped, err)
		}
		if state.FeatureAttemptOutcome(rb) != "" {
			t.Fatalf("stamped %v: the open attempt has no outcome: %q", stamped, state.FeatureAttemptOutcome(rb))
		}
		// A finishes: the store records the outcome B's claim reads.
		ra, _ := state.LoadRecipeState(wtA, r.ID)
		ra.Phase = "complete"
		_ = state.SaveRecipeState(wtA, ra)
		if err := Sync(wtA, r.ID); err != nil || state.FeatureAttemptOutcome(rb) != "done" {
			t.Fatalf("stamped %v: the ended attempt's outcome: %q, %v", stamped, state.FeatureAttemptOutcome(rb), err)
		}
	}
}

// A's .bts/local is lost (`git clean -fdx`), so its own stamped recipe reads
// as merged in.  The session that owns it adopts it again at its next
// session start or turn end, and the store hears from it as before.
func TestArrivedRecipe_TheOwnerAdoptsItsRecipeAfterALostLocal(t *testing.T) {
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("b"), Type: ptr("build")})
	f, _ := Load(dir)
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	wtA := gitRepo(t, "")
	c, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i1, Root: wtA})
	if err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: "r-001-a", Type: "build", Topic: "a", Phase: "implement", OwnerSession: "sess-A"}
	c.Bind(r)
	if err := state.StampOrigin(wtA, r); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(wtA, r); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(wtA, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(state.LocalPath(wtA)); err != nil {
		t.Fatal(err)
	}
	if !state.Arrived(wtA, r) {
		t.Fatal("with its id lost, the stamped recipe reads as merged in")
	}
	// Its item's claim still names this worktree: one item per worktree
	// holds, and the refusal says how to take the recipe back.
	if _, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i2, Root: wtA}); err == nil ||
		!strings.Contains(err.Error(), "item "+i1+"'s claim names this worktree for recipe r-001-a") ||
		!strings.Contains(err.Error(), "take it back with `bts recipe claim r-001-a`") {
		t.Fatalf("a second item in the worktree that lost its record: refused: %v", err)
	}
	if got := state.AdoptOwnRecipes(wtA, "sess-other"); len(got) != 0 {
		t.Fatalf("another session adopts nothing: %v", got)
	}
	if got := state.AdoptOwnRecipes(wtA, "sess-A"); len(got) != 1 || got[0] != r.ID {
		t.Fatalf("its owner adopts it: %v", got)
	}
	r, _ = state.LoadRecipeState(wtA, r.ID)
	if state.Arrived(wtA, r) {
		t.Fatal("adopted, it is this worktree's")
	}
	r.Phase = "complete"
	_ = state.SaveRecipeState(wtA, r)
	if err := Sync(wtA, r.ID); err != nil || state.FeatureAttemptOutcome(r) != "done" {
		t.Fatalf("the store hears of its completion: %q, %v", state.FeatureAttemptOutcome(r), err)
	}
}

// The owner ends its recipe from the CLI after the loss, before any
// session start or turn end adopts it: the write guard records it again
// first, so the end reaches the store (a recipe ended while it reads as
// merged in is never synced, nor adopted).
func TestArrivedRecipe_TheOwnerEndsItFromTheCLIAfterALostLocal(t *testing.T) {
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
	f, _ := Load(dir)
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	wtA := gitRepo(t, "")
	c, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i1, Root: wtA})
	if err != nil {
		t.Fatal(err)
	}
	r := &state.RecipeState{ID: "r-001-a", Type: "build", Topic: "a", Phase: "implement", OwnerSession: "sess-A"}
	c.Bind(r)
	if err := state.StampOrigin(wtA, r); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(wtA, r); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(wtA, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(state.LocalPath(wtA)); err != nil {
		t.Fatal(err)
	}
	if err := state.CheckWorkedHere(wtA, r, "sess-other"); err == nil {
		t.Fatal("another session is refused")
	}
	if err := state.CheckWorkedHere(wtA, r, "sess-A"); err != nil {
		t.Fatalf("its owner ends it here: %v", err)
	}
	r, _ = state.LoadRecipeState(wtA, r.ID)
	r.Phase = "cancelled"
	_ = state.SaveRecipeState(wtA, r)
	if err := Sync(wtA, r.ID); err != nil || state.FeatureAttemptOutcome(r) != "cancelled" {
		t.Fatalf("the store hears of its cancel: %q, %v", state.FeatureAttemptOutcome(r), err)
	}

	// The cancel is thrown away here (`git reset --hard && git clean
	// -fdx`): the open copy is stale, holds nothing, and the item is
	// retried here anew.
	r.Phase = "implement"
	_ = state.SaveRecipeState(wtA, r)
	if err := os.RemoveAll(state.LocalPath(wtA)); err != nil {
		t.Fatal(err)
	}
	if state.LostRecipe(wtA) != nil {
		t.Fatal("a copy of an attempt that ended is not lost")
	}
	if c, err := BeginClaim(ClaimRequest{FeatureID: f.ID, ItemID: i1, Root: wtA}); err != nil || c.Attempt != 2 {
		t.Fatalf("the item is retried here anew: %+v, %v", c, err)
	}
}
