package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/imtemp-dev/claude-bts/internal/template"
	"github.com/imtemp-dev/claude-bts/pkg/version"
)

type sessionStartHandler struct{}

func NewSessionStartHandler() Handler {
	return &sessionStartHandler{}
}

func (h *sessionStartHandler) EventType() EventType {
	return EventSessionStart
}

func (h *sessionStartHandler) Handle(input *HookInput) (*HookOutput, error) {
	var source string
	out, err := h.handle(input, &source)
	if err != nil || out == nil || source == "" {
		return out, err
	}
	root, rerr := input.ProjectRoot()
	if rerr != nil {
		return out, nil
	}
	for _, line := range []string{featureCoordinatorHint(root, source), arrivedNotice(root)} {
		if line == "" {
			continue
		}
		if out.HookSpecificOutput == nil {
			out.HookSpecificOutput = &HookSpecificOutput{HookEventName: "SessionStart"}
		}
		if out.HookSpecificOutput.AdditionalContext != "" {
			out.HookSpecificOutput.AdditionalContext += "\n"
		}
		out.HookSpecificOutput.AdditionalContext += line
	}
	return out, nil
}

// adoptOwnRecipes records this worktree on the recipes the session owns
// that read as merged in (state.AdoptOwnRecipes), and says so.
func adoptOwnRecipes(root, sessionID string) {
	if ids := state.AdoptOwnRecipes(root, sessionID); len(ids) > 0 {
		fmt.Fprintf(errW(), "[bts] %s recorded as this worktree's again: this session owns it, and the worktree's id in .bts/local was lost\n", strings.Join(ids, ", "))
	}
}

// arrivedNotice names each unfinished recipe that came into this worktree
// from another one, which its hooks and commands leave alone (bts #316),
// or "", with its way on (state.ArrivedWayOn).  Taking it over is offered
// only for a lost recipe of this worktree, a finalized spec, or when its
// own worktree is gone: an item worker that took over its base branch's
// recipe would carry the takeover back with its pull request.
func arrivedNotice(root string) string {
	var lines []string
	for _, r := range state.RecipesArrived(root) {
		if state.Lost(root, r) {
			lines = append(lines, fmt.Sprintf("[bts] Recipe %s (phase %s) reads as merged in from another worktree, so this worktree's hooks and commands leave it alone. %s.",
				r.ID, r.Phase, state.ArrivedWayOn(root, r)))
			continue
		}
		where := ""
		if c := state.FeatureClaimOf(r); c.Branch != "" {
			where = fmt.Sprintf(" (item %s, branch %s)", r.FeatureItem, c.Branch)
		}
		lines = append(lines, fmt.Sprintf("[bts] Recipe %s (phase %s)%s came into this worktree from another one with a merge or a rebase, so this worktree's hooks and commands leave it alone, "+
			"and this session does not work it. %s.", r.ID, r.Phase, where, state.ArrivedWayOn(root, r)))
	}
	return strings.Join(lines, "\n")
}

// handle builds the session's context, and sets *sourceOut to how the
// session started once it knows.
func (h *sessionStartHandler) handle(input *HookInput, sourceOut *string) (*HookOutput, error) {
	root, err := input.ProjectRoot()
	if err != nil {
		return &HookOutput{}, nil
	}
	// A recipe this session owns is worked here even when it reads as
	// merged in (a lost .bts/local): recorded again before anything below
	// leaves it alone (bts #316).
	adoptOwnRecipes(root, input.SessionID)

	// A subagent's compaction (a fork, an adversary) gets no recipe resume
	// context: its task is the one it was given, and the orchestrator's
	// next step injected here could pull it off that task.  It is not a
	// session either, so no template update and no session metric (trial
	// problem #114).
	if input.IsSubagent() {
		return &HookOutput{
			HookSpecificOutput: &HookSpecificOutput{
				HookEventName: "SessionStart",
				AdditionalContext: "[bts] Context compacted inside a subagent. Keep to the task you were given; " +
					"the recipe's next step belongs to the main session.",
			},
		}, nil
	}

	// A feature-bound recipe whose snapshot in the feature store is behind,
	// because a sync failed or the Stop hook ran out of time, is synced
	// again here.  Never fatal: the store reports, it does not gate.
	if synced, err := feature.SyncPending(root); err != nil {
		fmt.Fprintf(errW(), "[bts] warning: feature store sync: %v\n", err)
	} else if len(synced) > 0 {
		fmt.Fprintf(errW(), "[bts] synced %v to the feature store\n", synced)
	}

	// Auto-update templates if binary version changed; held is the line
	// that replaces the update while a recipe is active.
	updated, held := autoUpdateTemplates(root)

	// Try to load work state for rich context recovery.
	// ws may reference a recipe that has since been cancelled/deleted; we
	// validate below after loading the actual active recipe and discard
	// ws if it is stale so it never taints the recovery message.
	ws, _ := state.LoadWorkState(root)
	source := detectSource(root, input, ws)
	*sourceOut = source

	// Emit session_start metric (fire-and-forget)
	metricsEvent := &metrics.MetricsEvent{
		Kind:      metrics.KindSessionStart,
		SessionID: input.SessionID,
		Model:     input.Model,
		Source:    source,
	}
	defer func() { _ = metrics.Append(root, metricsEvent) }()

	recipe, err := state.ActiveRecipeFor(root, input.SessionID)
	if err != nil || recipe == nil {
		// Check for finalized recipes ready for implementation
		recipe, err = state.GetFinalizedRecipe(root)
		if err != nil || recipe == nil {
			// No recipe at all — handle non-recipe post-compact recovery first
			if source == "compact" {
				if msg := buildNonRecipeCompactMsg(root, updated); msg != "" {
					return &HookOutput{
						HookSpecificOutput: &HookSpecificOutput{
							HookEventName:     "SessionStart",
							AdditionalContext: msg,
						},
					}, nil
				}
			}

			// Check roadmap for next-item hint
			done, total, nextItem := state.RoadmapProgress(root)
			if total > 0 {
				var msg string
				if nextItem != "" {
					msg = fmt.Sprintf("[bts] Roadmap: %d/%d done. Next: %s\nRun /bts-recipe-blueprint to start.", done, total, nextItem)
				} else {
					msg = fmt.Sprintf("[bts] Roadmap complete: %d/%d done. Run /bts-recipe-blueprint to add new items or start a new vision.", done, total)
				}
				if updated {
					msg = fmt.Sprintf("[bts] Templates updated to %s\n%s", version.GetTemplateVersion(), msg)
				}
				return &HookOutput{
					HookSpecificOutput: &HookSpecificOutput{
						HookEventName:     "SessionStart",
						AdditionalContext: msg,
					},
				}, nil
			}
			// Check for incomplete vision (DRAFT without a recipe yet)
			if state.VisionExists(root) {
				visionData, _ := os.ReadFile(filepath.Join(state.SpecsPath(root), "vision.md"))
				if state.DocStatus(string(visionData)) == "DRAFT" {
					msg := "[bts] Vision document in progress (Status: DRAFT).\nRun /bts-recipe-blueprint to continue."
					if updated {
						msg = fmt.Sprintf("[bts] Templates updated to %s\n%s", version.GetTemplateVersion(), msg)
					}
					return &HookOutput{
						HookSpecificOutput: &HookSpecificOutput{
							HookEventName:     "SessionStart",
							AdditionalContext: msg,
						},
					}, nil
				}
			}
			if updated {
				return &HookOutput{
					HookSpecificOutput: &HookSpecificOutput{
						HookEventName:     "SessionStart",
						AdditionalContext: fmt.Sprintf("[bts] Templates updated to %s", version.GetTemplateVersion()),
					},
				}, nil
			}
			return &HookOutput{}, nil
		}

		metricsEvent.RecipeID = recipe.ID
		metricsEvent.Phase = recipe.Phase

		// Discard ws if it points to a different recipe than the one we
		// just found — otherwise ws.Summary would describe the wrong one.
		if ws != nil && ws.RecipeID != recipe.ID {
			ws = nil
		}

		msg := fmt.Sprintf(
			"[bts] Recipe ready for implementation: %s \"%s\" (ID: %s)\nRun /bts-implement %s to start coding.",
			recipe.Type, recipe.Topic, recipe.ID, recipe.ID,
		)

		// Enrich with work state if resuming
		if ws != nil && (source == "compact" || source == "resume") {
			msg = fmt.Sprintf("[bts] Resuming. %s\nRun /bts-implement %s to start coding.", ws.Summary, recipe.ID)
		}

		msg += openDecisionNotice(root, recipe.ID)
		msg += dirtyDocWarning(root, recipe)

		if updated {
			msg = fmt.Sprintf("[bts] Templates updated to %s\n%s", version.GetTemplateVersion(), msg)
		}

		return &HookOutput{
			HookSpecificOutput: &HookSpecificOutput{
				HookEventName:     "SessionStart",
				AdditionalContext: msg,
			},
		}, nil
	}

	// Another session in the project: one line, no resume hints, and its
	// events stay out of the recipe's metrics.
	if isObserver(recipe, input.SessionID) {
		metricsEvent.Observer = true
		return &HookOutput{
			HookSpecificOutput: &HookSpecificOutput{
				HookEventName:     "SessionStart",
				AdditionalContext: held + observerNotice(recipe),
			},
		}, nil
	}

	metricsEvent.RecipeID = recipe.ID
	metricsEvent.Phase = recipe.Phase

	// Discard ws if it points to a different recipe than the active one —
	// e.g. a previous recipe was cancelled and a new one started. The ws
	// snapshot is frozen at PreCompact time and would otherwise show the
	// old recipe's summary alongside the new recipe's hint.
	if ws != nil && ws.RecipeID != recipe.ID {
		ws = nil
	}

	// Build hint — actionable content only, no source prefix.
	// All sources (startup, resume, compact) get the same hint quality.
	hint := buildHint(root, recipe, ws)

	// Build message — source prefix in msg, hint appended with NEXT:
	var msg string
	switch source {
	case "resume":
		if ws != nil {
			msg = fmt.Sprintf("[bts] Session restored. %s\nNEXT: %s", ws.Summary, hint)
		} else {
			msg = fmt.Sprintf("[bts] Session restored. %s \"%s\" (Step: %s)\nNEXT: %s",
				recipe.Type, recipe.Topic, recipe.Phase, hint)
		}
	case "compact":
		if ws != nil {
			msg = fmt.Sprintf("[bts] Context compacted. %s\nNEXT: %s", ws.Summary, hint)
		} else {
			msg = fmt.Sprintf("[bts] Context compacted. %s \"%s\" (Step: %s)\nNEXT: %s",
				recipe.Type, recipe.Topic, recipe.Phase, hint)
		}
		if offer := orcaContinueOffer(root, recipe); offer != "" {
			msg += "\n[bts] If the recipe still has far to go, a fresh context serves it better than a compacted one. " + offer
		}
	default:
		msg = fmt.Sprintf(
			"[bts] Active recipe: %s \"%s\" (Step: %s, Iteration: %d)\nNEXT: %s",
			recipe.Type, recipe.Topic, recipe.Phase, recipe.Iteration, hint,
		)
	}

	msg += openDecisionNotice(root, recipe.ID)
	msg += dirtyDocWarning(root, recipe)

	if updated {
		msg = fmt.Sprintf("[bts] Templates updated to %s\n%s", version.GetTemplateVersion(), msg)
	}
	msg = held + msg

	return &HookOutput{
		HookSpecificOutput: &HookSpecificOutput{
			HookEventName:     "SessionStart",
			AdditionalContext: msg,
		},
	}, nil
}

// openDecisionNotice surfaces questions the recipe is waiting on. A new
// session has no memory of the conversation that raised them, so without
// this the recipe looks like ordinary in-progress work and the loop
// resumes as if nobody owed an answer. Best-effort: a read error produces
// no notice.
func openDecisionNotice(root, recipeID string) string {
	open, err := state.OpenDecisions(root, recipeID)
	if err != nil || len(open) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n⛔ BLOCKED on %d decision(s) awaiting you — do not resume the loop until they are answered:", len(open))
	for _, d := range open {
		fmt.Fprintf(&sb, "\n   • [%s] %s", d.Key, strings.Join(strings.Fields(d.Question), " "))
		if len(d.Options) > 0 {
			fmt.Fprintf(&sb, "\n     options: %s", strings.Join(d.Options, " | "))
		}
		fmt.Fprintf(&sb, "\n     record the answer: bts recipe decision resolve %s %s --answer \"...\"", recipeID, d.Key)
	}
	return sb.String()
}

// dirtyDocWarning returns a rule-3 warning when verified documents were
// modified after their last verification (per verify snapshots), ""
// otherwise. Best-effort: errors and legacy recipes (no snapshots)
// produce no warning.
//
// Rule 3 is a spec-phase rule. After implementation starts, sync edits
// final.md to record what the tested code does; the code and its runs are
// the truth then, and the stop hook's blind-stop backstop already lets
// these phases end (handleBlindStop). Asking for /bts-verify there sends
// the session back into model review rounds on a record of tested code.
func dirtyDocWarning(root string, recipe *state.RecipeState) string {
	if state.IsImplementPhase(recipe.Phase) {
		return ""
	}
	dirty, err := state.DirtyVerifiedDocs(root, recipe.ID)
	if err != nil || len(dirty) == 0 {
		return ""
	}
	restore := engine.RestoreMissingDocs(root, recipe.ID, dirty)
	if len(state.MissingVerifiedDocs(root, recipe.ID, dirty)) == len(dirty) {
		// Only missing: put back, nothing to verify (issue #199).
		return fmt.Sprintf("\n⚠ %s (rule 3).%s", state.DescribeDirty(root, recipe.ID, dirty), restore)
	}
	return fmt.Sprintf(
		"\n⚠ %s — run /bts-verify before continuing (rule 3).%s",
		state.DescribeDirty(root, recipe.ID, dirty), restore)
}

// buildHint chooses the most actionable next-step description.
// Priority: fresh assess.json → cached ws.NextAction → sub-state guidance → phase heuristics.
func buildHint(root string, recipe *state.RecipeState, ws *state.WorkState) string {
	// 1a. Re-read assess.json for freshness — it may have been updated
	// after the PreCompact snapshot was taken.
	if fresh := state.LoadAssessNextAction(root, recipe.ID); fresh != "" {
		return fresh
	}
	// 1b. Fallback to cached value if somehow fresh read fails but ws had it.
	if ws != nil && ws.NextAction != "" {
		return ws.NextAction
	}

	// 2. Sub-state guidance (a debate in progress)
	if ws != nil && ws.SubState != nil && ws.SubState.Kind == "debate" {
		return fmt.Sprintf("Resume debate (%s). Run /bts-debate to continue.", ws.SubState.Position)
	}

	// 3. Phase-specific hints (existing logic)
	if recipe.Phase == "discovery" {
		return fmt.Sprintf("Read .bts/specs/recipes/%s/intent.md and continue intent discovery.", recipe.ID)
	}
	if recipe.Phase == "scoping" {
		return fmt.Sprintf("Read .bts/specs/recipes/%s/scope.md and confirm or adjust scope.", recipe.ID)
	}
	if next := nextStepHint(root, recipe); next != "" {
		return next
	}
	if state.IsImplementPhase(recipe.Phase) {
		implCmd := fmt.Sprintf("/bts-implement %s", recipe.ID)
		if recipe.Type == "fix" {
			implCmd = fmt.Sprintf("/bts-recipe-fix %s", recipe.ID)
		}
		return fmt.Sprintf("Run %s to continue.", implCmd)
	}
	return fmt.Sprintf("Run /bts-recipe-%s to re-enter the recipe, or /recipe cancel to abort.", recipe.Type)
}

// buildNonRecipeCompactMsg returns a recovery message for compactions that
// happened with no active or finalized recipe. Returns empty string if
// there is nothing useful to say (falls through to the default branches).
func buildNonRecipeCompactMsg(root string, templatesUpdated bool) string {
	ss, err := state.LoadSessionState(root)
	if err != nil || ss == nil {
		return ""
	}
	if len(ss.RecentTools) == 0 && ss.PendingPlan == "" {
		return ""
	}
	var b strings.Builder
	if templatesUpdated {
		fmt.Fprintf(&b, "[bts] Templates updated to %s\n", version.GetTemplateVersion())
	}
	b.WriteString("[bts] Context compacted (no active recipe).")
	if len(ss.OpenFiles) > 0 {
		b.WriteString("\nOpen files: ")
		b.WriteString(strings.Join(ss.OpenFiles, ", "))
		b.WriteString(".")
	}
	if len(ss.RecentTools) > 0 {
		last := ss.RecentTools[len(ss.RecentTools)-1]
		detail := last.ToolName
		if last.File != "" {
			detail += "(" + last.File + ")"
		}
		b.WriteString("\nLast tool: ")
		b.WriteString(detail)
		b.WriteString(".")
	}
	if ss.PendingPlan != "" {
		b.WriteString("\nPending plan: ")
		b.WriteString(ss.PendingPlan)
	}
	b.WriteString("\nContinue from where you were.")
	return b.String()
}

// autoUpdateTemplates runs template.Update, the same routine as `bts
// update`, so the deploy and the cleanup of retired files can no longer
// diverge between the two paths.  It reports true when templates were
// deployed.  Cleanup notes and warnings go to stderr: this hook's stdout
// is the JSON the harness parses.
//
// While a recipe is active it deploys nothing (trial problem #55): a
// second worker's session start moved r-003's templates from 944b3e7 to
// 8bfa2c8 mid-recipe, and true-shark's moved at its architect step, so one
// recipe ran its steps under two sets of skills with no record of the
// switch.  Only the idempotent cleanup runs then, and held is one line of
// session-start context ("" when the templates are current) telling the
// user to move them with `bts update` between steps.  A finalized recipe
// does not hold them: finalize is where analyze, design and debug recipes
// stop for good, and implementation starting from it is itself a step
// boundary.
func autoUpdateTemplates(root string) (updated bool, held string) {
	current := version.GetTemplateVersion()
	active, _ := state.GetActiveRecipe(root)
	if active == nil {
		// A recipe of this worktree whose record here was lost still runs
		// on these templates (bts #316).
		active = state.LostRecipe(root)
	}
	if active != nil {
		res := template.CleanupOnly(root)
		reportTemplateResult(res, nil)
		if res.OldVersion != current {
			old := res.OldVersion
			if old == "" {
				old = "an unrecorded version"
			}
			held = fmt.Sprintf("[bts] Templates are at %s and the bts binary is at %s; recipe %s is active, so they were not updated. "+
				"Run `bts update` between steps to move them.\n", old, current, active.ID)
		}
		return false, held
	}
	res, err := template.Update(root, current)
	reportTemplateResult(res, err)
	return res.Deployed, ""
}

// reportTemplateResult writes an update's warnings and notes to stderr.
func reportTemplateResult(res *template.UpdateResult, err error) {
	for _, w := range res.Warnings {
		fmt.Fprintf(errW(), "[bts] warning: %s\n", w)
	}
	if err != nil {
		fmt.Fprintf(errW(), "[bts] warning: %v\n", err)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(errW(), "[bts] %s\n", n)
	}
}

// interrogateVerified reports whether `bts interrogate verify` has read
// the adversaries' reports for the current round.
func interrogateVerified(root, recipeID string) bool {
	run, err := state.LoadInterrogateRun(root, recipeID)
	return err == nil && run != nil && strings.TrimSpace(run.VerifiedAt) != ""
}

// nextStepHint returns a specific next-action hint based on recipe phase and state files.
// For implementation phases, always guides back to the orchestrator (/bts-implement)
// to maintain flow continuity, with a description of what step comes next.
func nextStepHint(root string, recipe *state.RecipeState) string {
	recipeDir := state.RecipeDir(root, recipe.ID)
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(recipeDir, name))
		return err == nil
	}

	// Spec phases — guide to specific commands
	switch {
	case recipe.IsExpress() && (recipe.Phase == "research" || recipe.Phase == "domain-model" ||
		recipe.Phase == "architect" || recipe.Phase == "wireframe"):
		// Where express differs from the full recipe.  A session that
		// resumes it without being told would run the full recipe's
		// steps (feature #132).
		return fmt.Sprintf("Resume /bts-recipe-build %s from its phase. It is an express recipe: follow § Express mode "+
			"(research only for owner questions, invariants with owners, and the decision block in wireframe.md "+
			"written without /bts-architect).", recipe.ID)
	case recipe.Phase == "discovery":
		return "Continue intent discovery — read intent.md and resume conversation."
	case recipe.Phase == "scoping":
		return "Read scope.md and confirm or adjust scope."
	case recipe.Phase == "wireframe":
		return "Run /bts-wireframe to design system structure."
	case recipe.Phase == "finalize" && engine.DoneWayBack(root, recipe) != "":
		// /bts-implement does not take it before DONE's gate passes, and
		// no marker reaches a recipe in finalize (#218).
		return fmt.Sprintf("%s was moved past DONE without its gate (%s). Run `%s` to put it back in its spec loop, "+
			"then end a turn with the DONE marker; /bts-implement takes it once DONE's gate passes.",
			recipe.ID, engine.DoneMovedPast(root, recipe), engine.DoneWayBack(root, recipe))
	case recipe.Phase == "finalize":
		return fmt.Sprintf("Spec finalized. Run /bts-implement %s to start implementation.", recipe.ID)
	case recipe.Phase == "skeleton":
		return fmt.Sprintf("Run /bts-skeleton %s: write the decomposition as code that compiles, then `bts check build`.", recipe.ID)
	case recipe.Phase == "falsify" && recipe.Type == "build":
		return buildTailHint(root, recipe)
	case recipe.Phase == "falsify":
		return fmt.Sprintf("Run /bts-falsify %s: one failing test per invariant, recorded with `bts falsifier run`.", recipe.ID)
	case recipe.Type == "build" && !state.IsImplementPhase(recipe.Phase):
		return fmt.Sprintf("Resume /bts-recipe-build %s from its phase.", recipe.ID)
	case !state.IsImplementPhase(recipe.Phase):
		// A verify loop that stopped itself is not resumed by assessing
		// the draft again: the hint is the stop's own (bts #29).
		if stop, ok := engine.ReadLoopStop(root, recipe); ok && stop.Lifted == "" {
			return stop.Summary()
		}
		return "Run /bts-assess on draft.md to determine next action."
	}

	// Implementation phases — always guide to orchestrator
	implCmd := fmt.Sprintf("/bts-implement %s", recipe.ID)
	if recipe.Type == "fix" {
		implCmd = fmt.Sprintf("/bts-recipe-fix %s", recipe.ID)
	}

	// A step whose gate has an override in force is one IMPLEMENT DONE or
	// FIX DONE will pass, so the hint does not send the session back to it
	// (issue #177): a resumed session was told to run the prove stage, the
	// review or the sync the user had decided to finish without.  The
	// overrides are read once, and only by a branch that needs them: the
	// Stop hook asks for this hint at the end of every turn in these
	// phases, and reading them can fingerprint the whole tree.  The hint
	// names the gates an override carried it past; the skill's resume
	// table reads the same gates from `bts recipe status` (issue #185).
	// The two still route differently around Step 5.7, an unfinished
	// drive and a build recipe's Step 5.2.
	var overrides map[string]bool
	read := false
	var passedUnder []string
	overridden := func(gate string) bool {
		if !read {
			overrides, read = overriddenGates(root, recipe), true
		}
		if overrides[gate] && !slices.Contains(passedUnder, gate) {
			passedUnder = append(passedUnder, gate)
		}
		return overrides[gate]
	}
	interrogated := func() bool { return interrogateVerified(root, recipe.ID) || overridden("interrogate_clean") }
	reviewed := func() bool { return exists("review.md") || overridden("review_before_done") }
	synced := func() bool { return exists("deviation.md") || overridden("sync_after_test") }
	// What comes after the review: a fix recipe has no sync step (its
	// Step 11 runs /bts-status and ends with FIX DONE); an implementation
	// syncs, unless the user decided to finish without it, which the
	// skill's early finish ends with IMPLEMENT DONE.
	afterReview := func() string {
		switch {
		case recipe.Type == "fix":
			return "complete the fix (Step 11: /bts-status, then FIX DONE)"
		case overridden("sync_after_test"):
			return "update project status (Step 7), then IMPLEMENT DONE"
		}
		return "sync spec with implementation"
	}

	var detail string
	switch recipe.Phase {
	case "implement":
		if !exists("tasks.json") {
			detail = "decompose tasks from spec"
		} else {
			detail = "continue task implementation"
		}
	case "test":
		// The order of the bts-implement resume table.  The hint used to
		// skip Step 5.2 and to send an agent to drive the app as soon as
		// `bts interrogate prepare` had written interrogate.json, before
		// any adversary reported (trial problem #101).
		//
		// The drive is done when its record holds on the code as it is, or
		// when the user decided to finish without it and the interrogate
		// round, which comes first, is done or overridden too.  A review on
		// record still stands for a finished drive, as it did before
		// overrides counted; a review override does not, since it says
		// nothing of the drive.
		var drove, droveRead bool
		driven := func() bool {
			if !droveRead {
				drove = (overridden("app_proven") && interrogated()) ||
					(exists("prove.json") && appProven(root, recipe.ID) == nil)
				droveRead = true
			}
			return drove
		}
		// Step 5.2's gaps, read once.  The override is asked only when
		// there is one, as overridden() names the gates it carried.
		var gaps []string
		gapsRead := false
		step52 := func() []string {
			if !gapsRead && recipe.Type == "build" {
				gaps, gapsRead = buildStep52Gaps(root, recipe), true
			}
			return gaps
		}
		switch {
		case !exists("test-results.json"):
			detail = "run tests"
		case len(step52()) > 0 && !overridden("falsifiers_able_to_fail"):
			detail = fmt.Sprintf("show each falsifier can fail (Step 5.2): %s; break a guard with "+
				"`bts falsifier mutate %s --inv <id> --patch <file> --expect \"<its test id>\"`, or rerun the stored mutations with `bts falsifier mutate %s --rerun`",
				strings.Join(step52(), "; "), recipe.ID, recipe.ID)
		case exists("prove.json") && exists("review.md"):
			detail = afterReview()
		case driven() && reviewed():
			detail = afterReview()
		case driven():
			detail = "run code review"
		case exists("prove.json"):
			// `bts prove plan` writes prove.json before any journey is
			// driven; neat-wolf heard "run code review" while its drive
			// was still running (trial problem #101).
			detail = "finish the prove stage (/bts-prove): drive each planned journey on the current code, or defer it with an owner"
		case interrogated():
			detail = "drive the app (/bts-prove)"
		case exists("interrogate.json"):
			detail = "finish the interrogate round: read each adversary's report and record it with `bts interrogate verify`"
		default:
			detail = "run the prove stage: /bts-interrogate, then /bts-prove"
		}
	case "review":
		if reviewed() {
			detail = afterReview()
		} else {
			detail = "run code review"
		}
	case "sync":
		// The sync itself, unless the recipe has none (a fix) or the user
		// decided to finish without it.
		detail = afterReview()
	case "status":
		if exists("tasks.json") && exists("test-results.json") && reviewed() && synced() {
			detail = "complete recipe"
		} else {
			detail = "update project status"
		}
	default:
		return ""
	}

	// In the order IMPLEMENT DONE checks them.
	order := []string{"falsifiers_able_to_fail", "interrogate_clean", "app_proven", "review_before_done", "sync_after_test"}
	slices.SortFunc(passedUnder, func(a, b string) int { return slices.Index(order, a) - slices.Index(order, b) })
	switch len(passedUnder) {
	case 0:
	case 1:
		detail += "; " + passedUnder[0] + " passes under the override in force on this code"
	default:
		detail += "; " + strings.Join(passedUnder[:len(passedUnder)-1], ", ") + " and " +
			passedUnder[len(passedUnder)-1] + " pass under the overrides in force on this code"
	}
	return fmt.Sprintf("Run %s to continue (next: %s).", implCmd, detail)
}

// overriddenGates names the gates with an override in force on the
// recipe's code as it is: the ones its IMPLEMENT DONE or FIX DONE gates
// would apply.  It reads them through the view the reports read
// (engine.RecipeOverrides), so a grant for a gate the recipe's type never
// checks, or one pinned to code that has changed since, does not count.
// It hashes nothing when the ledger is empty, and prints nothing.
func overriddenGates(root string, recipe *state.RecipeState) map[string]bool {
	if records, err := state.ReadOverrides(root, recipe.ID); err != nil || len(records) == 0 {
		return nil
	}
	view, err := engine.RecipeOverrides(root, recipe)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, rec := range view.InForce {
		out[rec.Gate] = true
	}
	return out
}

// detectSource determines the session source.
// Order: explicit input.Source → compact marker → SavedAt heuristic.
func detectSource(root string, input *HookInput, ws *state.WorkState) string {
	// Use explicit source if Claude Code provides it
	if input.Source != "" {
		return input.Source
	}

	// Deterministic marker from PreCompact — consume it so we don't
	// misidentify a subsequent startup as another compaction.
	if m, err := state.ConsumeCompactMarker(root); err == nil && m != nil {
		return "compact"
	}

	// Fallback heuristic for older Claude Code versions that didn't run
	// PreCompact or that drop the source field.
	if ws == nil {
		return "startup"
	}

	savedAt, err := time.Parse(time.RFC3339, ws.SavedAt)
	if err != nil {
		return "resume"
	}

	// If saved within 120 seconds, likely a compaction or clear
	if time.Since(savedAt) < 120*time.Second {
		return "compact"
	}

	return "resume"
}
