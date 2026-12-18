package state

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Recipes are committed, so an unfinished recipe on another branch comes
// into this worktree with a merge or a rebase (swingwork f-004 i1: r-014
// from main).  It is still worked where it was made, so this worktree's
// hooks and commands must not take it for theirs: pick it as the active
// recipe, cancel it, finish it, or report it to the feature store (bts
// #316).  A recipe records the worktree that works it as its Origin, an id
// kept in the worktree's own .bts/local, which is never committed.

// worktreeIDPath is where this worktree's id lives.
func worktreeIDPath(root string) string {
	return filepath.Join(LocalPath(root), "worktree-id")
}

// worktreeID reads this worktree's id: "" with no error when it has none
// (no file, or an empty one).
func worktreeID(root string) (string, error) {
	data, err := os.ReadFile(worktreeIDPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// WorktreeID is this worktree's id, or "" when it has none yet: no recipe
// was created or claimed here since recipes record their origin.
func WorktreeID(root string) string {
	id, _ := worktreeID(root)
	return id
}

// EnsureWorktreeID returns this worktree's id, making one when it has none.
// The file appears whole or not at all (a link to a file written first), so
// a run killed midway, or two runs at once, never leave an empty id.
func EnsureWorktreeID(root string) (string, error) {
	if id, err := worktreeID(root); err != nil || id != "" {
		return id, err
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	p := worktreeIDPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".worktree-id-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.WriteString(hex.EncodeToString(b) + "\n")
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}
	if err := os.Link(tmp.Name(), p); err != nil {
		// Another run made it first: its id is the worktree's.
		if id, rerr := worktreeID(root); rerr != nil || id != "" {
			return id, rerr
		}
		// An empty file, or a file system with no hard links (some shared
		// and removable ones): the file is put in place whole by a rename.
		if err := os.Rename(tmp.Name(), p); err != nil {
			return "", err
		}
	}
	return worktreeID(root)
}

// StampOrigin records this worktree as the one that works r (Origin), at
// create and at claim.  The caller saves r.
func StampOrigin(root string, r *RecipeState) error {
	id, err := EnsureWorktreeID(root)
	if err != nil {
		return fmt.Errorf("make this worktree's id in %s: %w", LocalPath(root), err)
	}
	r.Origin = id
	return nil
}

// Unfinished reports whether r still has work to do: in progress, or
// finalized with its implementation to come.  Finalize ends an analyze or
// design recipe.
func Unfinished(r *RecipeState) bool {
	return InProgress(r.Phase) || (r.Phase == "finalize" && r.Type != "analyze" && r.Type != "design")
}

// Arrived reports whether r came into this worktree from another one: its
// Origin names another worktree.  A recipe from before origins has none and
// counts as this worktree's, unless it is bound to a feature item whose
// claim in the store names another worktree.  When this worktree's id
// cannot be read, every recipe counts as its own, as before origins.
func Arrived(root string, r *RecipeState) bool {
	if r.Origin != "" {
		id, err := worktreeID(root)
		return err == nil && r.Origin != id
	}
	w := FeatureClaimOf(r).Worktree
	return w != "" && !SamePath(w, root)
}

// AdoptOwnRecipes records this worktree on each recipe that sessionID owns
// and that reads as arrived, and returns their ids.  The session runs
// here, so it works them here: the worktree's .bts/local, and with it its
// id, was lost (`git clean -fdx`).  A finished one is taken too, so that
// `bts feature pr` and harvest still find it.
func AdoptOwnRecipes(root, sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	all, _ := ListRecipes(root)
	var adopted []string
	for _, r := range all {
		if r.OwnerSession != sessionID || !Arrived(root, r) {
			continue
		}
		if StampOrigin(root, r) == nil && SaveRecipeState(root, r) == nil {
			adopted = append(adopted, r.ID)
		}
	}
	return adopted
}

// featureDirFinder finds a feature's directory in the store by its id
// (feature.Find, which the feature package registers), for a recipe whose
// recorded FeatureDir is gone: the store was moved.
var featureDirFinder func(featureID string) (string, error)

// SetFeatureDirFinder registers how a feature's directory is found by its
// id; the feature package registers feature.Find.
func SetFeatureDirFinder(f func(featureID string) (string, error)) {
	featureDirFinder = f
}

// FeatureClaimPath is the store's claim of the feature item attempt r is
// bound to (feature.attemptDir and feature.ClaimFile), or "" for a recipe
// bound to none.  Like attemptDir, it looks the feature up by id when the
// recorded directory is gone, and takes what it finds only when that
// attempt's claim names r and r's feature, by their full ids: the store
// numbers features per store, and recipes per worktree, so a recipe from
// another machine or store may share its feature's number, and even its
// own id, with an unrelated one here (feature.Sync refuses such an
// attempt too).  The recorded directory is read as it is: it is this
// machine's store's, and names another feature only after a store reset
// that made a feature of the same title again.  The feature package's
// tests hold the two paths equal.
func FeatureClaimPath(r *RecipeState) string {
	if r.FeatureDir == "" || r.FeatureItem == "" {
		return ""
	}
	rel := filepath.Join("items", r.FeatureItem, fmt.Sprintf("a%d", r.FeatureAttempt))
	ad := filepath.Join(r.FeatureDir, rel)
	if _, err := os.Stat(ad); err != nil && featureDirFinder != nil && r.Feature != "" {
		if dir, ferr := featureDirFinder(r.Feature); ferr == nil {
			var c FeatureClaim
			if ReadJSON(filepath.Join(dir, rel, "claim.json"), &c) == nil && c.RecipeID == r.ID && c.Feature == r.Feature {
				ad = filepath.Join(dir, rel)
			}
		}
	}
	return filepath.Join(ad, "claim.json")
}

// FeatureClaim is where the store's claim of a feature item attempt says
// the attempt is worked, and by which recipe of which feature
// (feature.Claim's fields of the same names).
type FeatureClaim struct {
	Feature  string `json:"feature"`
	RecipeID string `json:"recipe_id"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch,omitempty"`
}

// FeatureClaimOf reads the store's claim of r's item attempt; it is empty
// when r is bound to none or the claim cannot be read.
func FeatureClaimOf(r *RecipeState) FeatureClaim {
	var c FeatureClaim
	if p := FeatureClaimPath(r); p != "" {
		if err := ReadJSON(p, &c); err != nil {
			return FeatureClaim{}
		}
	}
	return c
}

// SamePath reports whether a and b name the same directory, through
// symlinks (/tmp and /private/tmp on macOS).
func SamePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}

// ClaimNamesHere reports whether r's feature item claim in the store names
// this worktree.  For a recipe that reads as arrived, that most likely
// means it is this worktree's own and only its record here was lost; it
// does not decide Arrived, since a worktree made anew at a removed one's
// path reads the same.
func ClaimNamesHere(root string, r *RecipeState) bool {
	w := FeatureClaimOf(r).Worktree
	return w != "" && SamePath(w, root)
}

// FeatureAttemptOutcome is how r's item attempt ended as the store's
// snapshot manifest records it ("done" or "cancelled"), or "" while it is
// open, for a recipe bound to none, or when the manifest cannot be read.
// It reads the snapshot feature.Sync writes beside the claim
// (feature.SnapshotDir and ManifestFile), or mid-swap the newest previous
// one; the feature package's tests hold it to the store's.
func FeatureAttemptOutcome(r *RecipeState) string {
	p := FeatureClaimPath(r)
	if p == "" {
		return ""
	}
	ad := filepath.Dir(p)
	prevs, _ := filepath.Glob(filepath.Join(ad, ".prev-*"))
	sort.Sort(sort.Reverse(sort.StringSlice(prevs)))
	for _, d := range append([]string{filepath.Join(ad, "snapshot")}, prevs...) {
		mf := filepath.Join(d, "manifest.json")
		if _, err := os.Stat(mf); err != nil {
			continue
		}
		// The current snapshot's manifest decides, read or not.
		var m struct {
			Outcome string `json:"outcome"`
		}
		if err := ReadJSON(mf, &m); err != nil {
			return ""
		}
		return m.Outcome
	}
	return ""
}

// Lost reports whether r, which reads as arrived, is unfinished, its
// item's claim names this worktree, and its attempt is still open: most
// likely this worktree's own, its record here lost with .bts/local.
func Lost(root string, r *RecipeState) bool {
	return Unfinished(r) && ClaimNamesHere(root, r) && FeatureAttemptOutcome(r) == ""
}

// LostRecipe is the first recipe that came in from another worktree and
// is Lost, or nil.  It still holds the worktree: one item per worktree,
// and the templates.  A recipe bound to no feature item has no claim to
// tell a lost one from a merged-in one, so it holds nothing until the
// session that owns it adopts it.
func LostRecipe(root string) *RecipeState {
	for _, r := range RecipesArrived(root) {
		if Lost(root, r) {
			return r
		}
	}
	return nil
}

// laterAttemptHere is the recipe of this worktree bound to the latest
// attempt of r's feature item after r's, or nil.
func laterAttemptHere(root string, r *RecipeState) *RecipeState {
	all, _ := ListRecipes(root)
	var latest *RecipeState
	for _, o := range all {
		if o.Feature == r.Feature && o.FeatureItem == r.FeatureItem && o.FeatureAttempt > r.FeatureAttempt && !Arrived(root, o) &&
			(latest == nil || o.FeatureAttempt > latest.FeatureAttempt) {
			latest = o
		}
	}
	return latest
}

// ArrivedWayOn is how a recipe that reads as arrived is taken on here, as
// one sentence:
//   - a finished one needs nothing;
//   - a stale copy of an attempt that ended in the store is left to the
//     restack or merge that brings the end, or to the later attempt this
//     worktree works;
//   - one whose item claim names this worktree is taken back;
//   - a finalized spec may be taken over to be implemented here;
//   - any other is finished or cancelled where it is worked, and taken over
//     only when that worktree is gone.
func ArrivedWayOn(root string, r *RecipeState) string {
	if r.Phase != "" && !Unfinished(r) {
		way := fmt.Sprintf("It is finished (phase %s), so there is nothing to take over", r.Phase)
		// Only this worktree's own, its record lost: a pull request opened
		// from another worktree would carry that one's head.  Only a
		// completed one: a cancelled recipe opens no pull request.
		if r.Feature != "" && r.Phase == "complete" && ClaimNamesHere(root, r) {
			way += fmt.Sprintf("; its feature item's claim names this worktree, and a command that takes the item finds it when the item is named (`bts feature pr %s %s`)",
				r.Feature, r.FeatureItem)
		}
		return way
	}
	switch out := FeatureAttemptOutcome(r); out {
	case "":
	case "cancelled":
		if later := laterAttemptHere(root, r); later != nil {
			if Unfinished(later) {
				return fmt.Sprintf("Its item's attempt a%d was cancelled in the feature store, and recipe %s works item %s here anew (attempt a%d), so this copy is stale and nothing takes it over",
					r.FeatureAttempt, later.ID, r.FeatureItem, later.FeatureAttempt)
			}
			return fmt.Sprintf("Its item's attempt a%d was cancelled in the feature store, and recipe %s took item %s up anew here (attempt a%d, now in phase %s), so this copy is stale and nothing takes it over",
				r.FeatureAttempt, later.ID, r.FeatureItem, later.FeatureAttempt, later.Phase)
		}
		return fmt.Sprintf("Its item's attempt a%d was cancelled in the feature store, so this copy is stale and nothing takes it over: "+
			"the item is open for a new attempt (`bts recipe create --feature %s --item %s`), and the restack or merge that brings the cancel replaces this copy",
			r.FeatureAttempt, r.Feature, r.FeatureItem)
	default:
		return fmt.Sprintf("Its item's attempt a%d ended %s in the feature store, so this copy is stale and nothing takes it over: "+
			"the restack or merge that brings its end replaces it", r.FeatureAttempt, out)
	}
	switch {
	case ClaimNamesHere(root, r):
		return fmt.Sprintf("Its feature item's claim names this worktree, so it is most likely this worktree's own and only its record here was lost (.bts/local deleted): "+
			"take it back with `bts recipe claim %s`, as a command of its own", r.ID)
	case r.Phase == "finalize":
		return fmt.Sprintf("Its spec is finalized: implement it in the worktree that made it, or, to implement it here instead, "+
			"take it over with `bts recipe claim %s`, as a command of its own", r.ID)
	}
	return fmt.Sprintf("Finish or cancel it in the worktree that works it; only if that worktree is gone, or this worktree's .bts/local was deleted, "+
		"and this one is to finish it, take it over with `bts recipe claim %s`, as a command of its own", r.ID)
}

// ArrivedError refuses a change made from this worktree to a recipe that
// came into it from another one: the change would reach that recipe's
// branch with the next merge, and its feature item at once.
type ArrivedError struct {
	ID string
	// Here is set when the recipe is Lost, and WayOn is ArrivedWayOn.
	Here  bool
	WayOn string
}

func (e *ArrivedError) Error() string {
	if e.Here {
		return fmt.Sprintf("recipe %s reads as another worktree's, so this worktree leaves it alone.  %s, then run this again", e.ID, e.WayOn)
	}
	return fmt.Sprintf("recipe %s came into this worktree from another one, with a merge or a rebase, so this worktree leaves it alone: "+
		"a change made here would reach its branch with the next merge.  %s", e.ID, e.WayOn)
}

// CheckWorkedHere refuses a change to r made from this worktree when r
// arrived from another one, unless sessionID is the session that owns it:
// that session works it here, so this worktree's record of it was lost,
// and it is recorded again (and r saved) before the change.  Otherwise a
// recipe the owner ends while it reads as arrived never reaches the
// feature store, and a finished one is never adopted.
func CheckWorkedHere(root string, r *RecipeState, sessionID string) error {
	if !Arrived(root, r) {
		return nil
	}
	if sessionID != "" && r.OwnerSession == sessionID {
		if err := StampOrigin(root, r); err != nil {
			return err
		}
		if err := SaveRecipeState(root, r); err != nil {
			return fmt.Errorf("record this worktree on %s: %w", r.ID, err)
		}
		return nil
	}
	return &ArrivedError{ID: r.ID, Here: Lost(root, r), WayOn: ArrivedWayOn(root, r)}
}
