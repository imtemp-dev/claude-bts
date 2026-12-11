package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A verify loop stops itself when its last round is logged failed: by the
// round cap (verify.max_rounds) or by the convergence budget
// (verify.max_iterations).  LoopStop is the one place that says what the
// recipe does next.  The stop hook's blind-stop block, `bts recipe log`,
// `bts recipe assess-precheck`, doctor and the session-start hint all
// print it, so they cannot give different orders (bts #29).
//
// The order finishes with the findings open, and it is the one that
// passes DONE: an edit to draft.md takes it off the text the stopped
// round judged, after which no override of a gate about that round
// applies (RoundSubject), and rule 3 takes no override at all.  So
// draft.md stays as the round read it, the open findings go into
// final.md's Known Uncertainties (final.md is read by no round, and
// deferred_minors_declared reads it), the gates DONE names on the round
// are granted on the round's text, and the recipe finishes as its Finalize
// step says, keeping that final.md.  Fixing a finding instead takes one
// more full round: a delta round does not clear an edit to draft.md.

// CapGrant is one gate DONE names on the stopped round, with the findings
// its override excuses; Findings is nil for a gate that is not about
// findings (--no-findings).
type CapGrant struct {
	Gate     string
	Findings []string
}

// FinalState is where the order's step 2 stands: final.md as draft.md
// with the open findings added under its Known Uncertainties.
type FinalState int

const (
	// FinalMissing: final.md does not exist yet.
	FinalMissing FinalState = iota
	// FinalFromDraft: final.md is draft.md as it is now, apart from its
	// '## Known Uncertainties' section.
	FinalFromDraft
	// FinalDiffers: final.md differs from draft.md outside that section,
	// so it was written from other text (an older draft, before a fix).
	FinalDiffers
)

// LoopStop is a verify loop that stopped itself, and what is left of the
// order that finishes the recipe with its findings open.
type LoopStop struct {
	RecipeID string
	Type     string
	// Round is the round that stopped the loop.
	Round state.VerifyLogEntry
	// ByCap is set when the round cap stopped it (the round's FailedBy),
	// else the convergence budget did.  When both fire on one round the
	// log records the budget, and so does every printer.
	ByCap bool
	// Lifted is the verify.max_rounds setting now, when the owner has
	// raised it (or turned it off) since the cap stopped the loop, so the
	// next round may run (bts #53).  Nothing below is read then.
	Lifted string
	// Spec is set when Round is draft.md's round that DONE judges
	// (SpecRound).  Only then does the order below apply: a loop stopped
	// on another document (wireframe.md) does not block DONE.
	Spec bool
	// Refusal says why no override can apply to Round now (OverridePinFor):
	// draft.md changed since the round read it, or rule 3 holds it.  The
	// remedy then names the ways out instead of grants.
	Refusal *PinRefusal
	// Grants are the gates DONE names on Round with no override in force,
	// in the order the stop hook checks them (SpecRoundGates).
	Grants []CapGrant
	// InForce are the gates of that list whose override is in force on
	// Round: the decision to finish with the findings open is recorded.
	InForce []string
	// buildFinal: a build recipe's review of final.md stopped at the round
	// cap, so the stop's order is buildCapRemedy's (issue #209).
	buildFinal bool
	// FalsifierOwed: a blueprint's spec file declares an invariant with no
	// falsifier and no falsifier_assigned override is in force on it.  Its
	// grant goes on final.md, so it comes after step 2.
	FalsifierOwed bool
	// SyncCheckOwed: a blueprint's sync-check gate, which takes no
	// override, holds DONE (SyncCheckOwed).
	SyncCheckOwed bool
	// Final is where step 2 stands.
	Final FinalState
	// Decisions are open decisions, which DONE waits on.
	Decisions []string
	// OtherDirty are verified documents other than the round's that
	// changed after their last verification (rule 3, no override).
	OtherDirty []string
	// otherRestore says how to put back each OtherDirty document's
	// verified text: its `cp` from the snapshot, "" when the snapshot does
	// not hold it, and no entry when the document's own text is unchanged
	// (it is stale because a document its round read changed), so only a
	// full round clears it.
	otherRestore map[string]string
	// fullRound: the round's document changed since the round, or since
	// its last full pass, so the way on is a new full round (or a restore).
	fullRound bool
	// restorable: with Refusal, putting back the text the round read is a
	// way out (RoundTextRestorable).
	restorable bool
	// missing: with Refusal, the round's document is gone, so there is
	// no current text to run a round on (issue #199).
	missing bool
	// otherMissing: the documents of OtherDirty that are gone, which are
	// put back or written again, not verified as they are.
	otherMissing map[string]bool
	// noRevision: with Refusal, the round recorded no revision an
	// override could be pinned to, and recording it again is refused as
	// the same content, so the way out is one more full round with --doc.
	noRevision bool
	// noLedger: a gate about findings has none to name: the round's block
	// listed no findings array, so the ledger was skipped, or every finding
	// in it was dismissed or closed.
	noLedger bool
	// specStopped: on a round of another document, draft.md's own loop is
	// stopped too, so draft.md stays as its round read it, and the open
	// findings go to final.md instead.
	specStopped bool
}

// ReadLoopStop returns the verify loop's stop: the log's last round when
// it was logged failed, else draft.md's round that DONE judges when that
// one was.  The log's last round can be another document's, for instance
// after the order's own "verify wireframe.md again", while draft.md's
// round still stops the loop.  Past the spec loop (after DONE) nothing
// is stopped.
func ReadLoopStop(root string, r *state.RecipeState) (LoopStop, bool) {
	if !state.Rule3Applies(r.Phase) {
		return LoopStop{}, false
	}
	// A read error past the first entries still returns those, and the
	// last one read is the best record there is.
	entries, _ := state.ReadVerifyLog(root, r.ID)
	if len(entries) == 0 {
		return LoopStop{}, false
	}
	last := entries[len(entries)-1]
	// draft.md's stop comes first, as DONE and the precheck read it: a
	// failed round on another document after it, which the order's own
	// "verify wireframe.md again" can produce, must not print a remedy
	// that edits draft.md under the order's grants.  A lifted spec stop
	// gives way to another document's stop that still holds.
	if finishesOpen(r.Type) {
		if spec, _ := SpecRound(root, r.ID); spec != nil && spec.Status == "failed" {
			if s := LoopStopAt(root, r, *spec); s.Lifted == "" || last.Status != "failed" {
				return s, true
			}
		}
	}
	if last.Status == "failed" {
		return LoopStopAt(root, r, last), true
	}
	return LoopStop{}, false
}

// LoopStopAt is the stop the round e made, read against the recipe now.
func LoopStopAt(root string, r *state.RecipeState, e state.VerifyLogEntry) LoopStop {
	s := LoopStop{RecipeID: r.ID, Type: r.Type, Round: e, ByCap: e.FailedBy == state.FailedByRoundCap}
	if s.ByCap {
		if lifted, now := roundCapLifted(root, r.ID, e); lifted {
			s.Lifted = now
			return s
		}
	}
	if !finishesOpen(r.Type) {
		if s.ByCap && r.Type == "build" && strings.EqualFold(e.Doc, "final.md") {
			s.buildCap(root, r.ID)
		}
		return s
	}
	spec, _ := SpecRound(root, r.ID)
	if (e.Doc != "" && e.Doc != "draft.md") || spec == nil || spec.Doc != e.Doc || spec.Iteration != e.Iteration || spec.DocHash != e.DocHash {
		if spec != nil && spec.Status == "failed" && (spec.Doc != e.Doc || spec.Iteration != e.Iteration) {
			if lifted, _ := roundCapLifted(root, r.ID, *spec); spec.FailedBy != state.FailedByRoundCap || !lifted {
				s.specStopped = true
			}
		}
		return s
	}
	s.Spec = true

	subject := RoundSubject(root, r.ID, spec)
	if _, err := OverridePinFor(root, r.ID, "verification_not_passed", subject); err != nil {
		var refusal *PinRefusal
		if errors.As(err, &refusal) {
			s.Refusal = refusal
			s.noRevision = subject.Rev == ""
			s.restorable = subject.Changed && RoundTextRestorable(root, r.ID, subject)
			s.missing = subject.Missing
		}
	}

	records, _ := state.ReadOverrides(root, r.ID)
	judge := NewOverrideJudge(root, r.ID)
	inForce := func(gate string) bool {
		sub := judge.Subject(gate)
		return !sub.None && state.ActiveOverride(records, gate, sub.Doc, sub.Rev).Active
	}
	_, fails, _ := SpecRoundGates(root, r.ID)
	seen := map[string]bool{}
	for _, f := range fails {
		if seen[f.Gate] {
			continue
		}
		seen[f.Gate] = true
		if inForce(f.Gate) {
			s.InForce = append(s.InForce, f.Gate)
			continue
		}
		g := CapGrant{Gate: f.Gate}
		if GateExcusesFindings(f.Gate) {
			g.Findings = f.Owed
			if len(g.Findings) == 0 {
				g.Findings = []string{}
				s.noLedger = true
			}
		}
		s.Grants = append(s.Grants, g)
	}

	if r.Type == "blueprint" {
		if data, err := os.ReadFile(SpecFile(root, r.ID)); err == nil && len(FalsifierCoverage(string(data))) > 0 {
			s.FalsifierOwed = !inForce("falsifier_assigned")
		}
		// The hook blocks on a changelog it cannot read as well, and the
		// sync-check run writes one.
		owed, err := SyncCheckOwed(root, r.ID)
		s.SyncCheckOwed = owed || err != nil
	}

	s.Final = finalState(root, r.ID, subject)
	if open, err := state.OpenDecisions(root, r.ID); err == nil {
		for _, d := range open {
			s.Decisions = append(s.Decisions, d.Key)
		}
	}
	s.fullRound = subject.Changed
	if dirty, err := state.DirtyVerifiedDocs(root, r.ID); err == nil {
		entries, _ := state.ReadVerifyLog(root, r.ID)
		for _, d := range dirty {
			if d == spec.Doc {
				s.fullRound = true
			} else if d != "draft.md" {
				s.OtherDirty = append(s.OtherDirty, d)
				if len(state.MissingVerifiedDocs(root, r.ID, []string{d})) > 0 {
					if s.otherMissing == nil {
						s.otherMissing = map[string]bool{}
					}
					s.otherMissing[d] = true
				}
				if cmd, own := otherRestoreCommand(root, r.ID, entries, d); own {
					if s.otherRestore == nil {
						s.otherRestore = map[string]string{}
					}
					s.otherRestore[d] = cmd
				}
			}
		}
	}
	return s
}

// buildCap fills in a build recipe's stop at the round cap on final.md's
// review (issue #209): build_review_clean's grant on the round, with the
// open findings the ledger holds on final.md, or the grant in force.  It
// is the one gate of DONE build that reads the review's findings.
func (s *LoopStop) buildCap(root, recipeID string) {
	s.buildFinal = true
	sub := FinalReviewSubject(root, recipeID)
	// final.md edited (or gone) since the round read it takes no grant:
	// the remedy names the ways out instead, as for draft.md's stop.
	if _, err := OverridePinFor(root, recipeID, "build_review_clean", sub); err != nil {
		var refusal *PinRefusal
		if errors.As(err, &refusal) {
			s.Refusal = refusal
		}
		return
	}
	records, _ := state.ReadOverrides(root, recipeID)
	if state.ActiveOverride(records, "build_review_clean", sub.Doc, sub.Rev).Active {
		s.InForce = append(s.InForce, "build_review_clean")
		return
	}
	g := CapGrant{Gate: "build_review_clean", Findings: []string{}}
	if states, err := state.LoadFindings(root, recipeID, "final.md"); err == nil {
		for _, st := range states {
			if state.NotClosed(st.Status) {
				g.Findings = append(g.Findings, st.ID)
			}
		}
	}
	s.noLedger = len(g.Findings) == 0
	s.Grants = append(s.Grants, g)
}

// otherRestoreCommand is the `cp` that puts back doc's verified text (the
// revision rule 3 counts) from the local snapshot, "" when the snapshot
// does not hold that text.  own is false when doc's own text is that
// revision: it is stale because a document its round read changed, and
// only a full round clears it.  A doc that is gone is not that revision
// (issue #199).
func otherRestoreCommand(root, recipeID string, entries []state.VerifyLogEntry, doc string) (cmd string, own bool) {
	want := state.VerifiedRevision(root, recipeID, entries, doc)
	if want == "" {
		return "", false
	}
	path := filepath.Join(state.RecipeDir(root, recipeID), doc)
	if p := state.LastFullPassPaths(entries)[doc]; p != "" {
		path = filepath.Join(root, p)
	}
	if h, ok, err := state.VerifiedDocHash(path); err != nil || (ok && h == want) {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", true
	}
	return RestoreCommand(root, recipeID, GateSubject{Doc: doc, Rev: want, Path: filepath.ToSlash(rel)}), true
}

// roundCapLifted reports whether verify.max_rounds now lets another round
// run on the document a round-cap failure stopped: the setting is off, or
// raised above both the cap that round recorded and the rounds the
// document has (bts #53).  now is the setting, for the note.  A settings
// or log read error keeps the stop the log records.
func roundCapLifted(root, recipeID string, e state.VerifyLogEntry) (lifted bool, now string) {
	settings, err := LoadSettings(root)
	if err != nil {
		return false, ""
	}
	current := settings.Verify.MaxRounds
	if current == 0 {
		return true, "0 (no cap)"
	}
	if current <= e.RoundCap {
		return false, ""
	}
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		return false, ""
	}
	return len(state.VerifyEntriesForDoc(entries, e.Doc)) < current, fmt.Sprintf("%d", current)
}

// finishesOpen reports whether a recipe type finishes a stopped loop by
// the order: the types whose DONE is the spec path (handleSpecDone).  A
// build recipe's review gate and a fix recipe's FIX DONE do not read the
// round's status, and the gates the order grants do not apply to them.
func finishesOpen(recipeType string) bool {
	return recipeType != "build" && recipeType != "fix"
}

// finalState compares final.md with the round's document as it is now,
// each without its '## Known Uncertainties' section.
func finalState(root, recipeID string, subject GateSubject) FinalState {
	final, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "final.md"))
	if err != nil {
		return FinalMissing
	}
	path := filepath.Join(state.RecipeDir(root, recipeID), "draft.md")
	if subject.Path != "" {
		path = filepath.Join(root, subject.Path)
	}
	draft, err := os.ReadFile(path)
	if err != nil || withoutKnownUncertainties(string(final)) != withoutKnownUncertainties(string(draft)) {
		return FinalDiffers
	}
	return FinalFromDraft
}

var (
	// The section's heading, as CheckKnownUncertainties reads it: any
	// case, a trailing colon, space between the words, up to three
	// leading spaces.
	kuHeading = regexp.MustCompile(`(?i)^ {0,3}##[ \t]+Known[ \t]+Uncertainties[ \t]*:?[ \t]*#*[ \t]*$`)
	// An ATX heading and its level.
	atxHeading = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]|$)`)
	// A setext heading's underline: level 1 with =, level 2 with -.
	setextUnderline = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	// A code fence opens or closes: a heading inside one is code.
	fenceLine = regexp.MustCompile("^ {0,3}(```|~~~)")
)

// withoutKnownUncertainties is a document with its '## Known
// Uncertainties' section left out, line endings normalised and
// surrounding space trimmed.  The section ends at the next heading of
// level 1 or 2, ATX or setext, outside a code fence: a new top-level
// section written under it, as `# Replacement spec` or an underlined
// title, is outside it, since /bts-implement reads final.md whole and
// final_is_verified_draft must see it (issue #194).
func withoutKnownUncertainties(doc string) string {
	lines := strings.Split(strings.ReplaceAll(doc, "\r\n", "\n"), "\n")
	var out []string
	skipping, fence := false, ""
	for i, l := range lines {
		if m := fenceLine.FindStringSubmatch(l); m != nil {
			if fence == "" {
				fence = m[1]
			} else if m[1] == fence {
				fence = ""
			}
		} else if fence == "" {
			switch {
			case kuHeading.MatchString(l):
				skipping = true
			case atxHeading.MatchString(l):
				if len(atxHeading.FindStringSubmatch(l)[1]) <= 2 {
					skipping = false
				}
			case strings.TrimSpace(l) != "" && i+1 < len(lines) && setextUnderline.MatchString(lines[i+1]):
				skipping = false
			}
		}
		if !skipping {
			out = append(out, strings.TrimRight(l, " \t"))
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// docName is the stopped round's document, draft.md for a legacy round
// that recorded none.
func (s LoopStop) docName() string {
	if s.Round.Doc == "" {
		return "draft.md"
	}
	return s.Round.Doc
}

func (s LoopStop) capName() string {
	if s.Round.RoundCap > 0 {
		return fmt.Sprintf("verify.max_rounds=%d", s.Round.RoundCap)
	}
	return "the round cap"
}

func (s LoopStop) openCounts() string {
	return fmt.Sprintf("%d critical, %d major, %d minor [resolvable]",
		s.Round.Critical, s.Round.Major, s.Round.EffectiveResolvable())
}

// Remedy is what to do next, as every printer prints it.
func (s LoopStop) Remedy() string {
	switch {
	case s.buildFinal:
		return s.buildCapRemedy()
	case s.fixSpecCapped():
		return s.fixCapRemedy()
	case !finishesOpen(s.Type):
		return s.otherRemedy("the spec's")
	case !s.Spec && s.specStopped:
		return s.otherRemedy("final.md's")
	case !s.Spec:
		return s.otherRemedy("draft.md's")
	case s.Refusal != nil:
		return s.refusedRemedy()
	case s.ByCap:
		return s.capRemedy()
	default:
		return s.budgetRemedy()
	}
}

// article is "An" before a recipe type that starts with a vowel, else "A".
func article(word string) string {
	if word != "" && strings.ContainsRune("aeiou", rune(word[0])) {
		return "An"
	}
	return "A"
}

// fixSpecCapped reports whether the round cap stopped a fix recipe's loop
// on fix-spec.md.
func (s LoopStop) fixSpecCapped() bool {
	return s.ByCap && s.Type == "fix" && strings.EqualFold(s.Round.Doc, "fix-spec.md")
}

// buildCapGrantNotice is CapGrantNotice for a build recipe, whose open
// findings stay in the ledger: its final.md is the reviewed text, and an
// entry added to it would take it off the text the round read.
func buildCapGrantNotice(recipeID string) string {
	return fmt.Sprintf("In your message to the user, say plainly that you granted build_review_clean yourself because the round "+
		"cap was reached, that nobody approved it, and that the review's findings stay open in the findings ledger "+
		"(`bts recipe findings list %s --doc final.md --open`).  Do not call them approved.  (If the user granted it, or told "+
		"you to, say that instead.)", recipeID)
}

// buildCapRemedy is the order for a build recipe whose review of final.md
// stopped at the round cap (issue #209).  DONE build reads the review's
// findings in build_review_clean alone, so one grant on the text the last
// round read finishes with them open, as the owner decided; the findings
// stay in the ledger.  Before, the advice was to move them into final.md
// and start implementing: the edit held DONE (final.md changed after its
// review), and the implement phases start at DONE (#217).
func (s LoopStop) buildCapRemedy() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Stop verifying final.md: the round cap stopped its review at round %d with %s open, and another round is "+
		"not the answer.  Finish with them open:\n", s.Round.Iteration, s.openCounts())
	fmt.Fprintf(&b, "  1. Leave final.md as round %d read it: an edit takes it off the text that round judged, and no override "+
		"applies to it after that.\n", s.Round.Iteration)
	switch {
	case s.Refusal != nil:
		fmt.Fprintf(&b, "  2. No override can apply to round %d now: %s.  %s  Then grant build_review_clean on the round that "+
			"reads the text, as the stop hook's block at DONE prints it.\n", s.Round.Iteration, s.Refusal.Reason, s.Refusal.Remedy)
	case len(s.InForce) > 0:
		fmt.Fprintf(&b, "  2. Recorded: build_review_clean is in force on the text round %d read.\n", s.Round.Iteration)
	default:
		reason := fmt.Sprintf("the round cap stopped final.md's review at round %d", s.Round.Iteration)
		fmt.Fprintf(&b, "  2. Record the decision on the text round %d read:\n       %s\n", s.Round.Iteration,
			grantCommand(s.RecipeID, s.Grants[0], reason))
	}
	fmt.Fprintf(&b, "  3. Emit the DONE marker (bts-recipe-build step 13).  %s\n", buildCapGrantNotice(s.RecipeID))
	fmt.Fprintf(&b, "  4. Then `/bts-implement %s` starts implementing: a compiler and a test run settle in seconds what another "+
		"round would argue about.\n", s.RecipeID)
	return b.String()
}

// fixCapRemedy is the order for a fix recipe whose review of fix-spec.md
// stopped at the round cap (issue #209).  FIX DONE does not read the
// round's findings, so nothing is granted; an edit to fix-spec.md is what
// would hold it, by rule 3, until a round the cap refuses.
func (s LoopStop) fixCapRemedy() string {
	return fmt.Sprintf("Stop verifying fix-spec.md: the round cap stopped its review at round %d with %s open, and another round "+
		"is not the answer.  Leave fix-spec.md as round %d read it: FIX DONE holds an edit to it until a full verify round reads "+
		"it (rule 3), which the cap refuses.  Its open findings stay in the findings ledger (`bts recipe findings list %s --doc "+
		"fix-spec.md --open`).  Tell the user that, then go on with the recipe's steps from the user's confirmation of the fix "+
		"spec: implementing, testing and FIX DONE, where the tests settle what another round would argue about.\n",
		s.Round.Iteration, s.openCounts(), s.Round.Iteration, s.RecipeID)
}

// otherRemedy is the remedy where the order does not apply: a build or fix
// recipe, or a loop stopped on a document other than draft.md.
func (s LoopStop) otherRemedy(into string) string {
	list := fmt.Sprintf("`bts recipe findings list %s --doc %s --open`", s.RecipeID, s.docName())
	if !s.ByCap {
		return fmt.Sprintf("Tell the user the loop stopped converging (%s), "+
			"and record the question you need answered with `bts recipe decision hold %s --key <key> --question \"...\"` "+
			"so it survives this session.", list, s.RecipeID)
	}
	if finishesOpen(s.Type) && s.specStopped {
		// draft.md's loop is stopped too: an edit to draft.md would take
		// it off the text its order grants on.  final.md, which the order
		// writes and no round reads, takes the entries, once the order's
		// step 2 has written it from draft.md: a final.md written before
		// that is one the order deletes.
		return fmt.Sprintf("Stop verifying %s: tell the user, and go on with the order draft.md's stopped loop prints "+
			"(`bts recipe assess-precheck %s`), leaving draft.md as its round read it.  Its open findings (%s) go under "+
			"final.md's '## Known Uncertainties', each with the command that would settle it (Opens-with:): add them when "+
			"that order's step 2 writes final.md, or to the final.md it wrote.", s.docName(), s.RecipeID, list)
	}
	// Not "start implementing": the implement phases start at DONE (#217),
	// and the recipe's completion gates, not another round, decide what
	// holds (#219).
	next := "go on with the recipe's steps to its completion marker: a compiler and a test run answer in seconds what " +
		"another round would spend a full document read arguing about."
	switch {
	case finishesOpen(s.Type):
		next = "go on: " + into + " own verify rounds judge that edit as they judge any other."
	}
	return fmt.Sprintf("Stop verifying %s: move its open findings (%s) into %s '## Known Uncertainties' — each with the "+
		"command that would settle it (Opens-with:) — tell the user, and %s", s.docName(), list, into, next)
}

// refusedRemedy names the ways out when no override can apply to the
// stopped round: OverridePinFor's own reason and remedy, which the DONE
// block's footer and `override grant`'s refusal print too.
func (s LoopStop) refusedRemedy() string {
	var b strings.Builder
	if !s.ByCap && len(s.InForce) == 0 {
		fmt.Fprintf(&b, "Tell the user the loop stopped converging, and hold the question with "+
			"`bts recipe decision hold %s --key <key> --question \"...\"` so it survives this session.  Whichever way they choose: ",
			s.RecipeID)
	}
	remedy := s.Refusal.Remedy
	if s.noRevision {
		// "Record the round again" is refused at the cap as the same
		// content: the way out is a new round that records its revision.
		// The new round runs the passes the capped one recorded, so it
		// owes no all_dimensions_before_final grant they did not.
		dims := ""
		for _, d := range s.Round.Dimensions {
			dims += " --dimension " + shellWord(d)
		}
		remedy = fmt.Sprintf("Run one more full verify round on %[2]s and record it with its document, "+
			"`bts recipe log %[1]s --from-verification .bts/specs/recipes/%[1]s/verification.md --doc .bts/specs/recipes/%[1]s/%[2]s --scope full%[3]s`, "+
			"so the round records the revision it read; the round already logged cannot be recorded again.", s.RecipeID, s.docName(), dims)
	}
	fmt.Fprintf(&b, "no override can apply to round %d now: %s.  %s", s.Round.Iteration, s.Refusal.Reason, remedy)
	if s.ByCap && (s.fullRound || s.noRevision) {
		b.WriteString("  If findings remain after a new full round, the cap logs it failed too; a clean one takes the loop on to its confirming pass.")
	}
	if s.Final != FinalMissing {
		if s.restorable {
			b.WriteString("  If you run the full round instead of restoring, delete final.md as well: the order copies draft.md again from the text the new round read.")
		} else {
			b.WriteString("  Delete final.md as well: the order copies draft.md again from the text the new round read.")
		}
	}
	fmt.Fprintf(&b, "\nThen `bts recipe assess-precheck %s` prints the order that finishes with the findings open, with its commands.", s.RecipeID)
	return b.String()
}

// CapHeadline is the line `bts recipe log`'s [ROUND CAP] report opens its
// advice with.  Where no override can apply to the capped round, the way
// out the remedy names (a restore, or one more full round) comes first,
// so the line must not say another round is not the answer.
func (s LoopStop) CapHeadline() string {
	if finishesOpen(s.Type) && s.Spec && s.Refusal != nil {
		return fmt.Sprintf("Do not start another improve-and-verify cycle: no override can apply to round %d now, so the way out below "+
			"comes first, then the order that finishes with the findings open (bts-verification-protocol.md § Convergence).", s.Round.Iteration)
	}
	return "Stop verifying: another round is not the answer (bts-verification-protocol.md § Convergence)."
}

func (s LoopStop) capRemedy() string {
	var b strings.Builder
	if len(s.InForce) > 0 {
		fmt.Fprintf(&b, "The overrides to finish at the cap are recorded (%s).  Go on in this order:\n", strings.Join(s.InForce, ", "))
	} else {
		b.WriteString("Tell the user the loop stopped at the cap and which findings are still open, then finish with them open, in this order:\n")
	}
	reason := fmt.Sprintf("round cap %s reached: the open findings go on as final.md's Known Uncertainties", s.capName())
	b.WriteString(s.steps("  ", reason))
	fmt.Fprintf(&b, "To fix findings instead: delete final.md if step 2 wrote it, fix %[1]s, and run one more full verify round on the fixed text.  "+
		"If findings remain, the cap logs that round failed too and these steps apply to it; a clean round takes the loop on to its confirming pass.  "+
		"A delta round does not clear an edit to %[1]s, so without the full round DONE stays blocked.", s.docName())
	return b.String()
}

func (s LoopStop) budgetRemedy() string {
	var b strings.Builder
	if len(s.InForce) > 0 {
		fmt.Fprintf(&b, "The decision to finish with the findings open is recorded (%s).  Go on in this order:\n", strings.Join(s.InForce, ", "))
		b.WriteString(s.steps("  ", "<the user's answer>"))
		return b.String()
	}
	fmt.Fprintf(&b, "Tell the user the loop stopped converging and which findings are still open, and hold the question with "+
		"`bts recipe decision hold %s --key <key> --question \"...\"` so it survives this session.  "+
		"Put the two ways on to the user, and grant nothing before they answer:\n", s.RecipeID)
	fmt.Fprintf(&b, "  - Fix them: fix %[1]s, then run one more full verify round on the fixed text.  "+
		"A delta round does not clear an edit to %[1]s, so without the full round DONE stays blocked.\n", s.docName())
	b.WriteString("  - Finish with them open: once the user answers, resolve the decision, then, with their answer as each grant's reason:\n")
	b.WriteString(s.steps("      ", "<the user's answer>"))
	return strings.TrimRight(b.String(), "\n")
}

// steps is the order that finishes with the findings open, from where it
// stands, each line indented by indent.
func (s LoopStop) steps(indent, reason string) string {
	doc := s.docName()
	var lines []string
	n := 0
	step := func(text string) {
		n++
		lines = append(lines, fmt.Sprintf("%s%d. %s", indent, n, text))
	}
	findings := fmt.Sprintf("`bts recipe findings list %s --doc %s --open`", s.RecipeID, doc)
	if s.noLedger {
		// A round whose block listed no findings array left the ledger
		// nothing to list or name.
		findings = fmt.Sprintf("the ledger holds no open finding on %s to name, so take them from what round %d's verification.md "+
			"reported; the overrides below name none", doc, s.Round.Iteration)
	}
	step(fmt.Sprintf("Leave %s as round %d read it: an edit takes it off the text that round judged, "+
		"and no override applies to it after that.", doc, s.Round.Iteration))
	add := fmt.Sprintf("add each open finding (%s) under final.md's '## Known Uncertainties' as a `### U-NNN: <title>` entry "+
		"with an `Opens-with:` line naming the command that would settle it, and register the file with "+
		"`bts recipe log %s --action finalize --output final.md`.", findings, s.RecipeID)
	switch s.Final {
	case FinalFromDraft:
		step("final.md is " + doc + " with its '## Known Uncertainties': check that each open finding (" + findings +
			") has its `### U-NNN` entry there with an `Opens-with:` line.")
	case FinalDiffers:
		step("final.md differs from " + doc + " outside its '## Known Uncertainties', so it was written from other text: " +
			"delete it, copy " + doc + " to final.md, then " + add)
	default:
		step("Copy " + doc + " to final.md, then " + add)
	}
	var grants []string
	for _, g := range s.Grants {
		grants = append(grants, indent+"     "+grantCommand(s.RecipeID, g, reason))
	}
	if s.FalsifierOwed {
		// The note is a line of its own, a shell comment, so the command
		// below it runs as printed.
		grants = append(grants, indent+"     # after step 2, since it reads final.md:",
			indent+"     "+grantCommand(s.RecipeID, CapGrant{Gate: "falsifier_assigned"}, reason))
	}
	if len(grants) > 0 {
		step(fmt.Sprintf("Record the decision on the text round %d read, one override per gate DONE names:", s.Round.Iteration))
		lines = append(lines, grants...)
	}
	var before []string
	for _, k := range s.Decisions {
		before = append(before, fmt.Sprintf("resolve the open decision %s: `bts recipe decision resolve %s %s --answer \"...\"`", k, s.RecipeID, k))
	}
	for _, d := range s.OtherDirty {
		if s.otherMissing[d] {
			// Gone: nothing to verify as it is (issue #199).
			way := fmt.Sprintf("%s is missing: put back the text its last full pass read", d)
			if cmd := s.otherRestore[d]; cmd != "" {
				way += fmt.Sprintf(" with `%s`, run from the project root", cmd)
			} else {
				way += fmt.Sprintf(" and record it with `%s`", RestoreRecord(s.RecipeID, d))
			}
			before = append(before, way+", or write it again and run a full verify round on it (rule 3 takes no override)")
			continue
		}
		// Rule 3 takes no override, and only a full pass moves the text
		// it counts as verified, so a delta round does not clear it.
		way := fmt.Sprintf("run a full verify round on %s (rule 3 takes no override, and a delta round does not clear it)", d)
		if cmd, own := s.otherRestore[d]; own {
			if cmd != "" {
				way += fmt.Sprintf(", or put back the text its last full pass read with `%s`, run from the project root, "+
					"which discards the edits made since", cmd)
			} else {
				way += fmt.Sprintf(", or put back the text its last full pass read and record it with `%s`", RestoreRecord(s.RecipeID, d))
			}
		}
		before = append(before, way)
	}
	if s.SyncCheckOwed {
		before = append(before, fmt.Sprintf("run /bts-sync-check, which records its pass with `bts sync-check %s`", s.RecipeID))
	}
	if len(before) > 0 {
		step("Before the marker, " + strings.Join(before, "; ") + ".")
	}
	finish := "Finish as the recipe's Finalize step says, which keeps this final.md, and emit the DONE marker."
	if s.ByCap {
		// At the cap the session grants with the cap as the reason, and
		// no one is asked: the user hears it from the session, in words
		// that do not make the grants sound approved.
		finish += "  " + CapGrantNotice
	}
	switch s.Type {
	case "design", "analyze":
		finish += fmt.Sprintf("  %s %s recipe has no implement phase: final.md carries the open findings on to the recipe that builds on it.", article(s.Type), s.Type)
	default:
		finish += fmt.Sprintf("  Then `/bts-implement %s` starts implementing: a compiler and a test run settle in seconds what another round would argue about.", s.RecipeID)
	}
	step(finish)
	return strings.Join(lines, "\n") + "\n"
}

// CapGrantNotice is what the order at the round cap tells the session to
// say to the user once it has granted the cap's overrides: that it granted
// them itself, that nobody approved them, and where the open findings are.
// The engine cannot tell who granted an override (a record names no
// grantor), so the notice leaves out grants the user made or asked for.
const CapGrantNotice = "In your message to the user, say plainly that you granted these overrides yourself because the round cap " +
	"was reached, that nobody approved them, and that the open findings are recorded under final.md's " +
	"'## Known Uncertainties'.  Do not call them approved.  (If the user granted them, or told you to, say that instead.)"

// capGrantNote is CapGrantNotice in the one-line summary's words.
const capGrantNote = "tell the user you granted the overrides yourself because the round cap was reached, that nobody " +
	"approved them, and that the open findings are in final.md's Known Uncertainties"

// grantCommand is the `bts recipe override grant` invocation for g.
// --doc is left out: grant takes the document the gate judges.
func grantCommand(recipeID string, g CapGrant, reason string) string {
	// A gate about findings with none in the ledger to name takes
	// --no-findings as well (the order's step 2 says why).
	sel := " --no-findings"
	if len(g.Findings) > 0 {
		sel = ""
		for _, f := range g.Findings {
			sel += " --finding " + f
		}
	}
	return fmt.Sprintf("bts recipe override grant %s --gate %s%s --reason \"%s\"", recipeID, g.Gate, sel, reason)
}

// Summary is the remedy in one line, with no quotes or angle brackets, for
// the precheck's decision block, the session-start hint and doctor.
func (s LoopStop) Summary() string {
	stopped := "stopped converging"
	if s.ByCap {
		stopped = "stopped at the round cap"
	}
	precheck := fmt.Sprintf("`bts recipe assess-precheck %s` prints the commands", s.RecipeID)
	switch {
	case s.buildFinal && s.Refusal != nil:
		return fmt.Sprintf("%s: the review of final.md %s, and no override can apply to round %d now: %s; the stop hook's "+
			"block at DONE names the way out.", s.RecipeID, stopped, s.Round.Iteration, s.Refusal.Reason)
	case s.buildFinal && len(s.InForce) > 0:
		return fmt.Sprintf("%s: the review of final.md %s; recorded: build_review_clean.  Left: tell the user you granted it yourself "+
			"because the round cap was reached and nobody approved it, then the DONE marker.", s.RecipeID, stopped)
	case s.buildFinal:
		return fmt.Sprintf("%s: the review of final.md %s with %s open: leave final.md as round %d read it, grant build_review_clean "+
			"with the cap as the reason (the findings stay open in the ledger), tell the user nobody approved it, then the DONE marker; "+
			"the stop hook's block at the turn's end prints the grant command.", s.RecipeID, stopped, s.openCounts(), s.Round.Iteration)
	case s.fixSpecCapped():
		return fmt.Sprintf("%s: the review of fix-spec.md %s with %s open: leave fix-spec.md as round %d read it, tell the user its "+
			"findings stay open in the ledger, and go on with implementing.", s.RecipeID, stopped, s.openCounts(), s.Round.Iteration)
	case !finishesOpen(s.Type) || !s.Spec:
		if s.ByCap {
			return fmt.Sprintf("%s: the verify loop for %s %s: tell the user and carry its open findings into Known Uncertainties.",
				s.RecipeID, s.docName(), stopped)
		}
		return fmt.Sprintf("%s: the verify loop for %s %s: tell the user and hold the question with `bts recipe decision hold`.",
			s.RecipeID, s.docName(), stopped)
	case s.Refusal != nil:
		way := "run one more full verify round on the current text"
		switch {
		case s.restorable:
			way = "restore its text or run one more full verify round"
		case s.missing:
			way = "write " + s.docName() + " again and run one more full verify round on it"
		case s.noRevision:
			way = "run one more full verify round recorded with --doc"
		}
		return fmt.Sprintf("%s: the verify loop %s, and no override can apply to round %d now: %s; %s.",
			s.RecipeID, stopped, s.Round.Iteration, way, precheck)
	case len(s.InForce) > 0 && s.ByCap:
		return fmt.Sprintf("%s: the verify loop %s; recorded: %s.  Left: %s, then %s; %s.",
			s.RecipeID, stopped, strings.Join(s.InForce, ", "), strings.Join(s.left(), ", "), capGrantNote, precheck)
	case len(s.InForce) > 0:
		return fmt.Sprintf("%s: the verify loop %s; recorded: %s.  Left: %s; %s.",
			s.RecipeID, stopped, strings.Join(s.InForce, ", "), strings.Join(s.left(), ", "), precheck)
	case s.ByCap:
		return fmt.Sprintf("%s: the verify loop %s with %s open: tell the user, finish with them open (%s), then %s; %s.",
			s.RecipeID, stopped, s.openCounts(), strings.Join(s.left(), ", "), capGrantNote, precheck)
	}
	return fmt.Sprintf("%s: the verify loop %s with %s open: ask the user whether to fix them (one more full verify round) "+
		"or finish with them open; %s.", s.RecipeID, stopped, s.openCounts(), strings.Replace(precheck, "the commands", "both", 1))
}

// left lists what remains of the order, step 2 first.
func (s LoopStop) left() []string {
	var out []string
	if s.Final != FinalFromDraft {
		out = append(out, "final.md with Known Uncertainties")
	}
	var gates []string
	for _, g := range s.Grants {
		gates = append(gates, g.Gate)
	}
	if s.FalsifierOwed {
		gates = append(gates, "falsifier_assigned")
	}
	if len(gates) > 0 {
		out = append(out, "grants of "+strings.Join(gates, ", "))
	}
	for _, k := range s.Decisions {
		out = append(out, "resolve decision "+k)
	}
	for _, d := range s.OtherDirty {
		if s.otherMissing[d] {
			out = append(out, d+" put back")
			continue
		}
		out = append(out, "a full verify round on "+d)
	}
	if s.SyncCheckOwed {
		out = append(out, "bts sync-check")
	}
	out = append(out, "the DONE marker")
	return out
}
