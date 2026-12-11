package feature

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// bts #147: Orca dispatch started every ready item at once, and on one
// machine they share devices, databases, CPU and disk.  A feature's
// max_active caps the items in flight; dispatch queues the rest, by stage
// and then plan order, and a later dispatch starts them as slots free.

// startGrace is how long a worker bts started may go without claiming its
// item before its start stops holding a slot and stops keeping a restart
// from being made again: a worker that died before claiming would hold
// the slot for good otherwise.
const startGrace = 30 * time.Minute

// SetMaxActive sets how many items Orca dispatch keeps in flight at once;
// 0 removes the limit.  It is a setting, not part of the plan, so it needs
// no confirmation.
func SetMaxActive(dir string, n int) error {
	if n < 0 {
		return fmt.Errorf("max active must be 0 (no limit) or more, not %d", n)
	}
	_, err := Mutate(dir, "max-active", func(f *Feature) (string, error) {
		if f.MaxActive == n {
			return "", ErrNoChange
		}
		f.MaxActive = n
		if n == 0 {
			return "max active: no limit", nil
		}
		return fmt.Sprintf("max active: %d", n), nil
	})
	return err
}

// startPending reports whether bts started a worker for the item that has
// not claimed it yet (no attempt since the start), within startGrace.
func startPending(oi *OrcaItem, is *ItemStatus) bool {
	if oi == nil || oi.Dispatch == "" || oi.Merged != nil || is.Attempts > oi.StartAttempts {
		return false
	}
	at, err := time.Parse(time.RFC3339, oi.At)
	return err != nil || time.Since(at) < startGrace
}

// inFlight lists, in the status's order, the items whose work holds one of
// the feature's max_active slots: an open attempt (a fix-forward on a done
// item and a hand-started item included), or a worker bts started that has
// not claimed yet.  A done item waiting for its merge holds none.
func inFlight(f *Feature, s *Status) []string {
	var out []string
	for _, is := range s.Items {
		if is.State == StateSkipped || is.State == StateDeferred {
			continue
		}
		var oi *OrcaItem
		if f.Orca != nil {
			oi = f.Orca.Items[is.ID]
		}
		if (is.latest != nil && is.latest.Open()) || startPending(oi, is) {
			out = append(out, is.ID)
		}
	}
	return out
}

// startOrder is the plan in the order dispatch starts it: by stage, then
// plan order.  The plan's order is the order items were added in.
func startOrder(plan []PlanItem) []PlanItem {
	out := append([]PlanItem(nil), plan...)
	st, err := stages(plan)
	if err != nil {
		return out
	}
	sort.SliceStable(out, func(i, j int) bool { return st[out[i].ID] < st[out[j].ID] })
	return out
}

// orcaStart is a ready item Orca dispatch would start or restart, on the
// base it would get, or why it waits.
type orcaStart struct {
	p              PlanItem
	verb           string // started or restarted
	base, baseItem string
	wait           string // chooseBase: it waits for its base
	queued         string // max_active: it waits for a slot
}

// orcaStarts decides, in start order, what a dispatch starts: the items
// ready with no worker, and the claimable ones whose restart is not
// pending, each on its base or waiting for it; past max_active, the rest
// are queued.
func orcaStarts(dir string, f *Feature, s *Status, plan []PlanItem, ready map[string]bool) []orcaStart {
	var starts []orcaStart
	held := inFlight(f, s)
	free := f.MaxActive - len(held)
	for _, p := range startOrder(plan) {
		is := s.item(p.ID)
		if is == nil || is.Removed || !ready[p.ID] {
			continue
		}
		var oi *OrcaItem
		if f.Orca != nil {
			oi = f.Orca.Items[p.ID]
		}
		var c orcaStart
		switch {
		case oi == nil:
			base, baseItem, wait := chooseBase(dir, f, p, s)
			c = orcaStart{p: p, verb: "started", base: base, baseItem: baseItem, wait: wait}
		case is.State == StateClaimable && !startPending(oi, is):
			// Its last attempt was released or cancelled: a new worker
			// starts on the base the item was given, or on the base branch
			// once the item it was stacked on reached it (bts #141).
			base, baseItem := oi.Base, oi.BaseItem
			if baseItem != "" && reachedBase(f, baseItem) {
				base, baseItem = f.BaseBranch, ""
			}
			c = orcaStart{p: p, verb: "restarted", base: base, baseItem: baseItem}
		default:
			continue
		}
		if c.wait == "" && f.MaxActive > 0 {
			if free <= 0 {
				c.queued = fmt.Sprintf("queued: %d of %d slots in use (%s)", f.MaxActive-free, f.MaxActive, strings.Join(held, ", "))
			} else {
				free--
				held = append(held, p.ID)
			}
		}
		starts = append(starts, c)
	}
	return starts
}

// MarkQueued adds what the feature's max_active does to its status: the
// limit, the items in flight, and on each ready item that a dispatch would
// queue, why it waits.  It does nothing for a feature with no limit.
func MarkQueued(dir string, f *Feature, s *Status) error {
	if f.MaxActive == 0 {
		return nil
	}
	s.MaxActive = f.MaxActive
	s.InFlight = inFlight(f, s)
	snap, err := ReadConfirmed(dir, f)
	if err != nil || snap == nil {
		return err
	}
	ready, _, err := Next(dir, f)
	if err != nil {
		return err
	}
	isReady := map[string]bool{}
	for _, r := range ready {
		isReady[r.ID] = true
	}
	starts := orcaStarts(dir, f, s, snap.Plan, isReady)
	for _, c := range starts {
		if c.queued != "" {
			s.item(c.p.ID).Waits = c.queued
		}
	}
	return nil
}
