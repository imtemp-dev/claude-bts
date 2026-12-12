package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// handleBuildSpecDone is <bts>DONE</bts> for a build recipe. The blueprint
// finalizes after rounds of verify, audit and simulate over prose converge;
// the build recipe takes its truth from runs instead, so its gates read
// what ran:
//
//   - skeleton_builds:    the skeleton compiles, on the code as it is now;
//   - falsifiers_red:     every invariant domain.md introduces has a test
//     that fails on that skeleton, and every one it carries has a test
//     that passes there (trial problem #41);
//   - build_review_clean: one full verify pass over the short final.md left
//     no critical or major finding, and final.md has not changed since, or
//     a clean delta review of what changed after it covers final.md now;
//   - build_verify_clean, in its place for an express recipe (feature
//     #132): the mechanical `bts verify` of final.md as it is now finds no
//     critical or major.
//
// Only build_review_clean takes an override, and only at what the review
// found and the text it read, while final.md's review loop is stopped: the
// owner's exit for a review stopped with findings open (issue #209),
// pinned to the text final.md's last round read (buildReviewGate).  The
// rest are not overridable: each remedy is to run something again, which
// is cheap, and an override could only mean "trust the prose instead".
func (h *stopHandler) handleBuildSpecDone(root string, recipe *state.RecipeState) (*HookOutput, error) {
	g := buildSpecGate(root, recipe)
	if g.gate != "" {
		return blockOutput(g.reason), nil
	}
	if g.excused != nil {
		fmt.Fprintf(errW(), "[bts] %s\n", g.note)
		h.apply(*g.excused)
	}

	prevPhase := recipe.Phase
	recipe.Phase = "finalize"
	recipe.Level = 3.0
	if err := state.SaveRecipeState(root, recipe); err != nil {
		return nil, fmt.Errorf("save recipe state: %w", err)
	}
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      recipe.ID,
		Phase:         "finalize",
		PreviousPhase: prevPhase,
	})
	// The record names the build_review_clean override it passed under,
	// or says none applied.
	_ = state.LogMarkerPassed(root, recipe.ID, prevPhase, "finalize", h.passed(engine.MarkerBuildDone))
	fmt.Fprintf(errW(), "[bts] Build spec ready ✓ skeleton builds, %d falsifier(s) red, %d carried green. Next: /bts-implement %s\n", g.introduced, g.carried, recipe.ID)
	if offer := orcaContinueOffer(root, recipe); offer != "" {
		fmt.Fprintf(errW(), "[bts] %s\n", offer)
	}
	return &HookOutput{}, nil
}

// buildGates is the build recipe's DONE gates read once: the first one not
// met, by name, with its message, or "" when all hold; introduced and
// carried count the invariants for the success line.
type buildGates struct {
	gate, reason        string
	introduced, carried int
	// excused is the build_review_clean override the gates hold by, with
	// the note DONE prints when it applies it.
	excused *state.OverrideRecord
	note    string
	// stop is final.md's stopped review when the block is its order.
	stop *engine.LoopStop
}

// buildSpecGate runs the build recipe's DONE gates in order.  The stop
// hook, the next-step hint and assess-precheck read the same answer, so
// the hint names what DONE would block on rather than guessing from the
// phase (trial problem #101), and none of them tells the session to review
// again beside an order that says to stop (issue #209's review).
func buildSpecGate(root string, recipe *state.RecipeState) buildGates {
	recipeDir := state.RecipeDir(root, recipe.ID)

	if open, derr := state.OpenDecisions(root, recipe.ID); derr == nil && len(open) > 0 {
		return buildGates{gate: "decisions", reason: fmt.Sprintf(
			"%d decision(s) still waiting on the user: %s. Get the answer and record it with "+
				"`bts recipe decision resolve %s <key> --answer \"...\"`, or retire the question with `bts recipe decision drop`.",
			len(open), decisionSummary(open), recipe.ID)}
	}

	finalPath := filepath.Join(recipeDir, "final.md")
	if _, err := os.Stat(finalPath); os.IsNotExist(err) {
		if recipe.IsExpress() {
			return buildGates{gate: "final_md", reason: fmt.Sprintf("No final.md. An express build recipe finalizes a short build spec "+
				"(bts-recipe-build, Build spec); write it, check it with `bts verify %s`, then complete.", finalRel(recipe.ID))}
		}
		return buildGates{gate: "final_md", reason: "No final.md. A build recipe finalizes a short build spec (bts-recipe-build, Build spec); " +
			"write it, review it once, then complete."}
	}

	ev, err := state.LoadBuildEvidence(root, recipe.ID)
	if err != nil {
		return buildGates{gate: "evidence", reason: fmt.Sprintf("build-evidence.json is unreadable (%v). Re-record it with "+
			"`bts check build` and `bts falsifier check --red`.", err)}
	}
	hash, herr := engine.CodeHash(root, recipe.ID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}

	if reason := engine.CheckSkeletonBuilds(ev, hash, recipe.ID); reason != "" {
		return buildGates{gate: "skeleton_builds", reason: reason}
	}

	intro, carr, derr := engine.DomainInvariantKinds(filepath.Join(recipeDir, "domain.md"))
	if derr != nil {
		return buildGates{gate: "domain", reason: fmt.Sprintf("domain.md invariants are unreadable (%v). The build recipe falsifies "+
			"each invariant in domain.md § 2.", derr)}
	}
	g := buildGates{introduced: len(intro), carried: len(carr)}
	block := func(gate, reason string) buildGates {
		g.gate, g.reason = gate, reason
		return g
	}
	if reason := engine.CheckFalsifiersRed(ev, intro, hash, recipe.ID); reason != "" {
		return block("falsifiers_red", reason)
	}
	if reason := engine.CheckCarriedGreen(ev, carr, hash, recipe.ID); reason != "" {
		return block("carried_green", reason)
	}

	// Every In Scope item has a line in final.md saying what holds it, or
	// which resolved decision changed it (trial problem #103).  Checked
	// before the review, since adding the section is an edit to review.
	if issues := engine.CheckScopeCoverage(finalPath); len(issues) > 0 {
		details := make([]string, 0, len(issues))
		for i, is := range issues {
			if i == 5 {
				details = append(details, fmt.Sprintf("and %d more", len(issues)-5))
				break
			}
			details = append(details, is.Detail)
		}
		return block("scope_coverage", "Scope coverage: "+strings.Join(details, " "))
	}

	if recipe.IsExpress() {
		if reason := buildVerifyClean(root, recipe.ID); reason != "" {
			return block("build_verify_clean", reason)
		}
		return g
	}
	reason, stop, rec, note := buildReviewGate(root, recipe)
	if reason != "" {
		g.stop = stop
		return block("build_review_clean", reason)
	}
	g.excused, g.note = rec, note
	return g
}

// BuildSpecGate is buildSpecGate for a command: the first build DONE gate
// not met and its message, or "" when every one holds.  bts recipe
// assess-precheck reads it on a build recipe, whose spec document is
// final.md and whose gates are these, not draft.md's verify history
// (trial problem #135).
func BuildSpecGate(root string, recipe *state.RecipeState) (gate, reason string) {
	g := buildSpecGate(root, recipe)
	return g.gate, g.reason
}

// finalRel is a recipe's final.md from the project root, as a command
// takes it.
func finalRel(recipeID string) string {
	return filepath.ToSlash(filepath.Join(".bts", "specs", "recipes", recipeID, "final.md"))
}

// buildVerifyClean is gate build_verify_clean, an express recipe's DONE
// gate in place of build_review_clean (feature #132): the mechanical
// `bts verify` of final.md, run here on final.md as it is now, finds no
// critical or major.  Express has no review round on final.md, whose
// review loop cost 19-121 active minutes per recipe; the code review at
// the end reads final.md with the code.  "" when it holds.
func buildVerifyClean(root, recipeID string) string {
	res, err := engine.VerifyDocument(filepath.Join(state.RecipeDir(root, recipeID), "final.md"), root, true)
	if err != nil {
		return fmt.Sprintf("final.md could not be checked (%v).", err)
	}
	if res.Summary.Critical == 0 && res.Summary.Major == 0 {
		return ""
	}
	var found []string
	for _, is := range res.Issues {
		if is.Severity != engine.SeverityCritical && is.Severity != engine.SeverityMajor {
			continue
		}
		found = append(found, fmt.Sprintf("%s %s %s: %s", is.Severity, is.Category, is.Claim, state.TruncateRunes(is.Detail, 200)))
	}
	if len(found) > 5 {
		found = append(found[:5], fmt.Sprintf("and %d more", len(found)-5))
	}
	return fmt.Sprintf("`bts verify` finds %d critical and %d major in final.md: %s. "+
		"Fix each where it lives (final.md, the skeleton, or a falsifier), rerun what the fix touched, and check again with "+
		"`bts verify %s`. An express recipe has no review round on final.md; the code review at the end reads it with the code.",
		res.Summary.Critical, res.Summary.Major, strings.Join(found, "; "), finalRel(recipeID))
}

// buildFalsifiersRecorded reports whether falsify's own work is done:
// every introduced invariant red and every carried one green on the
// current code.
func buildFalsifiersRecorded(root string, recipe *state.RecipeState) bool {
	ev, err := state.LoadBuildEvidence(root, recipe.ID)
	if err != nil {
		return false
	}
	intro, carr, derr := engine.DomainInvariantKinds(filepath.Join(state.RecipeDir(root, recipe.ID), "domain.md"))
	if derr != nil || len(intro)+len(carr) == 0 {
		return false
	}
	hash, _ := engine.CodeHash(root, recipe.ID)
	return engine.CheckFalsifiersRed(ev, intro, hash, recipe.ID) == "" && engine.CheckCarriedGreen(ev, carr, hash, recipe.ID) == ""
}

// buildTailHint is the next step for a build recipe in phase falsify,
// which covers steps 8 to 13: falsify, the empirical questions, final.md,
// its one review and DONE.  Keyed to the phase alone, the hint said "Run
// /bts-falsify" through all of them, four times on swift-eagle after its
// falsifiers were recorded, once at SessionStart after a compaction (trial
// problem #101).
func buildTailHint(root string, recipe *state.RecipeState) string {
	if !buildFalsifiersRecorded(root, recipe) {
		return fmt.Sprintf("Run /bts-falsify %s: one failing test per invariant, recorded with `bts falsifier run`.", recipe.ID)
	}
	g := buildSpecGate(root, recipe)
	switch {
	case g.gate == "" && g.excused != nil:
		return fmt.Sprintf("Every build gate holds for %s, build_review_clean under the override in force on final.md: output the "+
			"DONE marker (bts-recipe-build step 13).", recipe.ID)
	case g.gate == "":
		return fmt.Sprintf("Every build gate holds for %s: output the DONE marker (bts-recipe-build step 13).", recipe.ID)
	case g.stop != nil:
		// The order is longer than a hint carries, and its grant command
		// must not be cut: the one-line summary says where it is printed.
		return g.stop.Summary()
	case g.gate == "final_md":
		if recipe.IsExpress() {
			return fmt.Sprintf("Falsifiers are recorded for %s. Write final.md (bts-recipe-build step 10, the short express form), "+
				"then check it with `bts verify %s` (express step 11).", recipe.ID, finalRel(recipe.ID))
		}
		return fmt.Sprintf("Falsifiers are recorded for %s. Write final.md (bts-recipe-build step 10), then review it once (step 11).", recipe.ID)
	default:
		// The whole reason, not its first sentence: a gate's message
		// carries its instruction for a recipe whose held templates
		// predate the gate, and the cut left cool-crow's SessionStart with
		// "final.md has no Scope coverage section." alone (trial problem
		// #123).
		return fmt.Sprintf("Next for %s (DONE gate %s): %s", recipe.ID, g.gate, state.TruncateRunes(g.reason, 900))
	}
}

// firstSentence cuts a gate message at its first sentence, for a hint.
func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 {
		s = s[:i+1]
	}
	return state.TruncateRunes(s, 300)
}

// buildStep52Gaps is Step 5.2's work still to do: what gate
// falsifiers_able_to_fail finds missing for the introduced invariants, a
// clause per kind, less the runs the code changed after, which the
// Completion step reruns.  A run that survived, timed out, ran a command
// since repointed or placed its patch before bts #268 is not done (bts
// #299): the hint used to count only the invariants with no run at all.
func buildStep52Gaps(root string, recipe *state.RecipeState) []string {
	ev, err := state.LoadBuildEvidence(root, recipe.ID)
	if err != nil {
		return nil
	}
	intro, _, derr := engine.DomainInvariantKinds(filepath.Join(state.RecipeDir(root, recipe.ID), "domain.md"))
	if derr != nil {
		return nil
	}
	gaps, _ := engine.FalsifierProofGaps(ev, intro, "")
	return gaps
}

// buildReviewGate is gate build_review_clean: final.md had one full
// review, and either that pass left no critical or major and final.md is
// unchanged since, or every delta review after it was clean and the last
// one read the final.md on disk. One review, not a loop: minors are fixed
// or declared under Known Uncertainties, and nothing waits for a
// replicated clean pass.
//
// The delta path is trial problem #45: any edit to final.md after the
// review, a minor's fix included, used to need another full pass, and the
// fix text bred new minors in it. A delta review of the changed sections
// now absorbs a fix; a delta that finds a critical or major does not, and
// sends final.md back to a full pass (state.DeltaChain).
//
// What the review found, and final.md's text since, are excused only while
// final.md's review loop is stopped, by the round cap or the convergence
// budget, and an override of the gate is in force on the text its last
// round read (issue #209); the record (a review, a full one, a revision the
// last delta read) and the documents the review read beside final.md
// still hold then.  At a stop with no override in force, the block is the
// stop's order, returned as stop too: the grant at the cap, the user's
// choice at the budget.  Otherwise it is the gate's advice to fix and
// review again.  reason is "" when the gate holds; excused is then the
// override it holds by, if any, with the note DONE prints.
func buildReviewGate(root string, recipe *state.RecipeState) (reason string, stop *engine.LoopStop, excused *state.OverrideRecord, note string) {
	out, findings := buildReviewCheck(root, recipe.ID, false)
	switch {
	case out == nil:
		return "", nil, nil, ""
	case !findings:
		return out.Reason, nil, nil, ""
	}
	s, stopped := engine.ReadLoopStop(root, recipe)
	if !stopped || s.Lifted != "" || !s.BuildReview() {
		return out.Reason + unreadReviewGrant(root, recipe.ID), nil, nil, ""
	}
	if len(s.InForce) == 0 {
		return "DONE is held by build_review_clean, and no override of it is in force on the text final.md's last round read.\n" +
			s.Remedy(), &s, nil, ""
	}
	if rest, _ := buildReviewCheck(root, recipe.ID, true); rest != nil {
		return rest.Reason, nil, nil, ""
	}
	rec, note := overrideAllows(root, recipe.ID, "build_review_clean", engine.SubjectOf(root, recipe.ID, "build_review_clean"))
	if rec == nil {
		return out.Reason, nil, nil, ""
	}
	return "", nil, rec, note
}

// unreadReviewGrant says why an override of build_review_clean in force on
// the text final.md's last round read does not apply: the review loop is
// not stopped, and only a stop's exit takes one.  "" when none is recorded.
func unreadReviewGrant(root, recipeID string) string {
	sub := engine.SubjectOf(root, recipeID, "build_review_clean")
	records, err := state.ReadOverrides(root, recipeID)
	if err != nil || sub.Doc == "" || !state.ActiveOverride(records, "build_review_clean", sub.Doc, sub.Rev).Active {
		return ""
	}
	return "  The build_review_clean override recorded on that text does not apply: final.md's review loop is not stopped " +
		"(by the round cap or the convergence budget), and the gate takes an override only at a stop."
}

// buildReviewCheck runs build_review_clean in order and returns its first
// block, and whether that block is about the findings or final.md's text.
// excused skips those checks.
func buildReviewCheck(root, recipeID string, excused bool) (out *HookOutput, findings bool) {
	e, err := state.LastVerifyEntryForDoc(root, recipeID, "final.md")
	if err != nil || e == nil || !strings.EqualFold(e.Doc, "final.md") {
		return blockOutput(fmt.Sprintf(
			"No review of final.md is recorded. Run /bts-verify on final.md once, and record it with "+
				"`bts recipe log %s --doc final.md --dimension verify --scope full --from-verification <verification.md>`.", recipeID)), false
	}
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("verify-log.jsonl is unreadable (%v).", err)), false
	}
	chain := state.LastDeltaChain(state.VerifyEntriesForDoc(entries, "final.md"))
	if chain.Full == nil {
		return blockOutput("final.md has only delta reviews. Review it once at full scope: a delta pass counts only after a full one."), false
	}
	if b := chain.Breach(); b != nil && !excused {
		return blockOutput(fmt.Sprintf(
			"The delta review of final.md (round %d) found %d critical and %d major, so the fix reached past the sections it changed. "+
				"Fix each where it lives, rerun what the fix touched, and review final.md again at full scope.",
			b.Iteration, b.Critical, b.Major)), true
	}
	if len(chain.Deltas) == 0 && (chain.Full.Critical > 0 || chain.Full.Major > 0) && !excused {
		return blockOutput(fmt.Sprintf(
			"The review of final.md left %d critical and %d major. Fix each where it lives (the skeleton, a falsifier, or final.md), "+
				"rerun what the fix touched (`bts check build`, `bts falsifier check --red`), then review the changes with /bts-verify "+
				"at delta scope and record it with `bts recipe log %s --doc final.md --dimension verify --scope delta --from-verification <verification.md>`.",
			chain.Full.Critical, chain.Full.Major, recipeID)), true
	}
	if n := len(chain.Deltas); n > 0 && chain.Deltas[n-1].DocHash == "" {
		return blockOutput(fmt.Sprintf(
			"The delta review of final.md recorded no revision, so nothing shows it read the final.md on disk. "+
				"Record it again with a --doc path that resolves: `bts recipe log %s --doc final.md --scope delta ...`.", recipeID)), false
	}
	if dirty, derr := state.DirtyVerifiedDocs(root, recipeID); derr == nil {
		for _, d := range dirty {
			if strings.EqualFold(d, "final.md") {
				// The review also read the documents final.md points at; an
				// edit there leaves it as stale as an edit to final.md
				// (trial problem #106).
				if cited := state.CitedDocsChanged(root, recipeID, "final.md"); len(cited) > 0 {
					return blockOutput(fmt.Sprintf("final.md's review read %s, which changed after it. "+
						"Review the change with /bts-verify on final.md at delta scope (`--scope delta`), or revert it.",
						strings.Join(cited, ", "))), false
				}
				if !excused {
					return blockOutput("final.md changed after its review. Review the changed sections with /bts-verify at delta scope " +
						"(`--scope delta`), or revert the change."), true
				}
			}
		}
	}
	return nil, false
}

// buildFalsifiersGreen is gate falsifiers_green at IMPLEMENT DONE: every
// invariant's falsifier passes on the code as it is now, carried ones
// included.
func buildFalsifiersGreen(root, recipeID string) *HookOutput {
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("build-evidence.json is unreadable (%v). Run `bts falsifier check %s`.", err, recipeID))
	}
	ids, derr := engine.DomainInvariantIDs(filepath.Join(state.RecipeDir(root, recipeID), "domain.md"))
	if derr != nil {
		return blockOutput(fmt.Sprintf("domain.md invariants are unreadable (%v).", derr))
	}
	hash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}
	if reason := engine.CheckFalsifiersGreen(ev, ids, hash, recipeID); reason != "" {
		return blockOutput(reason)
	}
	return nil
}

// buildFalsifiersAbleToFail is gate falsifiers_able_to_fail at IMPLEMENT
// DONE: every invariant's falsifier has been seen failing, in its own test,
// on a copy of the current code with the invariant's guard broken, or the
// invariant is recorded as having no code guard (pstack's "able to fail").
func buildFalsifiersAbleToFail(root, recipeID string) *HookOutput {
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("build-evidence.json is unreadable (%v). Run `bts falsifier mutate %s --rerun`.", err, recipeID))
	}
	// Only the invariants this recipe introduces: a carried one's guard is
	// existing code the change keeps, not one it wrote (trial problem #41).
	introduced, _, derr := engine.DomainInvariantKinds(filepath.Join(state.RecipeDir(root, recipeID), "domain.md"))
	if derr != nil {
		return blockOutput(fmt.Sprintf("domain.md invariants are unreadable (%v).", derr))
	}
	hash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}
	if reason := engine.CheckFalsifiersAbleToFail(ev, introduced, hash, recipeID); reason != "" {
		return blockOutput(reason)
	}
	return nil
}

// generatedCurrent is gate generated_current at IMPLEMENT DONE, for every
// recipe whose wireframe has `generate` rows: the generators ran on the
// current code and their files are still what they wrote. Nothing held
// generated files to the code before (trial problem #66).
func generatedCurrent(root, recipeID string) *HookOutput {
	rows := engine.WireframeGenerateRows(root, recipeID)
	if len(rows) == 0 {
		return nil
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("build-evidence.json is unreadable (%v). Run `bts check generated %s`.", err, recipeID))
	}
	// The code the generators read: the agent's tooling (.claude/ and the
	// like) is no input to a generator (bts #96).
	hash, herr := engine.GeneratorCodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}
	codeFiles, _ := engine.GeneratorCodeFiles(root, recipeID)
	_, filesHash, ferr := engine.GeneratedFiles(root, engine.GenerateRowPaths(rows))
	if ferr != nil {
		return blockOutput(fmt.Sprintf("The generated files are unreadable (%v).", ferr))
	}
	if reason := engine.CheckGeneratedCurrent(ev.Generated, rows, hash, codeFiles, filesHash, recipeID); reason != "" {
		return blockOutput(reason)
	}
	return nil
}

// interrogateClean is gate interrogate_clean at IMPLEMENT DONE, for every
// recipe type, and at FIX DONE: adversaries tried to break the change, bts
// reran each finding on a fresh copy, and every finding that failed again
// is fixed on the current code or waived with the user's reason (prove
// stage, P3).
// When the code changed beyond the rescope rule since the adversaries'
// copies, a scoped round must attack the change first (trial problem #52).
func interrogateClean(root, recipeID string) *HookOutput {
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("interrogate.json is unreadable (%v).", err))
	}
	hash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}
	if reason := engine.CheckInterrogateClean(root, run, hash, recipeID); reason != "" {
		return blockOutput(reason)
	}
	v, ok, derr := engine.InterrogateRescope(root, recipeID, run)
	if derr != nil {
		fmt.Fprintf(errW(), "[bts] warning: interrogate drift: %v (rescope not checked)\n", derr)
		return nil
	}
	if ok {
		if v.Block != "" {
			return blockOutput(v.Block)
		}
		if v.Notice != "" {
			fmt.Fprintf(errW(), "[bts] %s\n", v.Notice)
		}
	}
	return nil
}

// appProven is gate app_proven at IMPLEMENT DONE, for every recipe type,
// and at FIX DONE: the user journeys the change touches were driven
// through the real app on the current code and left their evidence, or
// were deferred with a reason and an owner, or the change has no
// user-facing surface (prove stage, P2).
func appProven(root, recipeID string) *HookOutput {
	rec, err := state.LoadProveRecord(root, recipeID)
	if err != nil {
		return blockOutput(fmt.Sprintf("prove.json is unreadable (%v).", err))
	}
	hash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(errW(), "[bts] warning: code fingerprint: %v (freshness not checked)\n", herr)
	}
	if reason := engine.CheckAppProvenAt(root, rec, hash, recipeID); reason != "" {
		return blockOutput(reason)
	}
	// An invariant guarded by prompt text holds only when the model follows
	// it, so a driven journey must name it (trial problem #111).
	ev, everr := state.LoadBuildEvidence(root, recipeID)
	if everr != nil {
		return blockOutput(fmt.Sprintf("build-evidence.json is unreadable (%v), so prompt-guarded invariants cannot be checked.", everr))
	}
	if reason := engine.CheckBehaviourObserved(rec, ev, recipeID); reason != "" {
		return blockOutput(reason)
	}
	return nil
}
