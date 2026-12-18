package feature

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// deliveryPlan is a plan for the delivery tests: deps[i] lists the indexes
// item i depends on, decide[i] is skip or defer.
type deliveryPlan struct {
	name   string
	items  int
	deps   map[int][]int
	decide map[int]string
	limit  int
}

// build makes the plan's feature, sets its depth and decisions, and
// returns it with its item ids in order.
func (p deliveryPlan) build(t *testing.T) (string, *Feature, []string) {
	t.Helper()
	dir, _ := newFeature(t)
	var ids []string
	for i := 0; i < p.items; i++ {
		spec := ItemSpec{Title: ptr("item " + itoa(i+1)), Type: ptr("build")}
		if ds := p.deps[i]; len(ds) > 0 {
			var on []string
			for _, d := range ds {
				on = append(on, ids[d])
			}
			spec.DependsOn = &on
		}
		id, err := AddItem(dir, spec)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if p.limit > 0 {
		if err := SetMaxStack(dir, p.limit); err != nil {
			t.Fatal(err)
		}
	}
	for i, k := range p.decide {
		if err := DecideItem(dir, ids[i], k, "the user said so"); err != nil {
			t.Fatal(err)
		}
	}
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, f, ids
}

// itemLine is the text after an item's id on its line.
func itemLine(d *DeliveryShape, id string) string {
	for _, it := range d.Items {
		if it.ID == id {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(it.Line), id))
		}
	}
	return "(no line)"
}

// The shape a plan states, item by item, for the plans bts #40 and #44
// name: a chain at depths 1 to 3, independent items, a join, and skipped
// and deferred items.
func TestDelivery(t *testing.T) {
	chain3 := map[int][]int{1: {0}, 2: {1}}
	cases := []struct {
		plan    deliveryPlan
		header  string
		lines   map[int]string // item index -> its line after the id
		merge   string         // the merge order line, "" when none
		restack bool
	}{
		{
			plan:   deliveryPlan{name: "one item", items: 1},
			header: "Delivery: 1 draft pull request, opened as the item's recipe completes; ready and merge stay yours.",
			lines:  map[int]string{0: "on main"},
		},
		{
			plan:   deliveryPlan{name: "chain at the default depth", items: 3, deps: chain3},
			header: "Delivery: 3 draft pull requests, one per item, opened as each item's recipe completes; ready and merge stay yours.",
			lines: map[int]string{
				0: "on main",
				1: "stacked on i1's branch",
				2: "starts after i1 merges (at most 2 unmerged levels), then stacked on i2's branch",
			},
			merge:   "Merge order: i1 → i2 → i3; each merge restacks the item stacked on it onto main.",
			restack: true,
		},
		{
			plan: deliveryPlan{name: "chain at depth 3", items: 3, deps: chain3, limit: 3},
			lines: map[int]string{
				1: "stacked on i1's branch",
				2: "stacked on i2's branch",
			},
			restack: true,
		},
		{
			plan: deliveryPlan{name: "chain at depth 1", items: 3, deps: chain3, limit: 1},
			lines: map[int]string{
				0: "on main",
				1: "starts after i1 merges (at most 1 unmerged level), then on main",
				2: "starts after i2 merges (at most 1 unmerged level), then on main",
			},
			merge: "Merge order: i1 → i2 → i3.",
		},
		{
			plan: deliveryPlan{name: "chain of four", items: 4, deps: map[int][]int{1: {0}, 2: {1}, 3: {2}}},
			lines: map[int]string{
				3: "starts after i2 merges (at most 2 unmerged levels), then stacked on i3's branch",
			},
			restack: true,
		},
		{
			plan:  deliveryPlan{name: "independent items", items: 2},
			lines: map[int]string{0: "on main", 1: "on main"},
			merge: "Merge order: i1, i2 (any order).",
		},
		{
			plan: deliveryPlan{name: "a join and what follows it", items: 4, deps: map[int][]int{2: {0, 1}, 3: {2}}},
			lines: map[int]string{
				2: "starts after all but one of i1, i2 merge, then on main or stacked on the one left (at most 2 unmerged levels)",
				3: "stacked on i3's branch while that makes at most 2 unmerged levels, else after the items under i3 merge",
			},
			merge:   "Merge order: i1, i2 (any order) → i3 → i4; each merge restacks the item stacked on it onto main.",
			restack: true,
		},
		{
			plan:   deliveryPlan{name: "a skipped item", items: 3, deps: chain3, decide: map[int]string{1: "skip"}},
			header: "Delivery: 2 draft pull requests, one per item not skipped or deferred, opened as each item's recipe completes; ready and merge stay yours.",
			lines: map[int]string{
				1: "skipped: no pull request",
				2: "on main",
			},
			merge: "Merge order: i1 → i3.",
		},
		{
			plan: deliveryPlan{name: "a deferred item", items: 4, deps: map[int][]int{1: {0}, 2: {1}}, decide: map[int]string{0: "defer"}},
			lines: map[int]string{
				0: "deferred to later, outside this feature: no pull request",
				1: "cannot start while i1 is deferred",
				2: "cannot start while i1 is deferred",
				3: "on main",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.plan.name, func(t *testing.T) {
			_, f, ids := c.plan.build(t)
			d := Delivery(f)
			if d == nil {
				t.Fatal("no shape")
			}
			all := strings.Join(d.Lines, "\n")
			if c.header != "" && d.Lines[0] != c.header {
				t.Errorf("header:\n got %q\nwant %q", d.Lines[0], c.header)
			}
			for i, want := range c.lines {
				if got := itemLine(d, ids[i]); got != want {
					t.Errorf("%s:\n got %q\nwant %q\n%s", ids[i], got, want, all)
				}
			}
			if c.merge != "" && !strings.Contains(all, "  "+c.merge) {
				t.Errorf("merge order %q:\n%s", c.merge, all)
			}
			if d.Restack != c.restack {
				t.Errorf("restack = %v, want %v", d.Restack, c.restack)
			}
			if multi := d.PRs > 1; multi != strings.Contains(all, "For one pull request for the whole feature instead: `bts feature delivery") {
				t.Errorf("the one-PR line goes with more than one pull request:\n%s", all)
			}
		})
	}
}

// simStart is how an item first started in a simulated dispatch.
type simStart struct {
	step           int // merges done when it started
	base, baseItem string
	merged         map[string]bool
}

// simulate dispatches the confirmed plan with chooseBase itself: every
// item starts as soon as its dependencies are done, its recipe completes
// at once with a draft pull request, and the items merge one at a time in
// the shape's merge order.  It returns each item's start and whether
// chooseBase made it wait first.
func simulate(t *testing.T, dir string, f *Feature, d *DeliveryShape) (map[string]*simStart, map[string]bool) {
	t.Helper()
	s, err := Derive(dir, f)
	if err != nil {
		t.Fatal(err)
	}
	f.Orca = &OrcaLink{Items: map[string]*OrcaItem{}}
	started, waited, merged := map[string]*simStart{}, map[string]bool{}, map[string]bool{}
	decided := func(id string) bool { it := f.Item(id); return it != nil && it.Decision != nil }
	startReady := func(step int) {
		for progress := true; progress; {
			progress = false
			for _, p := range f.Plan() {
				if started[p.ID] != nil || decided(p.ID) {
					continue
				}
				ready := true
				for _, dep := range p.DependsOn {
					if it := f.Item(dep); it.Decision != nil && it.Decision.Kind == "skip" {
						continue
					}
					if started[dep] == nil {
						ready = false
					}
				}
				if !ready {
					continue
				}
				base, baseItem, wait := chooseBase(dir, f, p, s)
				if wait != "" {
					waited[p.ID] = true
					continue
				}
				m := map[string]bool{}
				for k := range merged {
					m[k] = true
				}
				started[p.ID] = &simStart{step: step, base: base, baseItem: baseItem, merged: m}
				writeAttempt(t, dir, p.ID, 1, "complete", "done", "gate")
				writePR(t, dir, p.ID, 1, "b-"+p.ID, base)
				f.Orca.Items[p.ID] = &OrcaItem{ItemBranch: ItemBranch{Base: base, BaseItem: baseItem}}
				progress = true
			}
		}
	}
	startReady(0)
	step := 0
	for _, g := range d.MergeOrder {
		for _, id := range g {
			if started[id] == nil {
				continue // waits on a deferred item: never starts, never merges
			}
			step++
			f.Orca.Items[id].Merged = &MergeRecord{SHA: "m", Into: f.BaseBranch}
			merged[id] = true
			startReady(step)
		}
	}
	return started, waited
}

// The shape Delivery states is what dispatch does: simulated with
// chooseBase itself, each item starts where the shape says, at once or
// after the merges it names, and an item the shape says cannot start does
// not.
func TestDeliveryAgreesWithDispatch(t *testing.T) {
	plans := []deliveryPlan{
		{name: "chain of four", items: 4, deps: map[int][]int{1: {0}, 2: {1}, 3: {2}}},
		{name: "chain at depth 1", items: 3, deps: map[int][]int{1: {0}, 2: {1}}, limit: 1},
		{name: "chain at depth 3", items: 4, deps: map[int][]int{1: {0}, 2: {1}, 3: {2}}, limit: 3},
		{name: "fan out", items: 4, deps: map[int][]int{1: {0}, 2: {0}, 3: {1}}},
		{name: "diamond", items: 4, deps: map[int][]int{1: {0}, 2: {0}, 3: {1, 2}}},
		{name: "join of two chains", items: 6, deps: map[int][]int{1: {0}, 3: {2}, 4: {1, 3}, 5: {4}}},
		{name: "skipped middle", items: 3, deps: map[int][]int{1: {0}, 2: {1}}, decide: map[int]string{1: "skip"}},
		{name: "deferred root", items: 4, deps: map[int][]int{1: {0}, 2: {1}}, decide: map[int]string{0: "defer"}},
	}
	for _, p := range plans {
		t.Run(p.name, func(t *testing.T) {
			dir, _, _ := p.build(t)
			if _, err := Confirm(dir, "go"); err != nil {
				t.Fatal(err)
			}
			f, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			d := Delivery(f)
			started, waited := simulate(t, dir, f, d)
			mergeStep := map[string]int{}
			step := 0
			for _, g := range d.MergeOrder {
				for _, id := range g {
					if started[id] != nil {
						step++
						mergeStep[id] = step
					}
				}
			}
			for _, it := range d.Items {
				got := started[it.ID]
				switch {
				case !it.PR || len(it.Deferred) > 0:
					if got != nil {
						t.Errorf("%s: the shape says it opens no pull request or cannot start, but it started on %s", it.ID, got.base)
					}
					continue
				case got == nil:
					t.Errorf("%s never started (%s)", it.ID, it.Line)
					continue
				case it.Join:
					left := 0
					for _, w := range it.WaitsFor {
						if !got.merged[w] {
							left++
							if got.baseItem != w {
								t.Errorf("%s: a join starts on the one left (%s), got %q", it.ID, w, got.baseItem)
							}
						}
					}
					if !waited[it.ID] || left > 1 {
						t.Errorf("%s: a join waits until all but one of %v merge; waited=%v, %d left", it.ID, it.WaitsFor, waited[it.ID], left)
					}
					continue
				case it.Unsure:
					if got.baseItem != it.StackedOn && got.base != f.BaseBranch {
						t.Errorf("%s: stacked on %s or on %s, got %s/%s", it.ID, it.StackedOn, f.BaseBranch, got.base, got.baseItem)
					}
					continue
				}
				want := 0
				for _, w := range it.WaitsFor {
					want = max(want, mergeStep[w])
				}
				if got.step != want || waited[it.ID] != (len(it.WaitsFor) > 0) {
					t.Errorf("%s: starts after %v merge (step %d), got step %d, waited=%v (%s)", it.ID, it.WaitsFor, want, got.step, waited[it.ID], it.Line)
				}
				if it.StackedOn != "" && (got.baseItem != it.StackedOn || got.base != "b-"+it.StackedOn) {
					t.Errorf("%s: stacked on %s, got %s/%s (%s)", it.ID, it.StackedOn, got.base, got.baseItem, it.Line)
				}
				if it.On != "" && (got.base != it.On || got.baseItem != "") {
					t.Errorf("%s: on %s, got %s/%s (%s)", it.ID, it.On, got.base, got.baseItem, it.Line)
				}
			}
		})
	}
}

// bts #40: a confirmation keeps the delivery shape the user was shown, and
// the shape is a record, not part of the fingerprint: a later depth change
// alters the shape without making the plan pending.
func TestConfirmKeepsTheDeliveryItWasShown(t *testing.T) {
	dir, f, _ := deliveryPlan{items: 3, deps: map[int][]int{1: {0}, 2: {1}}}.build(t)
	shown := Delivery(f).Lines
	n, err := Confirm(dir, "go")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, ConfirmedDir, itoa(n), DeliveryFile))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"); !reflect.DeepEqual(got, shown) {
		t.Fatalf("%s holds the lines shown:\n got %q\nwant %q", DeliveryFile, got, shown)
	}
	if err := SetMaxStack(dir, 3); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if p := Pending(dir, f); len(p) > 0 {
		t.Errorf("a depth change makes nothing pending, got %v", p)
	}
	if now := Delivery(f).Lines; reflect.DeepEqual(now, shown) {
		t.Errorf("at depth 3 the shape changes: %q", now)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, ConfirmedDir, itoa(n), DeliveryFile)); string(after) != string(b) {
		t.Error("the record keeps what the confirmation was shown")
	}
}
