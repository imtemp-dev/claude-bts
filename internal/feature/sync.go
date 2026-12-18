package feature

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/imtemp-dev/claude-bts/pkg/version"
)

// terminalPhase is the phase in which a recipe of the type is done.  An
// item is never analyze or design (ItemTypes); those cases are for a
// recipe in the worktree that no item claimed, such as the finalized one
// Claim looks at.
func terminalPhase(recipeType string) string {
	switch recipeType {
	case "analyze", "design":
		return "finalize"
	}
	return "complete"
}

// copyDir copies the regular files under src to dst.
func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// contentHash hashes the files under dir, by relative path and content.
func contentHash(dir string) (string, error) {
	var files []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, p := range files {
		rel, _ := filepath.Rel(dir, p)
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// lastPhaseVia returns the source of the change into phase, from the
// recipe's changelog.
func lastPhaseVia(root, recipeID, phase string) string {
	entries, err := state.ReadChangelog(root, recipeID)
	if err != nil {
		return ""
	}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Action == "phase" && strings.HasSuffix(e.Result, "→ "+phase) {
			return e.Via
		}
	}
	return ""
}

// attemptDir is the store directory of the recipe's attempt, and whether it
// exists.  When the recorded feature directory is gone (the store moved),
// the feature is looked up by id.
func attemptDir(r *state.RecipeState) (string, bool) {
	rel := filepath.Join(ItemsDir, r.FeatureItem, fmt.Sprintf("a%d", r.FeatureAttempt))
	ad := filepath.Join(r.FeatureDir, rel)
	if fileExists(ad) {
		return ad, true
	}
	if dir, err := Find(r.Feature); err == nil && fileExists(filepath.Join(dir, rel)) {
		return filepath.Join(dir, rel), true
	}
	return ad, false
}

// isTerminal reports whether a recipe's phase ends its attempt.
func isTerminal(r *state.RecipeState) bool {
	return r.Phase == terminalPhase(r.Type) || r.Phase == "cancelled"
}

// frozen reports whether the attempt's snapshot recorded the recipe ending
// in the phase it is still in.  A finished attempt is a record: a later
// write to the recipe (a fix-forward's "amended" entry) must not replace its
// head, branch or metrics with whatever worktree it is synced from.
func frozen(old *Manifest, r *state.RecipeState) bool {
	return old != nil && old.Outcome != "" && old.Phase == r.Phase
}

// Superseded says why a feature-bound recipe whose attempt ended
// (cancelled, or done) can no longer report to it: the item's attempts
// went on without it.  A cancel makes the item claimable and a done
// attempt can be followed by a fix-forward, so a later attempt may hold
// the item; reopening the ended one beside it puts two attempts at work on
// one item, in two worktrees (bts #218).  Derive and a claim read only the
// newest attempt, so even a later attempt that ended (released, cancelled)
// leaves the old one out.  "" when the recipe is not bound to a feature,
// its attempt has not ended, or no later attempt is in the store.  It
// does not read the recipe's phase, so a caller that moves a recipe out
// of the phase its attempt ended in (cancelled, or complete, or finalize
// for a spec-only type) can refuse the move with it up front, before the
// move is saved.  It is not a status check: a done attempt a fix-forward
// followed answers here in its steady state, and a move back into the
// ended phase is the remedy, never to be refused.
func Superseded(root, recipeID string) string {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil || r == nil || r.Feature == "" || r.FeatureDir == "" {
		return ""
	}
	ad, ok := attemptDir(r)
	if !ok {
		return ""
	}
	var m Manifest
	if snap := currentSnapshot(ad); snap == "" || state.ReadJSON(filepath.Join(snap, ManifestFile), &m) != nil {
		return ""
	}
	return supersededText(ad, &m, r)
}

// SupersededError is Sync's refusal to reopen an ended attempt that later
// attempts followed (Superseded).  A retry cannot clear it: the recipe
// has to be cancelled, or its work carried into the item's newest attempt.
type SupersededError struct{ Text string }

func (e *SupersededError) Error() string { return e.Text }

// ArrivedError is Sync's refusal of a recipe that came into this worktree
// from another one (state.Arrived).  A retry is refused the same way, so a
// warning gives the refusal's own way on and no retry (bts #316).
type ArrivedError struct{ Text string }

func (e *ArrivedError) Error() string { return e.Text }

// supersededText is Superseded for the attempt at ad with its snapshot's
// manifest old.
func supersededText(ad string, old *Manifest, r *state.RecipeState) string {
	if old == nil || old.Outcome == "" {
		return ""
	}
	newest := newestLaterAttempt(ad, r.FeatureAttempt)
	if newest == 0 {
		return ""
	}
	// The remedy puts the recipe back in the phase its attempt ended in,
	// where its snapshot is a record again (frozen).
	ended, remedy := "was cancelled", fmt.Sprintf("cancel it again (bts recipe log %s --phase cancelled)", r.ID)
	switch {
	case old.Outcome == "done":
		ended = "finished"
		remedy = fmt.Sprintf("set it back to %s, where it finished (bts recipe log %s --phase %s --force)", old.Phase, r.ID, old.Phase)
		if r.Phase == old.Phase {
			remedy = "leave it in " + old.Phase
		}
	case r.Phase == "cancelled":
		remedy = "leave it cancelled"
	}
	return fmt.Sprintf("attempt a%d of item %s %s, and the item's attempts went on without it (the newest is a%d), so this recipe's work no longer reaches the feature: %s, and carry new work into the attempt that holds the item, or into a new claim when none does",
		r.FeatureAttempt, r.FeatureItem, ended, newest, remedy)
}

// newestLaterAttempt is the newest attempt of the same item after attempt
// n, whose directory is ad: one that claimed the item, or is being
// claimed right now (no claim.json yet, made within claimGrace, which
// Attempts counts as holding the item).  0 when there is none.
func newestLaterAttempt(ad string, n int) int {
	items := filepath.Dir(ad)
	entries, err := os.ReadDir(items)
	if err != nil {
		return 0
	}
	newest := 0
	for _, e := range entries {
		var k int
		if !e.IsDir() || len(e.Name()) < 2 || e.Name()[0] != 'a' {
			continue
		}
		if _, err := fmt.Sscanf(e.Name(), "a%d", &k); err != nil || k <= n || fmt.Sprintf("a%d", k) != e.Name() {
			continue
		}
		dir := filepath.Join(items, e.Name())
		if !fileExists(filepath.Join(dir, ClaimFile)) {
			if fi, err := os.Stat(dir); err != nil || time.Since(fi.ModTime()) >= claimGrace {
				continue
			}
		}
		if k > newest {
			newest = k
		}
	}
	return newest
}

// staleAge is how old a .staging-* or .prev-* directory must be before a
// sync removes it as left by a killed sync.
const staleAge = 10 * time.Minute

// recoverSnapshot puts back a snapshot a sync set aside and then died, and
// removes old staging and set-aside directories.
func recoverSnapshot(ad string) {
	snap := filepath.Join(ad, SnapshotDir)
	if !fileExists(snap) {
		if cur := currentSnapshot(ad); cur != "" && cur != snap {
			_ = os.Rename(cur, snap)
		}
	}
	for _, pat := range []string{".staging-*", ".prev-*"} {
		olds, _ := filepath.Glob(filepath.Join(ad, pat))
		for _, p := range olds {
			if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > staleAge {
				_ = os.RemoveAll(p)
			}
		}
	}
}

// Sync copies a feature-bound recipe into its attempt in the store: the
// whole recipe directory and its metrics, staged and swapped in as
// snapshot/, with manifest.json.  It is idempotent, does nothing for a
// recipe bound to no feature, refuses one that came in from another
// worktree (state.Arrived), and leaves a finished attempt's snapshot as it
// was.  It runs on every phase change, at session start for a snapshot
// that is behind, and by hand (bts feature harvest).
func Sync(root, recipeID string) error {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return err
	}
	if r.Feature == "" || r.FeatureDir == "" {
		return nil
	}
	// A recipe that came in from another worktree is that worktree's to
	// report: a sync from here rewrote the attempt's branch and head with
	// this worktree's, and a cancel here reopened an item still worked
	// there (bts #316).
	if state.Arrived(root, r) {
		return &ArrivedError{Text: fmt.Sprintf("recipe %s came into this worktree from another one, which reports it to the feature store; nothing was synced.  %s",
			recipeID, state.ArrivedWayOn(root, r))}
	}
	ad, ok := attemptDir(r)
	if !ok {
		if isTerminal(r) {
			return nil // nothing left to report to
		}
		return fmt.Errorf("attempt a%d of item %s is not in the store (%s): the feature was deleted or moved", r.FeatureAttempt, r.FeatureItem, ad)
	}
	var c Claim
	if err := state.ReadJSON(filepath.Join(ad, ClaimFile), &c); err != nil {
		return fmt.Errorf("attempt %s has no claim: %w", ad, err)
	}
	// By the full ids: attemptDir finds a moved store's feature by its
	// number, and a recipe from another store may share that number, and
	// even its own id, with an unrelated feature here (bts #316).
	if c.RecipeID != recipeID || c.Feature != r.Feature {
		return fmt.Errorf("attempt %s belongs to recipe %s of feature %s, not %s of %s", ad, c.RecipeID, c.Feature, recipeID, r.Feature)
	}
	if c.Schema > Schema {
		return fmt.Errorf("attempt %s was written by a newer bts (schema %d); upgrade bts", ad, c.Schema)
	}
	recoverSnapshot(ad)
	var old *Manifest
	var om Manifest
	if err := state.ReadJSON(filepath.Join(ad, SnapshotDir, ManifestFile), &om); err == nil {
		old = &om
		if old.Schema > Schema {
			return fmt.Errorf("attempt %s was synced by a newer bts (schema %d); upgrade bts", ad, old.Schema)
		}
	}
	if frozen(old, r) {
		return nil
	}
	if why := supersededText(ad, old, r); why != "" {
		return &SupersededError{Text: why}
	}

	stage := filepath.Join(ad, fmt.Sprintf(".staging-%d-%d", os.Getpid(), time.Now().UnixNano()))
	defer os.RemoveAll(stage)
	if err := copyDir(state.RecipeDir(root, recipeID), filepath.Join(stage, "recipe")); err != nil {
		return err
	}
	if m := filepath.Join(state.LocalPath(root), "recipes", recipeID, "metrics.jsonl"); fileExists(m) {
		if err := copyFile(m, filepath.Join(stage, "metrics.jsonl")); err != nil {
			return err
		}
	}
	hash, err := contentHash(filepath.Join(stage, "recipe"))
	if err != nil {
		return err
	}
	m := &Manifest{
		Schema: Schema, RecipeID: recipeID, Phase: r.Phase, Type: r.Type, Mode: r.Mode,
		Branch: branch(root), HeadSHA: headSHA(root), Dirty: dirty(root),
		BtsVersion: version.GetVersion(), ContentHash: hash, SyncedAt: now(),
	}
	if isTerminal(r) {
		m.CompletedAt = m.SyncedAt
	}
	switch r.Phase {
	case terminalPhase(r.Type):
		m.Outcome = "done"
		switch lastPhaseVia(root, recipeID, r.Phase) {
		case state.PhaseViaGate:
			m.CompletedVia = "gate"
		case state.PhaseViaCLI:
			m.CompletedVia = "forced"
		default:
			m.CompletedVia = "unknown"
		}
	case "cancelled":
		m.Outcome = "cancelled"
	}
	// The terminal marker's via says nothing of DONE, which the recipe
	// may have been moved past on the command line before its later
	// marker passed through its gate (bts #218).
	m.MovedPastDone = engine.DoneMovedPast(root, r)
	if view, err := engine.RecipeOverrides(root, r); err == nil {
		m.ActiveOverrides = len(view.InForce)
		m.PassedOverrides = len(view.Passed)
	}
	if err := state.WriteJSON(filepath.Join(stage, ManifestFile), m); err != nil {
		return err
	}

	snap := filepath.Join(ad, SnapshotDir)
	prev := filepath.Join(ad, fmt.Sprintf(".prev-%d", time.Now().UnixNano()))
	if fileExists(snap) {
		if err := os.Rename(snap, prev); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, snap); err != nil {
		_ = os.Rename(prev, snap)
		return err
	}
	_ = os.RemoveAll(prev)
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

// Behind reports whether a feature-bound recipe's snapshot in the store is
// missing or older than the recipe in the worktree: its documents changed,
// or the worktree's head moved since the snapshot.  A finished attempt is
// never behind, and neither is a finished recipe whose attempt is gone, nor
// one that came in from another worktree, which Sync leaves to that one.
func Behind(root string, r *state.RecipeState) bool {
	if r.Feature == "" || r.FeatureDir == "" || state.Arrived(root, r) {
		return false
	}
	ad, ok := attemptDir(r)
	if !ok {
		return !isTerminal(r)
	}
	snap := currentSnapshot(ad)
	if snap == "" {
		return true
	}
	var m Manifest
	if err := state.ReadJSON(filepath.Join(snap, ManifestFile), &m); err != nil {
		return true
	}
	if frozen(&m, r) {
		return false
	}
	h, err := contentHash(state.RecipeDir(root, r.ID))
	if err != nil || h != m.ContentHash {
		return true
	}
	return m.HeadSHA != "" && headSHA(root) != m.HeadSHA
}

// SyncPending syncs every feature-bound recipe in the worktree whose
// snapshot is behind.  It returns the recipes it synced and the first
// error, preferring one a retry can clear over a recipe's refusal to
// reopen its ended attempt (SupersededError), which would otherwise hide
// it on every run.
func SyncPending(root string) ([]string, error) {
	recipes, err := state.ListRecipes(root)
	if err != nil {
		return nil, err
	}
	var synced []string
	var first, superseded error
	for _, r := range recipes {
		if !Behind(root, r) {
			continue
		}
		if err := Sync(root, r.ID); err != nil {
			var se *SupersededError
			switch {
			case errors.As(err, &se):
				if superseded == nil {
					superseded = fmt.Errorf("%s: %w", r.ID, err)
				}
			case first == nil:
				first = fmt.Errorf("%s: %w", r.ID, err)
			}
			continue
		}
		synced = append(synced, r.ID)
	}
	if first == nil {
		first = superseded
	}
	return synced, first
}

// OnPhaseChange is the phase observer that keeps the store in step.  A
// failure is a warning: the next turn end or session start retries it.
func OnPhaseChange(root, recipeID, from, to string) {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil || r == nil || r.Feature == "" {
		return
	}
	if err := Sync(root, recipeID); err != nil {
		var se *SupersededError
		var ae *ArrivedError
		if errors.As(err, &se) || errors.As(err, &ae) {
			fmt.Fprintf(os.Stderr, "[bts] warning: feature store not updated for %s (%s → %s): %v\n", recipeID, from, to, err)
			return
		}
		fmt.Fprintf(os.Stderr, "[bts] warning: feature store not updated for %s (%s → %s): %v; the next turn end or session start retries it, or run bts feature harvest\n", recipeID, from, to, err)
	}
}
