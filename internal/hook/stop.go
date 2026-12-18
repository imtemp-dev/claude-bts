package hook

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/comment"
	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

type stopHandler struct {
	// applied are the overrides the gates of the marker being decided
	// applied, recorded on the phase change when the marker passes, so the
	// reports keep them after the text or code they were pinned to changes
	// (issue #174).  decide empties it.
	applied []state.OverrideRef
}

// apply notes an override a gate applied.
func (h *stopHandler) apply(r state.OverrideRecord) {
	ref := state.OverrideRef{Gate: r.Gate, Doc: r.Doc, DocHash: r.DocHash}
	if !slices.Contains(h.applied, ref) {
		h.applied = append(h.applied, ref)
	}
}

// passed is the record of a marker passing, with the overrides its gates
// applied.
func (h *stopHandler) passed(marker string) *state.MarkerRecord {
	return &state.MarkerRecord{Marker: marker, Overrides: append([]state.OverrideRef{}, h.applied...)}
}

func NewStopHandler() Handler {
	return &stopHandler{}
}

func (h *stopHandler) EventType() EventType {
	return EventStop
}

func (h *stopHandler) Handle(input *HookInput) (*HookOutput, error) {
	root, err := input.ProjectRoot()
	if err != nil {
		return &HookOutput{}, nil
	}
	// What the turn wrote reaches the feature store at its end, blocked or
	// not: a phase change syncs only what existed then, and a Multica
	// worker's session ends with its run, so no session start may follow.
	defer syncFeatureStore(root)

	out, err := h.decide(root, input)
	if err != nil {
		return out, err
	}
	if out == nil || out.Decision != "block" {
		// Any allowed stop ends the episode: a recipe that recovered gets
		// a full budget for whatever it hits next.
		state.ClearStopBudget(root)
		return out, nil
	}

	// The gate already stood down on this reason in this session.  The
	// session heard it twice; blocking every later turn on a state it has
	// not changed only adds noise (trial problem #118).
	if state.StoodDown(root, input.SessionID, out.Reason) {
		fmt.Fprintf(errW(), "[bts] Still unresolved (the completion gate stood down on it earlier in this session): %s\n",
			firstSentence(out.Reason))
		return &HookOutput{}, nil
	}

	// Bound the block loop. The identity is the reason text itself: when
	// the model makes progress the message changes (different counts,
	// different gate) and the count restarts, so only a genuinely
	// unchanging complaint burns the budget.
	count, exhausted := state.ChargeStopBlock(root, input.SessionID, out.Reason, state.DefaultStopBlockBudget)
	if exhausted {
		state.MarkStoodDown(root, input.SessionID, out.Reason)
		fmt.Fprintf(errW(),
			"[bts] The completion gate blocked %d times on the same issue and is standing down.\n"+
				"      Unresolved: %s\n"+
				"      Nothing was marked complete. Resolve it with the user, or run `bts doctor` for the full state.\n",
			count, out.Reason)
		return &HookOutput{}, nil
	}
	return out, nil
}

// unresolvedRecipeReason is the block for a completion marker when no
// active recipe could be read: the recipes directory failed, or a
// recipe.json does not parse.
func unresolvedRecipeReason(marker string, dirErr error, bad []state.UnreadableRecipe) string {
	var why []string
	if dirErr != nil {
		why = append(why, fmt.Sprintf("the recipes directory could not be read (%v)", dirErr))
	}
	for _, b := range bad {
		why = append(why, fmt.Sprintf("%s cannot be read (%v)", b.Path, b.Err))
	}
	fix := "Fix what cannot be read, then end the turn again."
	if len(bad) > 0 {
		fix = fmt.Sprintf("Restore it (`git show HEAD:%s` if it is tracked) or repair the JSON, then end the turn again.", bad[0].Path)
	}
	return fmt.Sprintf("The %s marker was not applied: no active recipe could be read, because %s, so bts cannot tell which recipe it completes and completed nothing. %s",
		engine.MarkerLabel(marker), strings.Join(why, "; "), fix)
}

// arrivedMarkerReason refuses a completion marker when no recipe of this
// worktree is open and some that came in from another worktree are, or ""
// when none did.
func arrivedMarkerReason(root, marker string) string {
	arrived := state.RecipesArrived(root)
	if len(arrived) == 0 {
		return ""
	}
	ids := make([]string, 0, len(arrived))
	ways := make([]string, 0, len(arrived))
	for _, r := range arrived {
		ids = append(ids, fmt.Sprintf("%s (phase %s)", r.ID, r.Phase))
		way := state.ArrivedWayOn(root, r)
		if state.Lost(root, r) { // the way on takes it back
			way += "; once it is taken back, end the turn with the marker again"
		}
		ways = append(ways, fmt.Sprintf("%s: %s.", r.ID, way))
	}
	return fmt.Sprintf("The %s marker was not applied: no recipe of this worktree is open, and %s read as merged in from another worktree, "+
		"so this session completed nothing. Leave the marker out. %s",
		engine.MarkerLabel(marker), strings.Join(ids, ", "), strings.Join(ways, " "))
}

// syncFeatureStore syncs every feature-bound recipe whose snapshot is
// behind.  Never fatal: the store reports, it does not gate.  A recipe
// whose ended attempt later attempts superseded is refused by every sync,
// so its warning gives the refusal's own remedy and no retry (bts #218).
func syncFeatureStore(root string) {
	if _, err := feature.SyncPending(root); err != nil {
		var se *feature.SupersededError
		if errors.As(err, &se) {
			fmt.Fprintf(errW(), "[bts] warning: feature store sync: %v\n", err)
			return
		}
		fmt.Fprintf(errW(), "[bts] warning: feature store sync: %v; the next turn end or session start retries it, or run bts feature harvest\n", err)
	}
}

// decide runs the gates on the recipe the session works (ActiveRecipeFor)
// and returns the raw decision, before the block budget is applied.
func (h *stopHandler) decide(root string, input *HookInput) (*HookOutput, error) {
	h.applied = nil
	adoptOwnRecipes(root, input.SessionID)
	recipe, err := state.ActiveRecipeFor(root, input.SessionID)
	if err != nil || recipe == nil {
		// No active recipe as far as bts can read.  A recipe.json that
		// exists and does not parse is skipped by RecipesInProgress, so a
		// completion marker meant for it used to pass as if no recipe
		// were running (plan N5, AGEN-78): it blocks instead.
		bad := state.UnreadableRecipes(root)
		if marker := firstCompletionMarker(input.MarkerText()); marker != "" && (err != nil || len(bad) > 0) {
			return blockOutput(unresolvedRecipeReason(marker, err, bad)), nil
		}
		for _, b := range bad {
			fmt.Fprintf(errW(), "[bts] warning: %s cannot be read (%v), so recipe %s is not seen as active\n", b.Path, b.Err, b.ID)
		}
		// A recipe moved past DONE without its gate and left in finalize
		// is not active, so the DONE marker its readers send it to reached
		// nothing: it is refused with the way back (#218).
		if firstCompletionMarker(input.MarkerText()) == engine.MarkerDone {
			if why := doneOutOfReach(root); why != "" {
				return blockOutput(why), nil
			}
		}
		// Recipes merged in from another worktree are left alone here, so
		// a marker meant for one of them would pass as if no recipe were
		// running: one this session believes it works, its record of this
		// worktree lost, would look completed (bts #316).
		// A finalized spec of this worktree still to be implemented is
		// open work too, and the marker goes on as it did before.
		finalized, _ := state.GetFinalizedRecipe(root)
		if marker := firstCompletionMarker(input.MarkerText()); marker != "" && (finalized == nil || !state.Unfinished(finalized)) {
			if why := arrivedMarkerReason(root, marker); why != "" {
				return blockOutput(why), nil
			}
		}
		// Check for finalized recipe (ready for implementation)
		if finalized != nil {
			if back := engine.DoneWayBack(root, finalized); back != "" {
				fmt.Fprintf(errW(), "[bts] %s was moved past DONE without its gate: run `%s`, then the DONE marker runs its gate.\n", finalized.ID, back)
			} else {
				fmt.Fprintf(errW(), "[bts] Spec finalized. Run /bts-implement %s to start implementation.\n", finalized.ID)
			}
		}
		return &HookOutput{}, nil
	}
	return h.decideRecipe(root, input, recipe)
}

// decideRecipe runs the gates on recipe, which the caller resolved: the
// Stop hook the one its session works, `bts recipe finish` the one it was
// named (bts #294).
func (h *stopHandler) decideRecipe(root string, input *HookInput, recipe *state.RecipeState) (*HookOutput, error) {
	h.applied = nil
	// Completion markers count only with their <bts> tags and outside code.
	// Prose that names a marker, or quotes it in backticks or a code block
	// (a report, an explanation of a block), is not a completion.  They are
	// read from the stop payload alone: a fallback to the transcript, added
	// for a marker the hook missed on true-shark (trial problem #85), went
	// on a wrong diagnosis (the hook was reading another project, fixed in
	// 931fca8), and the transcript may lag the payload at Stop, so it could
	// only fail silently (plan D2, AGEN-79).
	text := input.MarkerText()

	// Another session in the project is not held by this recipe's rules,
	// and cannot complete it: its tagged marker is refused once, with the
	// owner named, so it does not believe it finished the recipe.
	if isObserver(recipe, input.SessionID) {
		if m := firstCompletionMarker(text); m != "" {
			return blockOutput(fmt.Sprintf(
				"This session does not own recipe %s; session %s works it, so this session's %s marker was not applied and nothing was completed. "+
					"Leave completion to that session, or run `bts recipe claim %s` here first to take the recipe over.",
				recipe.ID, shortSession(recipe.OwnerSession), engine.MarkerLabel(m), recipe.ID)), nil
		}
		return &HookOutput{}, nil
	}

	marker := firstCompletionMarker(text)
	if marker != "" {
		if why := markerRefused(root, recipe, marker); why != "" {
			return blockOutput(why), nil
		}
	}
	switch marker {
	case engine.MarkerFixDone:
		return h.handleFixDone(root, recipe)
	case engine.MarkerImplementDone:
		return h.handleImplementDone(root, recipe)
	case engine.MarkerDone:
		if recipe.Type == "build" {
			return h.handleBuildSpecDone(root, recipe)
		}
		return h.handleSpecDone(root, recipe)
	}

	// No completion marker. A marker-only gate has a trivial bypass: a
	// turn that simply never says DONE ends with the recipe mid-loop and
	// nothing is checked at all. The backstop below catches the states
	// where ending here would silently mislead the next session.
	return h.handleBlindStop(root, recipe)
}

// handleBlindStop is the state-based backstop for a turn that ends with no
// completion marker.
//
// It deliberately does NOT block merely because a recipe has open findings
// — that is the normal, expected mid-loop state, and blocking on it would
// make it impossible to stop for the day. It blocks only where ending the
// turn leaves the recipe's own records inconsistent, so that the next
// session (or `bts doctor`) would read a state that is not true:
//
//	A. a verification ran but was never logged — the findings ledger,
//	   convergence budget, and completion gate all read verify-log.jsonl,
//	   so an unlogged round is work that silently did not happen;
//	B. a verified document was modified after its verification — rule 3;
//	C. the convergence budget was exhausted — the loop gave up, and
//	   ending quietly means the next session resumes as if it had not.
//
// Scope is the spec loop. Implement-side phases run their own gates and
// stop mid-task constantly by design; /bts-sync legitimately rewrites
// final.md there, so condition B would fire on normal work.
//
// Every check fails open: a tooling error is not a veto (same policy as
// the DONE-path gates).
func (h *stopHandler) handleBlindStop(root string, recipe *state.RecipeState) (*HookOutput, error) {
	hint := nextStepHint(root, recipe)
	allow := func() (*HookOutput, error) {
		if hint != "" {
			fmt.Fprintf(errW(), "[bts] %s\n", hint)
		}
		return &HookOutput{}, nil
	}

	// A review on a local page, in any phase: a round the user sent that
	// no session took, or no session waiting for the one they will send
	// (bts #208).  An open decision lets the turn end below, which is the
	// handoff, but on a local page the answer reaches only a waiting
	// session.
	if why := reviewStopBlock(root, recipe); why != "" {
		return blockOutput(why), nil
	}

	if !state.Rule3Applies(recipe.Phase) {
		return allow()
	}

	// An open decision is a legitimate reason for the turn to end — the
	// recipe is waiting on a person, and blocking would make it
	// impossible to hand the question over. Surface it and allow.
	if open, derr := state.OpenDecisions(root, recipe.ID); derr == nil && len(open) > 0 {
		fmt.Fprintf(errW(),
			"[bts] %s is blocked on %d decision(s) awaiting you: %s\n",
			recipe.ID, len(open), decisionSummary(open))
		return &HookOutput{}, nil
	}

	// C. The verify loop stopped itself. Checked first: it is the most
	// consequential state to leave unannounced, and it is terminal for
	// the loop rather than a step the model can just redo.
	//
	// Two rules write Status "failed" and their remedies are opposites,
	// so the message branches on which one did. Before FailedBy existed
	// every halt was reported as an exhausted verify.max_iterations —
	// including a round-cap halt on a recipe that had improved every
	// round and never stagnated once — and it asked the agent to hold a
	// decision when what the cap actually says is "stop arguing and go
	// implement".
	//
	// What to do next is engine.LoopStop's remedy, which `bts recipe log`,
	// `bts recipe assess-precheck`, doctor and the session-start hint print
	// too (bts #29).  The block holds until the order has started: once an
	// override of a gate the stopped round fails is in force on that round,
	// the decision to finish with the findings open is recorded, and the
	// turn may end where the order stands (the hint says what is left).  A
	// verify fork in flight is the other way out, one more full round.  In
	// both cases A and B below still apply.  The stop is the log's last
	// round when it failed, else draft.md's round when that one did: a
	// clean round on another document logged after it does not lift it.
	if stop, stopped := engine.ReadLoopStop(root, recipe); stopped {
		last := &stop.Round
		running, since := state.VerifyInFlight(root)
		switch {
		case stop.Lifted != "":
			// The owner raised verify.max_rounds (or turned it off) to run
			// more rounds; the cap the failed round recorded no longer
			// holds, and the next round may run (bts #53).
			fmt.Fprintf(errW(), "[bts] round %d on %s hit verify.max_rounds=%d, and the setting is now %s: the next round may run. Record it as usual.\n",
				last.Iteration, lastVerifyLabel(last), last.RoundCap, stop.Lifted)
		case len(stop.InForce) > 0:
			// Recorded: fall through to A and B.
		case running:
			fmt.Fprintf(errW(), "[bts] the verify loop for %s stopped at round %d; a verify fork started at %s is still running, "+
				"so the turn may end. Record its round when it returns.\n",
				lastVerifyLabel(last), last.Iteration, since.Local().Format("15:04"))
		default:
			var head string
			if stop.ByCap {
				roundCap := "the round cap"
				if last.RoundCap > 0 {
					roundCap = fmt.Sprintf("verify.max_rounds=%d", last.RoundCap)
				}
				head = fmt.Sprintf("The verify loop for %s hit %s with %d critical, %d major, %d minor [resolvable] still open.",
					lastVerifyLabel(last), roundCap, last.Critical, last.Major, last.EffectiveResolvable())
			} else {
				budget := "the convergence budget"
				if last.Budget > 0 {
					budget = fmt.Sprintf("verify.max_iterations=%d", last.Budget)
				}
				head = fmt.Sprintf("The verify loop for %s gave up: %s was exhausted with %d critical, %d major, %d minor [resolvable] still open.",
					lastVerifyLabel(last), budget, last.Critical, last.Major, last.EffectiveResolvable())
			}
			return blockOutput(head + " Do not end the turn silently.\n" + stop.Remedy()), nil
		}
	}

	// A. Verification produced but never recorded.
	if unlogged, doc := unloggedVerification(root, recipe); unlogged {
		// Verify and audit run as one batch and are recorded as ONE round
		// with --merge (rule 11).  The fork that returns first has its
		// block written before the other returns, so while a verifier or
		// auditor fork is still running the turn may end to wait for it,
		// as B allows below; the block holds once none runs (bts #26).
		if running, since := state.VerifyInFlight(root); running {
			fmt.Fprintf(errW(), "[bts] .bts/specs/recipes/%s/verification.md is not recorded yet; a verify fork started at %s "+
				"is still running, so the turn may end. When the batch's last fork returns, record the batch as one round: "+
				"`bts recipe log %s --from-verification .bts/specs/recipes/%s/verification.md --merge .bts/specs/recipes/%s/audit.md "+
				"--doc %s --scope <full|delta> --dimension verify --dimension audit`.\n",
				recipe.ID, since.Local().Format("15:04"), recipe.ID, recipe.ID, recipe.ID, doc)
			return allow()
		}
		return blockOutput(fmt.Sprintf(
			".bts/specs/recipes/%s/verification.md holds a verification the log does not account for. The findings "+
				"ledger, convergence budget, and completion gate all read verify-log.jsonl, so this verification did "+
				"not happen as far as bts is concerned. Record it with `bts recipe log %s --from-verification "+
				".bts/specs/recipes/%s/verification.md --doc %s --scope <full|delta>` before ending the turn.",
			recipe.ID, recipe.ID, recipe.ID, doc,
		)), nil
	}

	// B. Verified document edited after its verification.
	if dirty, derr := state.DirtyVerifiedDocs(root, recipe.ID); derr != nil {
		fmt.Fprintf(errW(),
			"[bts] warning: dirty-doc check failed: %v (proceeding without check)\n", derr)
	} else if len(dirty) > 0 {
		// A verify fork the agent already started is the re-verify rule 3
		// asks for: let the turn end so the agent can wait for the fork's
		// notification, and keep the rule for when no fork is running
		// (trial problem #8).  The completion gates still require the round.
		if running, since := state.VerifyInFlight(root); running {
			fmt.Fprintf(errW(), "[bts] %s; a verify fork started at %s is still running, so the turn may end. Record its round when it returns.\n",
				state.DescribeDirty(root, recipe.ID, dirty), since.Local().Format("15:04"))
			return allow()
		}
		// A document left unverified on purpose, with nothing changed since
		// the record, lets the turn end: the hook cannot see a reply that
		// tells the user, so the record is that exit (trial problem #136).
		held, open := state.HeldUnverified(root, recipe.ID, dirty)
		for _, l := range held {
			fmt.Fprintf(errW(), "[bts] %s is left unverified: %s. Completion still needs its verify round.\n", l.Doc, l.Reason)
		}
		if len(open) == 0 {
			return allow()
		}
		doc := "<doc>"
		if len(open) == 1 {
			doc = open[0]
		}
		// A document that is only missing cannot be re-verified, and once
		// it is back as verified nothing more is owed (issue #199).
		way := "Either re-verify and record it, or, if it must stay unverified for now, record why with "
		if len(state.MissingVerifiedDocs(root, recipe.ID, open)) == len(open) {
			way = "If it must stay missing for now, record why with "
		}
		return blockOutput(fmt.Sprintf(
			"%s. Rule 3: every modification requires /bts-verify.%s "+way+
				"`bts recipe leave-unverified %s --doc %s --reason \"...\"` and tell the user. "+
				"Do not end the turn as if it were still verified.",
			state.DescribeDirty(root, recipe.ID, open), engine.RestoreMissingDocs(root, recipe.ID, open), recipe.ID, doc,
		)), nil
	}

	return allow()
}

// decisionSummary renders open decision keys for a one-line message.
func decisionSummary(open []state.DecisionState) string {
	keys := make([]string, 0, len(open))
	for _, d := range open {
		keys = append(keys, d.Key)
	}
	return strings.Join(keys, ", ")
}

// lastVerifyLabel names the document a verify entry belongs to, falling
// back to the recipe-wide stream for unscoped legacy entries.
func lastVerifyLabel(e *state.VerifyLogEntry) string {
	if e.Doc != "" {
		return e.Doc
	}
	return "this recipe"
}

// unloggedVerification reports whether the verification.md on disk is a
// different document from the one the last verify-log entry recorded —
// i.e. a verification round was produced but never logged. Returns the
// doc basename the round most likely belongs to, for the recovery
// command.
//
// Comparison is by content hash, not mtime. mtime is a property of the
// checkout, not of the file's history: `git checkout` stamps every file
// it materialises with the checkout time, so an mtime comparison
// reported "newer than the last round" for every recipe carried into a
// fresh worktree, and blocked turns that had done nothing wrong. The
// recorded hash travels with the branch and says what was actually
// verified.
//
// Fails closed toward "logged" whenever the evidence is missing or
// unreadable — an absent hash (a round logged before the field existed)
// must not manufacture a block.
func unloggedVerification(root string, recipe *state.RecipeState) (bool, string) {
	recipeDir := state.RecipeDir(root, recipe.ID)
	current, ok, err := state.FileContentHash(filepath.Join(recipeDir, "verification.md"))
	if err != nil || !ok {
		return false, ""
	}
	// The document the spec loop verifies: draft.md, or final.md in a
	// build recipe, which writes no draft (trial problem #135).
	specDoc := "draft.md"
	if recipe.Type == "build" {
		specDoc = "final.md"
	}
	last, err := readLastVerifyEntry(filepath.Join(recipeDir, "verify-log.jsonl"))
	if err != nil {
		// verification.md exists with no log at all — the round was never
		// recorded. Name the spec document.
		return true, specDoc
	}
	doc := last.Doc
	if doc == "" {
		doc = specDoc
	}
	if last.VerificationHash == "" {
		return false, doc
	}
	return current != last.VerificationHash, doc
}

// handleSpecDone validates spec recipe completion via verify-log.
func (h *stopHandler) handleSpecDone(root string, recipe *state.RecipeState) (*HookOutput, error) {
	recipeDir := state.RecipeDir(root, recipe.ID)

	// 0. A spec cannot finalize while a question that shaped it is still
	// unanswered. Fail-open on a read error, like the other gates.
	if open, derr := state.OpenDecisions(root, recipe.ID); derr == nil && len(open) > 0 {
		return blockOutput(fmt.Sprintf(
			"%d decision(s) still waiting on the user: %s. Finalizing now would bake in an answer nobody gave. "+
				"Get the answer and record it with `bts recipe decision resolve %s <key> --answer \"...\"`, "+
				"or retire the question with `bts recipe decision drop`.",
			len(open), decisionSummary(open), recipe.ID,
		)), nil
	}

	// 1. Check verification.md exists (proves /verify was actually run)
	verifyDocPath := filepath.Join(recipeDir, "verification.md")
	if _, err := os.Stat(verifyDocPath); os.IsNotExist(err) {
		return blockOutput("No verification.md found. Run /bts-verify on draft.md before completing."), nil
	}

	// 2. The gates about the spec document's verify round: its counts,
	// its status, the completion evidence (2a) and the findings ledger
	// (2a-bis).  engine.SpecRoundGates evaluates them in this order, and
	// the round-cap remedy lists the same ones as the grants its order
	// needs, so the two cannot disagree on which gates a capped round
	// fails (bts #29).
	//
	// The round is the spec document's OWN (engine.SpecRound): before
	// v0.10 a wireframe.md round could satisfy this gate for draft.md.
	// gateBlock matches an override with what the gate judges by
	// engine.SubjectOf, which the reports read too, so they cannot
	// disagree with the gate about whether an override applies (#182).
	//
	// Every unmet evidence condition has to be excused, not just the one
	// the evaluator names first: a grant of `verification_not_passed`
	// must not carry full_pass, dimensions and replication with it.  And
	// the ledger has to agree that nothing is still owed: a verifier that
	// simply stopped reporting eight majors produced a clean round, the
	// ledger demoted all eight to `unreported`, two such rounds confirmed
	// each other, and DONE went through with eight findings nobody had
	// resolved.  The ledger is the one record that survives a round going
	// quiet; with two clean rounds required, whatever goes `unreported`
	// on the first is confirmed `fixed` on the second.
	lastEntry, roundGates, rerr := engine.SpecRoundGates(root, recipe.ID)
	if lastEntry == nil {
		return blockOutput("No verification log found. Run verification before completing."), nil
	}
	if rerr != nil {
		fmt.Fprintf(errW(), "[bts] warning: read verify-log: %v\n", rerr)
	}
	// A verify loop that stopped itself is finished by its order, not by
	// fixing and re-verifying: the gate's block is the stop's remedy
	// (engine.LoopStop), as every other printer of the stop prints it, in
	// place of the gate's own advice and grant footer (bts #29).
	var stop *engine.LoopStop
	if lastEntry.Status == "failed" {
		if s := engine.LoopStopAt(root, recipe, *lastEntry); s.Spec && s.Lifted == "" {
			stop = &s
		}
	}
	for _, g := range roundGates {
		if stop == nil {
			if out, blocked := h.gateBlock(root, recipe.ID, g.Gate, g.Body); blocked {
				return out, nil
			}
			continue
		}
		head := fmt.Sprintf("DONE is held by %s: the verify loop stopped at round %d on %s with %d critical, %d major, %d minor [resolvable] open, "+
			"and no override of the gate is in force.\n",
			g.Gate, lastEntry.Iteration, lastVerifyLabel(lastEntry), lastEntry.Critical, lastEntry.Major, lastEntry.EffectiveResolvable())
		if out, blocked := h.gateBlockAs(root, recipe.ID, g.Gate, head+stop.Remedy()); blocked {
			return out, nil
		}
	}

	// 2b. Rule 3 hard gate: verified documents must be UNCHANGED since
	// their last verification. Mandatory verification was prompt-level
	// until v0.9.x; the content hash recorded by `recipe log --doc` makes
	// it machine-checkable, and because that hash lives in the tracked
	// verify-log it holds in a worktree too. No recorded revision →
	// nothing enforceable (legacy recipes) — gates 1-2 still apply.
	// Fail-open on read errors: a tooling failure is not a verification
	// veto (same policy as the BTS-BLOCK count below).
	if dirty, derr := state.DirtyVerifiedDocs(root, recipe.ID); derr != nil {
		fmt.Fprintf(errW(),
			"[bts] warning: dirty-doc check failed: %v (proceeding without check)\n", derr)
	} else if len(dirty) > 0 {
		return blockOutput(ruleThreeBlock(root, recipe.ID, dirty,
			fmt.Sprintf("Re-verify the modified doc(s), record with `bts recipe log %s --from-verification .bts/specs/recipes/%s/verification.md --doc <doc-path>`, then re-emit DONE.", recipe.ID, recipe.ID),
			"Then re-emit DONE.")), nil
	}

	// The document the round read, which the steps below send an edit to:
	// final.md is its copy, and an edit to final.md alone is refused by
	// 2b-bis.
	roundDoc := lastEntry.Doc
	if roundDoc == "" {
		roundDoc = "draft.md"
	}

	// 2b-bis. DONE certifies final.md, the document /bts-implement builds
	// from: it is the text the round read, apart from its Known
	// Uncertainties (issue #194).  After rule 3, so the round's document
	// is there to compare with.  It takes no override.  Only while the
	// spec loop runs: past DONE, /bts-sync and review proposals rewrite
	// final.md by design, and a stray DONE marker there must not be told
	// to copy draft.md over that work.
	if state.Rule3Applies(recipe.Phase) {
		if body := engine.CheckFinalIsVerifiedDraft(root, recipe.ID, lastEntry); body != "" {
			if stop != nil {
				// A stopped loop's order writes final.md with the open
				// findings under its Known Uncertainties (bts #29): a plain
				// copy would drop them, so the order is the way on.
				body = fmt.Sprintf("DONE is held by final_is_verified_draft: final.md is not yet round %d's text with the open findings "+
					"under its '## Known Uncertainties', and the verify loop stopped, so the order writes it.\n%s",
					lastEntry.Iteration, stop.Remedy())
			}
			return blockOutput(body), nil
		}
	}

	// 2c. Deferred minors must be declared as Known Uncertainties entries
	// (### U-NNN) so /bts-implement inherits the watch-list (blueprint
	// rule 3b). Without this, deferred findings silently vanish between
	// spec and implementation.
	if lastEntry.MinorDeferred > 0 {
		specPath := engine.SpecFile(root, recipe.ID)
		if all, _, uerr := engine.CheckKnownUncertainties(specPath); uerr == nil && len(all) == 0 {
			body := fmt.Sprintf(
				"%d minor [deferred] finding(s) recorded but %s has no '## Known Uncertainties' entries (### U-NNN form). Per blueprint rule 3b, append each deferred minor with its Why-deferred: line to %s, re-run /bts-verify (the append is a modification — rule 3), copy it to final.md again, then re-emit DONE.",
				lastEntry.MinorDeferred, filepath.Base(specPath), roundDoc)
			if stop != nil {
				// The verify loop stopped: an edit to draft.md is the dead
				// end the round-cap order exists to avoid (bts #29).  The
				// entries go in final.md, which no round reads.
				body = fmt.Sprintf(
					"%d minor [deferred] finding(s) recorded but %s has no '## Known Uncertainties' entries (### U-NNN form). "+
						"The verify loop has stopped, so do not edit %s: write them in final.md, as the order "+
						"`bts recipe assess-precheck %s` prints says, then re-emit DONE.",
					lastEntry.MinorDeferred, filepath.Base(specPath), lastEntry.Doc, recipe.ID)
			}
			// Pinned to the spec file it reads, as falsifier_assigned is
			// (engine.GateReadsSpecFile, issue #195).
			if out, blocked := h.gateBlock(root, recipe.ID, "deferred_minors_declared", body); blocked {
				return out, nil
			}
		}
	}

	// 2c-bis. Every invariant the spec declares must name what would prove
	// it false. Without this, completion certifies that three agents read
	// the same prose and agreed, which is not evidence that anything was
	// ever executed. On one measured recipe, nine of seventeen CRITICAL
	// findings were questions a single command answers, and the spec named
	// a falsifier for none of its nine invariants.
	if recipe.Type == "blueprint" {
		specPath := engine.SpecFile(root, recipe.ID)
		if data, rerr := os.ReadFile(specPath); rerr == nil {
			if uncovered := engine.FalsifierCoverage(string(data)); len(uncovered) > 0 {
				ids := make([]string, 0, len(uncovered))
				for _, u := range uncovered {
					ids = append(ids, u.ID)
				}
				// Pinned to the document whose invariants were read, not to
				// lastEntry.Doc — the DONE-path gates resolve that to
				// draft.md, and an override pinned there would survive
				// every later edit to final.md, which is the text it
				// excused. The subject is the spec as it stands, which is
				// the question the pin asks (engine.GateReadsSpecFile, so
				// SubjectOf gives engine.SpecFileSubject), as for step 2c
				// (issue #195).
				body := fmt.Sprintf(
					"%s declares %d invariant(s) with no falsifier: %s. Add a row in %s naming the test, probe or observation that would go red for each — the name only, not what it asserts. Then re-verify %s (the edit is a modification — rule 3), copy it to final.md again, and re-emit DONE.",
					filepath.Base(specPath), len(uncovered), strings.Join(ids, ", "), roundDoc, roundDoc)
				if stop != nil {
					// The verify loop stopped: re-verifying draft.md is not
					// the way on (bts #29), and final.md is draft.md plus its
					// Known Uncertainties, so the order's grant on final.md
					// records the gap.
					body = fmt.Sprintf(
						"%s declares %d invariant(s) with no falsifier: %s. The verify loop has stopped, so do not edit %s: "+
							"once final.md is written, grant falsifier_assigned on it as the order `bts recipe assess-precheck %s` prints says, "+
							"name the missing falsifiers to the user, then re-emit DONE.",
						filepath.Base(specPath), len(uncovered), strings.Join(ids, ", "), lastEntry.Doc, recipe.ID)
				}
				if out, blocked := h.gateBlock(root, recipe.ID, "falsifier_assigned", body); blocked {
					return out, nil
				}
			}
		}
	}

	// 2d. Blueprint-only changelog gate: sync-check-after-last-modification
	// (rule 8, {gate: hard}). The simulate-at-least-once gate (old rule 5)
	// is gone with simulation itself (prove-stage-design.md, decision 6).
	if recipe.Type == "blueprint" {
		owed, cerr := engine.SyncCheckOwed(root, recipe.ID)
		if cerr != nil {
			return blockOutput(fmt.Sprintf(
				"Cannot read changelog.jsonl (%v). Rule 4 requires every action logged; the sync-check completion gate needs the log.",
				cerr,
			)), nil
		}
		if owed {
			return blockOutput(
				"sync-check has not passed since the last draft modification. Rule 8: run /bts-sync-check (it logs a pass entry via `bts sync-check`), then re-emit DONE."), nil
		}
	}

	// 3. Block on unresolved [!BTS-BLOCK] callouts. These represent
	// reviewer-flagged spec issues that must be addressed (or downgraded
	// to a non-blocking comment) before the spec can finalize. The check
	// re-parses the source markdown — manifest counts may be stale if
	// callouts were edited without running `bts comment apply --finalize`.
	//
	// On parse error (recipe dir missing, file unreadable), surface the
	// failure to stderr but DO NOT block — a parse failure is a tooling
	// problem, not a reviewer veto. Conservative fail-open here is fine
	// because gates 1+2 already enforce verification soundness.
	blocking, err := comment.CountBlockingComments(recipeDir)
	if err != nil {
		fmt.Fprintf(errW(),
			"[bts] warning: could not count BTS-BLOCK comments in %s: %v (proceeding without check)\n",
			recipeDir, err)
	} else if blocking > 0 {
		return blockOutput(fmt.Sprintf(
			"%d BTS-BLOCK comment(s) unresolved. Run `bts comment list %s` to see them, then `/bts-comment-apply %s` to incorporate.",
			blocking, recipe.ID, recipe.ID,
		)), nil
	}

	// All clear — allow completion. Sprint 9 P21: normalize level and
	// iteration from the authoritative verify-log entry we just read.
	// handleSpecDone is only reached when the last entry is converged
	// (critical=0, major=0, minor_resolvable=0) — that IS Level 3.0 by
	// definition, so we set it explicitly to prevent recipe.json from
	// drifting (e.g. r-018 was phase=simulate, level=0 because finalize
	// was never emitted). Iteration stays monotonic — only raises.
	prevPhase := recipe.Phase
	recipe.Phase = "finalize"
	recipe.Level = 3.0
	if lastEntry.Iteration > recipe.Iteration {
		recipe.Iteration = lastEntry.Iteration
	}
	if err := state.SaveRecipeState(root, recipe); err != nil {
		return nil, fmt.Errorf("save recipe state: %w", err)
	}
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      recipe.ID,
		Phase:         "finalize",
		PreviousPhase: prevPhase,
	})
	_ = state.LogMarkerPassed(root, recipe.ID, prevPhase, "finalize", h.passed(engine.MarkerDone))

	fmt.Fprintf(errW(), "[bts] Spec verified ✓ Next: /bts-implement %s\n", recipe.ID)
	if offer := orcaContinueOffer(root, recipe); offer != "" {
		fmt.Fprintf(errW(), "[bts] %s\n", offer)
	}
	return &HookOutput{}, nil
}

// handleImplementDone validates implementation completion via tasks.json + test-results.json.
func (h *stopHandler) handleImplementDone(root string, recipe *state.RecipeState) (*HookOutput, error) {
	implCmd := fmt.Sprintf("/bts-implement %s", recipe.ID)
	if recipe.Type == "fix" {
		implCmd = fmt.Sprintf("/bts-recipe-fix %s", recipe.ID)
	}

	// 1. Check tasks.json
	tasks, err := state.LoadTaskState(root, recipe.ID)
	if err != nil {
		return blockOutput(fmt.Sprintf("No tasks.json found. Run %s to decompose tasks.", implCmd)), nil
	}

	// Only done and skipped are finished.  Any other word (todo, doing, a
	// typo) used to pass as done, because only blocked, pending and
	// in_progress were counted (trial problem #54).
	var blocked, pending int
	for _, t := range tasks.Tasks {
		switch t.Status {
		case "done", "skipped":
		case "blocked":
			blocked++
		default:
			pending++
		}
	}

	if blocked > 0 {
		return blockOutput(fmt.Sprintf(
			"Implementation incomplete: %d task(s) blocked. Resolve blocked tasks before completing.",
			blocked,
		)), nil
	}

	if pending > 0 {
		return blockOutput(fmt.Sprintf(
			"Implementation incomplete: %d task(s) not done or skipped. Run %s to complete remaining tasks.",
			pending, implCmd,
		)), nil
	}

	// 2. Check test-results.json
	testResults, err := state.LoadTestResults(root, recipe.ID)
	if err != nil {
		return blockOutput(fmt.Sprintf("No test-results.json found. Run %s to run tests.", implCmd)), nil
	}

	if testResults.Status != "pass" {
		if testResults.TimedOut {
			return blockOutput(fmt.Sprintf("Tests not passing: %s.", testResults.NotPassing())), nil
		}
		return blockOutput(fmt.Sprintf(
			"Tests not passing: %s. Run %s to fix and re-test.",
			testResults.NotPassing(), implCmd,
		)), nil
	}
	if out := testsCoverCurrentCode(root, recipe.ID, testResults); out != nil {
		return out, nil
	}
	if recipe.Type == "build" {
		if out := h.implementGate(root, recipe.ID, "falsifiers_green", buildFalsifiersGreen(root, recipe.ID)); out != nil {
			return out, nil
		}
		if out := h.implementGate(root, recipe.ID, "falsifiers_able_to_fail", buildFalsifiersAbleToFail(root, recipe.ID)); out != nil {
			return out, nil
		}
	}
	if out := generatedCurrent(root, recipe.ID); out != nil {
		return out, nil
	}
	if out := h.implementGate(root, recipe.ID, "interrogate_clean", interrogateClean(root, recipe.ID)); out != nil {
		return out, nil
	}
	if out := h.implementGate(root, recipe.ID, "app_proven", appProven(root, recipe.ID)); out != nil {
		return out, nil
	}

	// 3. Check that review has run (review.md exists)
	reviewPath := filepath.Join(state.RecipeDir(root, recipe.ID), "review.md")
	if _, err := os.Stat(reviewPath); os.IsNotExist(err) {
		if out := h.implementGate(root, recipe.ID, "review_before_done",
			blockOutput(fmt.Sprintf("No review.md found. Run %s to complete review.", implCmd))); out != nil {
			return out, nil
		}
	} else if out := reviewCriticalsProven(reviewPath); out != nil {
		return out, nil
	}

	// 4. Check that sync has run (deviation.md exists)
	deviationPath := filepath.Join(state.RecipeDir(root, recipe.ID), "deviation.md")
	if _, err := os.Stat(deviationPath); os.IsNotExist(err) {
		if out := h.implementGate(root, recipe.ID, "sync_after_test",
			blockOutput(fmt.Sprintf("No deviation.md found. Run %s to sync spec with code.", implCmd))); out != nil {
			return out, nil
		}
	}
	// deviation.md content is a REPORT, not a gate.
	// Deviations and not-implemented items become follow-up work,
	// not blockers for the current recipe's completion.

	// 5. Known Uncertainties gate (Phase 8.2).
	finalPath := filepath.Join(state.RecipeDir(root, recipe.ID), "final.md")
	if out := uncertaintiesResolved(finalPath, implCmd); out != nil {
		return out, nil
	}

	// 5b. Deviation schema gate (Phase 16): every row in deviation.md
	// must carry an ID, at least one Driver from the vocabulary, and a
	// valid Severity. Critical-level findings (missing ID / missing
	// driver) block completion; lower severities surface via
	// `bts validate`.  The refusal names every problem in the file, not
	// the first, so the writer fixes it in one pass (bts #84).
	devIssues := engine.CheckDeviationSchema(deviationPath)
	blocking := 0
	for _, issue := range devIssues {
		if issue.Severity == "critical" {
			blocking++
		}
	}
	if blocking > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "deviation.md schema failure: %d critical problem(s) block completion. Fix every row below in one pass (`bts validate` lists the same):", blocking)
		for _, issue := range devIssues {
			fmt.Fprintf(&b, "\n- [%s] %s", issue.Severity, issue.Detail)
		}
		return blockOutput(b.String()), nil
	}

	// 6. Modify scope gate (Phase 14): for Action=="modify" tasks,
	// CheckModifyScope with the real project root runs the
	// scope_symbol_missing check that the static validator cannot do
	// (it needs filesystem access to the target file). critical
	// findings block; lower severities are already caught by
	// `bts validate`.
	tasksPath := filepath.Join(state.RecipeDir(root, recipe.ID), "tasks.json")
	for _, issue := range engine.CheckModifyScope(finalPath, tasksPath, root) {
		if issue.Severity == "critical" {
			return blockOutput(fmt.Sprintf(
				"%s — %s. Resolve modify_scope violations before completing.",
				issue.Claim, issue.Detail,
			)), nil
		}
	}

	// All clear — mark as complete, with the files the recipe changed (bts
	// #149): a later item of its feature that changes one of them is
	// judged against this record, and another item's record answers for
	// this recipe's files.  With no start to diff from, none are recorded.
	prevPhase := recipe.Phase
	if err := state.RecordFixChanges(root, recipe); err != nil {
		fmt.Fprintf(errW(), "[bts] %s's changed files are not recorded: %v\n", recipe.ID, err)
	}
	recipe.Phase = "complete"
	if err := state.SaveRecipeState(root, recipe); err != nil {
		return nil, fmt.Errorf("save recipe state: %w", err)
	}
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      recipe.ID,
		Phase:         "complete",
		PreviousPhase: prevPhase,
	})
	_ = state.LogMarkerPassed(root, recipe.ID, prevPhase, "complete", h.passed(engine.MarkerImplementDone))

	if recipe.Feature != "" {
		return featureDoneHint(root, recipe, "Implementation complete."), nil
	}
	if err := state.MarkRoadmapItemDone(root, recipe.ID); err != nil {
		fmt.Fprintf(errW(), "warning: update roadmap: %v\n", err)
	}
	return roadmapHint(root, "Implementation complete."), nil
}

// testsCoverCurrentCode is gate tests_cover_current_code: a passing test
// run counts only for the code it ran on. `bts test run` records
// state.RecipeImplHash (the task files, or for a recipe without tasks.json
// the whole project, state.TreeHash); when the code hashes differently now,
// the pass describes code that no longer exists — typically a fix made
// after the review, which re-running the tests is cheap enough to cover.
//
// It is deliberately not overridable: the remedy is always to re-run the
// tests, so an override could only ever mean "skip testing this code".
//
// A result with no recorded hash (written before the field existed, or
// outside a git repository by a recipe with no tasks.json) passes; `bts
// doctor` reports it. A hash that
// cannot be computed now passes with a warning, so a read failure degrades
// coverage instead of manufacturing a block.
func testsCoverCurrentCode(root, recipeID string, tr *state.TestResults) *HookOutput {
	if tr.ImplHash == "" {
		return nil
	}
	current, err := state.RecipeImplHash(root, recipeID)
	if err != nil {
		fmt.Fprintf(errW(),
			"[bts] warning: code fingerprint check failed: %v (proceeding without check)\n", err)
		return nil
	}
	if current == tr.ImplHash {
		return nil
	}
	rerun := fmt.Sprintf("bts test run %s --cmd \"<test command>\"", recipeID)
	if tr.Command != "" {
		rerun = fmt.Sprintf("bts test run %s --cmd %q", recipeID, tr.Command)
	}
	return blockOutput(fmt.Sprintf(
		"Tests passed on different code: the code changed (a file tasks.json names, or for a "+
			"recipe without one, any project file outside .bts/, .claude/ and .verify/) after "+
			"the last `bts test run` recorded its result. Re-run the tests on the code "+
			"as it is now:\n  %s\nthen complete again.", rerun))
}

// uncertaintiesResolved is gate uncertainties_resolved: every entry in
// final.md's "## Known Uncertainties" section carries Resolved:, Diverged:
// or Still-unknown:.  The skill promises this at Step 5.7; the hook
// enforces it.  A spec that cannot be read passes, like the other gates.
func uncertaintiesResolved(finalPath, implCmd string) *HookOutput {
	_, unresolved, err := engine.CheckKnownUncertainties(finalPath)
	if err != nil || len(unresolved) == 0 {
		return nil
	}
	ids := make([]string, 0, len(unresolved))
	for _, u := range unresolved {
		ids = append(ids, u.ID)
	}
	return blockOutput(fmt.Sprintf(
		"Known Uncertainties unresolved (%d entr(y|ies): %s). Re-run Step 5.7 of %s to classify each as Resolved [L4]: (a test or command confirmed it; [L5] if the app was driven), Diverged: or Still-unknown:. A reasoned or unlevelled Resolved does not count.",
		len(unresolved), strings.Join(ids, ", "), implCmd,
	))
}

// reviewCriticalsProven is gate review_criticals_proven: every critical in
// review.md's <bts-review-findings> block carries the run that shows it
// (or, for a security finding, the scenario). `bts recipe log --action
// review` already refuses a review without that; this catches review.md
// edited after it was logged.
//
// Not overridable: the remedy is to run the falsifier or downgrade the
// finding to major, both cheap and both honest about what is known.
//
// A review.md with no block at all was written before the block existed;
// it passes, and `bts doctor` reports it.
func reviewCriticalsProven(reviewPath string) *HookOutput {
	data, err := os.ReadFile(reviewPath)
	if err != nil {
		fmt.Fprintf(errW(), "[bts] warning: read review.md: %v (proceeding without check)\n", err)
		return nil
	}
	_, perr := engine.ParseReviewFindingsBlock(data)
	if perr == nil || errors.Is(perr, engine.ErrNoReviewFindingsBlock) {
		return nil
	}
	return blockOutput(fmt.Sprintf(
		"review.md: %v.\nA critical code-review finding needs the run that shows it "+
			"(or, for a security finding, the scenario). Run its falsifier and record the output, "+
			"or downgrade it to major (bts-review Step 4.2), then complete again.", perr))
}

// handleFixDone validates fix recipe completion via fix-spec.md + test-results.json.
func (h *stopHandler) handleFixDone(root string, recipe *state.RecipeState) (*HookOutput, error) {
	// 1. Check fix-spec.md exists
	fixSpecPath := filepath.Join(state.RecipeDir(root, recipe.ID), "fix-spec.md")
	if _, err := os.Stat(fixSpecPath); os.IsNotExist(err) {
		return blockOutput("No fix-spec.md found. Create fix spec before completing."), nil
	}

	// 1b. Rule 3 hard gate — same as spec DONE: the verified fix-spec
	// must be unchanged since its last verification. (Applies only when
	// a verified revision was recorded; legacy fix recipes pass through.)
	if dirty, derr := state.DirtyVerifiedDocs(root, recipe.ID); derr != nil {
		fmt.Fprintf(errW(),
			"[bts] warning: dirty-doc check failed: %v (proceeding without check)\n", derr)
	} else if len(dirty) > 0 {
		return blockOutput(ruleThreeBlock(root, recipe.ID, dirty,
			fmt.Sprintf("Re-verify the modified doc(s), record with `bts recipe log %s --from-verification ... --doc <doc-path>`, then re-emit FIX DONE.", recipe.ID),
			"Then re-emit FIX DONE.")), nil
	}

	// 2. Check test-results.json
	testResults, err := state.LoadTestResults(root, recipe.ID)
	if err != nil {
		return blockOutput("No test-results.json found. Run tests before completing fix."), nil
	}

	if testResults.Status != "pass" {
		if testResults.TimedOut {
			return blockOutput(fmt.Sprintf("Tests not passing: %s.", testResults.NotPassing())), nil
		}
		return blockOutput(fmt.Sprintf("Tests not passing: %s. Fix and re-test.", testResults.NotPassing())), nil
	}
	if out := testsCoverCurrentCode(root, recipe.ID, testResults); out != nil {
		return out, nil
	}
	// The fix recipe's Step 9 runs the prove stage; its records gate the
	// fix as they gate an implementation, and a user who decides to finish
	// without the interrogate round or the drive records that the same way
	// (issue #165).  A fix writes no tasks.json, so the override is pinned
	// to the whole tree's fingerprint and any later edit makes it stale.
	if out := h.implementGate(root, recipe.ID, "interrogate_clean", interrogateClean(root, recipe.ID)); out != nil {
		return out, nil
	}
	if out := h.implementGate(root, recipe.ID, "app_proven", appProven(root, recipe.ID)); out != nil {
		return out, nil
	}

	// All clear — mark as complete, with the files the fix changed (bts
	// #313): what answers an amended recipe's drift, and the fix's own
	// fingerprint.  With no start to diff from, none are recorded.
	prevPhase := recipe.Phase
	if err := state.RecordFixChanges(root, recipe); err != nil {
		fmt.Fprintf(errW(), "[bts] %s's changed files are not recorded: %v\n", recipe.ID, err)
	}
	recipe.Phase = "complete"
	if err := state.SaveRecipeState(root, recipe); err != nil {
		return nil, fmt.Errorf("save recipe state: %w", err)
	}
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      recipe.ID,
		Phase:         "complete",
		PreviousPhase: prevPhase,
	})
	_ = state.LogMarkerPassed(root, recipe.ID, prevPhase, "complete", h.passed(engine.MarkerFixDone))

	if recipe.Feature != "" {
		return featureDoneHint(root, recipe, "Fix complete."), nil
	}
	if err := state.MarkRoadmapItemDone(root, recipe.ID); err != nil {
		fmt.Fprintf(errW(), "warning: update roadmap: %v\n", err)
	}
	return roadmapHint(root, "Fix complete."), nil
}

// featureDoneHint replaces the roadmap hint for a recipe that is one item of
// a feature: what comes next is the feature manager's call, not the next
// roadmap item.  It says whether the phase observer's sync reached the
// feature store.
func featureDoneHint(root string, recipe *state.RecipeState, prefix string) *HookOutput {
	where := "its records are in the feature store"
	if feature.Behind(root, recipe) {
		where = "its records did not reach the feature store yet (the next session start retries, or run bts feature harvest)"
		// No retry takes a superseded attempt's records (bts #218).
		if why := feature.Superseded(root, recipe.ID); why != "" {
			where = "its records will not reach the feature store: " + why
		}
	}
	fmt.Fprintf(errW(), "[bts] %s %s is item %s (attempt %d) of feature %s; %s, and the feature's manager decides what is next.\n",
		prefix, recipe.ID, recipe.FeatureItem, recipe.FeatureAttempt, recipe.Feature, where)
	return &HookOutput{}
}

// roadmapHint logs roadmap progress to stderr (Stop hook cannot use hookSpecificOutput).
func roadmapHint(root string, prefix string) *HookOutput {
	done, total, nextItem := state.RoadmapProgress(root)
	if total > 0 {
		hint := fmt.Sprintf("Roadmap: %d/%d done.", done, total)
		if nextItem != "" {
			hint += fmt.Sprintf(" Next: %s — run /bts-recipe-blueprint to start.", nextItem)
		}
		fmt.Fprintf(errW(), "[bts] %s %s\n", prefix, hint)
	}
	return &HookOutput{}
}

func blockOutput(reason string) *HookOutput {
	return &HookOutput{
		Decision: "block",
		Reason:   reason,
	}
}

func readLastVerifyEntry(path string) (*state.VerifyLogEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var last state.VerifyLogEntry
	found := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var entry state.VerifyLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		last = entry
		found = true
	}

	if !found {
		return nil, fmt.Errorf("empty verify log")
	}

	return &last, nil
}

// overrideAllows reports whether a recorded operator override lets this
// turn proceed past `gate`, and the note to print when it does.
//
// An override is deliberately noisy rather than silent. The point is not
// to make the gate stop mattering — it is to make the bypass leave a
// mark, on this turn's stderr and in the recipe's tracked state, instead
// of happening outside the system where nothing can see it.
//
// A stale override — one granted on a different revision — does NOT
// apply. The operator weighed a specific text; an edit since then is
// exactly when that judgement has to be made again.

// gateBlock renders a hard-gate block, first honouring any recorded
// override for that gate. It returns (nil, false) when an override
// applies, so the caller falls through to the next gate.
//
// What the gate judges, which an override must be pinned to, comes from
// engine.SubjectOf: the gate registry, not the call site, says which
// subject a gate has, so the hook and every report of an override read
// the same one (issue #182).
//
// Every overridable gate goes through here so the footer names the grant
// invocation the CLI will actually accept. Before this, one hard-coded
// footer served all of them and named `--finding <F-...>` for gates that
// fire on rounds with no findings at all.
func (h *stopHandler) gateBlock(root, recipeID, gate, body string) (*HookOutput, bool) {
	subject := engine.SubjectOf(root, recipeID, gate)
	if rec, note := overrideAllows(root, recipeID, gate, subject); rec != nil {
		fmt.Fprintf(errW(), "[bts] %s\n", note)
		h.apply(*rec)
		return nil, false
	}
	if footer := overrideFooter(root, recipeID, gate, subject); footer != "" {
		body += "\n\n" + footer
	}
	return blockOutput(body), true
}

// gateBlockAs is gateBlock with a block that already says how to proceed
// past the gate, so no grant footer is added: a stopped verify loop's
// remedy names its grants itself (engine.LoopStop).
func (h *stopHandler) gateBlockAs(root, recipeID, gate, block string) (*HookOutput, bool) {
	subject := engine.SubjectOf(root, recipeID, gate)
	if rec, note := overrideAllows(root, recipeID, gate, subject); rec != nil {
		fmt.Fprintf(errW(), "[bts] %s\n", note)
		h.apply(*rec)
		return nil, false
	}
	return blockOutput(block), true
}

// overrideFooter names how to record a decision to proceed past gate,
// which judges subject: the grant command, or, when grant would refuse on
// the gate's state (engine.OverridePinFor), why no override helps now.
func overrideFooter(root, recipeID, gate string, subject engine.GateSubject) string {
	if !engine.IsOverridableGate(gate) {
		return ""
	}
	if engine.GatePinsCode(gate) {
		// On cool-crow the user said to finish without the remaining
		// steps, and with no recorded way the session cancelled a finished
		// recipe (trial problem #125).
		return fmt.Sprintf(
			"If the user decides to finish without this step, record that rather than working around it:\n"+
				"  bts recipe override grant %s --gate %s --no-findings --reason \"<the user's decision>\"\n"+
				"It is pinned to the code as it is now, and the recipe reports as overridden in status, doctor "+
				"and stats.  Do not cancel a finished recipe or move its phase by hand.",
			recipeID, gate)
	}
	pin, err := engine.OverridePinFor(root, recipeID, gate, subject)
	if err != nil {
		return "No override granted now can get DONE through: " + err.Error()
	}
	selector := "--no-findings"
	if engine.GateExcusesFindings(gate) {
		selector = "--finding <F-...>"
	}
	docArg := " --doc " + pin.Doc
	if pin.Doc == "" {
		// A legacy round that names no document: grant requires --doc.
		docArg = " --doc <doc>"
	}
	return fmt.Sprintf(
		"If proceeding is the right call, record it rather than working around it:\n"+
			"  bts recipe override grant %s --gate %s%s \\\n"+
			"      %s --reason \"<why this is acceptable>\"\n"+
			"The recipe then reports as overridden in status, doctor and stats — which an "+
			"undocumented bypass does not.",
		recipeID, gate, docArg, selector)
}

// implementGate applies a recorded override to the block of a gate about
// the code, at IMPLEMENT DONE or FIX DONE.  With one in force on the code
// as it is now, the gate is passed and says so; without one, the block
// names how the user's decision to finish without the step is recorded
// (trial problem #125).
func (h *stopHandler) implementGate(root, recipeID, gate string, out *HookOutput) *HookOutput {
	if out == nil || out.Decision != "block" {
		return out
	}
	subject := engine.SubjectOf(root, recipeID, gate)
	if subject.None {
		// No fingerprint (a recipe whose tasks name no file, outside a git
		// repository): `bts recipe override grant` refuses to record an
		// override it cannot pin, so the block names no grant, and the
		// reports count none in force (issue #196).
		return out
	}
	if rec, note := overrideAllows(root, recipeID, gate, subject); rec != nil {
		fmt.Fprintf(errW(), "[bts] %s\n", note)
		h.apply(*rec)
		return nil
	}
	if footer := overrideFooter(root, recipeID, gate, subject); footer != "" {
		out.Reason += "\n" + footer
	}
	return out
}

// overrideAllows returns the override in force for a gate judging
// subject, with the note the hook prints when it applies it, or nil.  The
// subject comes from engine.SubjectOf, as it does for every report of an
// override, so they agree with the gate (issue #182).  A round that
// recorded no revision is judged at the document's revision now:
// engine.RoundSubject says why.
func overrideAllows(root, recipeID, gate string, subject engine.GateSubject) (*state.OverrideRecord, string) {
	if gate == "" || subject.None {
		return nil, ""
	}
	docBase, docHash := subject.Doc, subject.Rev
	// The CLI refuses to grant an override for a non-overridable gate,
	// but overrides.jsonl is a plain file in the repo. Re-check here so a
	// hand-written record cannot excuse a gate that protects the
	// integrity of the record rather than a judgement call.
	if !engine.IsOverridableGate(gate) {
		return nil, ""
	}
	records, err := state.ReadOverrides(root, recipeID)
	if err != nil || len(records) == 0 {
		return nil, ""
	}
	st := state.ActiveOverride(records, gate, docBase, docHash)
	if !st.Active && !st.Stale {
		// A grant on another document matches nothing here, which used to
		// pass in silence: a falsifier_assigned grant on draft.md, while
		// the gate reads final.md (issue #179).
		for _, i := range state.StandingOverrides(records) {
			if r := records[i]; r.Gate == gate && r.Doc != "" && docBase != "" && r.Doc != docBase {
				fmt.Fprintf(errW(),
					"[bts] the %s override was granted on %s, but the gate reads %s, so it does not apply — "+
						"grant it on %s if the judgement holds for that text\n",
					gate, r.Doc, docBase, docBase)
			}
		}
	}
	switch {
	case st.Active:
		note := fmt.Sprintf("proceeding past %s under a recorded override", gate)
		if n := len(st.Record.Findings); n > 0 {
			note += fmt.Sprintf(" excusing %d finding(s)", n)
		}
		note += ": " + firstLine(st.Record.Reason)
		return &st.Record, note
	case st.Stale && st.Record.DocHash == "":
		// Only a code gate's record with no fingerprint is stale unpinned
		// (state.ActiveOverride).  It may be a later line that replaced a
		// pinned grant, so the note names the latest record.
		fmt.Fprintf(errW(),
			"[bts] the latest %s override record is not pinned to the code, so it does not apply — "+
				"if the judgement holds for the code as it is, grant it again: grant pins it to the code\n", gate)
	case st.Stale:
		on := "an unrecorded revision"
		if docHash != "" {
			on = "revision " + shortRev(docHash)
		}
		fmt.Fprintf(errW(),
			"[bts] the %s override was granted on revision %s of %s but the gate judges %s, so it no longer applies — "+
				"if the judgement still holds, grant it again: grant pins it to the text the gate judges\n",
			gate, shortRev(st.Granted), docBase, on)
	}
	return nil, ""
}

// shortRev trims a digest to something a hook line can carry.
func shortRev(h string) string {
	h = strings.TrimPrefix(h, "sha256:")
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// firstLine trims a multi-line reason to something a hook line can carry.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return state.TruncateRunes(strings.TrimSpace(s), 160)
}
