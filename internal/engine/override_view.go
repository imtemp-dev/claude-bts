package engine

import "github.com/imtemp-dev/claude-bts/internal/state"

// OverrideView sorts a recipe's standing overrides (the newest record per
// gate and document, revocations removed) by what each one means now.
// `bts recipe status`, `bts doctor`, `bts stats`, `bts recipe override list`
// and the feature store's manifest read it, so they agree with the stop
// hook about which overrides a gate would apply.
type OverrideView struct {
	// InForce are the overrides a completion gate would apply now: pinned
	// to the document or code as it is (state.LiveOverrides).
	InForce []state.OverrideRecord
	// Stale were granted on a revision the document or code no longer
	// has, so no gate applies them unless they are granted again.
	Stale []state.OverrideRecord
	// Inapplicable are overrides of a gate no completion marker of the
	// recipe's type checks (GateUncheckedWhy), or of one that takes no
	// override, whatever revision they are pinned to.  `bts recipe override
	// grant` refuses them now (issue #176); these were granted before that,
	// or written by hand, and the recipe's own completion gates never read
	// them.  (The stop hook picks a handler by the marker's text, so a
	// session that prints another type's marker would: issue #180.)
	Inapplicable []state.OverrideRecord
}

// RecipeOverrides reads a recipe's override ledger into an OverrideView.
// A missing ledger is an empty view.
func RecipeOverrides(root string, r *state.RecipeState) (OverrideView, error) {
	records, err := state.ReadOverrides(root, r.ID)
	if err != nil || len(records) == 0 {
		return OverrideView{}, err
	}
	live := map[string]bool{}
	for _, rec := range state.LiveOverrides(records, state.CurrentDocHashes(root, r.ID, records)) {
		live[rec.Gate+"\x00"+rec.Doc] = true
	}
	var v OverrideView
	for _, rec := range state.LiveOverrides(records, nil) {
		switch {
		case !IsOverridableGate(rec.Gate) || !GateAppliesTo(rec.Gate, r.Type):
			v.Inapplicable = append(v.Inapplicable, rec)
		case live[rec.Gate+"\x00"+rec.Doc]:
			v.InForce = append(v.InForce, rec)
		default:
			v.Stale = append(v.Stale, rec)
		}
	}
	return v, nil
}
