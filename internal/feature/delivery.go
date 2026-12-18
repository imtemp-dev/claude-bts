package feature

import (
	"fmt"
	"sort"
	"strings"
)

// DeliveryFile is the delivery shape a confirmation was shown, as the
// lines bts printed, kept in confirmed/<n>/.  It is a record, not part of
// the confirmation's fingerprint: the plan hash pins the graph, and the
// base branch and the stack depth are settings.
const DeliveryFile = "delivery.txt"

// DeliveryShape is what a feature's plan will deliver, derived from the
// plan, the base branch and the stack depth: one draft pull request per
// item that is not skipped or deferred, where each starts, what it waits
// for, and the order they merge in (bts #40).  It is the prediction at
// confirmation, before anything has merged; the per-item draft lines of
// `bts feature status` show what dispatch then did.
type DeliveryShape struct {
	// Mode is the feature's delivery: DeliveryPerItem when empty,
	// DeliverySinglePR for one pull request for the whole feature.
	Mode     string `json:"mode,omitempty"`
	PRs      int    `json:"prs"`
	Base     string `json:"base"`
	MaxStack int    `json:"max_stack"`
	// Items are in merge order: by stage, then as the plan lists them.
	Items []DeliveryItem `json:"items"`
	// MergeOrder groups the items that open a pull request by stage; the
	// items in one group merge in any order.
	MergeOrder [][]string `json:"merge_order"`
	// Restack is true when some item stacks: each merge then restacks the
	// item stacked on the merged one onto the base branch.
	Restack bool `json:"restack"`
	// Lines are the shape as bts prints it; a page or a skill shows them
	// as written.
	Lines []string `json:"lines"`
}

// DeliveryItem is one item's place in the shape.  An item that opens a
// pull request starts On the base branch or StackedOn an unmerged item's
// branch, after the items in WaitsFor merge (with Join, all but one of
// them, and then where it starts depends on which one is left).
type DeliveryItem struct {
	ID string `json:"id"`
	PR bool   `json:"pr"`
	// Decision is skip or defer for an item that opens no pull request.
	Decision  string   `json:"decision,omitempty"`
	On        string   `json:"on,omitempty"`
	StackedOn string   `json:"stacked_on,omitempty"`
	WaitsFor  []string `json:"waits_for,omitempty"`
	Join      bool     `json:"join,omitempty"`
	// Deferred lists deferred dependencies: the item cannot start until
	// they are taken up again.
	Deferred []string `json:"deferred,omitempty"`
	// Unsure is true when where it starts depends on merges the plan
	// cannot order, below a join.
	Unsure bool   `json:"unsure,omitempty"`
	Line   string `json:"line"`
	// After lists another feature's items that must merge into the base
	// branch before it starts (bts #158).
	After []string `json:"after,omitempty"`
}

// stackRule is the stacking rule dispatch follows (chooseBase) and
// Delivery predicts from, given an item's dependencies that have not
// reached the base branch.  With none, the item starts on the base branch
// (stackOn and wait both "").  With more than one it waits.  With one, d,
// it waits while ready(d) gives a reason d's branch cannot be stacked on,
// or while stacking would make more than limit unmerged levels
// (depthUnder(d) is how many d and the items under it make); otherwise it
// stacks on d.
func stackRule(unmerged []string, ready func(d string) string, depthUnder func(d string) int, limit int) (stackOn, wait string) {
	switch len(unmerged) {
	case 0:
		return "", ""
	case 1:
	default:
		return "", fmt.Sprintf("%s have not merged; an item stacks on one unmerged item at most", strings.Join(unmerged, ", "))
	}
	d := unmerged[0]
	if why := ready(d); why != "" {
		return "", why
	}
	if depth := depthUnder(d) + 1; depth > limit {
		return "", fmt.Sprintf("stacking on %s would make %d unmerged levels (at most %d); waits for a merge", d, depth, limit)
	}
	return d, ""
}

// Delivery derives the feature's delivery shape from its working plan, or
// nil when the plan has no items or cannot be ordered.  It applies
// stackRule as dispatch will at confirmation: every dependency's recipe
// done and its draft open, nothing merged yet.
func Delivery(f *Feature) *DeliveryShape {
	if f == nil || len(f.Items) == 0 {
		return nil
	}
	plan := f.Plan()
	st, err := stages(plan)
	if err != nil {
		return nil
	}
	sort.SliceStable(plan, func(a, b int) bool { return st[plan[a].ID] < st[plan[b].ID] })
	decided := map[string]string{}
	for _, it := range f.Items {
		if it.Decision != nil {
			decided[it.ID] = it.Decision.Kind
		}
	}
	if f.SinglePR() {
		return singleDelivery(f, plan, decided)
	}
	limit := f.StackLimit()
	d := &DeliveryShape{Base: f.BaseBranch, MaxStack: limit}
	// chain[id] is the unmerged stack an item's branch tops when it starts,
	// bottom first, the item last; unsure[id] when that is not known.
	chain := map[string][]string{}
	unsure := map[string]bool{}
	// deferred[id] lists the deferred items an item waits on, directly or
	// through the items under it.
	deferred := map[string][]string{}
	ready := func(string) string { return "" } // every started item has its draft
	for _, p := range plan {
		di := DeliveryItem{ID: p.ID}
		if k := decided[p.ID]; k == "skip" || k == "defer" {
			di.Decision = k
			d.Items = append(d.Items, di)
			continue
		}
		di.PR = true
		di.After = p.After
		d.PRs++
		var unmerged []string
		for _, dep := range p.DependsOn {
			switch decided[dep] {
			case "skip":
				continue // met, as Next counts it
			case "defer":
				di.Deferred = appendNew(di.Deferred, dep)
			}
			for _, r := range deferred[dep] {
				di.Deferred = appendNew(di.Deferred, r)
			}
			unmerged = append(unmerged, dep)
		}
		deferred[p.ID] = di.Deferred
		on, wait := stackRule(unmerged, ready, func(dep string) int { return len(chain[dep]) }, limit)
		switch {
		case len(di.Deferred) > 0:
			unsure[p.ID] = true
		case on == "" && wait == "":
			di.On = f.BaseBranch
			chain[p.ID] = []string{p.ID}
		case len(unmerged) > 1:
			di.WaitsFor, di.Join = unmerged, true
			unsure[p.ID] = true
		case unsure[unmerged[0]]:
			di.StackedOn, di.Unsure = unmerged[0], true
			unsure[p.ID] = true
		case wait == "":
			di.StackedOn = on
			chain[p.ID] = append(append([]string(nil), chain[on]...), p.ID)
		default:
			// Too deep: the bottom of the stack under the dependency merges
			// first, then the rule decides again.
			below := chain[unmerged[0]]
			k := len(below) + 1 - limit
			di.WaitsFor = append([]string(nil), below[:k]...)
			var left []string
			if k < len(below) {
				left = unmerged
			}
			on, _ = stackRule(left, ready, func(string) int { return len(below) - k }, limit)
			if on == "" {
				di.On = f.BaseBranch
				chain[p.ID] = []string{p.ID}
			} else {
				di.StackedOn = on
				chain[p.ID] = append(append([]string(nil), below[k:]...), p.ID)
			}
		}
		if di.StackedOn != "" || di.Join {
			d.Restack = true // a join may stack on the one left
		}
		d.Items = append(d.Items, di)
	}
	var group []string
	for i, p := range plan {
		if decided[p.ID] != "skip" && decided[p.ID] != "defer" {
			group = append(group, p.ID)
		}
		if (i == len(plan)-1 || st[plan[i+1].ID] != st[p.ID]) && len(group) > 0 {
			d.MergeOrder = append(d.MergeOrder, group)
			group = nil
		}
	}
	d.render(len(decided) > 0)
	if d.PRs > 1 {
		// The other mode, which the user may choose (bts #322).
		d.Lines = append(d.Lines, fmt.Sprintf("  For one pull request for the whole feature instead: `bts feature delivery %s %s`.", f.ID, DeliverySinglePR))
	}
	return d
}

// singleDelivery is the shape of a feature that delivers as one pull
// request (bts #322): the items not skipped or deferred are worked one
// after another on one branch from the base branch, in plan order, and one
// draft pull request carries them all.  Nothing stacks, restacks or merges
// item by item.  plan is in stage order.
func singleDelivery(f *Feature, plan []PlanItem, decided map[string]string) *DeliveryShape {
	d := &DeliveryShape{Mode: DeliverySinglePR, Base: f.BaseBranch, MaxStack: f.StackLimit()}
	width := 0
	for _, p := range plan {
		width = max(width, len(p.ID))
	}
	var worked []string
	for _, p := range plan {
		di := DeliveryItem{ID: p.ID, After: p.After}
		var what string
		switch k := decided[p.ID]; k {
		case "skip":
			di.Decision, what = k, "skipped: not in the pull request"
		case "defer":
			di.Decision, what = k, "deferred to later, outside this feature: not in the pull request"
		default:
			di.On = f.BaseBranch
			what = "first, on the feature's branch from " + f.BaseBranch
			if len(worked) > 0 {
				what = "after " + worked[len(worked)-1] + ", on the same branch"
			}
			if len(di.After) > 0 {
				what = fmt.Sprintf("waits for %s, another feature's, to merge into %s; then %s", andList(di.After), f.BaseBranch, what)
			}
			worked = append(worked, p.ID)
		}
		di.Line = fmt.Sprintf("  %-*s  %s", width, p.ID, what)
		d.Items = append(d.Items, di)
	}
	switch {
	case len(worked) == 0:
		d.Lines = append(d.Lines, "Delivery: no pull request; every item is skipped or deferred.")
	default:
		d.PRs = 1
		d.MergeOrder = [][]string{worked}
		d.Lines = append(d.Lines, fmt.Sprintf("Delivery: 1 draft pull request for the whole feature, on one branch from %s with %s worked in turn, opened once the last of them completes; ready and merge stay yours.",
			f.BaseBranch, plural(len(worked), "item")))
	}
	for _, it := range d.Items {
		d.Lines = append(d.Lines, it.Line)
	}
	if len(worked) > 0 {
		d.Lines = append(d.Lines, "  Dispatch and `bts feature pr` do not run a one-pull-request feature yet (bts #322): work the items by hand on one branch, in this order, and open the pull request with gh.")
	}
	return d
}

// render writes the shape's lines and each item's line.
func (d *DeliveryShape) render(decisions bool) {
	width := 0
	for _, it := range d.Items {
		width = max(width, len(it.ID))
	}
	levels := plural(d.MaxStack, "unmerged level")
	switch {
	case d.PRs == 0:
		d.Lines = append(d.Lines, "Delivery: no pull requests; every item is skipped or deferred.")
	case d.PRs == 1 && len(d.Items) == 1:
		d.Lines = append(d.Lines, "Delivery: 1 draft pull request, opened as the item's recipe completes; ready and merge stay yours.")
	default:
		per := "one per item"
		if decisions {
			per += " not skipped or deferred"
		}
		d.Lines = append(d.Lines, fmt.Sprintf("Delivery: %s, %s, opened as each item's recipe completes; ready and merge stay yours.", plural(d.PRs, "draft pull request"), per))
	}
	for i := range d.Items {
		it := &d.Items[i]
		var what string
		switch {
		case it.Decision == "skip":
			what = "skipped: no pull request"
		case it.Decision == "defer":
			what = "deferred to later, outside this feature: no pull request"
		case len(it.Deferred) > 0:
			what = fmt.Sprintf("cannot start while %s %s deferred", andList(it.Deferred), isAre(len(it.Deferred)))
		case it.Join:
			what = fmt.Sprintf("starts after all but one of %s merge, then on %s or stacked on the one left (at most %s)", strings.Join(it.WaitsFor, ", "), d.Base, levels)
		case it.Unsure:
			what = fmt.Sprintf("stacked on %s's branch while that makes at most %s, else after the items under %s merge", it.StackedOn, levels, it.StackedOn)
		default:
			where := "on " + it.On
			if it.StackedOn != "" {
				where = "stacked on " + it.StackedOn + "'s branch"
			}
			what = where
			if len(it.WaitsFor) > 0 {
				verb := "merges"
				if len(it.WaitsFor) > 1 {
					verb = "merge"
				}
				what = fmt.Sprintf("starts after %s %s (at most %s), then %s", andList(it.WaitsFor), verb, levels, where)
			}
		}
		if len(it.After) > 0 && it.Decision == "" && len(it.Deferred) == 0 {
			what = fmt.Sprintf("waits for %s, another feature's, to merge into %s; then %s", andList(it.After), d.Base, what)
		}
		it.Line = fmt.Sprintf("  %-*s  %s", width, it.ID, what)
		d.Lines = append(d.Lines, it.Line)
	}
	if d.PRs > 1 {
		groups := make([]string, 0, len(d.MergeOrder))
		for _, g := range d.MergeOrder {
			s := strings.Join(g, ", ")
			if len(g) > 1 {
				s += " (any order)"
			}
			groups = append(groups, s)
		}
		line := "  Merge order: " + strings.Join(groups, " → ")
		if d.Restack {
			line += "; each merge restacks the item stacked on it onto " + d.Base
		}
		d.Lines = append(d.Lines, line+".")
	}
}

// andList is "a", "a and b" or "a, b and c".
func andList(ids []string) string {
	if len(ids) < 2 {
		return strings.Join(ids, "")
	}
	return strings.Join(ids[:len(ids)-1], ", ") + " and " + ids[len(ids)-1]
}

// appendNew appends id unless list holds it already.
func appendNew(list []string, id string) []string {
	for _, x := range list {
		if x == id {
			return list
		}
	}
	return append(list, id)
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
