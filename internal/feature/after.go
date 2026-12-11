package feature

import (
	"fmt"
	"strings"
)

// bts #158: an item could depend only on items of its own feature, so one
// that builds on another active feature's work was listed ready too early.
// An item's after lists another feature's items, as <feature id>/<item>,
// that must merge into the base branch first.  It is part of the plan (the
// user confirms it) but kept apart from depends_on: stages, stacking, the
// delivery's merge order and context read depends_on as this feature's own
// graph, and an item never stacks on another feature's branch.

// AfterStatus is one of an item's after refs as status shows it.
type AfterStatus struct {
	Ref string `json:"ref"`
	Met bool   `json:"met"`
	// Why says what it waits for while it is not met.
	Why string `json:"why,omitempty"`
}

// splitAfter splits a dependency list as --depends-on gives it: an item id
// of this feature, or <feature>/<item> of another, written with the
// feature's full id or its number (f-002).  A ref to this feature lands in
// the local list; another feature's item must exist, in the same
// repository, on the same base branch, and is kept as <feature id>/<item>.
func splitAfter(f *Feature, deps []string) (local, after []string, err error) {
	for _, d := range deps {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		fa, item, ok := strings.Cut(d, "/")
		if !ok {
			local = appendNew(local, d)
			continue
		}
		dir, err := Find(fa)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", d, err)
		}
		other, err := Load(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", d, err)
		}
		if strings.Count(fa, "-") >= 2 && fa != other.ID {
			// Find resolves by number alone: a wrong slug is a wrong guess.
			return nil, nil, fmt.Errorf("%s: %s is %s; write its full id or its number (%s)", d, featureNumber(other.ID), other.ID, featureNumber(other.ID))
		}
		if other.ID == f.ID {
			local = appendNew(local, item)
			continue
		}
		switch {
		case !sameRepo(other.Repo.Key, f.Repo.Key):
			hint := ""
			if strings.HasPrefix(other.Repo.Key, "local/") || strings.HasPrefix(f.Repo.Key, "local/") {
				hint = " (a local/ key is a feature made before its repository had an origin: run this from a checkout of the repository to match it)"
			}
			return nil, nil, fmt.Errorf("%s: %s is in %s, not %s%s", d, other.ID, other.Repo.Key, f.Repo.Key, hint)
		case other.BaseBranch != f.BaseBranch:
			return nil, nil, fmt.Errorf("%s: %s merges into %s, not %s, so its merge would not reach this feature's base", d, other.ID, other.BaseBranch, f.BaseBranch)
		case other.Item(item) == nil:
			return nil, nil, fmt.Errorf("no item %s in %s", item, other.ID)
		}
		after = appendNew(after, other.ID+"/"+item)
	}
	return local, after, nil
}

// featureNumber is a feature id's number, f-002 of f-002-ui-redesign.
func featureNumber(id string) string {
	parts := strings.SplitN(id, "-", 3)
	if len(parts) < 2 {
		return id
	}
	return parts[0] + "-" + parts[1]
}

// afterCycle refuses an after that closes a loop across features: self
// would wait on an item that, through its own dependencies and afters,
// waits on self.  f is this feature as it will be saved; the others are
// read as they are now, so a loop the other feature closes later is
// caught by its own check.
func afterCycle(f *Feature, self string) error {
	features := map[string]*Feature{f.ID: f}
	load := func(id string) *Feature {
		if g, ok := features[id]; ok {
			return g
		}
		var g *Feature
		if dir, err := Find(id); err == nil {
			g, _ = Load(dir)
		}
		features[id] = g
		return g
	}
	start := f.ID + "/" + self
	seen := map[string]bool{}
	var walk func(node string, path []string) error
	walk = func(node string, path []string) error {
		fid, item, _ := strings.Cut(node, "/")
		g := load(fid)
		if g == nil {
			return nil
		}
		it := g.Item(item)
		if it == nil {
			return nil
		}
		var next []string
		for _, d := range it.DependsOn {
			next = append(next, fid+"/"+d)
		}
		next = append(next, it.After...)
		for _, n := range next {
			if n == start {
				return fmt.Errorf("dependency cycle across features: %s", strings.Join(append(path, n), " → "))
			}
			if seen[n] {
				continue
			}
			seen[n] = true
			if err := walk(n, append(path, n)); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(start, []string{start})
}

// afterReason says why ref is not met for f, or "" once it is: the other
// feature's item reached f's base branch, as that feature recorded it or as
// f's dispatch read its pull request (AfterMerged).  Anything else holds
// the item, with the reason: a skipped item there was skipped without this
// one in view, so it does not count as met.
func afterReason(f *Feature, ref string, load func(id string) (*Feature, error)) string {
	if f.AfterMerged[ref] != nil {
		return ""
	}
	fid, item, _ := strings.Cut(ref, "/")
	other, err := load(fid)
	if err != nil {
		return fmt.Sprintf("%s cannot be read (%v)", fid, err)
	}
	it := other.Item(item)
	switch {
	case it == nil:
		return fmt.Sprintf("%s has no item %s any more", fid, item)
	case reachedBase(other, item) && other.BaseBranch == f.BaseBranch:
		return ""
	case it.Decision != nil:
		done := map[string]string{"skip": "skipped", "defer": "deferred"}[it.Decision.Kind]
		return fmt.Sprintf("%s is %s in %s, so it will not merge: edit the dependency away and confirm again", ref, done, fid)
	case other.Closed != nil && other.Closed.Kind == "cancelled":
		return fmt.Sprintf("%s was cancelled before %s merged: edit the dependency away and confirm again", fid, item)
	}
	if b := branchOf(other, item); b != nil && b.Merged != nil && b.Merged.Into != "" && b.Merged.Into != f.BaseBranch {
		return fmt.Sprintf("%s has not merged into %s (it merged into %s)", ref, f.BaseBranch, b.Merged.Into)
	}
	if odir, err := Find(fid); err == nil {
		if pr, _ := itemPR(odir, it); pr == nil {
			return fmt.Sprintf("%s has not merged into %s (it has no pull request yet)", ref, f.BaseBranch)
		}
	}
	return fmt.Sprintf("%s has not merged into %s (none recorded; this feature's dispatch reads its pull request)", ref, f.BaseBranch)
}

// featureLoader reads other features once each.
func featureLoader() func(id string) (*Feature, error) {
	cache := map[string]*Feature{}
	errs := map[string]error{}
	return func(id string) (*Feature, error) {
		if g, ok := cache[id]; ok {
			return g, errs[id]
		}
		dir, err := Find(id)
		var g *Feature
		if err == nil {
			g, err = Load(dir)
		}
		cache[id], errs[id] = g, err
		return g, err
	}
}

// afterNamedBy lists the items of other features whose after names
// feature id's item.
func afterNamedBy(id, item string) []string {
	ref := id + "/" + item
	return afterNaming(id, func(a string) bool { return a == ref })
}

// afterNaming lists the items of other features, by working or confirmed
// plan, with an after ref that match takes.
func afterNaming(id string, match func(ref string) bool) []string {
	dirs, err := All()
	if err != nil {
		return nil
	}
	var out []string
	for _, dir := range dirs {
		g, err := Load(dir)
		if err != nil || g.ID == id {
			continue
		}
		// The confirmed plan gates until a new confirmation, so a ref it
		// keeps counts as well as the working plan's.
		plan := g.Plan()
		if snap, err := ReadConfirmed(dir, g); err == nil && snap != nil {
			plan = append(plan, snap.Plan...)
		}
		for _, p := range plan {
			for _, a := range p.After {
				if match(a) {
					out = appendNew(out, g.ID+"/"+p.ID)
				}
			}
		}
	}
	return out
}

// readAfterMerges reads, before dispatch takes the feature lock, the pull
// request of each after ref that is not met yet: another feature records
// its merges only when its own dispatch runs, and a feature closed after a
// merge, or run by hand, never does.  A pull request that merged into this
// feature's base branch is returned, for recordAfterMerges, and a read that
// failed or saw it merged elsewhere is a note.
type afterRead struct {
	merged map[string]*MergeRecord
	notes  map[string]string
}

func readAfterMerges(dir string) afterRead {
	r := afterRead{merged: map[string]*MergeRecord{}, notes: map[string]string{}}
	f, err := Load(dir)
	if err != nil {
		return r
	}
	plan := f.Plan()
	if snap, err := ReadConfirmed(dir, f); err == nil && snap != nil {
		plan = append(plan, snap.Plan...)
	}
	load := featureLoader()
	seen := map[string]bool{}
	for _, p := range plan {
		for _, ref := range p.After {
			if seen[ref] || afterReason(f, ref, load) == "" {
				continue
			}
			seen[ref] = true
			fid, item, _ := strings.Cut(ref, "/")
			other, err := load(fid)
			if err != nil || other.Item(item) == nil {
				continue
			}
			odir, err := Find(fid)
			if err != nil {
				continue
			}
			pr, _ := itemPR(odir, other.Item(item))
			if pr == nil {
				continue
			}
			// A follow-up's record holds the item's merge (bts #305).
			if m := pr.priorMerge(); m != nil {
				if m.Into == f.BaseBranch || m.Into == "" {
					r.merged[ref] = m
				} else {
					r.notes[ref] = fmt.Sprintf("%s's pull request merged into %s, not %s, so it does not count", ref, m.Into, f.BaseBranch)
				}
				continue
			}
			st, err := prState(pr.URL)
			switch {
			case err != nil:
				r.notes[ref] = fmt.Sprintf("could not read %s's pull request %s: %v", ref, pr.URL, err)
			case st.State != "MERGED":
			case st.BaseRefName != f.BaseBranch:
				r.notes[ref] = fmt.Sprintf("%s's pull request merged into %s, not %s, so it does not count", ref, st.BaseRefName, f.BaseBranch)
			default:
				r.merged[ref] = &MergeRecord{SHA: st.MergeCommit.OID, At: st.MergedAt, Into: st.BaseRefName}
			}
		}
	}
	return r
}

// recordAfterMerges keeps what readAfterMerges saw in the feature, so the
// items that waited for it start in this same dispatch, and notes what it
// could not read.
func recordAfterMerges(f *Feature, r afterRead) ([]Action, bool) {
	var actions []Action
	for _, ref := range sortedKeys(r.notes) {
		actions = append(actions, Action{What: r.notes[ref], Note: true})
	}
	// Only a recorded merge changes the feature: a note alone (a read that
	// failed, a merge into another branch) repeats on every dispatch and
	// must not save it each time.
	changed := false
	merged := r.merged
	for _, ref := range sortedKeys(merged) {
		if f.AfterMerged[ref] != nil {
			continue
		}
		if f.AfterMerged == nil {
			f.AfterMerged = map[string]*MergeRecord{}
		}
		f.AfterMerged[ref] = merged[ref]
		changed = true
		actions = append(actions, Action{What: fmt.Sprintf("%s merged into %s (%s), as its pull request says", ref, f.BaseBranch, short(merged[ref].SHA))})
	}
	return actions, changed
}

// afterWaitActions are dispatch's notes for the confirmed items that wait
// only for another feature's items, in plan order.
func afterWaitActions(s *Status, plan []PlanItem) []Action {
	waits := s.afterWaits(plan)
	var actions []Action
	for _, p := range plan {
		if why := waits[p.ID]; why != "" {
			actions = append(actions, Action{Item: p.ID, What: "waits: " + why, Note: true})
		}
	}
	return actions
}
