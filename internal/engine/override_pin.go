package engine

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// PinRefusal says why no override of a gate granted now could get its
// marker past it, and what would.
type PinRefusal struct {
	Reason string // a clause: what stops an override from applying
	Remedy string // a sentence: what to do instead
}

func (r *PinRefusal) Error() string { return r.Reason + ".\n" + r.Remedy }

// RoundTextRestorable reports whether putting back the text a verify round
// read, the round's subject s, is a way out: the round's revision is the
// one rule 3 counts as verified (state.VerifiedRevision), so that text
// passes rule 3 as well as the override pin.  A delta round on edited
// text read a revision no full pass verified; with that text back, rule
// 3 still blocks and only a full round clears it.
func RoundTextRestorable(root, recipeID string, s GateSubject) bool {
	if s.Doc == "" || s.Rev == "" {
		return false
	}
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		return false
	}
	return state.VerifiedRevision(root, recipeID, entries, s.Doc) == s.Rev
}

// RestoreCommand is the command, run from the project root, that puts
// back the text a verify round read, the round's subject s, when the
// local verify snapshot holds that text, else "".  The snapshot is the
// last full pass's copy of the document (state.SaveVerifySnapshot), so it
// is the round's text only when its hash is the one the round recorded:
// never for a delta round on edited text.  The copy writes where the
// round read the document, and the command records it as a restore.
func RestoreCommand(root, recipeID string, s GateSubject) string {
	if s.Doc == "" || s.Rev == "" || s.Path == "" {
		return ""
	}
	snap := state.VerifySnapshotPath(root, recipeID, s.Doc)
	h, ok, err := state.FileContentHash(snap)
	if err != nil || !ok || h != s.Rev {
		return ""
	}
	rel, err := filepath.Rel(root, snap)
	if err != nil {
		return ""
	}
	// The copy is recorded as it is made, so the changelog says the edits
	// before it never reached DONE, and doctor's flow check reads that
	// (issue #210).
	return fmt.Sprintf("cp %s %s && %s", shellWord(filepath.ToSlash(rel)), shellWord(s.Path), RestoreRecord(recipeID, s.Doc))
}

// RestoreRecord is the command that records doc put back as its rounds
// verified it, for a restore made some other way than RestoreCommand's
// copy (from git, or by hand).  `bts recipe log` refuses it until doc is
// that text again (issue #210).
func RestoreRecord(recipeID, doc string) string {
	return fmt.Sprintf("bts recipe log %s --action restore --output %s", shellWord(recipeID), shellWord(doc))
}

// shellWord quotes s for a POSIX shell when it needs it, so a printed
// command runs as printed.
func shellWord(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@+,%", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// OverridePin is OverridePinFor the gate's subject now (SubjectOf).
func OverridePin(root, recipeID, gate string) (GateSubject, error) {
	return OverridePinFor(root, recipeID, gate, SubjectOf(root, recipeID, gate))
}

// OverridePinFor returns s, the subject of gate, as what an override
// granted now must be pinned to, or a *PinRefusal when no override granted
// now could get the marker past the gate: the gate has nothing to judge
// yet, its round recorded no revision a pin can match, the document
// changed since the round read it, rule 3 blocks DONE on that document
// whatever is granted (a gate about the verify round blocks before rule 3
// is checked), the gate does not fire on the round there is
// (deferredMinorsUnfired), or the gate reads no override until final.md's
// review stops (finalReviewUnstopped).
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
	if GateReadsFinalReview(gate) {
		if err := finalReviewUnstopped(root, recipeID); err != nil {
			return s, err
		}
	}
	if s.None {
		remedy := "Run /bts-verify first."
		switch {
		case GatePinsCode(gate):
			remedy = "An override that is not pinned would keep applying after the code changes."
		case s.Missing:
			// Nothing to edit or to verify as it is: put the round's text
			// back, or write the document again (issue #199).
			remedy = "Write " + s.Doc + " again, run a full verify round on it, then grant on its findings."
			if RoundTextRestorable(root, recipeID, s) {
				remedy = "Put back the text the round read and record it with `" + RestoreRecord(recipeID, s.Doc) + "`, " +
					"or write " + s.Doc + " again, run a full verify round on it and grant on its findings."
				if cmd := RestoreCommand(root, recipeID, s); cmd != "" {
					remedy = "Put back the text the round read with `" + cmd + "`, run from the project root, " +
						"or write " + s.Doc + " again, run a full verify round on it and grant on its findings."
				}
			}
		case s.Changed:
			// Restoring is offered only where it clears rule 3 too; after a
			// delta round on edited text it lands on the rule-3 refusal.
			// final.md's review takes a delta round on its changes, and its
			// grant excuses what that round finds (issue #209's review).
			round := "a full verify round"
			if GateReadsFinalReview(gate) {
				round = "a verify round (a delta review of the changes will do)"
			}
			remedy = "Run " + round + " on the current text, then grant on its findings."
			if RoundTextRestorable(root, recipeID, s) {
				remedy = "Restore the text the round read and record it with `" + RestoreRecord(recipeID, s.Doc) + "`, " +
					"or run " + round + " on the current text and grant on its findings."
				if cmd := RestoreCommand(root, recipeID, s); cmd != "" {
					remedy = "Restore the text the round read with `" + cmd + "`, run from the project root, which discards the edits made since, " +
						"or run " + round + " on the current text and grant on its findings."
				}
			}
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
		if gate == "deferred_minors_declared" {
			return s, deferredMinorsUnfired(root, recipeID)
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
	if s.Doc == "" || GateReadsFinalReview(gate) {
		// A build recipe's DONE has no rule-3 gate of its own: its review
		// gate holds final.md to the text a review read, and the grant is
		// pinned to the text the last round read (Changed refused above),
		// so an edit since the last clean review is what it decides on.
		return s, nil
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

// finalReviewUnstopped refuses an override of build_review_clean that no
// gate would read (issue #209's review): on an express recipe, whose DONE
// reads build_verify_clean, and while final.md's review loop is not
// stopped.  The owner's exit for the review's findings is the stop's: at
// the round cap the session grants it with the cap as the reason, and at
// the convergence budget it grants on the user's answer.  Before a stop,
// or once the owner lifts the cap, the gate's own advice holds (fix and
// review again), and the stop hook reads no override of it.  It returns
// nil when the gate would read one, and when no round is recorded, which
// the subject says.
func finalReviewUnstopped(root, recipeID string) error {
	if r, err := state.LoadRecipeState(root, recipeID); err == nil && r.IsExpress() {
		return &PinRefusal{
			Reason: "an express build recipe's DONE reads build_verify_clean, the mechanical check of final.md as it is, " +
				"not a review round, so an override of build_review_clean would be a record no gate reads",
			Remedy: "Fix what `bts verify` finds in final.md; build_verify_clean takes no override.",
		}
	}
	e, _ := FinalReviewRound(root, recipeID)
	if e == nil {
		return nil
	}
	again := "Fix the findings and review final.md again, as the DONE block says; build_review_clean takes an override only " +
		"once final.md's review loop stops, at the round cap or the convergence budget."
	if e.Status != "failed" {
		return &PinRefusal{
			Reason: fmt.Sprintf("final.md's review is not stopped: its last round, %d, was not logged failed by the round cap or "+
				"the convergence budget, so the stop hook reads no override of build_review_clean", e.Iteration),
			Remedy: again,
		}
	}
	if e.FailedBy == state.FailedByRoundCap {
		if lifted, now := roundCapLifted(root, recipeID, *e); lifted {
			return &PinRefusal{
				Reason: fmt.Sprintf("the round cap stopped final.md's review at round %d, but verify.max_rounds is now %s, so the "+
					"review runs on and the stop hook reads no override of build_review_clean", e.Iteration, now),
				Remedy: again,
			}
		}
	}
	return nil
}

// deferredMinorsUnfired refuses an override of deferred_minors_declared
// while the gate cannot fire.  Its subject is the spec file, which is
// readable whether or not a round ran, but DONE checks it only on a spec
// round that deferred a minor (stop hook step 2c).  Without a round, or on
// one that deferred none, a grant is a record no gate reads, which status,
// doctor and stats would report in force (#176; issue #195's review).  It
// returns nil when the gate can fire.
func deferredMinorsUnfired(root, recipeID string) error {
	round, err := SpecRound(root, recipeID)
	switch {
	case round == nil && err != nil:
		return &PinRefusal{
			Reason: "the verify log cannot be read (" + err.Error() + "), so the gate has nothing to judge",
			Remedy: "Repair the verify log, then grant.",
		}
	case round == nil:
		return &PinRefusal{
			Reason: "no verify round is recorded, so the gate has nothing to judge yet",
			Remedy: "Run /bts-verify first.",
		}
	case round.MinorDeferred == 0:
		return &PinRefusal{
			Reason: fmt.Sprintf("round %d deferred no minor finding, so DONE does not check the gate "+
				"and an override of it would be a record no gate reads", round.Iteration),
			Remedy: "Nothing needs granting; the gate fires only on a round that defers a minor.",
		}
	}
	return nil
}
