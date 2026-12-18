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
	if oi == nil || oi.Dispatch == "" || oi.Merged != nil || is.Attempts > oi.StartAttempts || startReleased(oi, is) {
		return false
	}
	at, err := time.Parse(time.RFC3339, oi.At)
	return err == nil && time.Since(at) < startGrace
}

// startReleased reports whether the user released the item's latest
// worker start before it claimed (bts #232).  Once that worker claims
// after all, the release no longer applies.
func startReleased(oi *OrcaItem, is *ItemStatus) bool {
	return oi != nil && oi.Released != nil && oi.Released.Dispatch == oi.Dispatch && is.Attempts <= oi.StartAttempts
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
	note           string // nothing starts: why, for a worker started earlier
}

// orcaStarts decides, in start order, what a dispatch starts: the items
// ready with no worker, and the claimable ones whose restart is not
// pending, each on its base or waiting for it; past max_active, the rest
// are queued.  A worker started earlier that has not claimed its item gets
// a note instead.
func orcaStarts(dir string, f *Feature, s *Status, plan []PlanItem, ready map[string]bool) []orcaStart {
	var starts []orcaStart
	held := inFlight(f, s)
	// A one-pull-request feature works its items one at a time on one
	// branch (bts #322), whatever max_active says.
	limit := f.MaxActive
	if f.SinglePR() {
		limit = 1
	}
	free := limit - len(held)
	var starting []string // what this pass starts, holding slots after it
	slots := func() string {
		var parts []string
		if len(held) > 0 {
			parts = append(parts, "in flight: "+strings.Join(held, ", "))
		}
		if len(starting) > 0 {
			parts = append(parts, "starting: "+strings.Join(starting, ", "))
		}
		if f.SinglePR() {
			return fmt.Sprintf("queued: the feature delivers as one pull request, so its items go one at a time (%s)", strings.Join(parts, "; "))
		}
		return fmt.Sprintf("queued: %d of %d slots in use (%s)", f.MaxActive-free, f.MaxActive, strings.Join(parts, "; "))
	}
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
		case oi == nil && f.SinglePR():
			// Nothing stacks: every item is on the feature's branch from
			// the base branch.
			c = orcaStart{p: p, verb: "started", base: f.BaseBranch}
		case oi == nil:
			base, baseItem, wait := chooseBase(dir, f, p, s)
			c = orcaStart{p: p, verb: "started", base: base, baseItem: baseItem, wait: wait}
		case is.State == StateClaimable && !startPending(oi, is) || startReleased(oi, is):
			// Its last attempt was released or cancelled, or the user
			// released a start that never claimed (bts #232): a new worker
			// starts on the base the item was given, or on the base branch
			// once the item it was stacked on reached it (bts #141).
			base, baseItem := oi.Base, oi.BaseItem
			if baseItem != "" && reachedBase(f, baseItem) {
				base, baseItem = f.BaseBranch, ""
			}
			c = orcaStart{p: p, verb: "restarted", base: base, baseItem: baseItem}
		case oi.Dispatch != "" && is.Attempts <= oi.StartAttempts:
			// A worker bts started has not claimed the item: say so rather
			// than nothing, since dispatch starts no other.
			if startPending(oi, is) {
				if is.State == StateClaimable {
					hold := ""
					if f.MaxActive > 0 {
						hold = "; it holds its slot meanwhile"
					}
					starts = append(starts, orcaStart{p: p, note: fmt.Sprintf(
						"restart pending: worker %s, started %s ago, has not claimed it yet; dispatch restarts it again after %d minutes, or sooner on the user's word: stop it (orca orchestration worker-stop --dispatch %s), then bts feature item release %s %s --answer \"<their words>\"%s",
						oi.Dispatch, startAge(oi), int(startGrace.Minutes()), oi.Dispatch, f.ID, p.ID, hold)})
				}
				continue
			}
			if is.State == StatePlanned {
				// Nobody cancelled or released it, so dispatch does not
				// start another worker on its own; the user's release of
				// the start does (bts #232).
				hold := ""
				if f.MaxActive > 0 {
					hold = " and holds no slot"
				}
				starts = append(starts, orcaStart{p: p, note: fmt.Sprintf(
					"worker %s, started %s ago, has not claimed it in %d minutes%s: read it (orca orchestration worker-read --dispatch %s) "+
						"and message it (orca orchestration send --to dispatch:%s); or, on the user's word, stop it (orca orchestration worker-stop --dispatch %s) "+
						"and release the start (bts feature item release %s %s --answer \"<their words>\"), and the next dispatch starts a new worker",
					oi.Dispatch, startAge(oi), int(startGrace.Minutes()), hold, oi.Dispatch, oi.Dispatch, oi.Dispatch, f.ID, p.ID)})
			}
			continue
		default:
			continue
		}
		if c.wait == "" && limit > 0 {
			if free <= 0 {
				c.queued = slots()
			} else {
				free--
				starting = append(starting, p.ID)
			}
		}
		starts = append(starts, c)
	}
	return starts
}

// MarkQueued adds what Orca dispatch would say to the feature's status: the
// max_active limit and the items in flight, and on each ready item why it
// waits, queued or for a worker that has not claimed it.  It does nothing
// for a feature on Multica, whose dispatch does not apply the limit, nor
// for one with no limit and no Orca workers.  It reads the feature as the
// last dispatch left it: a merge or a hand-started item it has not seen yet
// can change what the next one starts.
func MarkQueued(dir string, f *Feature, s *Status) error {
	if OnMultica(f) || (f.MaxActive == 0 && f.Orca == nil) {
		return nil
	}
	if f.MaxActive > 0 {
		s.MaxActive = f.MaxActive
		s.InFlight = inFlight(f, s)
	}
	if f.Closed != nil || s.Confirmation == 0 {
		return nil
	}
	snap, err := ReadConfirmed(dir, f)
	if err != nil || snap == nil {
		return err
	}
	for _, c := range orcaStarts(dir, f, s, snap.Plan, readyIn(s, snap.Plan)) {
		switch {
		case c.queued != "":
			s.item(c.p.ID).Waits = c.queued
		case c.note != "":
			s.item(c.p.ID).Waits = c.note
		}
	}
	return nil
}

// OnMultica reports whether the feature runs on Multica, whose dispatch
// starts every ready item whatever max_active says: items were dispatched
// there, which is what makes dispatch --via orca refuse it.
func OnMultica(f *Feature) bool {
	return f.Multica != nil && len(f.Multica.Items) > 0
}

// startAge is how long ago the item's latest worker started, in minutes.
func startAge(oi *OrcaItem) string {
	at, err := time.Parse(time.RFC3339, oi.At)
	if err != nil {
		return "an unknown time"
	}
	return fmt.Sprintf("%d minutes", int(time.Since(at).Minutes()))
}

// readyIn is the plan's items ready to start, as Next decides: planned or
// claimable, with every dependency done or skipped.
func readyIn(s *Status, plan []PlanItem) map[string]bool {
	ready := map[string]bool{}
	for _, p := range plan {
		is := s.item(p.ID)
		if is != nil && (is.State == StatePlanned || is.State == StateClaimable) && len(s.unmetDeps(p)) == 0 {
			ready[p.ID] = true
		}
	}
	return ready
}
