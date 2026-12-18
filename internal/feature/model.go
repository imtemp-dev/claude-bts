package feature

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Schema is the version of feature.json, claim.json and manifest.json this
// build writes.  A build refuses to write a file whose schema is newer: its
// structs would drop the fields it does not know (a rollback to an older
// release must not erase a fork point).  2 added feature.json's multica link,
// 3 its orca link, 4 an item's after (another feature's items it waits for)
// and, in the same release, an item's notes and closing issue (bts #136):
// no release wrote 4 without them (a build from main between the two
// commits did, and drops them on a save).
const Schema = 4

// FeatureSchema is the newest feature.json this build knows.  5 added its
// delivery (one pull request for the whole feature, bts #322): an older
// build would drop it on a save and dispatch the items one pull request
// each.  Only a feature.json that holds a delivery is written with 5
// (schemaFor); claims, manifests and pull request records stay at Schema.
const FeatureSchema = 5

// File names inside a feature directory.
const (
	FeatureFile   = "feature.json"
	IntentFile    = "intent.md"
	ContractsFile = "contracts.md"
	PlanFile      = "plan.json"
	ChangelogFile = "changelog.jsonl"
	ConfirmedDir  = "confirmed"
	ItemsDir      = "items"
)

// ItemTypes are the recipe types an item may have.  Spec-only types
// (analyze, design) end at finalize and make no change to deliver, so they
// are not items.
var ItemTypes = []string{"build", "blueprint", "fix", "debug"}

// Feature is feature.json: the plan and the decisions about it.  Only the
// manager writes it, under the lock (Mutate).  It holds no item progress;
// that is derived from the attempts children write (Derive).
type Feature struct {
	Schema        int             `json:"schema"`
	Rev           int             `json:"rev"`
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Ticket        string          `json:"ticket,omitempty"`
	Repo          Repo            `json:"repo"`
	BaseBranch    string          `json:"base_branch"`
	Setup         string          `json:"setup,omitempty"`      // makes a fresh checkout runnable; see SetupFor
	Teardown      string          `json:"teardown,omitempty"`   // undoes what a mutation run changed outside its copy; see TeardownFor
	MaxStack      int             `json:"max_stack,omitempty"`  // unmerged levels a stack may reach; 0 is DefaultMaxStack (see StackLimit)
	MaxActive     int             `json:"max_active,omitempty"` // items Orca dispatch keeps in flight at once; 0 is no limit (bts #147)
	CreatedAt     string          `json:"created_at"`
	Items         []Item          `json:"items"`
	Confirmations []Confirmation  `json:"confirmations,omitempty"`
	Closed        *Decision       `json:"closed,omitempty"`
	Seen          map[string]Seen `json:"seen,omitempty"`
	Multica       *MulticaLink    `json:"multica,omitempty"`
	Orca          *OrcaLink       `json:"orca,omitempty"`
	// AfterMerged records, by after ref, another feature's item this
	// feature's dispatch saw merged into its base branch when that feature
	// had not recorded the merge itself (bts #158).
	AfterMerged map[string]*MergeRecord `json:"after_merged,omitempty"`
	// Delivery is how the feature delivers its items: absent, one pull
	// request per item; DeliverySinglePR, one for the whole feature (bts
	// #322).  A setting, like the base branch and the stack depth, not part
	// of the confirmed plan; set with `bts feature delivery`.
	Delivery *DeliveryChoice `json:"delivery,omitempty"`
}

// DeliveryChoice is the delivery mode the user chose, with their words
// once the plan was confirmed.
type DeliveryChoice struct {
	Mode   string `json:"mode"`
	Answer string `json:"answer,omitempty"`
	At     string `json:"at"`
}

// The delivery modes.
const (
	DeliveryPerItem  = "per-item"
	DeliverySinglePR = "single-pr"
)

// SinglePR says whether the feature delivers as one pull request.
func (f *Feature) SinglePR() bool {
	return f != nil && f.Delivery != nil && f.Delivery.Mode == DeliverySinglePR
}

// DeliveryMode is the feature's delivery mode, DeliveryPerItem when unset.
func (f *Feature) DeliveryMode() string {
	if f.SinglePR() {
		return DeliverySinglePR
	}
	return DeliveryPerItem
}

// singlePROnMultica refuses Multica for a feature that delivers as one
// pull request: its dispatch stacks items on branches of their own.  Orca
// dispatch runs it, as does working its items by hand (bts #322).
func singlePROnMultica(f *Feature, what string) error {
	return fmt.Errorf("feature %s delivers as one pull request (bts feature delivery), and Multica cannot %s (bts #322): "+
		"dispatch it through Orca (bts feature dispatch %s --via orca), or work its items by hand in one worktree, in plan order, and open its pull request with bts feature pr %s; "+
		"or deliver one pull request per item with `bts feature delivery %s %s --answer \"<the user's words>\"`",
		f.ID, what, f.ID, f.ID, f.ID, DeliveryPerItem)
}

// Item is one planned piece of the feature, worked as one recipe.
type Item struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Type      string    `json:"type"`
	Express   bool      `json:"express,omitempty"`
	DependsOn []string  `json:"depends_on,omitempty"`
	Decision  *Decision `json:"decision,omitempty"` // skip or defer
	Released  []Release `json:"released,omitempty"`
	// After lists another feature's items, as <feature id>/<item>, that
	// must merge into the base branch before this item starts (bts #158).
	After []string `json:"after,omitempty"`
	// Notes is the item's own plan, which the worker reads in its context;
	// a confirmation covers it (bts #136).
	Notes string `json:"notes,omitempty"`
	// Issue is the GitHub issue the item's pull request closes.  It is a
	// link, not part of the plan, so it changes with no new confirmation
	// and feature pr reads it when it opens the pull request (bts #136).
	// The key is not "issue", which a Multica link uses for its own ids.
	Issue int `json:"github_issue,omitempty"`
}

// Decision is a choice made with the user's words beside it.
type Decision struct {
	Kind   string `json:"kind"`
	Answer string `json:"answer"`
	At     string `json:"at"`
}

// Release frees an attempt that will not finish (its worktree or run is
// gone), so the item can be claimed again.
type Release struct {
	Attempt int    `json:"attempt"`
	Answer  string `json:"answer"`
	At      string `json:"at"`
}

// Confirmation pins what the user confirmed: the hashes of the intent, the
// contracts and the plan, with copies under confirmed/<n>/.
type Confirmation struct {
	N             int    `json:"n"`
	Answer        string `json:"answer"`
	At            string `json:"at"`
	IntentHash    string `json:"intent_hash"`
	ContractsHash string `json:"contracts_hash"`
	PlanHash      string `json:"plan_hash"`
}

// Seen is the manager's reconcile cursor for one item.
type Seen struct {
	Attempt     int    `json:"attempt"`
	ContentHash string `json:"content_hash"`
	At          string `json:"at"`
}

// PlanItem is the part of an item a confirmation covers.  A field added
// here is hashed into the plan, so it comes with a Schema bump: an older
// build drops the field, reads the plan as changed, and only the newer
// schema lets ReadConfirmed say to upgrade (bts #265).  Make it omitempty,
// so plans without it keep their hash.
type PlanItem struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Type      string   `json:"type"`
	Express   bool     `json:"express,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
	After     []string `json:"after,omitempty"` // another feature's items; omitted when none, so older plans keep their hash
	Notes     string   `json:"notes,omitempty"` // the item's own plan; omitted when none, so older plans keep their hash
}

// Plan returns the items as a confirmation covers them.
func (f *Feature) Plan() []PlanItem {
	plan := make([]PlanItem, 0, len(f.Items))
	for _, it := range f.Items {
		plan = append(plan, PlanItem{ID: it.ID, Title: it.Title, Type: it.Type, Express: it.Express, DependsOn: it.DependsOn, After: it.After, Notes: it.Notes})
	}
	return plan
}

// Item returns the item with id, or nil.
func (f *Feature) Item(id string) *Item {
	for i := range f.Items {
		if f.Items[i].ID == id {
			return &f.Items[i]
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return hashBytes(nil)
	}
	return hashBytes(data)
}

func planHash(plan []PlanItem) string {
	b, _ := json.Marshal(plan)
	return hashBytes(b)
}

// Load reads feature.json.
func Load(dir string) (*Feature, error) {
	var f Feature
	if err := state.ReadJSON(filepath.Join(dir, FeatureFile), &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// ErrNoChange, returned by a Mutate function, leaves feature.json and the
// changelog untouched.
var ErrNoChange = errors.New("no change")

// Mutate changes feature.json under the feature's lock: it reads the file,
// refuses one written by a newer bts, applies fn, bumps rev and writes it
// back, and logs the change in the manager's changelog.
func Mutate(dir, action string, fn func(f *Feature) (string, error)) (*Feature, error) {
	return MutateWait(dir, action, lockTimeout, fn)
}

// savedError carries an error that MutateWait returns after it saves
// feature.json as the function left it.
type savedError struct{ err error }

func (e *savedError) Error() string { return e.err.Error() }
func (e *savedError) Unwrap() error { return e.err }

// saveAnd, returned by a Mutate function, saves its changes and then
// returns err: for a function that acted outside the store (on Multica)
// before it failed, so what it did is kept, not forgotten.
func saveAnd(err error) error { return &savedError{err: err} }

// MutateWait is Mutate waiting up to wait for the lock, for a change whose
// function talks to Multica while it holds the lock.
func MutateWait(dir, action string, wait time.Duration, fn func(f *Feature) (string, error)) (*Feature, error) {
	unlock, err := lockFor(dir, wait)
	if err != nil {
		return nil, err
	}
	defer unlock()
	f, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if f.Schema > FeatureSchema {
		return nil, fmt.Errorf("%s was written by a newer bts (schema %d, this build knows %d); upgrade bts before changing it", FeatureFile, f.Schema, FeatureSchema)
	}
	// Before fn, so what fn writes (a Multica brief naming the
	// repository) already has the origin's key and URL.
	from := adoptCheckoutKey(f)
	detail, err := fn(f)
	if from != "" && (err == nil || err == ErrNoChange || errors.As(err, new(*savedError))) {
		moved := "repo key " + from + " → " + f.Repo.Key
		if strings.TrimSpace(detail) == "" {
			detail = moved
		} else {
			detail = strings.TrimSpace(detail) + "; " + moved
		}
		if err == ErrNoChange {
			err = nil
		}
	}
	if err == ErrNoChange {
		return f, nil
	}
	var saved *savedError
	if errors.As(err, &saved) {
		if werr := save(dir, action, strings.TrimSpace(detail+" (stopped: "+saved.err.Error()+")"), f); werr != nil {
			return nil, fmt.Errorf("%w; saving what was done before it also failed: %v", saved.err, werr)
		}
		return f, saved.err
	}
	if err != nil {
		return nil, err
	}
	if err := save(dir, action, detail, f); err != nil {
		return nil, err
	}
	return f, nil
}

// adoptCheckoutKey gives a feature made before its repository had an
// origin (a local/ key) the key the origin gives, when this process runs
// in a checkout of that repository, and returns the old key; else "".
// The feature's directory stays where it is: recipes and claims record it
// by path (bts #137).  It runs inside the feature's own lock, so a change
// to one feature never takes another's lock.
func adoptCheckoutKey(f *Feature) string {
	if !strings.HasPrefix(f.Repo.Key, "local/") {
		return ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	r, err := RepoAt(cwd)
	if err != nil || r.Key == f.Repo.Key || strings.HasPrefix(r.Key, "local/") || !r.Matches(f.Repo.Key) {
		return ""
	}
	from := f.Repo.Key
	f.Repo = Repo{URL: r.URL, Key: r.Key}
	return from
}

// sameRepo reports whether two features' keys name one repository: they
// are equal, or a checkout of this process's repository matches both (one
// made before it had an origin, one after; bts #137).
func sameRepo(a, b string) bool {
	if a == b {
		return true
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	r, err := RepoAt(cwd)
	return err == nil && r.Matches(a) && r.Matches(b)
}

// schemaFor is the schema feature.json is written with: FeatureSchema when
// it holds what only that schema knows (a delivery), else Schema, so an
// older build still changes a feature that delivers one pull request per
// item.
func schemaFor(f *Feature) int {
	if f.Delivery != nil {
		return FeatureSchema
	}
	return Schema
}

// save writes feature.json with its rev bumped and logs the change.
func save(dir, action, detail string, f *Feature) error {
	f.Schema = schemaFor(f)
	f.Rev++
	if err := state.WriteJSON(filepath.Join(dir, FeatureFile), f); err != nil {
		return err
	}
	_ = state.AppendJSONL(filepath.Join(dir, ChangelogFile), map[string]interface{}{
		"time": now(), "action": action, "rev": f.Rev, "detail": detail,
	})
	return nil
}

// CreateOptions are the inputs of Create.
type CreateOptions struct {
	Title  string
	Slug   string // names the feature's id; "" takes it from Title (bts #135)
	Ticket string
	Repo   *Repo
	Base   string
	Setup  string
	// Delivery is DeliveryPerItem (or "") or DeliverySinglePR (bts #322).
	Delivery string
}

// SetSetup records the command that makes a fresh checkout of the
// feature's repository runnable; "" clears it.
func SetSetup(dir, setup string) error {
	_, err := Mutate(dir, "setup", func(f *Feature) (string, error) {
		setup = strings.TrimSpace(setup)
		if f.Setup == setup {
			return "", ErrNoChange
		}
		f.Setup = setup
		if setup == "" {
			return "setup cleared", nil
		}
		return "setup: " + setup, nil
	})
	return err
}

// SetTeardown records the command bts runs in each mutation copy of an
// item after the run, with the mutation undone, to undo what the run
// changed outside the copy (bts #78); "" clears it.
func SetTeardown(dir, teardown string) error {
	_, err := Mutate(dir, "teardown", func(f *Feature) (string, error) {
		teardown = strings.TrimSpace(teardown)
		if f.Teardown == teardown {
			return "", ErrNoChange
		}
		f.Teardown = teardown
		if teardown == "" {
			return "teardown cleared", nil
		}
		return "teardown: " + teardown, nil
	})
	return err
}

// SetMaxStack records how many unmerged items deep the feature's stacks may
// go.  It is a setting, not part of the plan, so a confirmed feature changes
// it without a new confirmation.  DefaultMaxStack clears it: the feature
// follows the default again.
func SetMaxStack(dir string, n int) error {
	if n < 1 {
		return fmt.Errorf("the stack depth must be at least 1, not %d", n)
	}
	stored := n
	if n == DefaultMaxStack {
		stored = 0
	}
	_, err := Mutate(dir, "max-stack", func(f *Feature) (string, error) {
		if f.MaxStack == stored {
			return "", ErrNoChange
		}
		f.MaxStack = stored
		if stored == 0 {
			return fmt.Sprintf("max stack: default (%d)", DefaultMaxStack), nil
		}
		return fmt.Sprintf("max stack: %d", n), nil
	})
	return err
}

// SetDelivery sets how the feature delivers its items: DeliveryPerItem or
// DeliverySinglePR.  It is a setting, not part of the plan, so it needs no
// new confirmation; once the plan is confirmed it needs the user's words
// (answer), since the confirmation was shown the delivery shape.  It
// changes only while the feature is open and nothing has been delivered or
// dispatched: no attempt has a pull request and no Orca or Multica item is
// recorded.
func SetDelivery(dir, mode, answer string) error {
	mode = strings.TrimSpace(mode)
	if mode != DeliveryPerItem && mode != DeliverySinglePR {
		return fmt.Errorf("the delivery is %s or %s, not %q", DeliveryPerItem, DeliverySinglePR, mode)
	}
	answer = strings.TrimSpace(answer)
	_, err := Mutate(dir, "delivery", func(f *Feature) (string, error) {
		if f.Closed != nil {
			return "", fmt.Errorf("feature %s is %s; its delivery no longer changes", f.ID, f.Closed.Kind)
		}
		if f.DeliveryMode() == mode {
			return "", ErrNoChange
		}
		if len(f.Confirmations) > 0 && answer == "" {
			return "", fmt.Errorf("feature %s's plan is confirmed with its delivery shape: pass --answer with the user's words for the change", f.ID)
		}
		if f.Orca != nil && len(f.Orca.Items) > 0 || f.Multica != nil && len(f.Multica.Items) > 0 {
			return "", fmt.Errorf("feature %s's items are already dispatched; its delivery no longer changes", f.ID)
		}
		for i := range f.Items {
			if pr, _ := itemPR(dir, &f.Items[i]); pr != nil {
				return "", fmt.Errorf("item %s of %s already has a pull request (%s); its delivery no longer changes", f.Items[i].ID, f.ID, pr.URL)
			}
			// Work begun under one mode is on branches the other cannot
			// deliver: one per item, or one shared (bts #322).
			if maxAttempt(dir, f.Items[i].ID) > 0 {
				return "", fmt.Errorf("item %s of %s was already started; its delivery no longer changes", f.Items[i].ID, f.ID)
			}
		}
		if mode == DeliveryPerItem {
			f.Delivery = nil
		} else {
			f.Delivery = &DeliveryChoice{Mode: mode, Answer: answer, At: now()}
		}
		detail := "delivery: " + mode
		if answer != "" {
			detail += " (" + answer + ")"
		}
		return detail, nil
	})
	return err
}

// SetupFor is the setup command of the feature a recipe is bound to, or
// "".  A Multica worktree's settings are written fresh by bts init, so the
// feature is where an item's worktree learns how to make the project
// runnable.
func SetupFor(r *state.RecipeState) string {
	if f := boundFeature(r); f != nil {
		return strings.TrimSpace(f.Setup)
	}
	return ""
}

// TeardownFor is the teardown command of the feature a recipe is bound to,
// or "": what bts runs in each mutation copy after the run, as SetupFor's
// setup runs before it (bts #78).
func TeardownFor(r *state.RecipeState) string {
	if f := boundFeature(r); f != nil {
		return strings.TrimSpace(f.Teardown)
	}
	return ""
}

// boundFeature is the feature a recipe is bound to, or nil.
func boundFeature(r *state.RecipeState) *Feature {
	if r == nil || r.Feature == "" {
		return nil
	}
	dir := r.FeatureDir
	if dir == "" || !fileExists(filepath.Join(dir, FeatureFile)) {
		d, err := Find(r.Feature)
		if err != nil {
			return nil
		}
		dir = d
	}
	f, err := Load(dir)
	if err != nil {
		return nil
	}
	return f
}

// Create makes a draft feature, or returns the open feature that already
// has the same ticket, so a manager that starts again does not make a twin.
func Create(o CreateOptions) (dir string, f *Feature, existed bool, err error) {
	if strings.TrimSpace(o.Title) == "" {
		return "", nil, false, fmt.Errorf("a feature needs a --title")
	}
	if o.Repo == nil || o.Repo.Key == "" {
		return "", nil, false, fmt.Errorf("no repository: run this inside the repository, or pass --repo")
	}
	if o.Slug != "" {
		if why := ValidSlug(o.Slug); why != "" {
			return "", nil, false, fmt.Errorf("--slug: %s", why)
		}
	}
	o.Delivery = strings.TrimSpace(o.Delivery)
	if o.Delivery != "" && o.Delivery != DeliveryPerItem && o.Delivery != DeliverySinglePR {
		return "", nil, false, fmt.Errorf("--delivery is %s or %s, not %q", DeliveryPerItem, DeliverySinglePR, o.Delivery)
	}
	if t := strings.TrimSpace(o.Ticket); t != "" {
		dirs, _ := All()
		for _, d := range dirs {
			// The key a feature was made under, which may be the local
			// one from before the repository had an origin (bts #137).
			if g, err := Load(d); err == nil && g.Ticket == t && o.Repo.Matches(g.Repo.Key) && g.Closed == nil {
				// The existing feature is returned as it is: a --delivery
				// it does not have is refused, not dropped.
				if o.Delivery != "" && o.Delivery != g.DeliveryMode() {
					return "", nil, false, fmt.Errorf("feature %s already exists for ticket %s and delivers %s; change it with `bts feature delivery %s %s`",
						g.ID, t, g.DeliveryMode(), g.ID, o.Delivery)
				}
				return d, g, true, nil
			}
		}
	}
	store, err := StoreRoot()
	if err != nil {
		return "", nil, false, err
	}
	id, dir, err := allocate(store, o.Repo.Key, o.Title, o.Slug)
	if err != nil {
		return "", nil, false, err
	}
	f = &Feature{
		Schema:     Schema,
		ID:         id,
		Title:      strings.TrimSpace(o.Title),
		Ticket:     strings.TrimSpace(o.Ticket),
		Repo:       Repo{URL: o.Repo.URL, Key: o.Repo.Key},
		BaseBranch: o.Base,
		Setup:      strings.TrimSpace(o.Setup),
		CreatedAt:  now(),
		Items:      []Item{},
	}
	if o.Delivery == DeliverySinglePR {
		f.Delivery = &DeliveryChoice{Mode: DeliverySinglePR, At: f.CreatedAt}
	}
	f.Schema = schemaFor(f)
	if err := state.WriteJSON(filepath.Join(dir, FeatureFile), f); err != nil {
		return "", nil, false, err
	}
	intent := fmt.Sprintf("# Intent: %s\n\n## Problem\n\n## Purpose\n\n## Success criteria\n\n## Out of scope\n", f.Title)
	contracts := fmt.Sprintf("# Contracts: %s\n\nInterfaces and promises between items.  Each one names the item that provides it and the items that rely on it.\n", f.Title)
	for name, body := range map[string]string{IntentFile: intent, ContractsFile: contracts} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			return "", nil, false, err
		}
	}
	_ = state.AppendJSONL(filepath.Join(dir, ChangelogFile), map[string]interface{}{
		"time": now(), "action": "create", "rev": 0, "detail": f.Title,
	})
	return dir, f, false, nil
}

func validType(t string) bool {
	for _, x := range ItemTypes {
		if t == x {
			return true
		}
	}
	return false
}

// checkPlan reports what makes a plan unfit to confirm or to claim from.
func checkPlan(plan []PlanItem) error {
	if len(plan) == 0 {
		return fmt.Errorf("the plan has no items")
	}
	ids := map[string]bool{}
	for _, it := range plan {
		ids[it.ID] = true
	}
	for _, it := range plan {
		if !validType(it.Type) {
			return fmt.Errorf("%s: type %q is not one of %s", it.ID, it.Type, strings.Join(ItemTypes, ", "))
		}
		if it.Express && it.Type != "build" {
			return fmt.Errorf("%s: express is a mode of the build recipe", it.ID)
		}
		for _, d := range it.DependsOn {
			if !ids[d] {
				return fmt.Errorf("%s depends on %s, which is not in the plan", it.ID, d)
			}
		}
	}
	if _, err := stages(plan); err != nil {
		return err
	}
	return nil
}

// stages layers the plan by dependency: an item's stage is one more than
// its latest dependency's.  A cycle is an error.
func stages(plan []PlanItem) (map[string]int, error) {
	deps := map[string][]string{}
	for _, it := range plan {
		deps[it.ID] = it.DependsOn
	}
	st := map[string]int{}
	visiting := map[string]bool{}
	var visit func(id string, path []string) (int, error)
	visit = func(id string, path []string) (int, error) {
		if s, ok := st[id]; ok {
			return s, nil
		}
		if visiting[id] {
			return 0, fmt.Errorf("dependency cycle: %s", strings.Join(append(path, id), " → "))
		}
		visiting[id] = true
		s := 1
		for _, d := range deps[id] {
			ds, err := visit(d, append(path, id))
			if err != nil {
				return 0, err
			}
			if ds+1 > s {
				s = ds + 1
			}
		}
		visiting[id] = false
		st[id] = s
		return s, nil
	}
	for _, it := range plan {
		if _, err := visit(it.ID, nil); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// Confirm records the user's confirmation of the intent, the contracts and
// the plan as they are now, and copies them to confirmed/<n>/.  A change
// after this is pending until the next confirmation.
func Confirm(dir, answer string) (int, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return 0, fmt.Errorf("--answer must carry the user's words")
	}
	var n int
	_, err := Mutate(dir, "confirm", func(f *Feature) (string, error) {
		if f.Closed != nil {
			return "", fmt.Errorf("feature %s is %s", f.ID, f.Closed.Kind)
		}
		plan := f.Plan()
		if err := checkPlan(plan); err != nil {
			return "", err
		}
		// Each file is read once: the bytes hashed are the bytes copied.
		intent, _ := os.ReadFile(filepath.Join(dir, IntentFile))
		contracts, _ := os.ReadFile(filepath.Join(dir, ContractsFile))
		if !hasContent(string(intent)) {
			return "", fmt.Errorf("%s says nothing yet; write the intent before confirming", IntentFile)
		}
		c := Confirmation{
			N:             len(f.Confirmations) + 1,
			Answer:        answer,
			At:            now(),
			IntentHash:    hashBytes(intent),
			ContractsHash: hashBytes(contracts),
			PlanHash:      planHash(plan),
		}
		if k := len(f.Confirmations); k > 0 {
			last := f.Confirmations[k-1]
			if last.IntentHash == c.IntentHash && last.ContractsHash == c.ContractsHash && last.PlanHash == c.PlanHash {
				return "", fmt.Errorf("nothing changed since confirmation %d", last.N)
			}
		}
		cdir := filepath.Join(dir, ConfirmedDir, fmt.Sprint(c.N))
		if err := os.MkdirAll(cdir, 0755); err != nil {
			return "", err
		}
		for name, data := range map[string][]byte{IntentFile: intent, ContractsFile: contracts} {
			if err := os.WriteFile(filepath.Join(cdir, name), data, 0644); err != nil {
				return "", err
			}
		}
		if err := state.WriteJSON(filepath.Join(cdir, PlanFile), plan); err != nil {
			return "", err
		}
		// The delivery shape the user was shown, kept as a record.
		if d := Delivery(f); d != nil {
			if err := os.WriteFile(filepath.Join(cdir, DeliveryFile), []byte(strings.Join(d.Lines, "\n")+"\n"), 0644); err != nil {
				return "", err
			}
		}
		f.Confirmations = append(f.Confirmations, c)
		n = c.N
		return fmt.Sprintf("confirmation %d: %s", c.N, answer), nil
	})
	return n, err
}

// hasContent reports whether a Markdown document says anything beyond
// headings.
func hasContent(doc string) bool {
	for _, line := range strings.Split(doc, "\n") {
		l := strings.TrimSpace(line)
		if l != "" && !strings.HasPrefix(l, "#") {
			return true
		}
	}
	return false
}

// Snapshot is a confirmation's copy, read and checked against its hashes.
type Snapshot struct {
	N         int
	Intent    []byte
	Contracts []byte
	Plan      []PlanItem
}

// ReadConfirmed reads the latest confirmation's copy under confirmed/<n>/
// and checks every part against the hashes recorded at confirm, so an edit
// of the copy is caught rather than served.  It returns nil when the feature
// has never been confirmed.
func ReadConfirmed(dir string, f *Feature) (*Snapshot, error) {
	if len(f.Confirmations) == 0 {
		return nil, nil
	}
	c := f.Confirmations[len(f.Confirmations)-1]
	cdir := filepath.Join(dir, ConfirmedDir, fmt.Sprint(c.N))
	s := &Snapshot{N: c.N}
	var err error
	if s.Intent, err = os.ReadFile(filepath.Join(cdir, IntentFile)); err != nil {
		return nil, fmt.Errorf("confirmation %d: %w", c.N, err)
	}
	if s.Contracts, err = os.ReadFile(filepath.Join(cdir, ContractsFile)); err != nil {
		return nil, fmt.Errorf("confirmation %d: %w", c.N, err)
	}
	if err := state.ReadJSON(filepath.Join(cdir, PlanFile), &s.Plan); err != nil {
		return nil, fmt.Errorf("confirmation %d has no plan: %w", c.N, err)
	}
	var bad []string
	if hashBytes(s.Intent) != c.IntentHash {
		bad = append(bad, IntentFile)
	}
	if hashBytes(s.Contracts) != c.ContractsHash {
		bad = append(bad, ContractsFile)
	}
	if planHash(s.Plan) != c.PlanHash {
		bad = append(bad, PlanFile)
	}
	if len(bad) > 0 {
		// A newer bts may hash plan fields this build does not know, so
		// its plan reads as changed here (bts #265).  An intent or a
		// contracts file that changed is changed whatever wrote it.
		if f.Schema > FeatureSchema && len(bad) == 1 && bad[0] == PlanFile {
			return nil, fmt.Errorf("confirmation %d of %s was written by a newer bts (schema %d, this build knows %d), whose plan this build cannot check; upgrade bts", c.N, f.ID, f.Schema, FeatureSchema)
		}
		return nil, fmt.Errorf("confirmation %d was changed after the user confirmed it (%s in %s); restore it, or change the working copies and confirm again", c.N, strings.Join(bad, ", "), cdir)
	}
	return s, nil
}

// Confirmed returns the latest confirmation and its plan, or n == 0.
func Confirmed(dir string, f *Feature) (n int, plan []PlanItem, err error) {
	s, err := ReadConfirmed(dir, f)
	if err != nil || s == nil {
		return 0, nil, err
	}
	return s.N, s.Plan, nil
}

// Pending lists what changed since the latest confirmation: "intent",
// "contracts", "plan".
func Pending(dir string, f *Feature) []string {
	if len(f.Confirmations) == 0 {
		return nil
	}
	c := f.Confirmations[len(f.Confirmations)-1]
	var out []string
	if hashFile(filepath.Join(dir, IntentFile)) != c.IntentHash {
		out = append(out, "intent")
	}
	if hashFile(filepath.Join(dir, ContractsFile)) != c.ContractsHash {
		out = append(out, "contracts")
	}
	if planHash(f.Plan()) != c.PlanHash {
		out = append(out, "plan")
	}
	return out
}
