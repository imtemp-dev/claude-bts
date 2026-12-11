package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts falsifier retire (bts #28).  A falsifier whose test is gone for good,
// because the code changed after its recipe completed, had no way out:
// its command selected no test, which read green until part 1 of #28, and
// now reads as a run that ran no test, which no gate accepts.  Retiring it
// records why, with the user's words when the recipe is not complete; the
// falsifier gates then skip it and name it.  The runs recorded before stay
// as history, and `--undo` or a repoint that passes puts it back.
//
//   bts falsifier retire <id> --inv INV-NNN --reason "<why>" [--answer "<the user's words>"]
//   bts falsifier retire <id> --inv INV-NNN --undo --reason "<why>"

func init() {
	falsifierCmd.AddCommand(falsifierRetireCmd)
	f := falsifierRetireCmd.Flags()
	f.String("inv", "", "Invariant id whose falsifier is retired, e.g. INV-003 (required)")
	_ = falsifierRetireCmd.MarkFlagRequired("inv")
	f.String("reason", "", "Why the invariant's test no longer holds it, or, with --undo, why it counts again (required)")
	_ = falsifierRetireCmd.MarkFlagRequired("reason")
	f.String("answer", "", "The user's words deciding it, in the project's record language; required before the recipe is complete")
	f.Bool("undo", false, "Put a retired falsifier back: the gates judge it on its runs again")
}

var falsifierRetireCmd = &cobra.Command{
	Use:   "retire <recipe-id>",
	Short: "Retire an invariant's falsifier whose test is gone for good: the gates skip it and name it (--undo puts it back)",
	Args:  cobra.ExactArgs(1),
	// A refusal is a finding about the record, not a usage mistake.
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		inv, _ := cmd.Flags().GetString("inv")
		reason, _ := cmd.Flags().GetString("reason")
		answer, _ := cmd.Flags().GetString("answer")
		undo, _ := cmd.Flags().GetBool("undo")
		if undo {
			if strings.TrimSpace(answer) != "" {
				return errors.New("--answer goes with a retirement, not with --undo")
			}
			was, err := executeFalsifierUnretire(root, args[0], inv, reason)
			if err != nil {
				return err
			}
			fmt.Printf("[bts] %s counts again (it was retired: %s) → build-evidence.json\n", inv, was.Reason)
			fmt.Printf("[bts] its runs were recorded before that; rerun them with `bts falsifier check %s`\n", args[0])
			return nil
		}
		if _, err := executeFalsifierRetire(root, args[0], inv, reason, answer); err != nil {
			return err
		}
		fmt.Printf("[bts] %s retired (%s) → build-evidence.json\n", inv, strings.TrimSpace(reason))
		fmt.Printf("[bts] the falsifier gates skip it and name it; `bts falsifier retire %s --inv %s --undo --reason \"...\"` puts it back\n", args[0], inv)
		return nil
	},
}

// executeFalsifierRetire retires inv's recorded falsifier.  Once the
// recipe is complete its gates have passed, and retiring a falsifier only
// stops a false or failing record, so the reason is enough.  Before that,
// the confirmed spec promises the invariant and a retired falsifier lets
// the gates pass without it: that changes the recipe's scope, which is the
// user's decision, so their words are required (as for `bts feature item
// release`).
func executeFalsifierRetire(root, recipeID, inv, reason, answer string) (*state.Retirement, error) {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	reason, answer = strings.TrimSpace(reason), strings.TrimSpace(answer)
	if reason == "" {
		return nil, errors.New("--reason must say why the invariant's test no longer holds it")
	}
	if r.Phase != "complete" && answer == "" {
		return nil, fmt.Errorf("%s is in phase %s, not complete: its confirmed spec promises %s, and a retired falsifier lets the gates pass without it, "+
			"so retiring one is the user's decision. Ask them, and pass their words with --answer. Nothing was changed. "+
			"A test that was renamed or moved is followed instead with `bts falsifier repoint %s --inv %s --cmd \"<test command>\"`, "+
			"and an invariant the change no longer makes leaves domain.md § 2 before the recipe finalizes",
			recipeID, r.Phase, inv, recipeID, inv)
	}
	hash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v\n", herr)
	}
	var ret *state.Retirement
	err = state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		f := ev.Falsifiers[inv]
		if f == nil || f.Command == "" {
			return fmt.Errorf("no falsifier is recorded for %s, so there is none to retire: an invariant the change does not make "+
				"leaves domain.md § 2, and one it keeps is marked [carried] and recorded with its existing test", inv)
		}
		if f.IsRetired() {
			return fmt.Errorf("%s is already retired (%s, %s); nothing was changed. To retire it for another reason, "+
				"put it back first with `bts falsifier retire %s --inv %s --undo --reason \"...\"`",
				inv, f.Retired.Reason, f.Retired.At, recipeID, inv)
		}
		ret = &state.Retirement{
			Reason: reason, Answer: answer, Phase: r.Phase, Command: f.Command, CodeHash: hash,
			At: time.Now().UTC().Format(time.RFC3339),
		}
		f.Retired = ret
		return nil
	})
	if err != nil {
		return nil, err
	}
	appendEvidenceChangelog(root, recipeID, "falsify", fmt.Sprintf("%s retired: %s", inv, reason), hash)
	return ret, nil
}

// retiredSummary names each retired falsifier with its reason, for `bts
// recipe status`, or "" when none is retired.
func retiredSummary(ev *state.BuildEvidence) string {
	ids := engine.RetiredInvariants(ev)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("%s (%s)", id, state.TruncateRunes(oneLine(ev.Falsifiers[id].Retired.Reason), 80)))
	}
	return strings.Join(parts, "; ")
}

// checkFalsifierRecords is `bts doctor`'s view of a recipe's falsifiers
// (bts #28): each retired one, which the gates skip, each whose latest run
// ran no test, and the mutation runs that placed their patch with less
// context before bts #268 (bts #299).  A completed recipe's gates no
// longer run, so only doctor shows these after it completed.
func checkFalsifierRecords(root, recipeID string) []doctorIssue {
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil
	}
	var issues []doctorIssue
	var placed []string
	for _, id := range engine.FalsifierIDs(ev) {
		f := ev.Falsifiers[id]
		if !f.IsRetired() && strings.TrimSpace(f.NotMutable) == "" && f.Mutation.Placed() {
			placed = append(placed, id)
		}
		if f.IsRetired() {
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "verification",
				message: fmt.Sprintf("falsifier retired: %s (%s); the gates skip it", id, state.TruncateRunes(oneLine(f.Retired.Reason), 120)),
				fix: fmt.Sprintf("keep it if the reason still holds, or `bts falsifier retire %s --inv %s --undo --reason \"...\"` to put it back",
					recipeID, id),
			})
			continue
		}
		latest := f.Green
		if latest == nil {
			latest = f.Red
		}
		if latest != nil && latest.NoTests != "" {
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "verification",
				message: fmt.Sprintf("%s's latest run ran no test (%s): its command no longer selects the invariant's test", id, latest.NoTests),
				fix: fmt.Sprintf("`bts falsifier repoint %s --inv %s --cmd \"<test command>\"` to the test that holds it now, "+
					"or, if it is gone for good, `bts falsifier retire %s --inv %s --reason \"...\"`", recipeID, id, recipeID, id),
			})
		}
	}
	if len(placed) > 0 {
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "verification",
			message: fmt.Sprintf("the mutation run for %s placed its patch with less context (git apply -C1 or -C0, before bts #268), "+
				"so it may have broken other lines than the guard, and its kill shows nothing about the falsifier", strings.Join(placed, ", ")),
			fix: fmt.Sprintf("`bts falsifier mutate %s --rerun`, which reruns every stored mutation of the recipe and applies each patch only as written, so it may refuse these; "+
				"where it refuses one, break the guard again in a new patch with `bts falsifier mutate %s --inv <id> --patch <file> --expect \"<its test id>\"`, "+
				"or record `--not-mutable \"<reason>\"` if no code guard is left", recipeID, recipeID),
		})
	}
	return issues
}

// executeFalsifierUnretire puts a retired falsifier back and returns the
// retirement it cleared.  The gates then judge the invariant on its runs,
// which predate the retirement and are likely stale.
func executeFalsifierUnretire(root, recipeID, inv, reason string) (*state.Retirement, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("--reason must say why the falsifier counts again")
	}
	var was *state.Retirement
	err := state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		f := ev.Falsifiers[inv]
		if !f.IsRetired() {
			return fmt.Errorf("%s is not retired; nothing was changed", inv)
		}
		was, f.Retired = f.Retired, nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "falsify", fmt.Sprintf("%s retirement undone: %s", inv, reason), hash)
	return was, nil
}
