package engine

import (
	"fmt"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// OverrideView sorts a recipe's overrides by what each one means now.
// `bts recipe status`, `bts doctor`, `bts stats`, `bts recipe override list`,
// the feature store's manifest and the hooks' next-step hint read it, so
// they agree with the stop hook about which overrides a gate would apply,
// and keep the ones a gate did apply after the recipe has moved past it.
type OverrideView struct {
	// InForce are the overrides a completion gate the recipe has still to
	// pass would apply now: the stop hook's answer for what the gate
	// judges (OverrideJudge.Verdict, GateSubject).
	InForce []state.OverrideRecord
	// Stale are the rest of the grants a gate ahead reads: granted on
	// another revision or another document than the one the gate judges,
	// a code gate's carrying no code fingerprint, or before the gate has
	// anything to judge, so no gate applies them unless they are granted
	// again.  Each says why.
	Stale []StaleOverride
	// Inapplicable are overrides of a gate no completion marker of the
	// recipe's type checks (GateUncheckedWhy), or of one that takes no
	// override, whatever revision they are pinned to.  `bts recipe
	// override grant` refuses them now (issue #176); these were granted
	// before that, or written by hand, and the recipe's own completion
	// gates never read them.  (The stop hook picks a handler by the
	// marker's text, so a session that prints another type's marker
	// would: issue #180.  One a marker recorded applying is in Passed.)
	Inapplicable []state.OverrideRecord
	// Cancelled are a cancelled recipe's standing grants that no marker
	// passed under: nothing reads them again.
	Cancelled []state.OverrideRecord
	// Passed are the overrides the recipe passed a completion marker
	// under, for each marker it is past (a cancelled recipe: was past
	// when it was cancelled).  An override of a gate whose markers the
	// recipe is past is history: it is here when a marker passed under
	// it, and in none of the lists above.  Edits and revocations after the
	// marker do not change this (issue #174).
	Passed []PassedOverride
}

// StaleOverride is a grant a gate ahead reads but would not apply, with
// why (OverrideJudge.Verdict).
type StaleOverride struct {
	state.OverrideRecord
	Why string
	// Revivable is set when the grant does not apply only because the
	// round's document is no longer the text the round read, and applies
	// again once that text is back (OverrideJudge.Verdict).
	Revivable bool
}

// Explanation is why the grant does not apply, as the reports print it:
// Why, and for a revivable grant, that it applies again with the round's
// text back.
func (s StaleOverride) Explanation() string {
	if s.Revivable {
		return s.Why + "; it applies again once the text the round read is back"
	}
	return s.Why
}

// PassedOverride is an override on the record of a completion marker the
// recipe passed.
type PassedOverride struct {
	state.OverrideRecord
	// Marker is the completion marker it was granted for, which the
	// recipe passed.
	Marker string
	// Recorded is true when the Stop hook recorded applying it at Marker.
	// When false, the marker passed before the hook recorded what it
	// applied, and this was granted before the marker: whether a gate
	// applied it is not known.
	Recorded bool
	// Forced is true when the recipe moved past Marker without its gate:
	// its phase was set on the command line (`bts recipe log --phase`) or
	// by `bts recipe reconcile`.
	Forced bool
	// Index is its position in the override ledger, or -1 when the
	// ledger no longer holds the record the hook applied.
	Index int
}

// How says how the recipe's record knows of the override, for a report.
func (p PassedOverride) How() string {
	label := MarkerLabel(p.Marker)
	switch {
	case p.Recorded:
		return "passed " + label + " under it"
	case p.Forced:
		return "granted before the recipe moved past " + label + " without its gate"
	}
	return "granted before " + label + "; whether it was applied was not recorded"
}

// StandsIn says how an override stands in for gate's step, for a reader
// that would otherwise report the step's record missing (doctor, `bts
// recipe log --phase`): "in force" when the stop hook would apply one at
// the gate's marker now, or how the recipe passed a marker under one
// (PassedOverride.How).  "" when none does.  The completion gates accept
// the override in place of the step, so the reader then agrees with them
// (issue #186).  A marker the recipe was moved past on the command line
// (Forced) counts for nothing: no gate accepted anything there, and the
// grants that stood then are taken with no check that they still applied.
func (v OverrideView) StandsIn(gate string) string {
	for _, p := range v.Passed {
		if p.Gate == gate && !p.Forced {
			return p.How()
		}
	}
	for _, r := range v.InForce {
		if r.Gate == gate {
			return "in force"
		}
	}
	return ""
}

// PassedUnder returns the override of gate that a marker the recipe passed
// was passed under, if there is one.
func (v OverrideView) PassedUnder(gate string) (PassedOverride, bool) {
	for _, p := range v.Passed {
		if p.Gate == gate {
			return p, true
		}
	}
	return PassedOverride{}, false
}

// RecipeOverrides reads a recipe's override ledger, and the record of the
// completion markers it has passed, into an OverrideView.  A missing
// ledger is an empty view, but for what the markers recorded.
func RecipeOverrides(root string, r *state.RecipeState) (OverrideView, error) {
	records, err := state.ReadOverrides(root, r.ID)
	if err != nil {
		return OverrideView{}, err
	}
	entries, _ := state.ReadChangelog(root, r.ID)
	// A cancelled recipe keeps what it passed before it was cancelled.
	at := *r
	cancelled := r.Phase == "cancelled"
	if cancelled {
		at.Phase = phaseBeforeCancel(entries)
	}
	v := OverrideView{Passed: passedOverrides(&at, records, entries)}
	inPassed := map[int]bool{}
	for _, p := range v.Passed {
		if p.Index >= 0 {
			inPassed[p.Index] = true
		}
	}
	var open []int
	for _, i := range state.StandingOverrides(records) {
		rec := records[i]
		applies := IsOverridableGate(rec.Gate) && GateAppliesTo(rec.Gate, r.Type)
		past := GatePassed(rec.Gate, &at)
		switch {
		case inPassed[i] && (past || !applies || cancelled):
			// History: a marker passed under it, and no gate ahead reads it.
		case !applies:
			v.Inapplicable = append(v.Inapplicable, rec)
		case cancelled:
			v.Cancelled = append(v.Cancelled, rec)
		case past:
			// The recipe is past every marker that checks the gate, and
			// none passed under this grant.
		default:
			open = append(open, i)
		}
	}
	// Only the overrides a gate has still to read are matched with what
	// the gate judges, by the stop hook's own rule (OverrideJudge.Verdict); for a
	// fix recipe the code's fingerprint is a walk of the whole tree, so it
	// is taken once.
	judge := NewOverrideJudge(root, r.ID)
	for _, i := range open {
		if ok, why, revivable := judge.Verdict(records, i); ok {
			v.InForce = append(v.InForce, records[i])
		} else {
			v.Stale = append(v.Stale, StaleOverride{OverrideRecord: records[i], Why: why, Revivable: revivable})
		}
	}
	return v, nil
}

// phaseChange reads a phase entry's "<from> → <to>"; from is "" for a new
// recipe.
func phaseChange(e state.ChangelogEntry) (from, to string, ok bool) {
	if e.Action != "phase" {
		return "", "", false
	}
	from, to, ok = strings.Cut(e.Result, " → ")
	if from == "(new)" {
		from = ""
	}
	return from, to, ok
}

// phaseBeforeCancel is the phase a cancelled recipe was cancelled from:
// the last phase change's origin when it is the cancel, else (a cancel
// written by a build before `bts recipe cancel` logged one, v0.21.0, or by
// an edit to recipe.json) the phase the last change moved it to.  "" when
// the changelog has no phase change.
func phaseBeforeCancel(entries []state.ChangelogEntry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		from, to, ok := phaseChange(entries[i])
		if !ok {
			continue
		}
		if to == "cancelled" {
			return from
		}
		return to
	}
	return ""
}

// PhaseBeforeCancel is the phase a cancelled recipe was cancelled in, from
// its changelog, or "" when the changelog does not say.
func PhaseBeforeCancel(root, recipeID string) string {
	entries, _ := state.ReadChangelog(root, recipeID)
	return phaseBeforeCancel(entries)
}

// DoneMovedPast says how a recipe moved past DONE without its gate: the
// phase change that did it, and whether it was set on the command line
// (`bts recipe log --phase ... --force`) or by `bts recipe reconcile`.  ""
// when DONE's gate passed it, when it has not passed DONE, or when the
// changelog does not say.  The override view marks the grants that stood
// then as Forced; this says it with no grant at all.  Its readers, `bts
// recipe status`, doctor, `bts stats --outcomes`, the feature manifest's
// moved_past_done (feature.Sync) and the stop hook (markerRefused, and its
// path with no active recipe), read a cancelled recipe as one that has
// passed nothing.
func DoneMovedPast(root string, r *state.RecipeState) string {
	how, _ := doneMovedPast(root, r)
	return how
}

// DoneWayBack is the command that puts a recipe moved past DONE without
// its gate back into the spec-loop phase the move left, when the recipe
// sits in finalize: the stop hook and `bts recipe finish` decide a marker
// only for an active recipe, and finalize is not active, so DONE reaches
// the recipe only once it is back in its loop.  "" when the recipe is not
// in finalize or was not moved past DONE (DoneMovedPast).  In an implement
// phase the recipe is active and DONE reaches it where it is.
func DoneWayBack(root string, r *state.RecipeState) string {
	if r.Phase != "finalize" {
		return ""
	}
	how, from := doneMovedPast(root, r)
	if how == "" {
		return ""
	}
	if from == "" {
		// Cancelled before any phase change the changelog records.
		from = "<the spec-loop phase its work reached>"
	}
	return fmt.Sprintf("bts recipe log %s --phase %s", r.ID, from)
}

// doneMovedPast is DoneMovedPast with the spec-loop phase the move left
// (the phase a recipe was cancelled in, for a move out of cancelled).
func doneMovedPast(root string, r *state.RecipeState) (how, from string) {
	passed := false
	for _, m := range RecipeMarkers(r.Type) {
		passed = passed || (m == MarkerDone || m == MarkerBuildDone) && MarkerPassed(m, r.Phase)
	}
	if !passed {
		return "", ""
	}
	entries, _ := state.ReadChangelog(root, r.ID)
	i, e := markerEntry(entries, "finalize")
	if e == nil {
		return "", ""
	}
	from, _, _ = phaseChange(*e)
	if from == "cancelled" {
		from = phaseBeforeCancel(entries[:i])
	}
	switch {
	case e.Via == state.PhaseViaCLI:
		return e.Result + ", set on the command line", from
	case reconciled(entries, i):
		return e.Result + ", by bts recipe reconcile, which runs no gate", from
	}
	return "", ""
}

// markerEntry is the phase change by which the recipe passed the
// markers leading to phase: for finalize (DONE), the last pass of DONE's
// gate, or the last move out of the spec loop into a phase past it, since
// the recipe may have moved on and been set back into finalize by hand;
// for complete, the last one into complete.  nil when the changelog has
// none.  DONE's gate can pass a recipe already moved past the spec loop on
// the command line (the stop hook decides a marker by its text), so a move
// into finalize the gate wrote is the marker's wherever it started.  A
// move out of cancelled is read as a move out of the phase the recipe was
// cancelled in, so a recipe cancelled in its spec loop and moved into
// implement on the command line reads as moved past DONE.
func markerEntry(entries []state.ChangelogEntry, phase string) (int, *state.ChangelogEntry) {
	for i := len(entries) - 1; i >= 0; i-- {
		from, to, ok := phaseChange(entries[i])
		if !ok {
			continue
		}
		if phase == "finalize" && to == "finalize" && entries[i].Via == state.PhaseViaGate {
			return i, &entries[i]
		}
		if from == "cancelled" {
			from = phaseBeforeCancel(entries[:i])
		}
		if phase == "complete" && to == "complete" ||
			phase == "finalize" && state.Rule3Applies(from) && !state.Rule3Applies(to) && to != "cancelled" {
			return i, &entries[i]
		}
	}
	return -1, nil
}

// markerPhase is the phase a completion marker moves a recipe to, which
// the Stop hook's phase change into records the marker on.
func markerPhase(marker string) string {
	if marker == MarkerDone || marker == MarkerBuildDone {
		return "finalize"
	}
	return "complete"
}

// passedOverrides reads, for each completion marker the recipe is past,
// the overrides it passed under, from the phase change that passed it
// (markerEntry).  Where that entry carries what the hook recorded, those
// are the ones.  Where it carries none (an entry written before the hook
// recorded it, or a phase set without the gate), they are the grants that
// stood when it was written, of a gate that marker checks; with no entry
// at all, the grants that stand.
func passedOverrides(r *state.RecipeState, records []state.OverrideRecord, entries []state.ChangelogEntry) []PassedOverride {
	var phases []string
	for _, m := range RecipeMarkers(r.Type) {
		if p := markerPhase(m); MarkerPassed(m, r.Phase) && (len(phases) == 0 || phases[len(phases)-1] != p) {
			phases = append(phases, p)
		}
	}
	var out []PassedOverride
	for _, phase := range phases {
		i, entry := markerEntry(entries, phase)
		if entry != nil && entry.Passed != nil {
			out = append(out, recordedOverrides(records, entry)...)
			continue
		}
		forced := entry != nil && (entry.Via == state.PhaseViaCLI || reconciled(entries, i))
		out = append(out, unrecordedOverrides(r, records, phase, entry, forced)...)
	}
	return out
}

// reconciled reports whether the phase change at i was made by `bts recipe
// reconcile`, which writes it with no via and then a finalize entry saying
// it reconciled.  Reconcile checks the verify log, not the gates, so no
// gate read an override.
func reconciled(entries []state.ChangelogEntry, i int) bool {
	return entries[i].Via == "" && i+1 < len(entries) &&
		entries[i+1].Action == "finalize" && strings.HasPrefix(entries[i+1].Result, "reconciled from")
}

// recordedOverrides are the overrides the hook recorded applying when it
// wrote entry, each matched to its ledger record: the newest grant of
// that gate, document and revision made no later than the entry, or the
// newest one at all when the clocks disagree.
func recordedOverrides(records []state.OverrideRecord, entry *state.ChangelogEntry) []PassedOverride {
	var out []PassedOverride
	for _, ref := range entry.Passed.Overrides {
		p := PassedOverride{
			OverrideRecord: state.OverrideRecord{Gate: ref.Gate, Doc: ref.Doc, DocHash: ref.DocHash},
			Marker:         entry.Passed.Marker,
			Recorded:       true,
			Index:          -1,
		}
		for i := len(records) - 1; i >= 0; i-- {
			g := records[i]
			if g.Revoked || g.Gate != ref.Gate || g.Doc != ref.Doc || g.DocHash != ref.DocHash {
				continue
			}
			if p.Index < 0 {
				p.Index = i
			}
			if !laterThan(g.Timestamp, entry.Timestamp) {
				p.Index = i
				break
			}
		}
		if p.Index >= 0 {
			p.OverrideRecord = records[p.Index]
		}
		out = append(out, p)
	}
	return out
}

// unrecordedOverrides are the grants that stood when the recipe moved
// into phase, of a gate a marker leading there checks for its type, for
// an entry that records nothing; with no entry, the grants that stand.
func unrecordedOverrides(r *state.RecipeState, records []state.OverrideRecord, phase string, entry *state.ChangelogEntry, forced bool) []PassedOverride {
	var before []state.OverrideRecord
	var at []int
	for i, rec := range records {
		if entry == nil || !laterThan(rec.Timestamp, entry.Timestamp) {
			before, at = append(before, rec), append(at, i)
		}
	}
	var out []PassedOverride
	for _, j := range state.StandingOverrides(before) {
		rec := before[j]
		if !IsOverridableGate(rec.Gate) {
			continue
		}
		for _, m := range GateMarkersFor(rec.Gate, r.Type) {
			if markerPhase(m) == phase && MarkerPassed(m, r.Phase) {
				out = append(out, PassedOverride{OverrideRecord: rec, Marker: m, Forced: forced, Index: at[j]})
				break
			}
		}
	}
	return out
}

// laterThan reports whether timestamp a is after b.  An unreadable one is
// not: a record whose time cannot be read is not held out of the history.
func laterThan(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	return errA == nil && errB == nil && ta.After(tb)
}
