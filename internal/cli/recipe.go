package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/multica"
	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(recipeCmd)
	recipeCmd.AddCommand(
		recipeStatusCmd, recipeListCmd, recipeLogCmd,
		recipeCancelCmd, recipeCreateCmd, recipeReconcileCmd,
		recipeVerifyFocusCmd, recipeClaimCmd,
	)
	recipeCreateCmd.Flags().String("type", "blueprint", "Recipe type (blueprint, build, design, analyze, fix, debug)")
	recipeCreateCmd.Flags().String("topic", "", "Recipe topic description")
	recipeCreateCmd.Flags().StringArray("amends", nil, "A completed recipe this fix recipe changes (--type fix); its records answer for the files the fix touches once it completes.  Repeatable or comma-separated, for a fix across several")
	recipeCreateCmd.Flags().String("ref", "", "A recipe this one reads for context (sets ref_recipe)")
	recipeCreateCmd.Flags().Bool("express", false, "Express mode for a small build recipe (--type build): no architect runners or debate, no review round on final.md, one interrogate adversary. bts recipe mode <id> full moves it to the full recipe later")
	recipeCreateCmd.Flags().String("feature", "", "Take an item of this feature (with --item): its type, mode and title come from the plan, and the recipe is synced to the feature store")
	recipeCreateCmd.Flags().String("item", "", "The feature item to take (with --feature); on a done item, --type fix opens a fix-forward attempt")
	// --topic is required except for a feature item, whose title is the
	// topic; RunE checks it, since cobra cannot make a flag conditional.
	recipeReconcileCmd.Flags().Bool("dry-run", false, "Print the plan without writing")
	recipeReconcileCmd.Flags().Bool("force", false, "Bypass blueprint-phase whitelist (implement-phase still protected)")
}

var recipeCmd = &cobra.Command{
	Use:     "recipe",
	Short:   "Manage recipe execution state",
	GroupID: "recipe",
}

var recipeStatusCmd = &cobra.Command{
	Use:   "status [recipe-id]",
	Short: "Show a recipe's status: the one named, else the active one",
	Long: `Show a recipe's status.  With a recipe ID, that recipe's, whatever else is
active in the checkout: /bts-implement's spec gate reads it for the recipe it
was given (issue #207).  Without one, the active recipe's, else the finalized
one's.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}

		var recipe *state.RecipeState
		if len(args) == 1 {
			recipe, err = state.LoadRecipeState(root, args[0])
			if err != nil {
				return fmt.Errorf("read recipe %s: %w", args[0], err)
			}
		} else {
			recipe, err = state.GetActiveRecipe(root)
			if err != nil {
				return fmt.Errorf("read state: %w", err)
			}
			if recipe == nil {
				recipe, _ = state.GetFinalizedRecipe(root)
			}
		}

		if recipe == nil {
			fmt.Println("No active recipe." + arrivedNote(root))
			return nil
		}

		// A recipe named by id may be one no hook reads as active.
		label := "Active recipe"
		switch {
		case state.Unfinished(recipe) && state.Arrived(root, recipe):
			label = "Recipe (merged in from another worktree, which works it; this worktree leaves it alone)"
		case recipe.Phase == "finalize" && engine.DoneMovedPast(root, recipe) != "":
			label = "Recipe (in finalize, moved past DONE without its gate)"
		case recipe.Phase == "finalize":
			label = "Finalized recipe (ready for implementation)"
		case recipe.Phase == "complete" || recipe.Phase == "cancelled" || recipe.Phase == "":
			label = "Recipe"
		}
		fmt.Printf("%s: %s\n", label, recipe.ID)
		fmt.Printf("  Type:         %s\n", recipe.Type)
		fmt.Printf("  Topic:        %s\n", recipe.Topic)
		fmt.Printf("  Phase:        %s\n", recipe.Phase)
		switch recipe.Mode {
		case state.ModeExpress:
			fmt.Printf("  Mode:         express (`bts recipe mode %s full` moves it to the full recipe)\n", recipe.ID)
		case state.ModeFull:
			fmt.Printf("  Mode:         full (moved from express)\n")
		}
		if recipe.OwnerSession != "" {
			fmt.Printf("  Owner:        session %.8s\n", recipe.OwnerSession)
		}
		// A recipe waiting on a person must not read as one still
		// working. Every other surface says so — the session-start hook,
		// the statusline, doctor, and the stop gate, which refuses to
		// finish while a decision is open — but the command a human types
		// to ask where a recipe stands printed the phase and nothing
		// else, so a held recipe looked like ordinary in-progress work.
		if open, derr := state.OpenDecisions(root, recipe.ID); derr == nil && len(open) > 0 {
			keys := make([]string, 0, len(open))
			for _, d := range open {
				keys = append(keys, d.Key)
			}
			fmt.Printf("  Blocked:      %d decision(s) awaiting you — %s\n",
				len(open), strings.Join(keys, ", "))
			fmt.Printf("                (answer with `bts recipe decision resolve %s <key>%s --answer \"...\"`; `decision list` shows the questions)\n",
				recipe.ID, byHint(root, recipe.ID, ""))
		}
		fmt.Printf("  Iteration:    %d\n", recipe.Iteration)
		if recipe.DraftVersion > 0 {
			fmt.Printf("  Draft:        v%d\n", recipe.DraftVersion)
		}
		fmt.Printf("  Level:        %.1f\n", recipe.Level)
		fmt.Printf("  Started:      %s\n", recipe.StartedAt)
		fmt.Printf("  Updated:      %s\n", recipe.UpdatedAt)
		// An overridden recipe must never read as an ordinary one. A
		// measured recipe finalized past two hard gates and every status
		// surface went on reporting it as a clean completion.
		if view, oerr := engine.RecipeOverrides(root, recipe); oerr == nil {
			if summary := state.SummarizeOverrides(view.InForce); summary != "" {
				fmt.Printf("  Overrides:    %s\n", summary)
				fmt.Printf("                (gates bypassed by recorded operator decision — `bts recipe override list`)\n")
			}
			// Once a marker passes under an override, the record keeps it
			// whatever is edited after (issue #174).
			if summary := passedSummary(view.Passed); summary != "" {
				fmt.Printf("  Passed under: %s\n", summary)
				fmt.Printf("                (completion markers passed under a recorded override)\n")
			}
		}
		// A move past DONE that no gate made shows with no grant at all
		// (bts #29, part b).
		if how := engine.DoneMovedPast(root, recipe); how != "" {
			fmt.Printf("  DONE:         moved past without its gate (%s)\n", how)
			if back := engine.DoneWayBack(root, recipe); back != "" {
				fmt.Printf("                (no marker reaches a recipe in finalize: `%s` puts it back in its spec loop, then the DONE marker runs its gate)\n", back)
			}
		}
		// A retired falsifier is skipped by the gates, so it is shown
		// beside the overrides (bts #28).
		if ev, eerr := state.LoadBuildEvidence(root, recipe.ID); eerr == nil {
			if summary := retiredSummary(ev); summary != "" {
				fmt.Printf("  Retired:      %s\n", summary)
				fmt.Printf("                (falsifiers the gates skip — `bts falsifier retire %s --inv <id> --undo --reason \"...\"` puts one back)\n", recipe.ID)
			}
		}
		return nil
	},
}

var recipeListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all recipes",
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}

		recipes, err := state.ListRecipes(root)
		if err != nil {
			return fmt.Errorf("list: %w", err)
		}

		if len(recipes) == 0 {
			fmt.Println("No recipes found.")
			return nil
		}

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tType\tTopic\tPhase\tIteration\tUpdated")
		for _, r := range recipes {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n",
				r.ID, r.Type, truncate(r.Topic, 30), r.Phase, r.Iteration, r.UpdatedAt)
		}
		w.Flush()
		return nil
	},
}

var recipeLogCmd = &cobra.Command{
	Use:   "log <recipe-id>",
	Short: "Record an action or verify iteration (called by skills via Bash)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}

		recipeID := args[0]
		action, _ := cmd.Flags().GetString("action")
		phase, _ := cmd.Flags().GetString("phase")

		// Update phase if specified (independent of action/iteration mode)
		if phase != "" {
			recipe, err := state.LoadRecipeState(root, recipeID)
			if err != nil {
				return fmt.Errorf("load recipe: %w", err)
			}

			// A recipe merged in from another worktree moves there: a
			// phase set here would reach its branch and feature item.
			if err := state.CheckWorkedHere(root, recipe, os.Getenv("CLAUDE_CODE_SESSION_ID")); err != nil {
				cmd.SilenceUsage = true
				return err
			}
			if err := checkNotSuperseded(root, recipe, phase); err != nil {
				cmd.SilenceUsage = true
				return err
			}
			// Pre-condition checks for phase transition
			force, _ := cmd.Flags().GetBool("force")
			skippedDone, _ := skipsDone(root, recipe, phase)
			if err := checkPhasePreConditions(root, recipe, phase, force); err != nil {
				cmd.SilenceUsage = true // the refusal says what to do; usage would bury it
				return err
			}
			if err := checkCodeEditGo(root, recipe, phase); err != nil {
				cmd.SilenceUsage = true
				return err
			}

			previousPhase := recipe.Phase
			recipe.Phase = phase
			if err := state.SaveRecipeState(root, recipe); err != nil {
				return fmt.Errorf("save recipe: %w", err)
			}
			if previousPhase != phase {
				_ = metrics.Append(root, &metrics.MetricsEvent{
					Kind:          metrics.KindPhaseChange,
					RecipeID:      recipeID,
					Phase:         phase,
					PreviousPhase: previousPhase,
				})
			}
			if err := state.LogPhaseChangeVia(root, recipeID, previousPhase, phase, state.PhaseViaCLI); err != nil {
				fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
			}
			fmt.Printf("Phase → %s\n", phase)
			if skippedDone {
				// Only --force gets here, and only once every other gate
				// let the move through.
				fmt.Fprintf(os.Stderr, "⚠ %s moved from %s to '%s' past DONE without its gate (--force): DONE's gates were not checked.\n",
					recipeID, phaseLabel(previousPhase), phase)
			}
			// Past the domain model, an express recipe's size shows in
			// its invariants (feature #132).
			switch phase {
			case "architect", "wireframe", "skeleton", "falsify":
				if q, err := suggestFull(root, recipe); err != nil {
					fmt.Fprintf(os.Stderr, "[bts] warning: the full-recipe question was not held: %v\n", err)
				} else if q != "" {
					printModeQuestion(recipeID, fullModeKey, q)
				}
			}
		}

		// A verify round is recorded only when neither --action nor
		// --phase is given, because those select the changelog and
		// phase-change modes instead. Nothing used to say so: the count
		// flags parse in every mode, and a caller that passed them
		// alongside --action got exit 0, an empty verify-log, and an
		// untouched findings ledger. `bts-recipe-fix` prescribed exactly
		// that form under the sentence "Enforced in code, not by
		// self-counting", so fix recipes had no convergence budget at
		// all — `--result "critical=9, major=99"` landed in changelog
		// prose and was read by nothing.
		//
		// Refusing is the whole point. Recording the round anyway would
		// guess which mode was meant, and a guess here writes to the
		// ledger every gate downstream trusts.
		if action != "" || phase != "" {
			var stray []string
			for _, f := range []string{
				"critical", "major", "minor", "minor-resolvable",
				"minor-deferred", "info", "from-verification", "merge", "dimension",
			} {
				if cmd.Flags().Changed(f) {
					stray = append(stray, "--"+f)
				}
			}
			if len(stray) > 0 {
				// The message names the fix; the flag list does not add to it.
				cmd.SilenceUsage = true
				return fmt.Errorf(
					"%s cannot be combined with --action/--phase: those record a changelog "+
						"entry or a phase change, and a verify round is neither — the counts "+
						"would be accepted and dropped.\n"+
						"Record the round on its own:\n"+
						"  bts recipe log %s --doc <document> --dimension verify,audit "+
						"--scope full --from-verification <verification.md>\n"+
						"then log the action or phase separately if you still need one",
					strings.Join(stray, ", "), recipeID)
			}
		}

		if action != "" {
			// Changelog mode: log an action
			output, _ := cmd.Flags().GetString("output")
			basedOn, _ := cmd.Flags().GetString("based-on")
			docType, _ := cmd.Flags().GetString("doc-type")
			result, _ := cmd.Flags().GetString("result")
			gaps, _ := cmd.Flags().GetInt("gaps")

			// A restore names the document it put back as its rounds read
			// it, which the manifest has already (issue #210): it is
			// recorded in the changelog only, and only once that text is
			// back, since the record excuses the edits logged before it.
			if action == "restore" {
				if docType != "" {
					return fmt.Errorf("--action restore registers no document, so --doc-type does not apply")
				}
				if err := checkRestored(root, recipeID, output); err != nil {
					return err
				}
			}
			registers := output != "" && action != "restore"
			var manifestType string
			if registers {
				if docType == "" {
					docType = recipeFileDocType(output)
				}
				t, err := outputDocType(action, docType)
				if err != nil {
					return err
				}
				manifestType = t
			}

			entry := &state.ChangelogEntry{
				Action: action,
				Output: output,
				Result: result,
			}
			if basedOn != "" {
				entry.BasedOn = []string{basedOn}
			}
			if gaps > 0 {
				entry.Result = fmt.Sprintf("%d gaps found", gaps)
			}
			// A review names the code it judged, so it can later be
			// matched to the test run on the same code.
			if action == "review" {
				// review.md must carry its machine-readable block, and
				// every critical in it the evidence that shows it. Refusing
				// here, at the step that records the review, is what makes
				// the rule bind rather than ask (bts-review Step 4.2).
				reviewPath := filepath.Join(state.RecipeDir(root, recipeID), "review.md")
				data, rerr := os.ReadFile(reviewPath)
				if rerr != nil {
					return fmt.Errorf("--action review: read %s: %w", reviewPath, rerr)
				}
				if _, perr := engine.ParseReviewFindingsBlock(data); perr != nil {
					return fmt.Errorf("--action review: %v.\n"+
						"bts-review Step 5 appends a <bts-review-findings> block, and every critical "+
						"in it carries the run (or, for security, the scenario) that shows it. Run the "+
						"falsifier, or downgrade the finding to major (Step 4.2), then log again", perr)
				}
				h, herr := state.RecipeImplHash(root, recipeID)
				if herr != nil {
					fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v (this review records none)\n", herr)
				}
				entry.ImplHash = h
			}

			if err := state.AppendChangelog(root, recipeID, entry); err != nil {
				return fmt.Errorf("changelog: %w", err)
			}

			// Update manifest if output specified
			if registers {
				manifest, _ := state.LoadManifest(root, recipeID)
				var deps []string
				if basedOn != "" {
					deps = []string{basedOn}
				}
				// The type was checked before the changelog entry was written.
				manifest.AddDocument(output, manifestType, deps)
				if err := state.SaveManifest(root, recipeID, manifest); err != nil {
					fmt.Fprintf(os.Stderr, "warning: save manifest: %v\n", err)
				}
			}
			if action == "sync" {
				if err := registerSyncDocuments(root, recipeID); err != nil {
					fmt.Fprintf(os.Stderr, "warning: save manifest: %v\n", err)
				}
			}

			fmt.Printf("Logged action: %s → %s\n", action, output)
		} else if phase == "" {
			// Verify-log mode: log an iteration result.
			// Preferred: --from-verification parses the <bts-findings>
			// block so counts can never drift from verification.md.
			// Fallback: --minor-resolvable / --minor-deferred (split form).
			// --minor is accepted for legacy callers and mapped to resolvable.
			iteration, _ := cmd.Flags().GetInt("iteration")
			critical, _ := cmd.Flags().GetInt("critical")
			major, _ := cmd.Flags().GetInt("major")
			minor, _ := cmd.Flags().GetInt("minor")
			minorR, _ := cmd.Flags().GetInt("minor-resolvable")
			minorD, _ := cmd.Flags().GetInt("minor-deferred")
			infoCt, _ := cmd.Flags().GetInt("info")
			doc, _ := cmd.Flags().GetString("doc")
			scope, _ := cmd.Flags().GetString("scope")
			rawDims, _ := cmd.Flags().GetStringSlice("dimension")

			if scope != "full" && scope != "delta" && scope != "confirm" {
				return fmt.Errorf("--scope must be full, delta or confirm, got %q", scope)
			}
			dims, derr := state.NormalizeDimensions(rawDims)
			if derr != nil {
				return fmt.Errorf("--dimension: %w", derr)
			}
			// A prompt-level requirement nothing notices is the failure
			// mode this whole field exists to fix: verify.max_iterations
			// was prose the model was expected to honour, and measured
			// recipes ran 15 rounds against a cap of 3. So an omitted
			// --dimension is not an error (that would strand callers
			// mid-upgrade) but it is never silent — a round with no
			// declared dimensions is incomparable with every round that
			// declares them, which quietly costs the budget its meaning.
			isBuild, recipeType := false, ""
			if rs, err := state.LoadRecipeState(root, recipeID); err == nil {
				isBuild, recipeType = rs.Type == "build", rs.Type
			}
			// A fix recipe's FIX DONE gate (handleFixDone) reads tests and
			// the prove records, never a round's dimensions, and its Step 6
			// records each round as verify only (bts #58).  Nothing below
			// tells it a round cannot count toward completion.
			dimsGateCompletion := recipeType != "fix"
			if len(dims) == 0 {
				completion := ", and it cannot count toward completion — " +
					"recording nothing is not a claim that every pass ran"
				if !dimsGateCompletion {
					completion = ""
				}
				fmt.Fprintf(os.Stderr,
					"[bts] note: no --dimension recorded for this round. It is compared only against other "+
						"dimensionless rounds by the convergence budget%s. Add one per pass that actually ran, "+
						"e.g. --dimension verify --dimension audit.\n", completion)
			}
			docBase := ""
			if doc != "" {
				docBase = filepath.Base(doc)
			}

			var reported []state.ReportedFinding
			var confirmedFixed []string
			haveFindingsArray := false

			fromVerification, _ := cmd.Flags().GetString("from-verification")
			mergePaths, _ := cmd.Flags().GetStringSlice("merge")
			if len(mergePaths) > 0 && fromVerification == "" {
				return fmt.Errorf("--merge needs --from-verification: the merged block is written into that file")
			}
			if fromVerification != "" {
				data, err := os.ReadFile(fromVerification)
				if err != nil {
					return fmt.Errorf("--from-verification: read %s: %w", fromVerification, err)
				}
				// One round, one entry. The three instruments are three
				// forks and return three findings blocks in three files;
				// joining them by hand is what produced three
				// single-dimension rounds from one concurrent batch on a
				// measured recipe. --merge does the join mechanically and
				// rewrites verification.md so `bts validate`'s cross-check
				// and the verification_hash both see the merged block.
				if len(mergePaths) > 0 {
					extras := make([][]byte, 0, len(mergePaths))
					names := make([]string, 0, len(mergePaths))
					for _, p := range mergePaths {
						b, rerr := os.ReadFile(p)
						if rerr != nil {
							return fmt.Errorf("--merge: read %s: %w", p, rerr)
						}
						extras = append(extras, b)
						names = append(names, filepath.ToSlash(p))
					}
					merged, mc, merr := engine.MergeFindingsBlocks(data, extras, names)
					if merr != nil {
						return fmt.Errorf("--merge: %w", merr)
					}
					if werr := os.WriteFile(fromVerification, merged, 0o644); werr != nil {
						return fmt.Errorf("--merge: write %s: %w", fromVerification, werr)
					}
					data = merged
					fmt.Fprintf(os.Stderr,
						"[bts] merged %d block(s) into %s: critical=%d major=%d minor_resolvable=%d minor_deferred=%d info=%d (%d findings)\n",
						len(mergePaths), fromVerification, mc.Critical, mc.Major, mc.MinorResolvable, mc.MinorDeferred, mc.Info, len(mc.Findings))
				}
				counts, err := engine.ParseFindingsBlock(data)
				if err != nil {
					return fmt.Errorf("--from-verification: %s: %w", fromVerification, err)
				}
				critical = counts.Critical
				major = counts.Major
				minorR = counts.MinorResolvable
				minorD = counts.MinorDeferred
				infoCt = counts.Info
				minor = 0
				reported = counts.Findings
				confirmedFixed = counts.ConfirmedFixed
				haveFindingsArray = len(counts.Findings) > 0 || counts.Total() == 0
			}

			// Iteration numbering follows the document's own history when
			// one is recorded — a wireframe round must not advance the
			// draft's counter.
			//
			// This used to sit inside the --from-verification branch, so a
			// caller passing explicit counts and no --iteration recorded
			// round 0. One measured recipe's seventeenth round is logged
			// as iteration 0 for exactly that reason.
			//
			// It is the MAXIMUM over the document's history and not the
			// last entry's number, because "last + 1" cannot recover from
			// a log that already holds a bad value: on that same recipe the
			// eighteenth round numbered itself 1, following the 0 rather
			// than the 16 rounds before it.
			if iteration == 0 {
				var scoped []state.VerifyLogEntry
				if history, herr := state.ReadVerifyLog(root, recipeID); herr == nil {
					scoped = history
					if docBase != "" {
						scoped = state.VerifyEntriesForDoc(history, docBase)
					}
				}
				iteration = state.NextIteration(scoped)
			}

			// Legacy fallback: caller passed --minor but not the split flags.
			// Treat as resolvable (the strict, conservative interpretation).
			if minor > 0 && minorR == 0 && minorD == 0 {
				minorR = minor
			}

			entry := &state.VerifyLogEntry{
				Iteration:       iteration,
				Critical:        critical,
				Major:           major,
				Minor:           minor,
				MinorResolvable: minorR,
				MinorDeferred:   minorD,
				Info:            infoCt,
				Doc:             docBase,
				FullPass:        scope == "full",
				Scope:           scope,
				Dimensions:      dims,
			}

			// Converged requires a clean triple — critical=0, major=0, no
			// resolvable minors ([deferred] minors are runtime watch-items
			// and do not block) — AND a measurement strong enough for that
			// triple to mean something.
			//
			// A clean number is a property of the measurement before it is
			// a property of the document. A measured recipe recorded
			// `converged` from a scoped delta round; the very next round
			// re-read the same bytes in full and found two criticals. A
			// second recorded its best triple on a verify-only round that
			// no completeness pass had ever touched. Both numbers were
			// true about the sample and false about the document.
			//
			// Record what was verified, by content, BEFORE deciding the
			// status: "converged" is a claim about a specific revision,
			// and a round that cannot say which revision it read has not
			// earned it. Both rule-3 gates read these hashes instead of
			// mtimes and gitignored snapshots, so they behave the same in
			// a worktree as on the branch the recipe started on — see
			// state.VerifyLogEntry.DocHash.
			stampContentHashes(root, recipeID, doc, entry)

			status := "continue"
			// Printed once the round is judged: a round the loop stops on
			// prints the stop's order instead, which says not to review
			// again (issue #209's review).
			buildDeltaNote := ""
			switch {
			case !entry.FullPass && isBuild && strings.EqualFold(docBase, "final.md"):
				// A build recipe's final.md takes one full review, and a
				// delta round after it absorbs a fix (trial problem #45):
				// telling this caller to re-run at full scope is the
				// advice that rule replaces. build_review_clean judges
				// the round; "converged" is not the build recipe's bar.
				if critical != 0 || major != 0 {
					buildDeltaNote = fmt.Sprintf("[bts] note: this delta review of final.md found %d critical and %d major, "+
						"so it does not count for build_review_clean: fix them and review final.md again at full scope.",
						critical, major)
				} else {
					buildDeltaNote = "[bts] note: a delta review of final.md with no critical or major counts for " +
						"build_review_clean when a full review came before it and no delta since found a critical or major."
				}
			case critical != 0 || major != 0 || minorR != 0:
				// not clean
			case !entry.FullPass:
				fmt.Fprintf(os.Stderr, "[bts] note: clean triple on a scoped delta round — "+
					"not recorded as converged. A delta pass never re-read the untouched "+
					"sections against the edits. Re-run with --scope full.\n")
			case !entry.HasAllDimensions() && dimsGateCompletion:
				// Recording nothing is not recording everything. The
				// earlier form exempted dimensionless rounds, so the
				// caller who declared `--dimension verify` truthfully was
				// held back and the caller who declared nothing was not.
				ran := "no dimensions"
				if len(dims) > 0 {
					ran = strings.Join(dims, "+") + " only"
				}
				fmt.Fprintf(os.Stderr, "[bts] note: clean triple with %s — not recorded as "+
					"converged. Completion needs every dimension (%s): a clean result from one "+
					"instrument is not evidence the others agree.\n",
					ran, strings.Join(state.VerifyDimensions, ", "))
			case doc != "" && entry.DocHash == "":
				fmt.Fprintf(os.Stderr, "[bts] note: clean triple but no revision was recorded for %s — "+
					"not recorded as converged. Without a doc_hash no later round can confirm this one.\n",
					docBase)
			default:
				status = "converged"
			}
			entry.Status = status

			// Convergence budget (bts-verification-protocol.md § Convergence).
			// Evaluated on this document's history INCLUDING the round being
			// logged, so the streak the operator sees is the real one.
			settings, serr := engine.LoadSettings(root)
			if serr != nil {
				return fmt.Errorf("load settings: %w", serr)
			}
			// Stamp the budget this round is judged under. The verdict below
			// is recomputed over the whole history from CURRENT settings, so
			// without this stamp the log cannot say which regime produced a
			// given Status — see state.VerifyLogEntry.Budget.
			entry.Budget = settings.Verify.MaxIterations
			entry.RoundCap = settings.Verify.MaxRounds
			history, herr := state.ReadVerifyLog(root, recipeID)
			if herr != nil {
				fmt.Fprintf(os.Stderr, "warning: read verify-log for convergence check: %v\n", herr)
			}
			// Narrow to this document's history, then append the round
			// being logged. Copy rather than append in place: the slice
			// may alias `history`'s backing array, and filepath.Base("")
			// is "." — an unscoped round must fall back to the whole
			// stream, not match a document literally named ".".
			priorRounds := history
			if docBase != "" {
				priorRounds = state.VerifyEntriesForDoc(history, docBase)
			}
			// A verification.md this document already recorded is not a new
			// reading of it.  On swift-eagle a failed write of a delta's
			// output left round 1's file in place, and the record logged it
			// again as round 2 (trial problem #99): one of six rounds spent,
			// a delta that "found" round 1's critical and majors, an extra
			// full review, and no way to take the round back.  Refuse before
			// anything is written.
			if scope == "confirm" {
				if reason := confirmRefusal(root, recipeID, docBase, priorRounds, reported); reason != "" {
					return fmt.Errorf("%s; nothing was logged", reason)
				}
			}
			if fromVerification != "" && entry.VerificationHash != "" {
				for _, p := range priorRounds {
					if p.VerificationHash != entry.VerificationHash {
						continue
					}
					short := strings.TrimPrefix(p.VerificationHash, "sha256:")
					if len(short) > 12 {
						short = short[:12]
					}
					return fmt.Errorf("verification.md holds the same content iteration %d recorded (%s), "+
						"so this round's output has not been written there yet.  Write the verify fork's output "+
						"to it, then record the round; nothing was logged", p.Iteration, short)
				}
			}
			label := docBase
			if label == "" {
				label = "(unscoped)"
			}
			// Tie this record to a fork actually having run. Evidence, not
			// a gate — see state.VerifyLogEntry.AgentEvidence.
			entry.AgentEvidence = agentEvidenceSince(root, recipeID, priorRounds)

			scopedHistory := make([]state.VerifyLogEntry, 0, len(priorRounds)+1)
			scopedHistory = append(scopedHistory, priorRounds...)
			scopedHistory = append(scopedHistory, *entry)
			verdict := engine.EvaluateConvergenceWithCap(scopedHistory,
				settings.Verify.MaxIterations, settings.Verify.MaxRounds)

			// A budget change re-judges this document's whole history on the
			// next evaluation. That is a legitimate operator action, but it
			// must not happen silently: an earlier round's stored "failed"
			// was decided under the old budget and would not be reproduced
			// under the new one.
			if prev, drifted := state.BudgetDrift(priorRounds, settings.Verify.MaxIterations); drifted {
				fmt.Fprintf(os.Stderr,
					"[bts] note: verify.max_iterations changed %d → %d since the last round of %s. "+
						"Earlier rounds were judged under the old budget; the convergence verdict is "+
						"recomputed from the current one.\n",
					prev, settings.Verify.MaxIterations, label)
			}

			// Ledger sync gives findings identity across rounds, which is
			// what makes the stagnation half of the rule computable.
			var sync *state.SyncResult
			if haveFindingsArray && docBase != "" {
				s, serr := state.SyncFindings(root, recipeID, entry, reported, settings.Verify.MaxIterations)
				if serr != nil {
					fmt.Fprintf(os.Stderr, "warning: findings ledger sync: %v\n", serr)
				} else {
					sync = s
					verdict.Stagnant = s.Stagnant
				}
				// Earlier findings the verifier re-checked and found fixed
				// close now, not after a second silent round (trial #71).
				if fixed, skipped, cerr := state.ConfirmFixedFindings(root, recipeID, entry, confirmedFixed, reported); cerr != nil {
					fmt.Fprintf(os.Stderr, "warning: confirmed-fixed findings: %v\n", cerr)
				} else {
					if len(fixed) > 0 {
						fmt.Fprintf(os.Stderr, "[bts] confirmed fixed by this round: %s\n", strings.Join(fixed, ", "))
						absorbConfirmedFixed(sync, fixed)
					}
					// An ID already fixed or dismissed needs nothing, so it
					// is no warning (trial problem #122).
					var settled, unapplied []string
					for _, s := range state.ConfirmSkips(root, recipeID, entry, skipped, reported) {
						if s.Settled {
							settled = append(settled, s.String())
						} else {
							unapplied = append(unapplied, s.String())
						}
					}
					if len(settled) > 0 {
						fmt.Fprintf(os.Stderr, "[bts] confirmed_fixed, nothing more to do: %s\n", strings.Join(settled, ", "))
					}
					if len(unapplied) > 0 {
						fmt.Fprintf(os.Stderr, "[bts] warning: confirmed_fixed not applied: %s\n", strings.Join(unapplied, ", "))
					}
				}
			}

			if verdict.Exceeded || verdict.CapHit {
				entry.Status = "failed"
				status = "failed"
				// Which rule stopped the loop, so the reader of the log does
				// not have to guess — the two have opposite remedies. See
				// state.VerifyLogEntry.FailedBy. Convergence wins when both
				// fire: it is the more specific diagnosis, and its remedy
				// (ask the operator) is the safer one to be given twice.
				entry.FailedBy = state.FailedByRoundCap
				if verdict.Exceeded {
					entry.FailedBy = state.FailedByConvergence
				}
			} else if buildDeltaNote != "" {
				fmt.Fprintln(os.Stderr, buildDeltaNote)
			}

			// A logged round ends any verify fork still marked in flight
			// (trial problem #8), and the document's leave-unverified
			// record (#136).
			defer state.ClearVerifyInFlight(root)
			if docBase != "" {
				defer state.ClearLeftUnverified(root, recipeID, docBase)
			}
			if err := state.AppendVerifyLog(root, recipeID, entry); err != nil {
				return fmt.Errorf("log: %w", err)
			}

			// Also log to changelog with the split fields for downstream validators.
			if err := state.AppendChangelog(root, recipeID, &state.ChangelogEntry{
				Action: "verify",
				Result: fmt.Sprintf("critical=%d major=%d minor_resolvable=%d minor_deferred=%d → %s",
					critical, major, minorR, minorD, status),
			}); err != nil {
				fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
			}

			// Snapshot the just-verified doc revision so the next
			// verify round can diff against it (verify-focus). Only full
			// passes update the snapshot: a delta round verified part of
			// the document, so the next round's focus diff must still
			// carry everything not covered since the last full pass.
			// Same resolution as the hash stamp above: --doc arrives as a
			// bare basename far more often than as a path that resolves
			// from the caller's cwd, and a snapshot that silently failed
			// left verify-focus with nothing to diff against.
			if doc != "" && scope == "full" {
				if err := state.SaveVerifySnapshot(root, recipeID, resolveDocPath(root, recipeID, doc)); err != nil {
					fmt.Fprintf(os.Stderr, "warning: verify snapshot: %v\n", err)
				}
			}

			fmt.Printf("Logged iteration %d [%s, %s pass]: critical=%d major=%d minor_resolvable=%d minor_deferred=%d → %s (budget=%d)\n",
				iteration, label, scope, critical, major, minorR, minorD, status, entry.Budget)

			if sync != nil {
				fmt.Printf("Findings ledger: %d new, %d carried, %d unreported, %d confirmed fixed, %d reopened\n",
					len(sync.New), len(sync.Carried), len(sync.Unreported), len(sync.Fixed), len(sync.Reopened))
				if len(sync.Unreported) > 0 {
					fmt.Printf("  unreported this round — NOT closures, confirm or re-raise each: %v\n", sync.Unreported)
				}
				if len(sync.Restated) > 0 {
					fmt.Printf("  held back from closure (their anchor is still producing findings — likely restated under a new title): %v\n",
						sync.Restated)
				}
				if len(sync.Reopened) > 0 {
					fmt.Printf("  reopened (previously fixed or dismissed): %v\n", sync.Reopened)
				}
				if len(sync.Unjudged) > 0 {
					fmt.Printf("  not judged by this round's instruments (state unchanged): %d — %v\n",
						len(sync.Unjudged), sync.Unjudged)
				}
				for _, rc := range sync.Reclassified {
					fmt.Printf("  re-rated %s → %s: %s — the count moved, the document did not. "+
						"Decide which rating is right before reading this round as progress.\n",
						rc.From, rc.To, rc.ID)
				}
				for _, d := range sync.Duplicates {
					fmt.Printf("  possible duplicate on %s: %s and %s both name %s — "+
						"one defect counted twice inflates every gate downstream. "+
						"Merge them under one title or say why they are separate.\n",
						d.Anchor, d.A, d.B, strings.Join(d.Shared, ", "))
				}
			} else if docBase == "" {
				fmt.Fprintln(os.Stderr,
					"[bts] note: no --doc given — verify state stays unscoped and the findings ledger is skipped.")
			} else if !haveFindingsArray {
				fmt.Fprintln(os.Stderr,
					"[bts] note: <bts-findings> has no \"findings\" array — ledger skipped, so stagnation detection is unavailable this round.")
			}

			// The report follows the rule the log records (entry.FailedBy):
			// when both fire it is the budget, whose remedy asks the user,
			// and the stop hook, assess-precheck and doctor read the same
			// record.  The remedy is engine.LoopStop's, which they all print
			// (bts #29).
			if verdict.CapHit || verdict.Exceeded {
				// The round WAS logged; this is a loop-control outcome,
				// not a misuse of flags, so suppress cobra's usage dump —
				// it would bury the report the operator needs to read.
				cmd.SilenceUsage = true
				remedy, headline := "", ""
				if rs, err := state.LoadRecipeState(root, recipeID); err == nil {
					stop := engine.LoopStopAt(root, rs, *entry)
					remedy, headline = stop.Remedy(), stop.CapHeadline()
				}
				if entry.FailedBy == state.FailedByRoundCap {
					fmt.Fprintln(os.Stderr, verdict.CapMessage(label, headline, remedy))
					return fmt.Errorf("round cap reached: %d rounds recorded on %s (verify.max_rounds=%d)",
						verdict.Rounds, label, verdict.RoundCap)
				}
				msg := verdict.Message(label)
				if verdict.CapHit {
					msg += fmt.Sprintf("\n  The round cap was reached too (verify.max_rounds=%d); the log records the budget, "+
						"so its remedy holds.", verdict.RoundCap)
				}
				if remedy != "" {
					msg += "\n" + remedy
				}
				fmt.Fprintln(os.Stderr, msg)
				return fmt.Errorf("convergence budget exhausted after %d rounds without progress", verdict.Streak)
			}
			if verdict.Budget > 0 && verdict.Streak > 0 {
				fmt.Printf("Convergence: %d/%d rounds without progress (best so far: %s)\n",
					verdict.Streak, verdict.Budget, verdict.Best)
			}
			if verdict.RoundCap > 0 {
				fmt.Printf("Rounds: %d/%d on %s\n", verdict.Rounds, verdict.RoundCap, label)
			}

			// A partial round costs the budget exactly what a full one
			// costs and can never satisfy completion. The blueprint skill
			// says so in bold — "All three instruments, every round …
			// spending three of them on one instrument each buys nothing
			// and costs half the budget" — and the first recipe to run
			// under that rule spent three of six rounds on one instrument
			// each anyway. Prose the model is expected to honour is the
			// failure mode this project keeps rediscovering, so the
			// accounting is printed where the cost is actually paid.
			//
			// A note, not a refusal: a single-dimension delta re-check is
			// a legitimate use, and blocking it would remove a cheap way
			// to look at one thing.
			//
			// Not for a build recipe: its one review of final.md is a
			// verify round, and its gate (build_review_clean) counts it.
			// Not for a fix recipe either: FIX DONE reads no dimensions.
			if len(dims) > 0 && !entry.HasAllDimensions() && !isBuild && dimsGateCompletion {
				qualifying := 0
				for i := range scopedHistory {
					if scopedHistory[i].HasAllDimensions() && scopedHistory[i].FullPass {
						qualifying++
					}
				}
				fmt.Fprintf(os.Stderr,
					"[bts] note: this round declared %d of %d dimensions (%s). It cannot count toward "+
						"completion, and verify.max_rounds counts it the same as a full one — %d round(s) "+
						"recorded on %s, %d of them qualifying. Run verify and audit in one "+
						"batch and record them as a single round.\n",
					len(dims), len(state.VerifyDimensions), strings.Join(dims, "+"),
					verdict.Rounds, label, qualifying)
			}
		}

		return nil
	},
}

// recipeVerifyFocusCmd prints changes since the last verified snapshot
// of a document. /bts-verify prepends this to the verifier prompt as
// focus hints — full re-verification still applies; this only directs
// extra scrutiny at changed sections and their ripple effects.
var recipeVerifyFocusCmd = &cobra.Command{
	Use:   "verify-focus <doc-path> | [recipe-id] --doc <doc-path>",
	Short: "Print changes since the doc's last verified snapshot (focus hints for /bts-verify)",
	Args:  cobra.MaximumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}

		docPath, err := docArgument(cmd, args)
		if err != nil {
			return err
		}
		recipeID := state.RecipeIDFromDocPath(docPath)
		if recipeID == "" {
			fmt.Println("Not a recipe document (no recipes/<id>/ in path) — no focus hints. Full verification only.")
			return nil
		}

		current, err := os.ReadFile(docPath)
		if err != nil {
			return fmt.Errorf("read doc: %w", err)
		}

		snap, ok, err := state.LoadVerifySnapshot(root, recipeID, filepath.Base(docPath))
		if err != nil {
			return fmt.Errorf("load snapshot: %w", err)
		}
		if !ok {
			fmt.Printf("FIRST VERIFICATION of %s — no previous verified snapshot. Full verification only; no focus hints.\n", filepath.Base(docPath))
			return nil
		}

		diff, changed := engine.UnifiedLineDiff(string(snap), string(current))
		if !changed {
			fmt.Println("No changes since the last verified snapshot.")
			return nil
		}
		fmt.Println("## Changes since last verified revision (focus hints — full verification still required)")
		fmt.Println()
		fmt.Print(diff)
		return nil
	},
}

var recipeCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new recipe and output its ID",
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}

		recipeType, _ := cmd.Flags().GetString("type")
		topic, _ := cmd.Flags().GetString("topic")
		amends, _ := cmd.Flags().GetStringArray("amends")
		ref, _ := cmd.Flags().GetString("ref")
		express, _ := cmd.Flags().GetBool("express")
		featureID, _ := cmd.Flags().GetString("feature")
		itemID, _ := cmd.Flags().GetString("item")

		if featureID != "" || itemID != "" {
			if featureID == "" || itemID == "" {
				return fmt.Errorf("--feature and --item go together")
			}
			if len(amends) > 0 || ref != "" || cmd.Flags().Changed("express") {
				return fmt.Errorf("an item's recipe takes its type, mode and amended recipe from the feature; drop --amends, --ref and --express")
			}
			typeFlag := ""
			if cmd.Flags().Changed("type") {
				typeFlag = recipeType
			}
			refreshTemplatesBeforeCreate(root)
			id, err := createFeatureRecipe(root, featureID, itemID, typeFlag, topic)
			if err != nil {
				cmd.SilenceUsage = true
				return err
			}
			fmt.Println(id)
			return nil
		}
		if strings.TrimSpace(topic) == "" {
			return fmt.Errorf(`required flag(s) "topic" not set`)
		}

		refreshTemplatesBeforeCreate(root)
		id, err := executeRecipeCreateList(root, recipeType, topic, amends, ref, express, nil)
		if err != nil {
			return err
		}
		// Output ID only (for skill capture via Bash)
		fmt.Println(id)
		return nil
	},
}

// executeRecipeCreate creates a recipe and returns its id.  amends names a
// completed recipe a fix recipe changes; ref names a recipe it only reads
// for context.  Both used to be hand edits of recipe.json (bts-recipe-fix
// step 2 said "Set ref_recipe in recipe.json"), and a change to a completed
// recipe had no path at all: true-shark's PR review was applied to sealed
// documents by hand (trial problem #90).  express makes a build recipe an
// express one (feature #132).
func executeRecipeCreate(root, recipeType, topic, amends, ref string, express bool) (string, error) {
	return executeRecipeCreateWith(root, recipeType, topic, amends, ref, express, nil)
}

// executeRecipeCreateWith is executeRecipeCreateList with at most one
// amended recipe.
func executeRecipeCreateWith(root, recipeType, topic, amends, ref string, express bool, beforeSave func(id string, r *state.RecipeState) error) (string, error) {
	var list []string
	if strings.TrimSpace(amends) != "" {
		list = []string{amends}
	}
	return executeRecipeCreateList(root, recipeType, topic, list, ref, express, beforeSave)
}

// featureOpen reports whether the feature a recipe is bound to still takes
// changes to its items: it is found (the recipe's own feature directory
// first, then the store) and not closed.  A feature bts cannot find leaves
// no manager here to see an attempt, so it reads as closed, with a note;
// one found but unreadable is an error, since it may be open.
func featureOpen(r *state.RecipeState) (open bool, note string, err error) {
	dir := r.FeatureDir
	if info, serr := os.Stat(filepath.Join(dir, feature.FeatureFile)); dir == "" || serr != nil || !info.Mode().IsRegular() {
		d, ferr := feature.Find(r.Feature)
		if ferr != nil {
			return false, fmt.Sprintf("[bts] note: feature %s is not found on this machine (%v), so the change is recorded on this recipe only", r.Feature, ferr), nil
		}
		dir = d
	}
	f, lerr := feature.Load(dir)
	if lerr != nil {
		return false, "", fmt.Errorf("read feature %s, to see whether it is open: %w", r.Feature, lerr)
	}
	return f.Closed == nil, "", nil
}

// amendsThroughFeature is the refusal of --amends on an item of an open
// feature: it names the route for one item and for several (bts #279).
func amendsThroughFeature(target *state.RecipeState) error {
	return fmt.Errorf("--amends %s: it is item %s of feature %s, which is open, so its change goes through the feature, where the manager sees it.  "+
		"For this item alone, while its pull request is not merged: bts recipe create --feature %s --item %s --type fix.  "+
		"For a fix across several items, or one whose pull request merged: the coordinator adds a fix item, bts feature item add %s --type fix --title \"<the fix>\" --depends-on <the items>, and the user confirms the plan.  Nothing was created",
		target.ID, target.FeatureItem, target.Feature, target.Feature, target.FeatureItem, target.Feature)
}

// amendAdvice is the command that changes a completed recipe, for doctor:
// --amends, or for an item of an open feature, the feature's routes.
func amendAdvice(root, recipeID string) string {
	r, err := state.LoadRecipeState(root, recipeID)
	if err == nil && r != nil && r.Feature != "" {
		if open, _, ferr := featureOpen(r); open || ferr != nil {
			return fmt.Sprintf("record the change through feature %s, which is open: for this item alone, while its pull request is not merged, "+
				"`bts recipe create --feature %s --item %s --type fix`; for a fix across several items, or one whose pull request merged, "+
				"the coordinator adds a fix item (`bts feature item add %s --type fix --title \"<the fix>\" --depends-on <the items>`) and the user confirms the plan",
				r.Feature, r.Feature, r.FeatureItem, r.Feature)
		}
	}
	return "record the change in a fix recipe that amends this one (`bts recipe create --type fix --amends " + recipeID + "`; for a fix that also changed other completed recipes, repeat --amends for each) so the spec and the code agree again"
}

// executeRecipeCreateList is executeRecipeCreate with every recipe a fix
// changes (amends, bts #279) and beforeSave, which runs once the id is
// known and before the recipe is first saved, so it can bind the recipe (a
// feature item's claim) before the first phase change reaches the phase
// observers.  Every amended recipe is checked before anything is written:
// one that does not qualify refuses the whole create.
func executeRecipeCreateList(root, recipeType, topic string, amendsList []string, ref string, express bool, beforeSave func(id string, r *state.RecipeState) error) (string, error) {
	if express && recipeType != "build" {
		return "", fmt.Errorf("--express is a mode of the build recipe; use --type build")
	}
	ref = strings.TrimSpace(ref)
	var targets []string
	seen := map[string]bool{}
	// Ids are slugs: commas and whitespace separate them, so a list pasted
	// one per line is every id, not the first one (bts #279).
	for _, v := range amendsList {
		for _, a := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			if !seen[a] {
				seen[a] = true
				targets = append(targets, a)
			}
		}
	}
	if len(targets) > 0 && recipeType != "fix" {
		return "", fmt.Errorf("--amends opens a fix recipe; use --type fix")
	}
	var notes []string
	for _, amends := range targets {
		target, err := state.LoadRecipeState(root, amends)
		if err != nil || target == nil {
			return "", fmt.Errorf("--amends %s: no such recipe", amends)
		}
		if target.Phase != "complete" {
			return "", fmt.Errorf("--amends %s: it is in phase %s, not complete; continue it instead", amends, target.Phase)
		}
		// A feature item's recipe is changed through the feature while the
		// feature is open, so the change is an attempt the manager and the
		// store can see.  A closed feature has neither (bts #279).
		if target.Feature != "" && beforeSave == nil {
			open, note, ferr := featureOpen(target)
			if ferr != nil {
				return "", fmt.Errorf("--amends %s: %w", amends, ferr)
			}
			if open {
				return "", amendsThroughFeature(target)
			}
			if note != "" {
				notes = append(notes, note)
			}
		}
	}
	if ref == "" && len(targets) > 0 {
		ref = targets[0]
	}
	if ref != "" {
		if r, err := state.LoadRecipeState(root, ref); err != nil || r == nil {
			return "", fmt.Errorf("--ref %s: no such recipe", ref)
		}
	}

	// Notes only once every target passed: never a note before a refusal.
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, n)
	}
	amends, amendsAlso := "", []string(nil)
	if len(targets) > 0 {
		amends, amendsAlso = targets[0], targets[1:]
	}

	id := state.NewRecipeID(root, topic)

	// Initial phase depends on recipe type
	initialPhase := "discovery" // blueprint: intent discovery first
	switch recipeType {
	case "fix", "debug", "analyze", "design":
		initialPhase = "research"
	}

	recipe := &state.RecipeState{
		ID:         id,
		Type:       recipeType,
		Topic:      topic,
		Phase:      initialPhase,
		StartedAt:  time.Now().UTC().Format(time.RFC3339),
		RefRecipe:  ref,
		Amends:     amends,
		AmendsAlso: amendsAlso,
	}
	if express {
		recipe.Mode = state.ModeExpress
	}
	// Where the recipe starts, so what it changed can be told later (bts
	// #313).  A failure records no start, and the recipe goes on without it.
	if err := state.StampRecipeStart(root, recipe); err != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: recording the recipe's start: %v (what it changes will not be recorded)\n", err)
	}
	// The worktree that works it, so a worktree it is later merged into
	// leaves it alone (bts #316).  A failure records none, which reads as
	// this worktree's everywhere, as before.
	if err := state.StampOrigin(root, recipe); err != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: recording the recipe's worktree: %v (a worktree it is merged into will take it for its own)\n", err)
	}
	// Inside a Multica run, the recipe belongs to the run's issue; set before
	// the first phase change so that change already reaches the issue.
	if tc := multica.FindTaskContext(root); tc != nil && tc.IssueID != "" {
		recipe.MulticaIssue = tc.IssueID
	}
	if beforeSave != nil {
		if err := beforeSave(id, recipe); err != nil {
			return "", err
		}
	}

	if err := state.SaveRecipeState(root, recipe); err != nil {
		return "", fmt.Errorf("create recipe: %w", err)
	}

	// Create empty manifest.json
	manifest := &state.Manifest{
		Documents: make(map[string]state.DocumentEntry),
	}
	if err := state.SaveManifest(root, id, manifest); err != nil {
		return "", fmt.Errorf("create manifest: %w", err)
	}
	// The first phase, with the build that started the recipe (trial
	// problem #55). Diagnostics go to stderr: stdout is the ID alone.
	if err := state.LogPhaseChange(root, id, "", initialPhase); err != nil {
		fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
	}
	if express {
		if err := state.AppendChangelog(root, id, &state.ChangelogEntry{
			Action: "mode",
			Result: "express (chosen at create)",
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
		}
	}
	for _, target := range targets {
		_ = state.AppendChangelog(root, target, &state.ChangelogEntry{
			Action: "amended",
			Result: fmt.Sprintf("amended by %s: %s", id, state.TruncateRunes(topic, 160)),
		})
	}

	// The PostToolUse hook makes the calling session the owner only
	// when this request is waiting for it (state.OwnerRequest).
	if err := state.WriteOwnerRequest(root, id, "create"); err != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: record the owner request: %v\n", err)
	}
	return id, nil
}

var recipeCancelCmd = &cobra.Command{
	Use:   "cancel [recipe-id]",
	Short: "Cancel a recipe of this worktree: the one named, or this session's",
	Long: `Cancel a recipe this worktree works: the one named, or with no id the
one recipe in progress that this session owns (CLAUDE_CODE_SESSION_ID), or
the only recipe in progress here.

Refused: a recipe already complete or cancelled; one that came into this
worktree from another with a merge or a rebase (the cancel would reach its
branch and its feature item), unless this worktree takes it over first with
` + "`bts recipe claim <id>`" + `; one another Claude Code session owns, when this run
has a session id; and, with no id, more than one recipe in progress here and
none of them this session's.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		id := ""
		if len(args) == 1 {
			id = args[0]
		}
		cmd.SilenceUsage = true // a refusal says what to do
		return executeRecipeCancel(root, id, os.Getenv("CLAUDE_CODE_SESSION_ID"), os.Stdout)
	},
}

func init() {
	// Verify-log flags
	recipeLogCmd.Flags().Int("iteration", 0, "Iteration number")
	recipeLogCmd.Flags().Int("critical", 0, "Critical finding count")
	recipeLogCmd.Flags().Int("major", 0, "Major finding count")
	recipeLogCmd.Flags().Int("minor", 0, "Legacy: undifferentiated minor count (maps to --minor-resolvable)")
	recipeLogCmd.Flags().Int("minor-resolvable", 0, "Minor [resolvable] count — fixable in spec, blocks completion")
	recipeLogCmd.Flags().Int("minor-deferred", 0, "Minor [deferred] count — runtime-observable, does not block")
	recipeLogCmd.Flags().Int("info", 0, "Info suggestion count")
	recipeLogCmd.Flags().String("from-verification", "", "Parse counts from a verification.md <bts-findings> block (atomic; iteration auto-increments unless --iteration given)")
	recipeLogCmd.Flags().StringSlice("merge", nil, "Other instrument outputs (audit.md, simulations/NNN.md) whose <bts-findings> blocks are joined into the --from-verification file before it is parsed, so one concurrent verify+audit+simulate batch is recorded as ONE round. Repeatable or comma-separated.")
	// No backticks in flag usage strings: cobra reads the first
	// backtick-quoted word as the value placeholder name.
	recipeLogCmd.Flags().String("doc", "", "Path of the verified document — scopes the verify state and findings ledger to it, and snapshots the revision for the next verify-focus diff")
	recipeLogCmd.Flags().String("scope", "full", "Verification scope of this round: full (whole document), delta (changed sections + reference closure), or confirm (only the previous round's minors, after a round with no critical or major; raises nothing new). Only a full pass may satisfy the completion gate.")
	recipeLogCmd.Flags().StringSlice("dimension", nil, "Semantic pass(es) that produced this round's counts: verify, audit (simulate is a legacy name, accepted and ignored). Repeatable or comma-separated. Rounds are only compared against rounds of the same dimensions+scope, and completion needs all three.")
	// Changelog flags
	recipeLogCmd.Flags().String("action", "", "Action type (research, improve, verify, debate, audit, assess, implement, test, sync, status, restore; restore's --output names the document put back as its rounds verified it, and registers none)")
	recipeLogCmd.Flags().String("output", "", "Output file path")
	recipeLogCmd.Flags().String("based-on", "", "Dependency document path")
	recipeLogCmd.Flags().String("doc-type", "", "Manifest document type (overrides auto-detection from action)")
	recipeLogCmd.Flags().String("result", "", "Summary of outcome")
	recipeLogCmd.Flags().Int("gaps", 0, "Number of gaps found (for simulate)")
	// Phase flag
	recipeLogCmd.Flags().String("phase", "", "Update recipe phase (implement, test, sync, status, etc.)")
	recipeLogCmd.Flags().Bool("force", false, "Force protected phase transitions (complete, finalize, and an implement phase before DONE)")
}

// actionToDocType maps changelog action names to manifest document types.
func actionToDocType(action string) string {
	switch action {
	case "research":
		return "research"
	case "draft", "improve":
		return "draft"
	case "debate":
		return "debate"
	case "simulate":
		return "simulation"
	case "verify", "audit", "assess", "sync-check":
		return "verification"
	case "implement":
		return "implementation"
	case "test":
		return "test-result"
	case "sync":
		return "deviation"
	case "adjudicate":
		return "verification"
	case "domain-model":
		return "domain"
	case "wireframe":
		return "wireframe"
	case "architect":
		return "architect-decision"
	case "discover":
		return "discover"
	case "resolve-uncertainties":
		return "verification"
	case "review", "midrun-review":
		return "review"
	case "finalize":
		return "final"
	default:
		return action
	}
}

// checkPhasePreConditions warns about missing prerequisites for a phase transition.
// Warnings go to stderr; phase transition always proceeds (warn, not block).
// checkIntentConfirmed holds a blueprint or build recipe in discovery until
// its intent is confirmed, as `bts recipe confirm <id> intent` records it
// (a resolved intent-confirm decision).  The skills said to wait for the
// confirmation and nothing in Go did: a headless run, with no user to ask,
// moved the recipe to scoping with the intent unconfirmed in 4 of 6 runs
// (trial problem #157).  intent.md's Status line is not read, since a
// session can write it.  --force does not pass it: the confirmation is the
// user's, and a forced pass is the same skip.  Moving to cancelled is
// always allowed, and so are complete and finalize, which take --force on
// their own and record the completion as forced: they end the recipe
// rather than carry it past the intent.
func checkIntentConfirmed(root string, recipe *state.RecipeState, newPhase string) error {
	if recipe.Phase != "discovery" {
		return nil
	}
	switch newPhase {
	case "discovery", "cancelled", "complete", "finalize":
		return nil
	}
	if recipe.Type != "blueprint" && recipe.Type != "build" {
		return nil
	}
	decisions, err := state.LoadDecisions(root, recipe.ID)
	if err != nil {
		return fmt.Errorf("read %s's decisions to check its intent confirmation: %w", recipe.ID, err)
	}
	for _, d := range decisions {
		if d.Status == state.DecisionResolved && (d.Key == "intent-confirm" || strings.HasPrefix(d.Key, "intent-confirm-")) {
			return nil
		}
	}
	return fmt.Errorf("intent.md of %s is not confirmed, so it stays in discovery.  Ask the user and record their words: "+
		"`bts recipe confirm %s intent --answer \"<their words>\"` (`--by feature` for a feature item, `--via review` on a review page).  "+
		"With no user to ask, hold the question (`bts recipe decision hold %s --key intent-confirm --question \"Confirm the intent in intent.md?\"`) and stop; "+
		"never write the user's words yourself", recipe.ID, recipe.ID, recipe.ID)
}

// specConfirmKey is the decision that records the user's confirmation of
// the spec, the document the implementation is built from.
const specConfirmKey = "spec-confirm"

// checkSpecConfirmed refuses the move into the implement phases until the
// user has confirmed the spec (review.SpecDoc): a resolved spec-confirm
// decision, recorded by `bts recipe confirm <id> spec`.  The user
// confirmed intent and scope, and then nothing put the document the code
// is built from in front of them: what they confirmed was a direction, and
// the spec settles the parts, owners, contracts and deferred questions the
// code follows.  --force does not pass it, for the reason the intent gate
// gives.  A recipe already in an implement phase is not held again.
func checkSpecConfirmed(root string, recipe *state.RecipeState, newPhase string) error {
	if !state.IsImplementPhase(newPhase) || state.IsImplementPhase(recipe.Phase) {
		return nil
	}
	switch recipe.Type {
	case "blueprint", "build", "debug", "fix":
	default:
		return nil
	}
	decisions, err := state.LoadDecisions(root, recipe.ID)
	if err != nil {
		return fmt.Errorf("read %s's decisions to check its spec confirmation: %w", recipe.ID, err)
	}
	held := false
	for _, d := range decisions {
		if d.Key != specConfirmKey && !strings.HasPrefix(d.Key, specConfirmKey+"-") {
			continue
		}
		if d.Status == state.DecisionResolved {
			return nil
		}
		held = held || d.Status == state.DecisionOpen
	}
	doc := review.SpecDoc(recipe.Type)
	record := fmt.Sprintf("`bts recipe confirm %s spec --answer \"<their words>\"` (`--via review --hash <fingerprint>` from the review page, `--by manager` for a feature item)", recipe.ID)
	if held {
		return fmt.Errorf("%s of %s is not confirmed: the decision %s is open, so the recipe cannot enter %s.  When the user answers, record their words with %s; "+
			"never write them yourself.  --force does not pass this gate", doc, recipe.ID, specConfirmKey, newPhase, record)
	}
	return fmt.Errorf("%s of %s is not confirmed, so the recipe cannot enter %s.  Put it in front of the user: "+
		"on the review page (`/bts-review-page %s spec`) when review.surface is artifact, otherwise ask; then record their words with %s.  "+
		"With no user to ask, hold the question (`bts recipe decision hold %s --key %s --question \"Confirm %s as written?\"`) and stop; "+
		"never write the user's words yourself.  --force does not pass this gate",
		doc, recipe.ID, newPhase, recipe.ID, record, recipe.ID, specConfirmKey, doc)
}

// checkDonePassed refuses the move into the implement phases before DONE,
// for a recipe whose lifecycle has that marker (bts #29, part b).  DONE is
// where the stop hook checks the spec's gates and moves the recipe to
// finalize.  A phase set on the command line went around it: on
// silver-parrot a debug recipe at the round cap copied draft.md to
// final.md, logged --phase implement, and left DONE's gates and the
// overrides that would have carried it unchecked.  DONE is passed in the
// phases MarkerPassed names: finalize and the phases after it.  A fix
// recipe's lifecycle has no DONE; it enters implement from its spec phase
// by design.  A cancelled recipe is judged by the phase it was cancelled
// in.  --force passes: the move is then a phase change set on the command
// line, which `bts recipe status` shows as DONE moved past without its
// gate (engine.DoneMovedPast), and the override view reads the grants
// that stood then as Forced.
func checkDonePassed(root string, recipe *state.RecipeState, newPhase string, force bool) error {
	skip, cancelledIn := skipsDone(root, recipe, newPhase)
	if !skip || force {
		return nil
	}
	from := phaseLabel(recipe.Phase)
	var b strings.Builder
	fmt.Fprintf(&b, "%s has not passed DONE, so it cannot enter '%s' from %s.  DONE is where the stop hook checks the spec's gates "+
		"and moves the recipe to finalize, and the implement phases start there.\n", recipe.ID, newPhase, from)
	stop, stopped := engine.ReadLoopStop(root, recipe)
	stopped = stopped && stop.Lifted == ""
	switch {
	case recipe.Phase == "":
		// GetActiveRecipe skips a recipe with no phase, so neither the
		// stop hook nor `bts recipe finish` would read its DONE.
		fmt.Fprintf(&b, "It records no phase, so neither the stop hook nor `bts recipe finish` sees it: set the phase its work is at "+
			"first (`bts recipe log %s --phase <phase>`), then go on with its steps to its Finalize step.\n", recipe.ID)
	case recipe.Phase == "cancelled" && cancelledIn != "":
		fmt.Fprintf(&b, "It was cancelled in phase '%s', before DONE.  To take it up again, set it back to that phase "+
			"(`bts recipe log %s --phase %s`) and go on with its steps from there.\n", cancelledIn, recipe.ID, cancelledIn)
	case recipe.Phase == "cancelled":
		fmt.Fprintf(&b, "It was cancelled, and its changelog records no phase change, so it does not say where.  To take it up "+
			"again, set it back to the spec phase its work reached (`bts recipe log %s --phase <phase>`) and go on with its steps "+
			"from there.\n", recipe.ID)
	case stopped:
		// A build recipe's review stopped by the cap has an order that
		// reaches DONE too: build_review_clean's grant (#209).
		b.WriteString("Its verify loop stopped.  The way on:\n")
		b.WriteString(strings.TrimRight(stop.Remedy(), "\n"))
		b.WriteString("\n")
		b.WriteString(doneReadNote(recipe.ID))
	default:
		b.WriteString("Go on with the recipe's steps to its Finalize step.\n")
		b.WriteString(doneReadNote(recipe.ID))
	}
	fmt.Fprintf(&b, "To enter an implement phase without DONE, which leaves its gates unchecked, ask the user first, and on their word run "+
		"this command again with --force.  It moves the phase and nothing else: the changelog records the move from %s as set on the "+
		"command line, `bts recipe status` shows DONE as moved past without its gate, and /bts-implement does not take the recipe "+
		"until DONE's gate passes it (its Prerequisite 2).", from)
	return fmt.Errorf("%s", b.String())
}

// phaseLabel names a phase in a message: "phase 'verify'", or "no phase"
// for a recipe that records none.
func phaseLabel(phase string) string {
	if phase == "" {
		return "no phase"
	}
	return "phase '" + phase + "'"
}

// doneReadNote says when DONE's gates run.
func doneReadNote(recipeID string) string {
	return fmt.Sprintf("The stop hook reads the DONE marker when the turn ends; `bts recipe finish %s` runs the same gates now.\n", recipeID)
}

// skipsDone reports whether moving recipe to newPhase enters an implement
// phase before DONE, for a recipe whose lifecycle has that marker, and for
// a cancelled recipe the phase it was cancelled in.
func skipsDone(root string, recipe *state.RecipeState, newPhase string) (skip bool, cancelledIn string) {
	if !state.IsImplementPhase(newPhase) {
		return false, ""
	}
	marker := doneMarker(recipe.Type)
	if marker == "" {
		return false, ""
	}
	at := recipe.Phase
	if at == "cancelled" {
		cancelledIn = engine.PhaseBeforeCancel(root, recipe.ID)
		at = cancelledIn
	}
	return !engine.MarkerPassed(marker, at), cancelledIn
}

// doneMarker is the DONE marker a recipe of the given type reaches before
// its implement phases, "" for a type whose lifecycle has none (fix).
func doneMarker(recipeType string) string {
	for _, m := range engine.RecipeMarkers(recipeType) {
		if m == engine.MarkerDone || m == engine.MarkerBuildDone {
			return m
		}
	}
	return ""
}

// endedPhases are the phases a feature item's attempt can end in: a
// cancel, or the end of the recipe's type (complete, or finalize for a
// spec-only type).
var endedPhases = map[string]bool{"cancelled": true, "complete": true, "finalize": true}

// checkNotSuperseded refuses a move that takes a recipe out of an ended
// phase while later attempts of its feature item went on without it
// (feature.Superseded, bts #218).  The feature store's sync refuses to
// reopen such an attempt, but only after the move is saved, as a warning;
// and a done attempt taken from complete to implement and back to
// complete again with new commits was frozen at complete by the second
// move, so its work reached the store under neither guard.  --force does
// not pass it: the refusal is about the item's other attempts, not this
// recipe's gates.  A move into a phase an attempt ends in, cancelled or
// complete (an item is never analyze or design, the types that end at
// finalize), is never refused, since putting the recipe back there is the
// remedy.  Any other move out is: complete to finalize and back made the
// same round trip through a phase that is not live.
func checkNotSuperseded(root string, recipe *state.RecipeState, newPhase string) error {
	if !endedPhases[recipe.Phase] || newPhase == "cancelled" || newPhase == "complete" {
		return nil
	}
	if why := feature.Superseded(root, recipe.ID); why != "" {
		return fmt.Errorf("%s stays in %s: %s", recipe.ID, recipe.Phase, why)
	}
	return nil
}

func checkPhasePreConditions(root string, recipe *state.RecipeState, newPhase string, force bool) error {
	recipeDir := state.RecipeDir(root, recipe.ID)
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(recipeDir, name))
		return err == nil
	}
	stateExists := func(name string) bool {
		_, err := os.Stat(filepath.Join(state.SpecsPath(root), name))
		return err == nil
	}
	warn := func(msg string) {
		fmt.Fprintf(os.Stderr, "⚠ %s\n", msg)
	}

	if err := checkIntentConfirmed(root, recipe, newPhase); err != nil {
		return err
	}
	// DONE comes before the spec's confirmation in a recipe's order, so a
	// recipe short of both hears about DONE first.
	if err := checkDonePassed(root, recipe, newPhase, force); err != nil {
		return err
	}
	if err := checkSpecConfirmed(root, recipe, newPhase); err != nil {
		return err
	}

	switch newPhase {
	case "complete", "finalize":
		if !force {
			fmt.Fprintf(os.Stderr, "✗ Phase '%s' is protected — set automatically by completion gates.\n", newPhase)
			fmt.Fprintf(os.Stderr, "  Use --force to override (e.g., for legacy recipes).\n")
			return fmt.Errorf("phase '%s' is protected", newPhase)
		}
		fmt.Fprintf(os.Stderr, "⚠ Force-completing recipe (bypassing completion gates)\n")
		// A fix forced complete records what it changed, as FIX DONE does
		// (bts #313).
		if newPhase == "complete" && recipe.Type == "fix" {
			if err := state.RecordFixChanges(root, recipe); err != nil {
				fmt.Fprintf(os.Stderr, "[bts] %s's changed files are not recorded: %v\n", recipe.ID, err)
			}
		}

	case "research":
		if recipe.Type == "blueprint" && !stateExists("project-map.md") {
			warn("project-map.md not found — scan codebase to create it")
		}

	case "wireframe":
		// domain.md is a strict precondition for wireframe in blueprint/design
		// recipes. See bts-recipe-blueprint § "Entering the Adaptive Loop".
		// The intent: wireframe components must honor the invariant owners
		// declared in domain.md, so domain.md must exist first.
		if (recipe.Type == "blueprint" || recipe.Type == "design") && !exists("domain.md") && !force {
			fmt.Fprintf(os.Stderr, "✗ domain.md not found — run /bts-domain-model before /bts-wireframe.\n")
			fmt.Fprintf(os.Stderr, "  Use --force to override (e.g., for legacy recipes).\n")
			return fmt.Errorf("domain.md required before phase 'wireframe'")
		}

	case "draft":
		if recipe.Type == "blueprint" && !exists("wireframe.md") {
			warn("wireframe.md not found — run /bts-wireframe to design structure first")
		}
		if (recipe.Type == "blueprint" || recipe.Type == "design") && !exists("domain.md") && !force {
			// Same rationale as wireframe — draft references domain entities.
			fmt.Fprintf(os.Stderr, "✗ domain.md not found — run /bts-domain-model before drafting.\n")
			fmt.Fprintf(os.Stderr, "  Use --force to override (e.g., for legacy recipes).\n")
			return fmt.Errorf("domain.md required before phase 'draft'")
		}

	case "implement":
		if !exists("final.md") {
			warn("final.md not found — complete spec before implementing")
		}

	case "test":
		if recipe.Type != "fix" && !exists("tasks.json") {
			warn("tasks.json not found — run /bts-implement to decompose tasks")
		}

	case "review":
		if exists("test-results.json") {
			data, _ := os.ReadFile(filepath.Join(recipeDir, "test-results.json"))
			var tr state.TestResults
			if json.Unmarshal(data, &tr) == nil && tr.Status != "pass" {
				if tr.TimedOut {
					warn("tests not passing — " + tr.NotPassing())
				} else {
					warn("tests not passing — fix before review")
				}
			}
		}

	// FIX DONE checks neither the review nor the sync, and a fix recipe
	// has no sync or status phase: it is not told review.md or
	// deviation.md is missing, but that it has no such phase (issue #203).
	case "sync":
		switch {
		case recipe.Type == "fix":
			warn(fixHasNoPhase(newPhase))
		case !exists("review.md"):
			skipped(root, recipe, newPhase, "review.md", "review_before_done", "run /bts-review first")
		}

	case "status":
		switch {
		case recipe.Type == "fix":
			warn(fixHasNoPhase(newPhase))
		case !exists("deviation.md"):
			skipped(root, recipe, newPhase, "deviation.md", "sync_after_test", "run /bts-sync first")
		}
	}

	return nil
}

// fixHasNoPhase says a fix recipe has no phase like the one it is moved
// to: after its review, FIX DONE completes it (bts-recipe-fix Step 11).
func fixHasNoPhase(phase string) string {
	return fmt.Sprintf("a fix recipe has no %s phase: after its review (phase review), FIX DONE completes it", phase)
}

// skipped says that file, the record of the step gate checks, is missing
// as the recipe moves to newPhase: a warning naming remedy, or, when an
// override of gate stands in for the step, a note, since IMPLEMENT DONE
// accepts the override in place of the step (issue #186).  The override
// is judged in newPhase, as doctor will judge it after the move: a
// complete recipe set back past its marker reads its grants as standing
// again, not as history.  The override view is read only here, for a
// missing file: it can fingerprint the whole tree.
func skipped(root string, recipe *state.RecipeState, newPhase, file, gate, remedy string) {
	at := *recipe
	at.Phase = newPhase
	if view, err := engine.RecipeOverrides(root, &at); err == nil {
		if how := view.StandsIn(gate); how != "" {
			fmt.Fprintf(os.Stderr, "ℹ %s not found, but %s is overridden (%s)\n", file, gate, how)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "⚠ %s not found — %s\n", file, remedy)
}

// codeEditGoKey is the decision that records the user's go-ahead to start
// writing product code.
const codeEditGoKey = "code-edit-go"

// checkCodeEditGo refuses the phase where a recipe first writes product
// code until the user's go-ahead is a resolved decision code-edit-go,
// when implement.require_edit_go is on. On true-shark the user's "wait
// for approval before editing" held only because the agent chose to ask
// (trial problem #67); a decision makes the go-ahead a record the CLI can
// check, and one that survives a compaction or a new session. --force
// does not pass it: the flag is the agent's, and the go-ahead is not.
func checkCodeEditGo(root string, recipe *state.RecipeState, newPhase string) error {
	if !entersFirstCodePhase(recipe, newPhase) {
		return nil
	}
	settings, err := engine.LoadSettings(root)
	if err != nil {
		return fmt.Errorf("load settings: %w", err)
	}
	if !settings.Implement.RequireEditGo {
		return nil
	}
	decisions, err := state.LoadDecisions(root, recipe.ID)
	if err != nil {
		return fmt.Errorf("read decisions: %w", err)
	}
	status := ""
	for _, d := range decisions {
		if d.Key == codeEditGoKey {
			status = d.Status
		}
	}
	if status == state.DecisionResolved {
		return nil
	}
	resolve := fmt.Sprintf("  bts recipe decision resolve %s %s%s --answer \"<the user's words>\"", recipe.ID, codeEditGoKey, byHint(root, recipe.ID, codeEditGoKey))
	how := "Ask the user, then record the question and their answer:\n" +
		fmt.Sprintf("  bts recipe decision hold %s --key %s --question \"Start writing product code for %s?\"\n", recipe.ID, codeEditGoKey, recipe.ID) +
		resolve
	if status == state.DecisionOpen {
		how = "The decision " + codeEditGoKey + " is open; when the user answers, record it:\n" + resolve
	}
	return fmt.Errorf("phase '%s' is where recipe %s starts writing product code, and implement.require_edit_go "+
		"is on: it waits for the user's go-ahead, recorded as the resolved decision %s.\n%s\n"+
		"then run this command again (--force does not pass this gate)",
		newPhase, recipe.ID, codeEditGoKey, how)
}

// entersFirstCodePhase reports whether moving recipe to newPhase starts its
// product code: a build recipe's skeleton (its implement phases come after
// the skeleton and are not gated again), and for any other type the move
// into the implement phases from outside them.
func entersFirstCodePhase(recipe *state.RecipeState, newPhase string) bool {
	if recipe.Type == "build" {
		return newPhase == "skeleton" && recipe.Phase != "skeleton"
	}
	return state.IsImplementPhase(newPhase) && !state.IsImplementPhase(recipe.Phase)
}

// agentEvidenceSince classifies whether a subagent finished between the
// previous recorded round for this document and now. Returns "" when the
// signal cannot be read at all, so an unreadable metrics log records no
// claim rather than a false "none".
func agentEvidenceSince(root, recipeID string, priorRounds []state.VerifyLogEntry) string {
	var since time.Time
	for i := len(priorRounds) - 1; i >= 0; i-- {
		if ts, err := time.Parse(time.RFC3339, priorRounds[i].Timestamp); err == nil {
			since = ts
			break
		}
	}
	active, ok := metrics.SubagentActivitySince(root, recipeID, since)
	if !ok {
		return ""
	}
	if active {
		return state.AgentEvidenceObserved
	}
	return state.AgentEvidenceNone
}

// stampContentHashes records the content identity of what this round
// verified: the document itself, and the recipe's verification.md.
//
// verification.md is always taken from the recipe directory rather than
// from whatever path --from-verification named, because that is the file
// the unrecorded-verification gate inspects. Hashing anything else would
// leave the gate comparing against a document it never reads.
//
// A hash that cannot be computed is left empty and warned about: the
// gates fall back rather than treat a missing hash as a mismatch, so a
// read failure degrades coverage instead of manufacturing a block.
func stampContentHashes(root, recipeID, docPath string, entry *state.VerifyLogEntry) {
	stampCitedHashes(root, recipeID, docPath, entry)
	if docPath != "" {
		// Resolve exactly as `override grant` does. --doc is routinely
		// given as a bare basename ("draft.md") from the project root,
		// where the file does not exist; FileContentHash then returned
		// ok=false with a nil error and this function recorded an empty
		// hash in silence. That is why a measured recipe's last rounds
		// carry no doc_hash at all, and why the two rule-3 gates that
		// read it stood down without anyone noticing.
		resolved := resolveDocPath(root, recipeID, docPath)
		// Record WHERE, not just what. Doc carries only the basename, so
		// without this the rule-3 dirty check can only look under the
		// recipe directory.
		if rel, rerr := filepath.Rel(root, resolved); rerr == nil && !strings.HasPrefix(rel, "..") {
			entry.DocPath = filepath.ToSlash(rel)
		}
		h, ok, err := state.FileContentHash(resolved)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "warning: hash %s: %v\n", resolved, err)
		case !ok:
			fmt.Fprintf(os.Stderr,
				"[bts] warning: %s not found (looked in %s), so this round records no revision. "+
					"The rule-3 gates and the completion replication check both need it — "+
					"re-run with a --doc path that resolves.\n", docPath, resolved)
		default:
			entry.DocHash = h
		}
	}
	vpath := filepath.Join(state.RecipeDir(root, recipeID), "verification.md")
	h, ok, err := state.FileContentHash(vpath)
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "warning: hash verification.md: %v\n", err)
	case !ok:
		// Silence here was worse than for the document, because it does
		// not merely disarm a gate — it makes completion UNREACHABLE. The
		// replication check needs each confirming round to cite its own
		// verification.md content; rounds that all record nothing are
		// indistinguishable, so the count stops at 1 no matter how many
		// more rounds are run, and the operator is told to run more.
		fmt.Fprintf(os.Stderr,
			"[bts] warning: no verification.md at %s, so this round records no verification_hash. "+
				"Completion needs consecutive rounds to be told apart by it, and rounds that record none "+
				"cannot be — write the round's verification output there before logging it.\n", vpath)
	default:
		entry.VerificationHash = h
	}
}

// absorbConfirmedFixed moves the IDs a round confirmed fixed into the
// summary's fixed list and out of every list that says they are still
// pending.  Unjudged was missed, so a delta round printed the same 14
// findings as "confirmed fixed" and as "not judged ... (state unchanged)"
// (trial problem #100).
func absorbConfirmedFixed(sync *state.SyncResult, fixed []string) {
	if sync == nil {
		return
	}
	sync.Fixed = append(sync.Fixed, fixed...)
	sync.Unreported = without(sync.Unreported, fixed)
	sync.Restated = without(sync.Restated, fixed)
	sync.Unjudged = without(sync.Unjudged, fixed)
}

// confirmRefusal says why a confirm round cannot be recorded, or "" when
// it can.  A confirm round ends the minors loop of trial problem #105: it
// follows a round that left no critical or major, checks only that round's
// minors, and raises nothing new.  A round that does more is a delta.
func confirmRefusal(root, recipeID, docBase string, prior []state.VerifyLogEntry, reported []state.ReportedFinding) string {
	if docBase == "" {
		return "a confirm round needs --doc"
	}
	if state.LastDeltaChain(prior).Full == nil {
		return "a confirm round follows a full review of " + docBase + ", and none is recorded"
	}
	last := prior[len(prior)-1]
	if last.Critical > 0 || last.Major > 0 {
		return fmt.Sprintf("a confirm round follows a round with no critical or major, and iteration %d left "+
			"%d critical and %d major: review the fix at delta scope (--scope delta)", last.Iteration, last.Critical, last.Major)
	}
	events, err := state.ReadFindingEvents(root, recipeID)
	if err != nil {
		return fmt.Sprintf("the findings ledger is unreadable (%v), so the round's findings cannot be checked against it", err)
	}
	known := state.FoldFindings(events)
	var fresh []string
	for _, rf := range reported {
		if rf.Severity != "minor_resolvable" && rf.Severity != "minor_deferred" {
			continue
		}
		if _, ok := known[state.FindingID(docBase, rf.Title)]; !ok {
			fresh = append(fresh, fmt.Sprintf("%q", rf.Title))
		}
	}
	if len(fresh) > 0 {
		return fmt.Sprintf("a confirm round raises no new minor, and this one reports %s: "+
			"a round that reviewed beyond the cited fixes is a delta (--scope delta)", strings.Join(fresh, ", "))
	}
	return ""
}

// buildReviewCites are the documents a build recipe's final.md points at
// instead of copying them (bts-recipe-build § Build spec), and so the ones
// its review reads besides final.md.
var buildReviewCites = []string{"domain.md", "wireframe.md"}

// stampCitedHashes records, for a review of a build recipe's final.md, the
// content hashes of the documents that review also read.  On cool-crow and
// neat-wolf the last round's minors were fixed in domain.md seconds after
// the round, and DONE passed with the change unread, because only
// final.md's own hash was compared (trial problem #106).
func stampCitedHashes(root, recipeID, docPath string, entry *state.VerifyLogEntry) {
	if !strings.EqualFold(filepath.Base(docPath), "final.md") {
		return
	}
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil || r == nil || r.Type != "build" {
		return
	}
	for _, name := range buildReviewCites {
		h, ok, herr := state.FileContentHash(filepath.Join(state.RecipeDir(root, recipeID), name))
		if herr != nil || !ok {
			continue
		}
		if entry.CitedHashes == nil {
			entry.CitedHashes = map[string]string{}
		}
		entry.CitedHashes[name] = h
	}
}

// truncate is state.TruncateRunes under the name its callers already
// use. The byte-slicing version it replaces cut mid-rune on any
// multi-byte input — recipe topics and decision questions in this
// project are routinely Korean — and panicked outright for max < 3.
func truncate(s string, max int) string { return state.TruncateRunes(s, max) }

// ===== Sprint 9 P21 — `bts recipe reconcile` =========================

// reconcileEligiblePhases lists the blueprint-side phases from which
// reconcile may promote a recipe to `finalize`. Implementation-lifecycle
// phases are NEVER eligible — they have their own completion gates via
// handleImplementDone and reconciling past them would corrupt progress
// tracking. Kept in a single var so tests and the --force path share
// one source.
var reconcileEligiblePhases = map[string]bool{
	"discovery":    true,
	"scoping":      true,
	"domain-model": true,
	"wireframe":    true,
	"architect":    true,
	"research":     true,
	"draft":        true,
	"assess":       true,
	"improve":      true,
	"verify":       true,
	"debate":       true,
	"simulate":     true,
	"audit":        true,
	"sync-check":   true, // sync-check is still blueprint-side
}

// Sentinel errors callers (and tests) match on for specific remediation.
var (
	ErrNoVerifyLog    = fmt.Errorf("no verify-log entries")
	ErrNotConverged   = fmt.Errorf("verify-log not converged")
	ErrProtectedPhase = fmt.Errorf("phase protected from reconcile")
	ErrAlreadyFinal   = fmt.Errorf("recipe already finalized")
)

// reconcileOpts carries CLI flags into the pure reconcile function so
// the function stays testable without spinning a cobra command.
type reconcileOpts struct {
	dryRun bool
	force  bool
}

// reconcilePlan is what the command prints (and, unless dryRun, writes).
// Callers inspect it to show a before/after diff.
type reconcilePlan struct {
	FromPhase     string
	FromLevel     float64
	FromIteration int
	ToPhase       string
	ToLevel       float64
	ToIteration   int
	Reason        string
}

var recipeReconcileCmd = &cobra.Command{
	Use:   "reconcile [recipe-id]",
	Short: "Normalize recipe.json state from verify-log (recover from a missed DONE marker)",
	Long: `When a session ends without the DONE marker being emitted,
the stop hook never runs and recipe.json stays in a mid-blueprint phase
(e.g. phase=audit, level=0, iteration=0) while verify-log.jsonl
already shows 'converged'. Reconcile reads the verify round DONE's gate
judges (the spec document's last round) and, when it is converged with
critical=0, major=0, resolvable=0, or when the user decided to finish
with its findings open, an override in force covers each gate that round
fails (the spec round-cap order's grants), and final.md is the text it
read with those findings under its Known Uncertainties, updates
recipe.json to:

  phase     = finalize
  level     = 3.0
  iteration = max(recipe.iteration, that round's iteration)

Reconcile runs no gate, so the recipe it moves shows as moved past DONE
without its gate, and /bts-implement does not take it until DONE's gate
passes: put it back with the command 'bts recipe status <id>' prints,
then end a turn with the DONE marker.  It reads only the spec loop's
gates: a build recipe's build_review_clean grant is its DONE's to read.

SAFETY:
  - Only blueprint-lifecycle phases are eligible by default (discovery
    through audit, plus sync-check). Implementation-lifecycle phases
    (implement, test, review, sync, status, complete, finalize,
    cancelled) are NEVER touched — even with --force.
  - If verify-log.jsonl is missing, or its last entry is not converged
    and no override in force records finishing without it, reconcile
    refuses.
  - recipe.json.bak is written before any change.
  - --dry-run prints the plan without writing.
  - --force bypasses only the blueprint-phase whitelist. It does not
    re-enable implement-phase reconciliation.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runRecipeReconcile,
}

func runRecipeReconcile(cmd *cobra.Command, args []string) error {
	cwd, _ := os.Getwd()
	root, err := state.FindRoot(cwd)
	if err != nil {
		return fmt.Errorf("not a bts project: %w", err)
	}

	recipeID := ""
	if len(args) == 1 {
		recipeID = args[0]
	} else {
		active, _ := state.GetActiveRecipe(root)
		if active == nil {
			return fmt.Errorf("no active recipe and no id given")
		}
		recipeID = active.ID
	}

	dryRun, _ := cmd.Flags().GetBool("dry-run")
	force, _ := cmd.Flags().GetBool("force")

	plan, err := reconcileRecipe(root, recipeID, reconcileOpts{dryRun: dryRun, force: force})
	if err != nil {
		return err
	}

	verb := "Reconciled"
	if dryRun {
		verb = "DRY RUN — would update"
	}
	fmt.Printf("%s %s:\n", verb, recipeID)
	fmt.Printf("  phase:     %s → %s\n", plan.FromPhase, plan.ToPhase)
	fmt.Printf("  level:     %.1f → %.1f\n", plan.FromLevel, plan.ToLevel)
	fmt.Printf("  iteration: %d → %d\n", plan.FromIteration, plan.ToIteration)
	fmt.Printf("  reason:    %s\n", plan.Reason)
	if !dryRun {
		fmt.Printf("  backup:    recipe.json.bak\n")
	}
	return nil
}

// reconcileRecipe is the pure function driving the CLI. Separated so
// unit tests can drive it without setting up a cobra invocation.
func reconcileRecipe(root, recipeID string, opts reconcileOpts) (*reconcilePlan, error) {
	recipe, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load recipe: %w", err)
	}
	// A recipe merged in from another worktree is finalized there (bts
	// #316); a dry run writes nothing.
	if !opts.dryRun {
		if err := state.CheckWorkedHere(root, recipe, os.Getenv("CLAUDE_CODE_SESSION_ID")); err != nil {
			return nil, err
		}
	}

	// Already-final short-circuit. Force cannot re-finalize (nothing
	// would change) — this is a refusal even with --force because it
	// signals operator confusion.
	if recipe.Phase == "finalize" || recipe.Phase == "complete" {
		return nil, fmt.Errorf("%w: recipe already in phase %q", ErrAlreadyFinal, recipe.Phase)
	}

	// Implement-lifecycle phases are NEVER reconciled. This is the
	// hardcoded safety — --force does not bypass. handleImplementDone
	// owns these phases; reconcile touching them would corrupt tasks/
	// test/sync progress tracking.
	if state.IsImplementPhase(recipe.Phase) {
		return nil, fmt.Errorf("%w: recipe is in implement-lifecycle phase %q — reconcile is blueprint-only",
			ErrProtectedPhase, recipe.Phase)
	}

	// Blueprint-phase whitelist. --force bypasses.
	if !opts.force && !reconcileEligiblePhases[recipe.Phase] {
		return nil, fmt.Errorf("%w: phase %q not in reconcile-eligible set; use --force to override",
			ErrProtectedPhase, recipe.Phase)
	}

	if _, err := state.LastVerifyEntry(root, recipeID); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoVerifyLog, err)
	}
	// The round DONE's gate judges (engine.SpecRound): the spec
	// document's own last round, not the log's last entry, which may be
	// another document's (as #207 item 4 found in /bts-implement).
	round, _ := engine.SpecRound(root, recipeID)
	if round == nil {
		return nil, fmt.Errorf("%w: no verify round recorded", ErrNoVerifyLog)
	}
	doc := round.Doc
	if doc == "" {
		doc = "draft.md"
	}

	// Convergence pre-check mirrors handleSpecDone's gate. If any
	// count is non-zero or status is not "converged", reconcile
	// refuses, unless the decision to finish with the round's findings
	// open is recorded: an override in force of each gate the round
	// fails, as the gate itself would apply them (issue #202), and
	// final.md is the text the round read with the open findings under
	// its Known Uncertainties, which DONE asks of that decision too.
	resolvable := round.EffectiveResolvable()
	reason := fmt.Sprintf("verify round %d of %s is converged", round.Iteration, doc)
	if round.Critical > 0 || round.Major > 0 || resolvable > 0 ||
		round.Status != "converged" {
		if !findingsOpenUnderOverrides(root, recipe) {
			return nil, fmt.Errorf("%w: verify round %d of %s has critical=%d major=%d resolvable=%d status=%s",
				ErrNotConverged, round.Iteration, doc, round.Critical, round.Major, resolvable, round.Status)
		}
		if why := engine.CheckFinalIsVerifiedDraft(root, recipeID, round); why != "" {
			return nil, fmt.Errorf("%w: overrides in force cover verify round %d of %s, but DONE would still hold it: %s",
				ErrNotConverged, round.Iteration, doc, why)
		}
		reason = fmt.Sprintf("verify round %d of %s finishes with its findings open under the overrides in force", round.Iteration, doc)
	}

	nextIter := recipe.Iteration
	if round.Iteration > nextIter {
		nextIter = round.Iteration
	}
	plan := &reconcilePlan{
		FromPhase:     recipe.Phase,
		FromLevel:     recipe.Level,
		FromIteration: recipe.Iteration,
		ToPhase:       "finalize",
		ToLevel:       3.0,
		ToIteration:   nextIter,
		Reason:        reason,
	}

	if opts.dryRun {
		return plan, nil
	}

	// Backup recipe.json before overwrite. Non-fatal if no existing
	// file (brand-new recipes won't have one) but any IO error stops us.
	recipePath := filepath.Join(state.RecipeDir(root, recipeID), "recipe.json")
	if err := backupRecipeJSON(recipePath); err != nil {
		return nil, fmt.Errorf("backup recipe.json: %w", err)
	}

	recipe.Phase = plan.ToPhase
	recipe.Level = plan.ToLevel
	recipe.Iteration = plan.ToIteration
	if err := state.SaveRecipeState(root, recipe); err != nil {
		return nil, fmt.Errorf("save: %w", err)
	}

	// Audit: emit a metrics event + a changelog entry so operators can
	// trace post-hoc which reconciles fired and why.
	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:          metrics.KindPhaseChange,
		RecipeID:      recipeID,
		Phase:         plan.ToPhase,
		PreviousPhase: plan.FromPhase,
	})
	_ = state.LogPhaseChange(root, recipeID, plan.FromPhase, plan.ToPhase)
	_ = state.AppendChangelog(root, recipeID, &state.ChangelogEntry{
		Action: "finalize",
		Result: fmt.Sprintf(
			"reconciled from phase=%s level=%.1f iter=%d (force=%v)",
			plan.FromPhase, plan.FromLevel, plan.FromIteration, opts.force,
		),
	})
	return plan, nil
}

// findingsOpenUnderOverrides reports whether the decision to finish the
// spec loop with its findings open is recorded, as DONE's gate reads it:
// the round DONE judges (engine.SpecRound) fails at least one of the
// gates about it, and an override in force covers each one it fails
// (engine.OverrideView.InForce, the stop hook's own rule).  A round that
// fails none leaves the last entry's state unexplained by any override,
// and an unreadable verify log or override ledger proves nothing, so
// both keep reconcile's refusal (issue #202).
func findingsOpenUnderOverrides(root string, recipe *state.RecipeState) bool {
	round, fails, warn := engine.SpecRoundGates(root, recipe.ID)
	if round == nil || warn != nil || len(fails) == 0 {
		return false
	}
	view, err := engine.RecipeOverrides(root, recipe)
	if err != nil {
		return false
	}
	inForce := map[string]bool{}
	for _, r := range view.InForce {
		inForce[r.Gate] = true
	}
	for _, f := range fails {
		if !inForce[f.Gate] {
			return false
		}
	}
	return true
}

func backupRecipeJSON(path string) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path+".bak", data, 0644)
}

// checkRestored refuses to record a restore of doc unless doc is back
// where its rounds read it, as the text rule 3 counts as verified
// (state.VerifiedRevision).  The record excuses the edits of doc logged
// before it in doctor's flow check, so a restore that did not happen, or
// put back other text, is not recorded (issue #210).
func checkRestored(root, recipeID, doc string) error {
	if doc == "" {
		return fmt.Errorf("--action restore needs --output, the document put back")
	}
	name := filepath.Base(doc)
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		return fmt.Errorf("--action restore: read the verify log: %w", err)
	}
	want := state.VerifiedRevision(root, recipeID, entries, name)
	if want == "" {
		return fmt.Errorf("--action restore: no full verify round of %s is recorded, so it has no verified text to put back; nothing was logged", name)
	}
	at := state.VerifiedDocPath(root, recipeID, name)
	path := at
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	got, ok, herr := state.VerifiedDocHash(path)
	switch {
	case herr != nil:
		return fmt.Errorf("--action restore: read %s: %w", at, herr)
	case !ok:
		return fmt.Errorf("--action restore: %s is not at %s, where its rounds read it; put it back first, then log the restore", name, at)
	case got != want:
		return fmt.Errorf("--action restore: %s at %s is not the text its rounds verified, so the edits made since are still there; nothing was logged", name, at)
	}
	return nil
}

// outputDocType is the manifest type `bts recipe log --output` records:
// the explicit --doc-type, or the one the action implies. A type the
// manifest does not accept is refused here, before anything is written,
// instead of surfacing later as a `bts validate` error.
func outputDocType(action, docType string) (string, error) {
	t := docType
	if t == "" {
		t = actionToDocType(action)
	}
	if engine.ManifestDocTypes[t] {
		return t, nil
	}
	if docType != "" {
		return "", fmt.Errorf("--doc-type %q is not a manifest document type (%s)", docType, strings.Join(sortedDocTypes(), ", "))
	}
	return "", fmt.Errorf("action %q records no document, so it takes no --output; drop --output, or pass --doc-type with one of: %s",
		action, strings.Join(sortedDocTypes(), ", "))
}

// recipeFileDocType is the manifest type a recipe file has whichever action
// registers it, or "" when the action decides.  final.md is the recipe's
// final document, and its pre-sync backup a draft: a build recipe that
// registered final.md with `--action sync` recorded it as a deviation (bts
// #43).
func recipeFileDocType(output string) string {
	switch filepath.ToSlash(filepath.Clean(output)) {
	case "final.md":
		return "final"
	case "final.pre-sync.md":
		return "draft"
	}
	return ""
}

// registerSyncDocuments registers, when they are on disk and not yet in
// the manifest, the final.md a sync updated and the final.pre-sync.md
// backup /bts-sync made of it.  A build recipe's flow never registered
// final.md, and /bts-sync had the session add the backup to manifest.json
// by hand (bts #43).
func registerSyncDocuments(root, recipeID string) error {
	dir := state.RecipeDir(root, recipeID)
	manifest, _ := state.LoadManifest(root, recipeID)
	changed := false
	for _, name := range []string{"final.md", "final.pre-sync.md"} {
		if _, ok := manifest.Documents[name]; ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			continue
		}
		manifest.AddDocument(name, recipeFileDocType(name), nil)
		changed = true
	}
	if !changed {
		return nil
	}
	return state.SaveManifest(root, recipeID, manifest)
}

func sortedDocTypes() []string {
	types := make([]string, 0, len(engine.ManifestDocTypes))
	for t := range engine.ManifestDocTypes {
		types = append(types, t)
	}
	sort.Strings(types)
	return types
}

// without returns list minus every entry in drop, keeping order.
func without(list, drop []string) []string {
	skip := make(map[string]bool, len(drop))
	for _, d := range drop {
		skip[d] = true
	}
	var out []string
	for _, s := range list {
		if !skip[s] {
			out = append(out, s)
		}
	}
	return out
}
