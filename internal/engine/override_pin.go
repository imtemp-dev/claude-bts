package engine

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// PinRefusal says why no override of a gate granted now could get its
// marker past it, and what would.
type PinRefusal struct {
	Reason string // a clause: what stops an override from applying
	Remedy string // a sentence: what to do instead
}

func (r *PinRefusal) Error() string { return r.Reason + ".\n" + r.Remedy }

// OverridePin is OverridePinFor the gate's subject now (SubjectOf).
func OverridePin(root, recipeID, gate string) (GateSubject, error) {
	return OverridePinFor(root, recipeID, gate, SubjectOf(root, recipeID, gate))
}

// OverridePinFor returns s, the subject of gate, as what an override
// granted now must be pinned to, or a *PinRefusal when no override granted
// now could get the marker past the gate: the gate has nothing to judge
// yet, its round recorded no revision a pin can match, the document
// changed since the round read it, or rule 3 blocks DONE on that document
// whatever is granted (a gate about the verify round blocks before rule 3
// is checked).
//
// `bts recipe override grant` refuses on the same answer, and the stop
// hook's block, given the subject the gate was judged with, says why in
// place of naming a grant command it would refuse.  Grant can still refuse
// what the block names for reasons outside the gate's state: a --doc that
// does not resolve to the file the round read.
//
// The rule-3 refusal looks only at the document the gate judges, so a
// grant on draft.md's round is not refused while another document awaits
// its re-verify: that round stands, and the grant applies once the other
// is verified.  A log with no draft.md round is judged on its last round
// of any document, so there the other document's re-verify becomes the
// round the gate judges, and the grant goes stale.
func OverridePinFor(root, recipeID, gate string, s GateSubject) (GateSubject, error) {
	if s.None {
		remedy := "Run /bts-verify first."
		if GatePinsCode(gate) {
			remedy = "An override that is not pinned would keep applying after the code changes."
		}
		return s, &PinRefusal{Reason: s.Why, Remedy: remedy}
	}
	if GatePinsCode(gate) {
		return s, nil
	}
	if GateReadsSpecFile(gate) {
		if s.Rev == "" {
			return s, &PinRefusal{
				Reason: s.Doc + " cannot be read, so no override can be pinned to it",
				Remedy: "Write the spec, then grant on it.",
			}
		}
		return s, nil
	}
	if s.Rev == "" {
		what := "no document or revision"
		if s.Doc != "" {
			what = "no revision of " + s.Doc + ", and the file cannot be read"
		}
		return s, &PinRefusal{
			Reason: "the verify round it judges recorded " + what + ", so no pinned override can apply",
			Remedy: fmt.Sprintf("Record the round again with `bts recipe log %s --from-verification "+
				".bts/specs/recipes/%s/verification.md --doc <doc-path>`.", recipeID, recipeID),
		}
	}
	if s.Doc == "" {
		return s, nil
	}
	if h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, recipeID), s.Doc)); err == nil && ok && h != s.Rev {
		return s, &PinRefusal{
			Reason: s.Doc + " changed since the verify round the gate judges read it, so an override granted on the text now " +
				"would not apply until a verify round reads that text",
			Remedy: "Restore the text the round read, or run a full verify round on the current text and grant on its findings.",
		}
	}
	// Fail open on a read error, as rule 3 itself does.
	if dirty, err := state.DirtyVerifiedDocs(root, recipeID); err == nil && slices.Contains(dirty, s.Doc) {
		return s, &PinRefusal{
			Reason: state.DescribeDirty(root, recipeID, []string{s.Doc}) +
				", and rule 3 blocks DONE until it is verified again whatever is granted, " +
				"so an override granted now would apply to findings nobody has weighed",
			Remedy: "Run a full verify round on the current text, then grant on its findings.",
		}
	}
	return s, nil
}
