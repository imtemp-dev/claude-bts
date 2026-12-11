package engine

import (
	"fmt"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// CheckFinalIsVerifiedDraft is gate final_is_verified_draft at a spec
// recipe's DONE: final.md is the text the spec's last verify round read,
// differing from it at most under '## Known Uncertainties', where the
// deferred findings and a stopped loop's open ones go (issue #194).  DONE
// certifies final.md, the document /bts-implement builds from and the
// user confirms, and no gate read it: DONE passed with a final.md written
// from other text, or with none.  round is the spec's last verify round.
//
// It returns "" when the gate is met, and when the round recorded no
// revision: a legacy log, which rule 3 does not hold either.  A document
// the round read that is gone is rule 3's to report (issue #199), and
// that gate runs first.
func CheckFinalIsVerifiedDraft(root, recipeID string, round *state.VerifyLogEntry) string {
	if round == nil || round.DocHash == "" {
		return ""
	}
	s := RoundSubject(root, recipeID, round)
	doc := s.Doc
	if doc == "" {
		doc = "draft.md"
	}
	from := doc
	if s.Path != "" {
		from = s.Path
	}
	switch finalState(root, recipeID, s) {
	case FinalMissing:
		return fmt.Sprintf("final.md is missing.  DONE certifies final.md as the text verify round %d read in %s: "+
			"copy %s to final.md, as the Finalize step's first step says (a stopped loop's order writes it with the open findings under "+
			"'## Known Uncertainties'), then output the DONE marker.", round.Iteration, doc, from)
	case FinalDiffers:
		return fmt.Sprintf("final.md differs from %s outside its '## Known Uncertainties', so it is not the text verify round %d read, "+
			"which DONE certifies.  Copy %s to final.md again, keeping in final.md only its Known Uncertainties entries, "+
			"then output the DONE marker.  A change final.md needs goes into %s first, and a verify round reads it.",
			doc, round.Iteration, from, doc)
	}
	return ""
}
