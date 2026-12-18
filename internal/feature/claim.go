package feature

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/imtemp-dev/claude-bts/internal/template"
	"github.com/imtemp-dev/claude-bts/pkg/version"
)

// gitCmd builds a git command in dir that never takes the index lock, since
// it can run inside a hook beside the session's own git commands.
func gitCmd(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

// git runs git in dir and returns its trimmed output, or "" on failure.
func git(dir string, args ...string) string {
	out, err := gitCmd(dir, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func headSHA(dir string) string { return git(dir, "rev-parse", "HEAD") }
func branch(dir string) string  { return git(dir, "branch", "--show-current") }

// dirty reports uncommitted changes git does not ignore, leaving out bts's
// own files: in a project that tracks .bts/, recipe.json changes at every
// completion.
func dirty(dir string) bool {
	return len(dirtyFiles(dir)) > 0
}

// dirtyFiles lists the uncommitted paths dirty counts, as git status
// prints them: everything but bts's own files, which are .bts/, .claude/,
// .verify/ and the files a template update overwrites elsewhere
// (.vscode/markdown.code-snippets), so an update at session start does not
// read as the item's unfinished work (bts #159).
func dirtyFiles(dir string) []string {
	args := []string{"status", "--porcelain", "-z", "--", ".", ":(exclude).bts", ":(exclude).claude", ":(exclude).verify"}
	for _, p := range template.ForceWrittenOutside() {
		args = append(args, ":(exclude)"+p)
	}
	out, err := gitCmd(dir, args...).Output()
	if err != nil {
		return nil
	}
	return porcelainZ(out)
}

// porcelainZ parses `git status --porcelain -z`: each entry is "XY path",
// unquoted; a rename or copy is followed by its source path, which is
// listed too, since either may be a file the item touched.
func porcelainZ(out []byte) []string {
	var files []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		e := fields[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if (e[0] == 'R' || e[0] == 'C') && i+1 < len(fields) && fields[i+1] != "" {
			i++
			files = append(files, fields[i])
		}
	}
	return files
}

// isAncestor reports whether sha is in HEAD's history; ok is false when git
// cannot say (no repository, unknown commit).
func isAncestor(dir, sha string) (yes, ok bool) {
	if sha == "" {
		return false, false
	}
	err := gitCmd(dir, "merge-base", "--is-ancestor", sha, "HEAD").Run()
	if err == nil {
		return true, true
	}
	if ee, isExit := err.(*exec.ExitError); isExit && ee.ExitCode() == 1 {
		return false, true
	}
	return false, false
}

// ClaimRequest asks to start an item in a worktree.
type ClaimRequest struct {
	FeatureID string
	ItemID    string
	Root      string // the worktree's bts root
	Type      string // "" for the item's own type; "fix" opens a fix-forward on a done item
}

// Claimed is a claim taken in the store, before its recipe exists.
type Claimed struct {
	Dir          string
	Feature      *Feature
	Item         PlanItem
	Kind         string
	RecipeType   string
	Express      bool
	Attempt      int
	AttemptDir   string
	Confirmation int
	Amends       string // the done attempt's recipe, for a fix-forward
	restoreFrom  string // its snapshot, restored into the worktree if absent
	amendsN      int    // the done attempt's number
	// DepRecipes are, for a fix item, the recipes of its depends_on items'
	// done attempts, in depends_on order and each item's oldest attempt
	// first: the done work the fix changes, which
	// its recipe records as amended (bts #311).
	DepRecipes []DepRecipe
}

// DepRecipe is a done attempt's recipe of an item a fix item depends on.
type DepRecipe struct {
	Item     string
	Attempt  int
	RecipeID string
}

// BeginClaim checks that the item may start in this worktree and takes the
// next attempt directory with os.Mkdir, so of two concurrent claims exactly
// one wins.  The caller creates the recipe, then calls Write, or Abort.
func BeginClaim(req ClaimRequest) (*Claimed, error) {
	dir, err := Find(req.FeatureID)
	if err != nil {
		return nil, err
	}
	f, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if f.Closed != nil {
		return nil, fmt.Errorf("feature %s is %s", f.ID, f.Closed.Kind)
	}
	n, plan, err := Confirmed(dir, f)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("feature %s is not confirmed yet: the user confirms the intent and plan first (bts feature confirm)", f.ID)
	}
	var pi *PlanItem
	for i := range plan {
		if plan[i].ID == req.ItemID {
			pi = &plan[i]
		}
	}
	if pi == nil {
		return nil, fmt.Errorf("item %s is not in confirmation %d of %s; the changed plan needs the user's confirmation first", req.ItemID, n, f.ID)
	}
	if f.Item(req.ItemID) == nil {
		return nil, fmt.Errorf("item %s was removed from the plan of %s; the removal awaits the user's confirmation, so it is not started", req.ItemID, f.ID)
	}
	// The attempt number is fixed before the state is read.  Two claims
	// racing then either aim at the same number, and os.Mkdir lets one in,
	// or the later one reads the earlier one's directory as holding the
	// item.  Taken after the read, each could aim at its own number.
	next := maxAttempt(dir, req.ItemID) + 1
	s, err := Derive(dir, f)
	if err != nil {
		return nil, err
	}
	is := s.item(req.ItemID)
	if is == nil {
		return nil, fmt.Errorf("item %s has no status in %s", req.ItemID, f.ID)
	}
	switch is.State {
	case StateSkipped, StateDeferred:
		return nil, fmt.Errorf("item %s is %s", is.ID, is.State)
	}
	if is.latest != nil && is.latest.Open() {
		holder := fmt.Sprintf("attempt a%d", is.latest.N)
		if c := is.latest.Claim; c != nil && c.RecipeID != "" {
			holder += fmt.Sprintf(" (recipe %s in %s", c.RecipeID, c.Worktree)
			if c.MulticaIssue != "" {
				holder += ", Multica issue " + c.MulticaIssue
			}
			holder += ")"
		}
		return nil, fmt.Errorf("item %s is held by %s; it must finish, or the manager releases it (bts feature item release)", is.ID, holder)
	}
	if unmet := s.unmetDeps(*pi); len(unmet) > 0 {
		msg := fmt.Sprintf("item %s waits for %s to be done", is.ID, strings.Join(unmet, ", "))
		if strings.Contains(strings.Join(unmet, ","), "/") {
			// Another feature's item is not merely done: it must have
			// merged into the base branch, or this item starts without its
			// code (bts #158).
			msg += fmt.Sprintf(" (another feature's item: merged into %s)", f.BaseBranch)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	if active, _ := state.GetActiveRecipe(req.Root); active != nil {
		return nil, fmt.Errorf("this worktree already works recipe %s (phase %s); one item per worktree", active.ID, active.Phase)
	}
	// A recipe at finalize is between its spec and its implementation,
	// unless it is a spec-only type (analyze or design, never an item's),
	// which ends there and leaves the worktree free.
	if fin, _ := state.GetFinalizedRecipe(req.Root); fin != nil && terminalPhase(fin.Type) != "finalize" {
		return nil, fmt.Errorf("this worktree already works recipe %s (finalized, not yet implemented); one item per worktree", fin.ID)
	}
	// A recipe that reads as merged in while its item's claim names this
	// worktree and its attempt is open is most likely this worktree's own,
	// its record here lost with .bts/local (bts #316).  A copy of an
	// attempt that ended holds nothing: the item is retried here anew.
	if r := state.LostRecipe(req.Root); r != nil {
		return nil, fmt.Errorf("item %s's claim names this worktree for recipe %s (phase %s), which reads as merged in from another worktree; "+
			"one item per worktree.  %s", r.FeatureItem, r.ID, r.Phase, state.ArrivedWayOn(req.Root, r))
	}

	c := &Claimed{Dir: dir, Feature: f, Item: *pi, Kind: "build", RecipeType: pi.Type, Express: pi.Express, Confirmation: n}
	if is.done != nil {
		if req.Type != "fix" {
			return nil, fmt.Errorf("item %s is done (attempt a%d); a change to it is a fix-forward: --type fix", is.ID, is.done.N)
		}
		c.Kind, c.RecipeType, c.Express = "fix-forward", "fix", false
		c.Amends, c.amendsN = is.done.Claim.RecipeID, is.done.N
		c.restoreFrom = filepath.Join(currentSnapshot(is.done.Dir), "recipe")
	} else if req.Type != "" && req.Type != pi.Type {
		return nil, fmt.Errorf("item %s is a %s item; --type %s is only for a fix-forward on a done item", is.ID, pi.Type, req.Type)
	}
	// A fix item changes the done work of the items it depends on (the
	// route #307 names for a fix across items): its recipe records their
	// done recipes as amended.  Another feature's item (an "after" ref)
	// has its own routes; a dependency never done adds nothing.
	if pi.Type == "fix" {
		for _, dep := range pi.DependsOn {
			if strings.Contains(dep, "/") {
				continue
			}
			if ds := s.item(dep); ds != nil {
				for _, a := range ds.doneAll {
					if a.Claim != nil && a.Claim.RecipeID != "" {
						c.DepRecipes = append(c.DepRecipes, DepRecipe{Item: dep, Attempt: a.N, RecipeID: a.Claim.RecipeID})
					}
				}
			}
		}
	}

	base := filepath.Join(dir, ItemsDir, pi.ID)
	if err := os.MkdirAll(base, 0755); err != nil {
		return nil, err
	}
	for k := next; ; k++ {
		ad := filepath.Join(base, fmt.Sprintf("a%d", k))
		if err := os.Mkdir(ad, 0755); err != nil {
			if !os.IsExist(err) {
				return nil, err
			}
			// A directory left by a claim that died before claim.json is
			// skipped; any other means another claim got there first.
			if fi, serr := os.Stat(ad); serr == nil && !fileExists(filepath.Join(ad, ClaimFile)) && time.Since(fi.ModTime()) >= claimGrace {
				continue
			}
			return nil, fmt.Errorf("item %s was just claimed by another session (attempt a%d)", pi.ID, k)
		}
		c.Attempt, c.AttemptDir = k, ad
		return c, nil
	}
}

// Abort gives the attempt directory back after a failed create.
func (c *Claimed) Abort() { _ = os.RemoveAll(c.AttemptDir) }

// RestoreAmended copies the done attempt's recipe into the worktree when the
// worktree does not have it, so `--amends` can find it: the worktree that
// built it may be gone.
func (c *Claimed) RestoreAmended(root string) error {
	if c.Amends == "" {
		return nil
	}
	dst := state.RecipeDir(root, c.Amends)
	if _, err := os.Stat(dst); err == nil {
		// Recipe ids repeat across worktrees: the one here must be the
		// done attempt's, not another item's recipe with the same id.
		r, err := state.LoadRecipeState(root, c.Amends)
		if err != nil || r.Feature != c.Feature.ID || r.FeatureItem != c.Item.ID || r.FeatureAttempt != c.amendsN {
			other := "an unbound recipe"
			if err == nil && r.Feature != "" {
				other = fmt.Sprintf("item %s attempt a%d of %s", r.FeatureItem, r.FeatureAttempt, r.Feature)
			}
			return fmt.Errorf("this worktree's %s is %s, not item %s attempt a%d; open the fix-forward in another worktree", c.Amends, other, c.Item.ID, c.amendsN)
		}
		return nil
	}
	if err := copyDir(c.restoreFrom, dst); err != nil {
		return fmt.Errorf("restore %s from the feature store: %w", c.Amends, err)
	}
	return nil
}

// Write records the claim, once the recipe id is known.
func (c *Claimed) Write(root, recipeID, multicaIssue string) error {
	cl := &Claim{
		Schema: Schema, Feature: c.Feature.ID, FeatureDir: c.Dir, Item: c.Item.ID, Attempt: c.Attempt,
		Kind: c.Kind, Amends: c.Amends, RecipeID: recipeID, RecipeType: c.RecipeType, Confirmation: c.Confirmation,
		Worktree: root, StartSHA: headSHA(root), Branch: branch(root), MulticaIssue: multicaIssue,
		BtsVersion: version.GetVersion(), ClaimedAt: now(),
	}
	return state.WriteJSON(filepath.Join(c.AttemptDir, ClaimFile), cl)
}

// Bind sets the recipe's link to this attempt.
func (c *Claimed) Bind(r *state.RecipeState) {
	r.Feature, r.FeatureItem, r.FeatureAttempt, r.FeatureDir = c.Feature.ID, c.Item.ID, c.Attempt, c.Dir
}

// AmendDeps adds to r, after what it already amends, the recipes of the
// done items this fix item depends on (bts #311).  They need not be in the
// worktree: doctor matches the ids.  A recipe id that is r's own, or that
// this worktree holds for something else (ids repeat across worktrees), is
// left out, with a note.  It returns the notes and the ids it added that
// this worktree holds, bound to that item, whose changelog may say so.
func (c *Claimed) AmendDeps(root string, r *state.RecipeState) (notes, present []string) {
	have := map[string]bool{}
	for _, id := range r.AmendedRecipes() {
		have[id] = true
	}
	list := r.AmendedRecipes()
	for _, d := range c.DepRecipes {
		if have[d.RecipeID] {
			continue
		}
		if d.RecipeID == r.ID {
			notes = append(notes, fmt.Sprintf("item %s's recipe %s has this recipe's id, so it is not recorded as amended", d.Item, d.RecipeID))
			continue
		}
		if here, err := state.LoadRecipeState(root, d.RecipeID); err == nil {
			if here.Feature != c.Feature.ID || here.FeatureItem != d.Item || here.FeatureAttempt != d.Attempt {
				notes = append(notes, fmt.Sprintf("this worktree's %s is another recipe than item %s attempt a%d's, so it is not recorded as amended", d.RecipeID, d.Item, d.Attempt))
				continue
			}
			present = append(present, d.RecipeID)
		}
		have[d.RecipeID] = true
		list = append(list, d.RecipeID)
	}
	if len(list) > 0 {
		r.Amends, r.AmendsAlso = list[0], list[1:]
		if len(r.AmendsAlso) == 0 {
			r.AmendsAlso = nil
		}
	}
	return notes, present
}
