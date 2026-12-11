package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

func init() {
	recipeCmd.AddCommand(recipeDecisionCmd)
	recipeDecisionCmd.AddCommand(
		recipeDecisionHoldCmd, recipeDecisionListCmd,
		recipeDecisionResolveCmd, recipeDecisionDropCmd,
	)

	recipeDecisionHoldCmd.Flags().String("key", "", "Stable identity for this decision (e.g. token-storage)")
	recipeDecisionHoldCmd.Flags().String("question", "", "What the user must decide")
	recipeDecisionHoldCmd.Flags().String("doc", "", "Document this decision blocks")
	recipeDecisionHoldCmd.Flags().StringArray("option", nil, "A candidate answer (repeatable)")
	recipeDecisionHoldCmd.Flags().StringArray("blocks", nil, "Finding or task ID held by this decision (repeatable); holding an open decision again with the same key and question replaces its blocks, doc and options")
	_ = recipeDecisionHoldCmd.MarkFlagRequired("key")
	_ = recipeDecisionHoldCmd.MarkFlagRequired("question")

	recipeDecisionListCmd.Flags().Bool("open", false, "Only decisions still waiting on the user")
	recipeDecisionListCmd.Flags().Bool("json", false, "Emit JSON")

	recipeDecisionResolveCmd.Flags().String("by", "", "Who answers: user (--answer is their words) or manager (a feature item's recipe: the feature manager's words, from the feature's confirmed intent and contracts; not a confirmation, nor code-edit-go).  Required on a feature item's recipe; elsewhere the answer is the user's")
	recipeDecisionResolveCmd.Flags().String("answer", "", "The decision, in the words of whoever --by names and in the project's record language; a translation is marked as one, e.g. \"approved (translated from Korean)\"")
	_ = recipeDecisionResolveCmd.MarkFlagRequired("answer")

	recipeDecisionDropCmd.Flags().String("reason", "", "Why the question no longer needs an answer")
	_ = recipeDecisionDropCmd.MarkFlagRequired("reason")
}

var recipeDecisionCmd = &cobra.Command{
	Use:   "decision",
	Short: "Record and resolve questions that only the user can answer",
	Long: `A decision hold is the durable half of "ask the user for guidance".

When the verify loop exhausts its convergence budget, or a finding turns out
to need a product call rather than a spec edit, the question and its answer
otherwise live only in the conversation — a compaction or a new session loses
both, and the recipe cannot tell "waiting on a person" apart from "still
working".

  bts recipe decision hold <id> --key token-storage \
      --question "Refresh tokens in the keychain or an httpOnly cookie?" \
      --option keychain --option cookie --doc draft.md

While a decision is open the recipe is blocked: the completion gate refuses to
finalize, session start surfaces it, and bts doctor reports it. Recording the
answer clears the block and keeps it in the spec's tracked provenance:

  bts recipe decision resolve <id> token-storage --answer "httpOnly cookie"

On a feature item's recipe, --by says whose answer it is: --by user for the
user's words, --by manager for the feature manager's.`,
}

var recipeDecisionHoldCmd = &cobra.Command{
	Use:   "hold [recipe-id]",
	Short: "Record a question for the user and block the recipe on it",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, recipeID, err := resolveRootAndRecipe(args)
		if err != nil {
			return err
		}
		key, _ := cmd.Flags().GetString("key")
		question, _ := cmd.Flags().GetString("question")
		doc, _ := cmd.Flags().GetString("doc")
		options, _ := cmd.Flags().GetStringArray("option")
		blocks, _ := cmd.Flags().GetStringArray("blocks")

		outcome, err := state.HoldOrCorrectDecision(root, recipeID, &state.DecisionEvent{
			Key: key, Question: question, Doc: doc, Options: options, Blocks: blocks,
		})
		if err != nil {
			return err
		}
		switch outcome {
		case state.HoldUnchanged:
			fmt.Printf("Decision %q already open — unchanged.\n", key)
			return nil
		case state.HoldCorrected:
			fmt.Printf("Decision %q still open — corrected (doc, options or blocks replaced by this hold's).\n", key)
			return nil
		}
		fmt.Printf("Decision %q held. %s is blocked until it is resolved:\n  bts recipe decision resolve %s %s%s --answer \"...\"\n",
			key, recipeID, recipeID, key, byHint(root, recipeID, key))
		return nil
	},
}

var recipeDecisionListCmd = &cobra.Command{
	Use:   "list [recipe-id]",
	Short: "Show decisions and their current state",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, recipeID, err := resolveRootAndRecipe(args)
		if err != nil {
			return err
		}
		decisions, err := state.LoadDecisions(root, recipeID)
		if err != nil {
			return err
		}
		onlyOpen, _ := cmd.Flags().GetBool("open")
		if onlyOpen {
			var filtered []state.DecisionState
			for _, d := range decisions {
				if d.Status == state.DecisionOpen {
					filtered = append(filtered, d)
				}
			}
			decisions = filtered
		}

		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			if decisions == nil {
				decisions = []state.DecisionState{}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(decisions)
		}

		if len(decisions) == 0 {
			fmt.Println("No decisions recorded.")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "KEY\tSTATUS\tDOC\tQUESTION")
		for _, d := range decisions {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.Key, d.Status, orDash(d.Doc), truncate(oneLine(d.Question), 60))
		}
		_ = w.Flush()
		for _, d := range decisions {
			if d.Status == state.DecisionResolved {
				fmt.Printf("\n%s → %s\n", d.Key, d.Answer)
			}
		}
		return nil
	},
}

var recipeDecisionResolveCmd = &cobra.Command{
	Use:          "resolve <recipe-id> <key>",
	Short:        "Record the user's answer (or, with --by manager, the feature manager's) and unblock the recipe",
	Args:         cobra.ExactArgs(2),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		answer, _ := cmd.Flags().GetString("answer")
		by, _ := cmd.Flags().GetString("by")
		answer, err = resolveAnswer(root, args[0], args[1], by, answer)
		if err != nil {
			return err
		}
		if err := state.ResolveDecision(root, args[0], args[1], answer); err != nil {
			return err
		}
		fmt.Printf("Decision %q resolved: %s\n", args[1], answer)

		remaining, err := state.OpenDecisions(root, args[0])
		if err == nil && len(remaining) > 0 {
			fmt.Printf("%d decision(s) still open — %s stays blocked.\n", len(remaining), args[0])
		}
		return nil
	},
}

// confirmedDoc is the document a confirmation key confirms (intent, scope
// or spec), or "": the key `bts recipe confirm` records, or one after it,
// as the gates read them (checkIntentConfirmed, checkSpecConfirmed).
func confirmedDoc(key string) string {
	for _, which := range []string{"intent", "scope", "spec"} {
		base := which + "-confirm"
		if key == base || strings.HasPrefix(key, base+"-") {
			return which
		}
	}
	return ""
}

// resolveAnswer is the answer resolve records for by (bts #151): the
// user's words as given, or the feature manager's, marked as the
// manager's and tied to the feature confirmation they answer within, as
// `recipe confirm --by manager` records a confirmation.  A confirmation
// goes through `recipe confirm`, which also sets the document's Status
// line, and the go-ahead to write code is the user's.
func resolveAnswer(root, recipeID, key, by, answer string) (string, error) {
	if by == "" {
		// On a feature item's recipe the answer may be the user's or the
		// manager's, and a resolved decision cannot be relabelled, so it
		// is said before anything is recorded (bts #151).
		if r, err := state.LoadRecipeState(root, recipeID); err == nil && r.Feature != "" {
			return "", byRequired(r, key)
		}
		by = "user"
	}
	switch by {
	case "user":
		kind := "decided"
		if key == codeEditGoKey {
			kind = key
		} else if which := confirmedDoc(key); which != "" {
			kind = which
		}
		return checkMark(answer, by, kind, userPathLatest(root, recipeID))
	case "manager":
	default:
		return "", fmt.Errorf("--by takes user or manager, got %q (a feature's confirmation answers no decision of its own: the manager answers from it with --by manager)", by)
	}
	if userPathLatest(root, recipeID) < 0 {
		return "", standaloneResolveError(recipeID, key)
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", errors.New("--by manager needs --answer: the manager's words")
	}
	f, c, _, err := featureConfirmation(root, recipeID, by)
	if err != nil {
		return "", err
	}
	switch which := confirmedDoc(key); which {
	case "intent":
		return "", fmt.Errorf("%s is a confirmation: a feature item's intent is confirmed through the feature, `bts recipe confirm %s intent --by feature`, which also sets the Status line", key, recipeID)
	case "scope", "spec":
		return "", fmt.Errorf("%s is a confirmation: record the manager's with `bts recipe confirm %s %s --by manager --answer \"...\"`, which also sets the document's Status line", key, recipeID, which)
	}
	if key == codeEditGoKey {
		return "", fmt.Errorf("%s is the user's go-ahead to write code, not the manager's: record the user's words with --by user", key)
	}
	prefix := fmt.Sprintf("Resolved by the feature manager within feature %s, confirmation %d: ", f.ID, c.N)
	if strings.HasPrefix(answer, prefix) {
		return answer, nil
	}
	// The coordinator's mark is said once, by the prefix, after its
	// confirmation number is checked (bts #282).
	if answer, err = checkMark(answer, by, "decided", c.N); err != nil {
		return "", err
	}
	return prefix + answer, nil
}

// byRequired is resolve's refusal on a feature item's recipe with no --by:
// it names the --by that fits the key.
func byRequired(r *state.RecipeState, key string) error {
	who := fmt.Sprintf("%s is item %s of feature %s", r.ID, r.FeatureItem, r.Feature)
	switch which := confirmedDoc(key); {
	case key == codeEditGoKey:
		return fmt.Errorf("%s: %s is the user's go-ahead to write code, so pass --by user with their words.  Nothing was recorded", who, key)
	case which == "intent":
		return fmt.Errorf("%s: %s is a confirmation; record it with `bts recipe confirm %s intent --by feature`, or the user's own words with `bts recipe confirm %s intent --by user --answer \"...\"`.  Nothing was recorded", who, key, r.ID, r.ID)
	case which != "":
		return fmt.Errorf("%s: %s is a confirmation; record the manager's with `bts recipe confirm %s %s --by manager --answer \"...\"`, or the user's own words with `bts recipe confirm %s %s --by user --answer \"...\"`, which also sets the Status line.  Nothing was recorded", who, key, r.ID, which, r.ID, which)
	}
	return fmt.Errorf("%s: say whose answer this is.  --by user when --answer is the user's own words; --by manager when the feature manager (the coordinator) decided it from the confirmed intent and contracts, marked \"Decided within confirmation <n>:\".  Nothing was recorded; run it again with --by", who)
}

// byHint is the --by a printed resolve command names (bts #151): none for
// a recipe of no feature, where the answer is the user's; on a feature
// item's recipe, where resolve needs one, --by user for code-edit-go and
// either for the rest.
func byHint(root, recipeID, key string) string { return state.ResolveByHint(root, recipeID, key) }

var recipeDecisionDropCmd = &cobra.Command{
	Use:   "drop <recipe-id> <key>",
	Short: "Retire a question that no longer needs an answer",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		reason, _ := cmd.Flags().GetString("reason")
		if err := state.DropDecision(root, args[0], args[1], reason); err != nil {
			return err
		}
		fmt.Printf("Decision %q dropped: %s\n", args[1], reason)
		return nil
	},
}

// projectRoot resolves the bts project from the working directory.
func projectRoot() (string, error) {
	cwd, _ := os.Getwd()
	root, err := state.FindRoot(cwd)
	if err != nil {
		return "", fmt.Errorf("not a bts project: %w", err)
	}
	return root, nil
}

// resolveRootAndRecipe resolves the project root plus the target recipe,
// falling back to the active recipe when no id is given.
func resolveRootAndRecipe(args []string) (root, recipeID string, err error) {
	root, err = projectRoot()
	if err != nil {
		return "", "", err
	}
	recipeID, err = resolveRecipeID(args, root)
	if err != nil {
		return "", "", err
	}
	return root, recipeID, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// oneLine flattens a question for table display. Truncation itself is
// recipe.go's truncate.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
