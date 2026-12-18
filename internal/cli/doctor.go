package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/comment"
	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/imtemp-dev/claude-bts/internal/template"
	"github.com/imtemp-dev/claude-bts/pkg/version"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(doctorCmd)
	doctorCmd.Flags().Bool("strict", false, "Treat warnings as errors")
}

var doctorCmd = &cobra.Command{
	Use:     "doctor [recipe-id]",
	Short:   "Run system diagnostics and recipe health checks",
	Long:    "Without arguments: system diagnostics. With recipe-id: inspect recipe documents, manifest, and flow for issues.",
	Args:    cobra.MaximumNArgs(1),
	GroupID: "tools",
	RunE:    runDoctor,
}

type doctorIssue struct {
	level   string // "error", "warning", or "info": printed, not counted, and not failing --strict
	section string // "documents", "manifest", "flow"
	message string
	fix     string // resolution guidance
}

// tallyIssues counts a recipe's errors and warnings.  An info issue is
// neither: it is printed, and `--strict` does not fail on it (a completion
// passed under an override stays on the record, with nothing to fix).
// Any other level counts as a warning.
func tallyIssues(issues []doctorIssue) (errs, warns int) {
	for _, iss := range issues {
		switch iss.level {
		case "error":
			errs++
		case "info":
		default:
			warns++
		}
	}
	return errs, warns
}

func runDoctor(cmd *cobra.Command, args []string) error {
	// System diagnostics (always)
	fmt.Println("bts doctor")
	fmt.Println("----------")
	fmt.Printf("bts version:  %s\n", version.GetFullVersion())
	fmt.Printf("Platform:     %s/%s (%s)\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	// Template version check
	cwd, _ := os.Getwd()
	root, rootErr := state.FindRoot(cwd)
	if rootErr == nil {
		vf := filepath.Join(root, ".bts", "config", ".template-version")
		if data, err := os.ReadFile(vf); err == nil {
			tmplVer := strings.TrimSpace(string(data))
			binVer := version.GetTemplateVersion()
			if tmplVer == binVer {
				fmt.Printf("Templates:    %s (up to date)\n", tmplVer)
			} else {
				fmt.Printf("Templates:    %s (outdated, binary: %s)\n", tmplVer, binVer)
				fmt.Println("              → Run 'bts update' to refresh templates")
			}
		}
	}

	if claudePath, err := exec.LookPath("claude"); err == nil {
		fmt.Printf("Claude Code:  %s\n", claudePath)
	} else {
		fmt.Println("Claude Code:  NOT FOUND")
		fmt.Println("              → Install: npm install -g @anthropic-ai/claude-code")
	}
	if gitPath, err := exec.LookPath("git"); err == nil {
		fmt.Printf("Git:          %s\n", gitPath)
	} else {
		fmt.Println("Git:          NOT FOUND")
		fmt.Println("              → Install: https://git-scm.com/downloads")
	}

	// Recipe health checks
	if rootErr != nil {
		fmt.Println("\nNo .bts/ project found.")
		fmt.Println("  → Run 'bts init' to initialize bts in this project")
		return nil
	}

	// A project agent that declares a bts agent's name can take its place
	// (bts #38).  It is a project check, so it runs with no recipe too.
	clashes := template.AgentNameClashes(root)
	for _, c := range clashes {
		fmt.Printf("\n⚠ [agents] %s\n", c)
	}

	strict, _ := cmd.Flags().GetBool("strict")

	var recipes []*state.RecipeState
	var err error
	if len(args) > 0 {
		r, err := state.LoadRecipeState(root, args[0])
		if err != nil {
			return fmt.Errorf("load recipe %s: %w", args[0], err)
		}
		recipes = append(recipes, r)
	} else {
		recipes, err = state.ListRecipes(root)
		if err != nil {
			return fmt.Errorf("list recipes: %w", err)
		}
	}

	if len(recipes) == 0 {
		fmt.Println("\nNo recipes found.")
		if strict && len(clashes) > 0 {
			os.Exit(1)
		}
		return nil
	}

	// Check for multiple active recipes.  One merged in from another
	// worktree is that worktree's, and cancelling it here is refused (bts
	// #316): it is named, not counted.
	activeCount := 0
	var arrived []string
	for _, r := range recipes {
		if !state.InProgress(r.Phase) {
			continue
		}
		if state.Arrived(root, r) {
			arrived = append(arrived, r.ID)
			continue
		}
		activeCount++
	}

	totalErrors, totalWarnings := 0, len(clashes)
	var quickFixes []string

	if activeCount > 1 {
		fmt.Printf("\n⚠ %d active recipes found (expected 1)\n", activeCount)
		fmt.Println("  → Cancel the ones no longer worked with 'bts recipe cancel <id>'")
		totalWarnings++
		quickFixes = append(quickFixes, "bts recipe cancel <id>")
	}
	if len(arrived) > 0 {
		fmt.Printf("\nℹ In progress in another worktree, merged in here and left alone: %s\n", strings.Join(arrived, ", "))
	}

	for _, recipe := range recipes {
		recipeDir := state.RecipeDir(root, recipe.ID)
		fmt.Printf("\n── Recipe: %s (%s) \"%s\" — %s\n",
			recipe.ID, recipe.Type, truncate(recipe.Topic, 35), recipe.Phase)

		// The override view, read once for the checks of a step's records
		// (it can fingerprint the whole tree), so that they agree with the
		// completion gates, which accept an override in place of the step
		// (issue #186).  An unreadable ledger reads as no override.
		view, _ := engine.RecipeOverrides(root, recipe)

		var issues []doctorIssue
		issues = append(issues, checkDocuments(recipeDir, recipe, view)...)

		manifest, _ := state.LoadManifest(root, recipe.ID)
		issues = append(issues, checkManifestConsistency(recipeDir, recipe.ID, manifest)...)
		issues = append(issues, recipeVerifyIssues(root, recipe, view)...)
		issues = append(issues, checkFlowCompliance(recipeDir, recipe, view)...)
		issues = append(issues, checkOpenComments(recipeDir, recipe.ID, recipe.Phase)...)
		issues = append(issues, checkTestResultsProvenance(root, recipe.ID)...)
		issues = append(issues, checkReviewFindingsBlock(root, recipe.ID)...)
		issues = append(issues, checkDirtyVerifiedDocs(root, recipe.ID)...)
		issues = append(issues, checkCompleteDrift(root, recipe.ID)...)
		issues = append(issues, checkUnenforceableRule3(root, recipe.ID)...)
		issues = append(issues, checkUnrecordedRevisions(root, recipe.ID)...)
		issues = append(issues, checkActiveOverrides(root, recipe.ID)...)
		issues = append(issues, checkDoneMovedPast(root, recipe)...)
		issues = append(issues, checkFalsifierRecords(root, recipe.ID)...)
		issues = append(issues, checkInterrogateRecords(root, recipe.ID)...)
		issues = append(issues, checkLedgerAgreesWithVerifyLog(root, recipe.ID)...)
		issues = append(issues, checkDebateTreeDivergence(root, recipe.ID)...)
		issues = append(issues, checkOpenDecisions(root, recipe.ID)...)
		issues = append(issues, checkReviewRounds(root, recipe.ID)...)
		issues = append(issues, checkGateEvidence(root, recipe.ID)...)

		errs, warns := tallyIssues(issues)
		if errs+warns == 0 {
			fmt.Println("   ✓ All checks pass")
		}
		for _, iss := range issues {
			mark := "✗"
			switch iss.level {
			case "warning":
				mark = "⚠"
			case "info":
				mark = "ℹ"
			}
			fmt.Printf("   %s [%s] %s\n", mark, iss.section, iss.message)
			if iss.fix != "" {
				fmt.Printf("     → %s\n", iss.fix)
			}
		}

		for _, iss := range issues {
			if iss.level == "error" && iss.fix != "" && len(quickFixes) < 3 {
				quickFixes = append(quickFixes, iss.fix)
			}
		}
		totalErrors += errs
		totalWarnings += warns
	}

	// Project-level checks
	fmt.Println()
	mapPath := filepath.Join(state.SpecsPath(root), "project-map.md")
	if _, err := os.Stat(mapPath); os.IsNotExist(err) {
		fmt.Println("   ⚠ project-map.md not found")
		fmt.Println("     → Run /bts-status to generate, or created during next /bts-recipe-blueprint scoping")
		totalWarnings++
	} else {
		fmt.Println("   ✓ project-map.md exists")
	}

	// Vision check
	if state.VisionExists(root) {
		visionData, _ := os.ReadFile(filepath.Join(state.SpecsPath(root), "vision.md"))
		if state.DocStatus(string(visionData)) == "DRAFT" {
			fmt.Println("   ⚠ vision.md exists (Status: DRAFT — confirm with next /bts-recipe-blueprint)")
			totalWarnings++
		} else {
			fmt.Println("   ✓ vision.md exists")
		}
	}

	// Roadmap check
	done, total, nextItem := state.RoadmapProgress(root)
	if total > 0 {
		if nextItem != "" {
			fmt.Printf("   ✓ roadmap.md (%d/%d done — next: %s)\n", done, total, nextItem)
		} else {
			fmt.Printf("   ✓ roadmap.md (%d/%d done)\n", done, total)
		}
	}

	for _, iss := range checkFeatureSync(root) {
		fmt.Printf("   ⚠ %s\n", iss.message)
		if iss.fix != "" {
			fmt.Printf("     → %s\n", iss.fix)
		}
		totalWarnings++
	}

	// Config drift checks — user-owned files (settings.yaml, .mcp.json)
	// are preserved by `bts update`, so they silently miss new defaults.
	driftIssues := checkConfigDrift(root)
	driftIssues = append(driftIssues, checkDuplicateHookRegistration(root)...)
	driftIssues = append(driftIssues, checkUnreadSettings(root)...)
	driftIssues = append(driftIssues, checkMissingSettingsKeys(root)...)
	driftIssues = append(driftIssues, checkEvidenceProviderNeverSucceeded(root)...)
	driftIssues = append(driftIssues, checkOrphanedProjectDebates(root)...)
	if len(driftIssues) == 0 {
		fmt.Println("   ✓ config drift: none")
	}
	for _, iss := range driftIssues {
		fmt.Printf("   ⚠ [%s] %s\n", iss.section, iss.message)
		if iss.fix != "" {
			fmt.Printf("     → %s\n", iss.fix)
		}
		totalWarnings++
	}

	fmt.Printf("\n%d error(s), %d warning(s)\n", totalErrors, totalWarnings)

	if totalErrors > 0 && len(quickFixes) > 0 {
		fmt.Println("\nQuick fixes:")
		for _, fix := range quickFixes {
			fmt.Printf("  %s\n", fix)
		}
	}

	if totalErrors > 0 || (strict && totalWarnings > 0) {
		os.Exit(1)
	}

	return nil
}

// checkDocuments verifies expected files exist based on recipe type and
// phase.  A missing review.md or deviation.md is a note, not a problem,
// when an override of the review's or the sync's gate stands in for the
// step (view.StandsIn): IMPLEMENT DONE accepts it (issue #186).
func checkDocuments(recipeDir string, recipe *state.RecipeState, view engine.OverrideView) []doctorIssue {
	var issues []doctorIssue

	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(recipeDir, name))
		return err == nil
	}
	// missing reports file, the record of the step gate checks, at level
	// with fix, or notes the override that stands in for the step.
	missing := func(file, gate, level, fix string) {
		if how := view.StandsIn(gate); how != "" {
			issues = append(issues, doctorIssue{"info", "documents",
				fmt.Sprintf("%s — missing, but %s is overridden (%s)", file, gate, how), ""})
			return
		}
		issues = append(issues, doctorIssue{level, "documents", file + " — missing", fix})
	}

	phaseWeight := map[string]int{
		"scoping": 1, "research": 2,
		// Pre-draft structural phases (Phase 15+ blueprint flow). Weight 2
		// keeps them past scoping/research but below draft=3, so doctor
		// checks scope/research artifacts without false-flagging a missing
		// draft.md while the recipe is still deciding its decomposition.
		"domain-model": 2, "architect": 2, "wireframe": 2,
		"draft": 3, "assess": 3, "improve": 3,
		"verify": 3, "debate": 3, "simulate": 3, "audit": 3,
		"finalize": 4, "implement": 5, "test": 6, "review": 7,
		"sync": 8, "status": 9, "complete": 10,
	}
	pw := phaseWeight[recipe.Phase]

	switch recipe.Type {
	case "fix":
		if pw >= 2 && !exists("diagnosis.md") {
			issues = append(issues, doctorIssue{"warning", "documents",
				"diagnosis.md — missing",
				"Run /bts-recipe-fix to start diagnosis"})
		}
		if pw >= 3 && !exists("fix-spec.md") {
			issues = append(issues, doctorIssue{"error", "documents",
				"fix-spec.md — missing",
				"Run /bts-recipe-fix to create fix spec"})
		}
		if pw >= 6 {
			issues = append(issues, checkTestFile(recipeDir)...)
		}
		// No review.md or deviation.md: FIX DONE checks neither (the
		// fix skill's Step 10 reviews, but its marker does not read the
		// review), and a fix recipe has no sync step (issue #203).

	case "debug":
		if pw >= 2 && !exists("perspectives.md") {
			issues = append(issues, doctorIssue{"warning", "documents",
				"perspectives.md — missing",
				"Run /bts-recipe-debug to collect perspectives"})
		}
		if pw >= 3 && !exists("draft.md") {
			issues = append(issues, doctorIssue{"warning", "documents",
				"draft.md — missing",
				"Draft should exist at this phase"})
		}
		if pw >= 4 {
			if !exists("final.md") {
				issues = append(issues, doctorIssue{"error", "documents",
					"final.md — missing",
					"Complete /bts-recipe-debug to produce final.md"})
			}
			// verify-log checked separately with recipe ID
		}
		if pw >= 5 {
			issues = append(issues, checkTasks(recipeDir)...)
		}
		if pw >= 6 {
			issues = append(issues, checkTestFile(recipeDir)...)
		}
		if pw >= 8 && !exists("review.md") {
			missing("review.md", "review_before_done", "error", "Run /bts-review to generate code review")
		}

	default: // blueprint, analyze, design
		if pw >= 1 && recipe.Type == "blueprint" {
			if exists("scope.md") {
				data, _ := os.ReadFile(filepath.Join(recipeDir, "scope.md"))
				if len(data) > 0 {
					if state.DocStatus(string(data)) == "DRAFT" {
						issues = append(issues, doctorIssue{"warning", "documents",
							"scope.md — Status: DRAFT (not confirmed)",
							"Confirm scope in /bts-recipe-blueprint"})
					}
				}
			}
		}
		if pw >= 3 && recipe.Type == "blueprint" && !exists("draft.md") {
			issues = append(issues, doctorIssue{"warning", "documents",
				"draft.md — missing",
				"Draft should exist at this phase"})
		}
		if pw >= 4 {
			if !exists("final.md") {
				issues = append(issues, doctorIssue{"error", "documents",
					"final.md — missing",
					fmt.Sprintf("Complete /bts-recipe-%s to produce final.md", recipe.Type)})
			}
			// verify-log checked separately with recipe ID
		}
		if pw >= 5 {
			issues = append(issues, checkTasks(recipeDir)...)
		}
		if pw >= 6 {
			issues = append(issues, checkTestFile(recipeDir)...)
		}
		if pw >= 8 && !exists("review.md") {
			missing("review.md", "review_before_done", "error", "Run /bts-review to generate code review")
		}
		if pw >= 8 && !exists("deviation.md") {
			missing("deviation.md", "sync_after_test", "warning", "Run /bts-sync to compare spec with code")
		}
	}

	return issues
}

// checkGateEvidence reports verify rounds recorded with no sign that a
// fork ever ran.
//
// It is deliberately self-calibrating. A harness that never emits
// subagent events would mark every round "none", and warning on all of
// them would be noise that says nothing about this project. So the check
// stays silent unless the SAME recipe has also produced rounds WITH
// evidence — the only configuration in which an evidence-free round is a
// genuine outlier rather than a missing signal.
//
// Warning, never error: this is evidence about how a round was produced,
// not a verification verdict.
func checkGateEvidence(root, recipeID string) []doctorIssue {
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil || len(entries) == 0 {
		return nil
	}
	// Only rounds recorded AFTER the first observation are judged. Every
	// round before it predates the signal working in this project, and
	// the honest reading of "none" there is "nothing was watching", not
	// "nobody forked". Without the cut, the round that first records
	// evidence retroactively turns a recipe's whole history into
	// warnings and `--strict` fails a healthy project.
	first := -1
	for i, e := range entries {
		if e.AgentEvidence == state.AgentEvidenceObserved {
			first = i
			break
		}
	}
	if first < 0 {
		return nil
	}
	var bare []string
	for _, e := range entries[first+1:] {
		if e.AgentEvidence != state.AgentEvidenceNone {
			continue
		}
		label := e.Doc
		if label == "" {
			label = "(unscoped)"
		}
		bare = append(bare, fmt.Sprintf("#%d %s", e.Iteration, label))
	}
	if len(bare) == 0 {
		return nil
	}
	return []doctorIssue{{"warning", "evidence",
		fmt.Sprintf("%d verify round(s) recorded with no subagent activity: %s",
			len(bare), strings.Join(bare, ", ")),
		"Verification must run in a fork (/bts-verify), not inline — re-run it for those rounds if the spec still depends on them"}}
}

// checkOpenDecisions reports questions the recipe is waiting on. This is
// the state that otherwise looks identical to "still working" — the whole
// point of the ledger is that a person, not the loop, owes the next move.
func checkOpenDecisions(root, recipeID string) []doctorIssue {
	open, err := state.OpenDecisions(root, recipeID)
	if err != nil || len(open) == 0 {
		return nil
	}
	issues := make([]doctorIssue, 0, len(open))
	for _, d := range open {
		issues = append(issues, doctorIssue{"error", "decision",
			fmt.Sprintf("blocked on your decision %q: %s", d.Key, truncate(oneLine(d.Question), 60)),
			fmt.Sprintf("bts recipe decision resolve %s %s --answer \"...\"", recipeID, d.Key)})
	}
	return issues
}

// checkReviewRounds reports the rounds the user sent from the recipe's
// local review page that nothing will take, as an open decision is
// reported: one sent and not taken while no session waits or works, or one
// taken by a session no longer in a turn (review.Attend, bts #208).
func checkReviewRounds(root, recipeID string) []doctorIssue {
	sub := review.RecipeSubject(root, recipeID)
	if s, err := review.Load(sub); err != nil || s.Surface != review.SurfaceLocal {
		return nil
	}
	a, err := review.Attend(sub)
	if err != nil {
		return nil
	}
	fix := fmt.Sprintf("bts review import %s", recipeID)
	var issues []doctorIssue
	if a.Next() == review.NextNone {
		for _, p := range a.Pending {
			issues = append(issues, doctorIssue{"error", "review",
				fmt.Sprintf("round %d (%s) sent from the review page %s, and no session will take it", p.Round, p.Kind, sentAgo(p.Submitted)), fix})
		}
	}
	for _, n := range a.Stalled {
		issues = append(issues, doctorIssue{"error", "review",
			fmt.Sprintf("round %d was taken from the review page, but the session that took it is not in a turn", n), fix})
	}
	return issues
}

// verifyFixHint is checkVerifyLog's fix for open criticals and majors on a
// loop still running.
const verifyFixHint = "Fix issues and re-run /bts-verify"

// recipeVerifyIssues is checkVerifyLog for the recipe, with a stopped
// loop's remedy as the fix: a loop that stopped itself is not fixed by
// another round (bts #29, engine.LoopStop).
func recipeVerifyIssues(root string, recipe *state.RecipeState, view engine.OverrideView) []doctorIssue {
	issues := checkVerifyLog(root, recipe, view)
	if stop, ok := engine.ReadLoopStop(root, recipe); ok && stop.Lifted == "" {
		// checkVerifyLog's error is about the round the gate judges: its
		// fix is the stop's summary only when the stop is that round's.  A
		// build recipe's error can be on an earlier delta round of
		// final.md than the stop's, and the gate's block at the stop is
		// still the stop's order.
		same := false
		if judged, _ := engine.JudgedRound(root, recipe); judged != nil {
			same = judged.Doc == stop.Round.Doc && judged.Iteration == stop.Round.Iteration
		}
		named := false
		for i := range issues {
			if same && issues[i].fix == verifyFixHint {
				issues[i].fix = stop.Summary()
				named = true
			}
		}
		// The check above reads only the judged round's criticals and
		// majors: a loop stopped with minors open, or on another
		// document's round than the one the gate judges, is named on its
		// own.
		if !named {
			issues = append(issues, doctorIssue{"warning", "flow",
				fmt.Sprintf("verify-log: the verify loop stopped itself on round %d of %s",
					stop.Round.Iteration, lastVerifyDoc(stop.Round)),
				stop.Summary()})
		}
	}
	return issues
}

// lastVerifyDoc is a round's document, draft.md for a legacy round that
// recorded none.
func lastVerifyDoc(e state.VerifyLogEntry) string {
	if e.Doc == "" {
		return "draft.md"
	}
	return e.Doc
}

// checkVerifyLog checks the verify log against the changelog, and the
// round the recipe's completion gate judges (engine.JudgedRound) for open
// criticals and majors.  Doctor read the log's last line, so a
// wireframe.md round with majors logged last erred for good though DONE
// judges draft.md's (issue #203).  The open findings are a note, not an
// error, once <bts>DONE</bts> passed under an override of
// verification_not_passed, or a build recipe's build_review_clean, granted
// on the judged round's document and revision (doneExcused): the round-cap
// exit of #29 left doctor erring in every phase after DONE (the override
// liveness plan's PR-B, beside #186).
func checkVerifyLog(root string, recipe *state.RecipeState, view engine.OverrideView) []doctorIssue {
	var issues []doctorIssue
	recipeID := recipe.ID
	recipeDir := state.RecipeDir(root, recipeID)
	logPath := filepath.Join(recipeDir, "verify-log.jsonl")
	changelogPath := filepath.Join(recipeDir, "changelog.jsonl")

	verifyCount := countActions(changelogPath, "verify")
	logCount := countLines(logPath)

	if verifyCount > 0 && logCount == 0 {
		issues = append(issues, doctorIssue{"error", "flow",
			fmt.Sprintf("verify-log.jsonl — %d verify in changelog, 0 in verify-log", verifyCount),
			fmt.Sprintf("bts recipe log %s --iteration 1 --critical 0 --major 0", recipeID)})
	}

	// Check the round the completion gate judges for unresolved issues.
	// An override is pinned to the judged round, not to an earlier delta
	// whose findings hold a build recipe's DONE.
	if judged, findings := engine.JudgedRound(root, recipe); findings != nil {
		if findings.Critical > 0 || findings.Major > 0 {
			open := fmt.Sprintf("verify-log: %d critical, %d major unresolved", findings.Critical, findings.Major)
			if gate, how := doneExcused(view, judged); how != "" {
				issues = append(issues, doctorIssue{"info", "flow",
					open + ", but " + gate + " is overridden (" + how + ")", ""})
			} else {
				issues = append(issues, doctorIssue{"error", "flow", open, verifyFixHint})
			}
		}
	}

	return issues
}

// doneExcused says how the recipe passed <bts>DONE</bts> under an override
// of the gate that judged last's findings, granted on last's document and
// revision, and which gate that is; how is "" when it did not.  The gate is
// verification_not_passed on a spec round, or build_review_clean on a
// build recipe's review of final.md (issue #209's review): grant takes
// each only on the recipe types whose DONE reads it.  Only a marker passed
// counts: with an override in force the recipe is still in its verify
// loop, where doctor names the override beside the error, and DONE may yet
// go another way.  An override on another document or revision excused
// another round.  A marker the recipe was moved past on the command line
// excuses nothing: no gate accepted the grant there
// (OverrideView.StandsIn).
func doneExcused(view engine.OverrideView, last *state.VerifyLogEntry) (gate, how string) {
	for _, p := range view.Passed {
		switch {
		case p.Gate != "verification_not_passed" && p.Gate != "build_review_clean", p.Forced:
			continue
		case p.Doc != "" && last.Doc != "" && p.Doc != last.Doc:
			continue
		case p.DocHash != "" && last.DocHash != "" && p.DocHash != last.DocHash:
			continue
		}
		return p.Gate, p.How()
	}
	return "", ""
}

// checkFeatureSync warns about feature-bound recipes whose records have
// not reached the feature store.  One a sync failed for, or the hook ran
// out of time on, is fixed by `bts feature harvest`, which syncs again.
// One whose attempt ended and later attempts superseded is refused by
// every sync (feature.Superseded, bts #218), so harvest would refuse it
// too: doctor gives the refusal's own words, which say what to do.
func checkFeatureSync(root string) []doctorIssue {
	recipes, err := state.ListRecipes(root)
	if err != nil {
		return nil
	}
	var issues []doctorIssue
	var behind []string
	for _, r := range recipes {
		if !feature.Behind(root, r) {
			continue
		}
		name := fmt.Sprintf("%s (item %s of %s)", r.ID, r.FeatureItem, r.Feature)
		if why := feature.Superseded(root, r.ID); why != "" {
			issues = append(issues, doctorIssue{"warning", "feature", "will not sync to the feature store: " + name + ": " + why, ""})
			continue
		}
		behind = append(behind, name)
	}
	if len(behind) > 0 {
		issues = append([]doctorIssue{{"warning", "feature", "not synced to the feature store: " + strings.Join(behind, ", "), "bts feature harvest"}}, issues...)
	}
	return issues
}

func checkTasks(recipeDir string) []doctorIssue {
	var issues []doctorIssue
	path := filepath.Join(recipeDir, "tasks.json")
	data, err := os.ReadFile(path)
	if err != nil {
		issues = append(issues, doctorIssue{"error", "documents",
			"tasks.json — missing",
			"Run /bts-implement to decompose tasks"})
		return issues
	}
	var ts state.TaskState
	if err := json.Unmarshal(data, &ts); err != nil {
		return issues
	}
	done, blocked, pending, total := 0, 0, 0, len(ts.Tasks)
	for _, t := range ts.Tasks {
		switch t.Status {
		case "done", "skipped":
			done++
		case "blocked":
			blocked++
		case "pending", "in_progress":
			pending++
		}
	}
	fmt.Printf("   · tasks: %d/%d done", done, total)
	if blocked > 0 {
		fmt.Printf(", %d blocked", blocked)
		issues = append(issues, doctorIssue{"warning", "documents",
			fmt.Sprintf("tasks.json — %d task(s) blocked", blocked),
			"Run /bts-implement to retry or skip blocked tasks"})
	}
	if pending > 0 {
		fmt.Printf(", %d pending", pending)
	}
	fmt.Println()
	return issues
}

func checkTestFile(recipeDir string) []doctorIssue {
	var issues []doctorIssue
	path := filepath.Join(recipeDir, "test-results.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return issues // optional at some phases
	}
	var tr state.TestResults
	if err := json.Unmarshal(data, &tr); err != nil {
		return issues
	}
	switch {
	case tr.Status != "pass" && tr.TimedOut:
		// Not "0/0 fail": the run was stopped (#230's review).
		fmt.Printf("   · tests: timed out, %d/%d passed before it stopped\n", tr.Passed, tr.Total)
	default:
		fmt.Printf("   · tests: %d/%d %s\n", tr.Passed, tr.Total, tr.Status)
	}
	switch {
	case tr.Status == "pass":
	case tr.TimedOut:
		what, remedy := tr.TimedOutParts()
		issues = append(issues, doctorIssue{"warning", "documents",
			"tests — " + what, strings.ToUpper(remedy[:1]) + remedy[1:]})
	default:
		issues = append(issues, doctorIssue{"warning", "documents",
			fmt.Sprintf("tests — %d/%d failed", tr.Failed, tr.Total),
			"Fix failing tests and re-run /bts-test"})
	}
	return issues
}

// checkOpenComments warns when BTS callouts remain in any recipe doc and
// errors when any [!BTS-BLOCK] callouts are unresolved (these block finalize).
// Skips recipes already past the spec lifecycle — comments on a finalized
// or completed recipe are stale by definition (the spec is sealed).
func checkOpenComments(recipeDir, recipeID, phase string) []doctorIssue {
	switch phase {
	case "finalize", "complete", "cancelled", "implement", "test", "review", "sync", "status":
		return nil
	}
	cs, err := comment.ParseRecipe(recipeDir)
	if err != nil {
		return []doctorIssue{{
			level:   "warning",
			section: "comments",
			message: fmt.Sprintf("could not parse recipe for BTS comments: %v", err),
			fix:     "ensure recipe directory is readable",
		}}
	}
	if len(cs) == 0 {
		return nil
	}
	summary := comment.Summarize(cs)
	var issues []doctorIssue
	if summary.TotalBlocking > 0 {
		issues = append(issues, doctorIssue{
			level:   "error",
			section: "comments",
			message: fmt.Sprintf("%d BTS-BLOCK comment(s) unresolved (blocks finalize)", summary.TotalBlocking),
			fix:     fmt.Sprintf("bts comment list %s   then   /bts-comment-apply %s", recipeID, recipeID),
		})
	}
	openOnly := summary.TotalOpen - summary.TotalBlocking
	if openOnly > 0 {
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "comments",
			message: fmt.Sprintf("%d BTS comment(s) pending (non-blocking)", openOnly),
			fix:     fmt.Sprintf("/bts-comment-apply %s", recipeID),
		})
	}
	return issues
}

// checkManifestConsistency compares disk files vs manifest entries.
func checkManifestConsistency(recipeDir string, recipeID string, manifest *state.Manifest) []doctorIssue {
	var issues []doctorIssue

	// Files in manifest but not on disk
	for path := range manifest.Documents {
		fullPath := filepath.Join(recipeDir, path)
		if _, err := os.Stat(fullPath); os.IsNotExist(err) {
			issues = append(issues, doctorIssue{"error", "manifest",
				path + " — in manifest but not on disk",
				"Remove entry from manifest.json or recreate the file"})
		}
	}

	// Known files on disk but not in manifest, each with the action that
	// registers it, as the skills log it.  The hint used to say
	// `--action [type]`, and every action a session guessed for final.md
	// recorded the wrong type (bts #43).
	knownFiles := []string{
		"scope.md", "final.md", "tasks.json", "test-results.json",
		"deviation.md", "diagnosis.md", "fix-spec.md", "perspectives.md", "review.md",
		"draft.md", "verification.md",
	}
	registerAction := map[string]string{
		"scope.md": "research", "final.md": "finalize", "tasks.json": "implement",
		"test-results.json": "test", "deviation.md": "sync", "diagnosis.md": "research",
		"fix-spec.md": "draft", "perspectives.md": "research", "review.md": "review",
		"draft.md": "draft", "verification.md": "verify",
	}
	for _, name := range knownFiles {
		fullPath := filepath.Join(recipeDir, name)
		if name == "verification.md" && verifyRoundsRecorded(recipeDir) {
			// A verify round's report is recorded in verify-log.jsonl
			// through --from-verification, not in the manifest (trial
			// problem #84).
			continue
		}
		if _, err := os.Stat(fullPath); err == nil {
			if _, inManifest := manifest.Documents[name]; !inManifest {
				issues = append(issues, doctorIssue{"warning", "manifest",
					name + " — on disk but not in manifest",
					fmt.Sprintf("bts recipe log %s --action %s --output %s", recipeID, registerAction[name], name)})
			}
		}
	}

	return issues
}

// verifyRoundsRecorded reports whether the recipe has logged a verify round.
func verifyRoundsRecorded(recipeDir string) bool {
	info, err := os.Stat(filepath.Join(recipeDir, "verify-log.jsonl"))
	return err == nil && info.Size() > 0
}

// checkFlowCompliance analyzes changelog action sequence.
func checkFlowCompliance(recipeDir string, recipe *state.RecipeState, view engine.OverrideView) []doctorIssue {
	var issues []doctorIssue
	changelogPath := filepath.Join(recipeDir, "changelog.jsonl")
	actions := readActions(changelogPath)

	pw := phaseWeightOf(recipe.Phase)

	// Check: improve before finalize without verify.  A restore after the
	// improve put that document back as its rounds read it, so the edit
	// never reached finalize: a stop's remedy offers it, and the command
	// it prints records it (issue #210).  An improve a restore excused
	// does not end the walk: an earlier improve of another document may
	// still have reached finalize unverified.
	steps := readChangelogSteps(changelogPath)
	for i, s := range steps {
		if s.Action != "finalize" {
			continue
		}
		restored := map[string]bool{}
	walk:
		for j := i - 1; j >= 0; j-- {
			switch steps[j].Action {
			case "verify", "sync-check":
				break walk
			case "restore":
				restored[steps[j].doc()] = true
			case "improve":
				if !restored[steps[j].doc()] {
					issues = append(issues, doctorIssue{"warning", "flow",
						"improve before finalize without verify",
						"Run /bts-verify before finalizing"})
					break walk
				}
			}
		}
	}

	// Check: implement without test
	if pw >= 6 && containsAction(actions, "implement") && !containsAction(actions, "test") {
		issues = append(issues, doctorIssue{"warning", "flow",
			"implement without test",
			"Run /bts-test to generate and execute tests"})
	}

	// Check: test without review.  A review skipped under an override of
	// its gate logs no review action, and checkDocuments notes the override
	// beside the missing review.md (issue #186).  A fix recipe is not
	// told: FIX DONE does not check its review, and checkDocuments is
	// silent on its review.md too (issue #203).
	if pw >= 8 && recipe.Type != "fix" && containsAction(actions, "test") && !containsAction(actions, "review") &&
		view.StandsIn("review_before_done") == "" {
		issues = append(issues, doctorIssue{"warning", "flow",
			"test without review",
			"Run /bts-review to check code quality"})
	}

	return issues
}

func phaseWeightOf(phase string) int {
	w := map[string]int{
		"scoping": 1, "research": 2,
		// Pre-draft structural phases (Phase 15+ blueprint flow). Weight 2
		// keeps them past scoping/research but below draft=3, so doctor
		// checks scope/research artifacts without false-flagging a missing
		// draft.md while the recipe is still deciding its decomposition.
		"domain-model": 2, "architect": 2, "wireframe": 2,
		"draft": 3, "assess": 3, "improve": 3,
		"verify": 3, "debate": 3, "simulate": 3, "audit": 3,
		"finalize": 4, "implement": 5, "test": 6, "review": 7,
		"sync": 8, "status": 9, "complete": 10,
	}
	return w[phase]
}

func containsAction(actions []string, target string) bool {
	for _, a := range actions {
		if a == target {
			return true
		}
	}
	return false
}

// changelogStep is a changelog entry's action and the document it names.
type changelogStep struct {
	Action string `json:"action"`
	Output string `json:"output"`
}

// doc is the step's document by name; draft.md, which improve edits, when
// it names none.  Steps are matched by basename, as the verify log names
// documents: two documents of one name in different directories count as
// one, which is close enough for an advisory check.
func (s changelogStep) doc() string {
	if s.Output == "" {
		return "draft.md"
	}
	return filepath.Base(s.Output)
}

// readChangelogSteps reads the changelog's steps in order, skipping lines
// that do not parse, as readActions does.
func readChangelogSteps(path string) []changelogStep {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var steps []changelogStep
	for _, line := range strings.Split(string(data), "\n") {
		var s changelogStep
		if strings.TrimSpace(line) == "" || json.Unmarshal([]byte(line), &s) != nil || s.Action == "" {
			continue
		}
		steps = append(steps, s)
	}
	return steps
}

func readActions(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var actions []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw map[string]interface{}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		if a, ok := raw["action"].(string); ok {
			actions = append(actions, a)
		}
	}
	return actions
}

func countActions(path, target string) int {
	count := 0
	for _, a := range readActions(path) {
		if a == target {
			count++
		}
	}
	return count
}

func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	count := 0
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) != "" {
			count++
		}
	}
	return count
}
