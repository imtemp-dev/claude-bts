package engine

import (
	"fmt"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// RoundGateFailure is one gate about the verify round that DONE judges on
// the spec document, which that round fails.
type RoundGateFailure struct {
	Gate string
	// Body is the block the stop hook prints when no override applies.
	Body string
	// Owed are the ledger's findings on the round's document that are
	// neither confirmed fixed nor dismissed, for an override that names
	// the findings it excuses (GateExcusesFindings).
	Owed []string
}

// SpecRoundGates evaluates the gates the stop hook's spec DONE path checks
// on the verify round of the spec document (engine.SpecRound): the round's
// counts, its status, the completion evidence and the findings ledger, in
// the order the hook checks them.  The hook blocks on the first one with
// no override in force; the round-cap remedy lists the same ones as the
// grants that order needs (LoopStop), so the two cannot disagree on which
// gates a capped round fails (bts #29).
//
// round is nil when no round is recorded.  warn is a read error the hook
// reports and proceeds past (the verify log could not be read to its end).
// A gate may appear twice: verification_not_passed is both the counts
// check and the evidence check's first condition, as in the hook.
func SpecRoundGates(root, recipeID string) (round *state.VerifyLogEntry, fails []RoundGateFailure, warn error) {
	round, _ = SpecRound(root, recipeID)
	if round == nil {
		return nil, nil, nil
	}

	var states []*state.FindingState
	var owed []string
	ledgerRead := false
	if round.Doc != "" {
		if s, err := state.LoadFindings(root, recipeID, round.Doc); err == nil {
			ledgerRead = true
			for _, st := range s {
				if state.NotClosed(st.Status) {
					states = append(states, st)
					owed = append(owed, st.ID)
				}
			}
		}
	}

	resolvable := round.EffectiveResolvable()
	if round.Critical > 0 || round.Major > 0 || resolvable > 0 {
		fails = append(fails, RoundGateFailure{
			Gate: "verification_not_passed",
			Body: fmt.Sprintf(
				"Verification not passed for %s: %d critical, %d major, %d minor [resolvable] remain. Fix and re-verify. Deferred minors are runtime watch-items and do not block here.",
				round.Doc, round.Critical, round.Major, resolvable),
			Owed: owed,
		})
	}

	if round.Status == "failed" {
		var body string
		if round.FailedBy == state.FailedByRoundCap {
			roundCap := "the round cap"
			if round.RoundCap > 0 {
				roundCap = fmt.Sprintf("verify.max_rounds=%d", round.RoundCap)
			}
			// The stop hook prints LoopStop's remedy in place of this body
			// wherever the order applies, so this is read where it does
			// not: the cap was lifted since, or the stop is not on the
			// document DONE judges.
			if lifted, now := roundCapLifted(root, recipeID, *round); lifted {
				body = fmt.Sprintf(
					"Last verification round is marked failed (%s reached), and verify.max_rounds is now %s: "+
						"a failed round cannot pass DONE, so run the next verify round, which is judged under the new setting.",
					roundCap, now)
			} else {
				body = fmt.Sprintf(
					"Last verification round is marked failed (%s reached). Another round is not the answer: "+
						"tell the user and finish with the findings open (bts-verification-protocol.md § Convergence).",
					roundCap)
			}
		} else {
			budget := "unrecorded"
			if round.Budget > 0 {
				budget = fmt.Sprintf("verify.max_iterations=%d", round.Budget)
			}
			body = fmt.Sprintf(
				"Last verification round is marked failed (convergence budget exhausted under %s). "+
					"The loop stopped making progress — resolve with the user rather than re-emitting DONE. "+
					"See `bts recipe findings list --open` for the findings that would not clear.",
				budget)
		}
		fails = append(fails, RoundGateFailure{Gate: "convergence_budget", Body: body, Owed: owed})
	}

	// Completion evidence: the clean result must come from a strong
	// enough measurement, repeated on one revision.  Entries written
	// before the scope flag existed carry FullPass=false with no Doc;
	// only enforce when the log is doc-scoped (v0.10+).  EVERY unmet
	// condition is listed, not just the first: a grant of
	// verification_not_passed must not carry full_pass, dimensions and
	// replication with it.
	if round.Doc != "" {
		confirmPasses := 2
		if s, serr := LoadSettings(root); serr == nil {
			confirmPasses = s.Verify.ConfirmPasses
		}
		history, herr := state.ReadVerifyLog(root, recipeID)
		if herr != nil {
			warn = herr
		}
		scoped := state.VerifyEntriesForDoc(history, round.Doc)
		if ev := EvaluateCompletionEvidence(scoped, confirmPasses); !ev.Confirmed {
			for _, f := range ev.Failures {
				fails = append(fails, RoundGateFailure{
					Gate: f.Gate,
					Body: fmt.Sprintf("%s cannot be finalized on the evidence recorded: %s.\n%s", round.Doc, f.Reason, f.Remedy),
					Owed: owed,
				})
			}
		}
	}

	// The findings ledger has to agree that nothing is still owed: a
	// verifier that stopped reporting a finding produced a clean round
	// with the finding unresolved (absence_is_not_closure).
	if ledgerRead && len(states) > 0 {
		lines := make([]string, 0, len(states))
		for _, st := range states {
			lines = append(lines, fmt.Sprintf("%s [%s] %s", st.ID, st.Status, firstTitleLine(st.Title)))
		}
		shown := lines
		if len(shown) > 5 {
			shown = shown[:5]
		}
		body := fmt.Sprintf(
			"%d finding(s) in the ledger for %s are still owed — neither confirmed fixed nor dismissed:\n  %s",
			len(lines), round.Doc, strings.Join(shown, "\n  "))
		if len(lines) > len(shown) {
			body += fmt.Sprintf("\n  ... and %d more", len(lines)-len(shown))
		}
		body += "\n\nA finding that stopped being reported is `unreported`, not fixed: absence is equally the " +
			"signature of a repair and of a verifier rewording the same defect. Resolve them and re-verify, or " +
			"dismiss the ones that are not defects with `bts recipe findings dismiss`. " +
			"See `bts recipe findings list " + recipeID + " --doc " + round.Doc + " --open`."
		fails = append(fails, RoundGateFailure{Gate: "absence_is_not_closure", Body: body, Owed: owed})
	}
	return round, fails, warn
}

// SyncCheckOwed reports whether a blueprint's DONE is held by its
// sync-check gate (rule 8): no passing `bts sync-check` entry in the
// changelog since the last draft modification.  err is a changelog read
// error, which the gate blocks on.
func SyncCheckOwed(root, recipeID string) (bool, error) {
	entries, err := state.ReadChangelog(root, recipeID)
	if err != nil {
		return false, err
	}
	lastModify := -1
	lastSyncCheckPass := -1
	for i, e := range entries {
		switch e.Action {
		case "draft", "improve", "comment-apply":
			lastModify = i
		case "sync-check":
			if strings.HasPrefix(e.Result, "pass") {
				lastSyncCheckPass = i
			}
		}
	}
	return lastSyncCheckPass == -1 || lastSyncCheckPass < lastModify, nil
}

// firstTitleLine is a finding title's first line, trimmed to fit a block.
func firstTitleLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return state.TruncateRunes(strings.TrimSpace(s), 160)
}
