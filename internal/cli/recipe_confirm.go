package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// `bts recipe confirm` records the user's confirmation of intent.md or
// scope.md as a resolved decision and sets the document's status line.
// The skills used to say "update intent.md Status to CONFIRMED", so agents
// flipped the line by hand: `sed -i` was denied twice on true-shark and
// once on swift-eagle, and on neat-wolf it went through and a revised
// scope.md read CONFIRMED with nothing showing who confirmed it (trial
// problem #88).  Now the status changes only with the user's words beside
// it.
//
// It also records the user's confirmation of the spec, the document the
// implementation is built from (final.md, or fix-spec.md in a fix recipe),
// as a resolved spec-confirm decision.  The spec's status line is left
// alone: verify-log pins the spec's exact content, so writing a line into
// it would read as an edit made after the review.

// confirmTarget names what `confirm` was asked for and the file it covers.
// final and fix-spec are the spec under the name the review page's confirm
// row carries; each is refused in a recipe whose spec is the other one.
func confirmTarget(root, recipeID, arg string) (which, doc string, err error) {
	which = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(arg)), ".md")
	switch which {
	case "intent", "scope":
		return which, which + ".md", nil
	case "spec", "final", "fix-spec":
	default:
		return "", "", fmt.Errorf("confirm takes intent, scope or spec, got %q", arg)
	}
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return "", "", err
	}
	doc = review.SpecDoc(r.Type)
	if which != "spec" && which+".md" != doc {
		return "", "", fmt.Errorf("the spec of %s recipe %s is %s, not %s.md", r.Type, recipeID, doc, which)
	}
	return "spec", doc, nil
}

func init() {
	recipeCmd.AddCommand(recipeConfirmCmd)
	recipeConfirmCmd.Flags().String("answer", "", "The user's confirmation, in their words and in the project's record language")
	recipeConfirmCmd.Flags().String("by", "", "Who confirms, required on a feature item's recipe (elsewhere the user): user (--answer is their words); feature (intent of a feature item: the feature's confirmation is the user's, recorded with its number and words); manager (a feature item's scope or spec: the feature manager's words, within the feature's confirmation)")
	recipeConfirmCmd.Flags().String("via", "", "review: the user confirmed on the review page; needs --hash, the fingerprint they confirmed")
	recipeConfirmCmd.Flags().String("hash", "", "With --via review: the document fingerprint on the confirm row the user pressed")
}

// reviewConfirmAnswer checks a confirmation made on the review page and
// returns the answer to record: the fingerprint must be the document's
// current one and the page may hold no open work on it.
func reviewConfirmAnswer(root, recipeID, doc, by, hash, answer string) (string, error) {
	if by != "" && by != "user" {
		return "", errors.New("--via review is the user's confirmation; it does not combine with --by " + by)
	}
	if strings.TrimSpace(answer) == "" {
		return "", errors.New("--answer is required: the user's words on the confirm row")
	}
	sub := review.RecipeSubject(root, recipeID)
	if err := review.ConfirmCheck(sub, doc, hash); err != nil {
		return "", err
	}
	s, err := review.Load(sub)
	if err != nil {
		return "", err
	}
	v := 0
	if d := s.Docs[doc]; d != nil {
		v = d.Version
	}
	return fmt.Sprintf("Confirmed on the review page, %s v%d (%s): %s", doc, v, strings.TrimSpace(hash), strings.TrimSpace(answer)), nil
}

// confirmAnswer turns --by and --answer into the answer recorded, with where
// it came from.  Only the user's own words are recorded bare.
func confirmAnswer(root, recipeID, which, by, answer string) (string, error) {
	answer = strings.TrimSpace(answer)
	if by == "" {
		// On a feature item's recipe the confirmation may be the user's,
		// the feature's or the manager's, and a resolved one cannot be
		// relabelled, so it is said first (bts #282).
		if r, err := state.LoadRecipeState(root, recipeID); err == nil && r.Feature != "" {
			return "", confirmByRequired(r, which)
		}
		by = "user"
	}
	switch by {
	case "user":
		if answer == "" {
			return "", errors.New("--answer is required: the user's confirmation, in their words")
		}
		return checkMark(answer, by, which, userPathLatest(root, recipeID))
	case "feature", "manager":
	default:
		return "", fmt.Errorf("--by takes user, feature or manager, got %q", by)
	}
	if userPathLatest(root, recipeID) < 0 {
		return "", standaloneConfirmError(recipeID, by, which)
	}
	f, c, item, err := featureConfirmation(root, recipeID, by)
	if err != nil {
		return "", err
	}
	if by == "feature" {
		if which != "intent" {
			return "", errors.New("--by feature confirms intent only: the feature's confirmation covers the item, not the scope or spec its recipe works out")
		}
		if answer != "" {
			return "", errors.New("--by feature records the feature's confirmation; drop --answer")
		}
		return fmt.Sprintf("Confirmed through feature %s, confirmation %d (%s), item %s: %s", f.ID, c.N, c.At, item, c.Answer), nil
	}
	if answer == "" {
		return "", errors.New("--by manager needs --answer: the manager's words")
	}
	prefix := fmt.Sprintf("Confirmed by the feature manager within feature %s, confirmation %d: ", f.ID, c.N)
	if strings.HasPrefix(answer, prefix) {
		return answer, nil
	}
	// The coordinator's "Scope confirmed within confirmation N:" is said
	// once, by the prefix, after N is checked (bts #282).
	if answer, err = checkMark(answer, by, which, c.N); err != nil {
		return "", err
	}
	return prefix + answer, nil
}

// confirmByRequired is confirm's refusal on a feature item's recipe with no
// --by: it names the --by that fits the document (bts #282).
func confirmByRequired(r *state.RecipeState, which string) error {
	who := fmt.Sprintf("%s is item %s of feature %s", r.ID, r.FeatureItem, r.Feature)
	if which == "intent" {
		return fmt.Errorf("%s: its intent is confirmed through the feature, `bts recipe confirm %s intent --by feature`, or with the user's own words, --by user.  Nothing was recorded", who, r.ID)
	}
	return fmt.Errorf("%s: say whose confirmation this is.  --by manager when the coordinator confirmed the %s, marked \"%s confirmed within confirmation <n>:\"; --by user when --answer is the user's own words, marked \"%s confirmed by the user:\" when the coordinator relays them.  With neither, ask the coordinator.  Nothing was recorded", who, which, strings.ToUpper(which[:1])+which[1:], strings.ToUpper(which[:1])+which[1:])
}

// userPathLatest is checkMark's latest on the user's path: -1 on a recipe
// bound to no feature, where a coordinator's mark has nothing to be
// recorded with, else 0.
func userPathLatest(root, recipeID string) int {
	if r, err := state.LoadRecipeState(root, recipeID); err == nil && r != nil && r.Feature == "" {
		return -1
	}
	return 0
}

// standaloneByError refuses --by manager or --by feature on a recipe bound
// to no feature.  The coordinator's authority comes from the user's
// confirmation of a feature, so on a standalone recipe, a dispatched fix
// included, confirmations and decisions stay with the user; it names how
// to record the user's words, relayed or not, and how to hold the
// question when no user is there (bts #280).
func standaloneByError(recipeID, by string) error {
	return fmt.Errorf("--by %s: a coordinator answers only within a feature it manages, and %s is bound to no feature, so this stays with the user: record the user's own words without --by.  Nothing was recorded", by, recipeID)
}

// standaloneConfirmError is standaloneByError for `recipe confirm`: it
// names the command, the relay mark and the hold that fit the document.
func standaloneConfirmError(recipeID, by, which string) error {
	relay := ""
	if which == "scope" || which == "spec" {
		relay = fmt.Sprintf("; when the coordinator relays them, the answer starts \"%s confirmed by the user:\"", strings.ToUpper(which[:1])+which[1:])
	}
	return fmt.Errorf("--by %s: a coordinator confirms only within a feature it manages, and %s is bound to no feature, so its %s confirmation stays with the user.  "+
		"Record the user's own words: `bts recipe confirm %s %s --answer \"<their words>\"`, or `--via review --hash <fingerprint>` from the review page%s.  "+
		"With no user to ask, hold it: `bts recipe decision hold %s --key %s-confirm --question \"Confirm %s?\"`.  Nothing was recorded",
		by, recipeID, which, recipeID, which, relay, recipeID, which, which)
}

// standaloneResolveError is standaloneByError for `decision resolve`: the
// decision is already held, so it stays open until the user answers.
func standaloneResolveError(recipeID, key string) error {
	return fmt.Errorf("--by manager: a coordinator answers only within a feature it manages, and %s is bound to no feature, so %s stays with the user and stays open until they answer.  "+
		"Record their own words: `bts recipe decision resolve %s %s --answer \"<their words>\"`; when the coordinator relays them, the answer starts \"The user's answer:\".  Nothing was recorded",
		recipeID, key, recipeID, key)
}

// featureConfirmation is the feature confirmation a feature item's recipe
// works within: the recipe must be bound to a feature, the feature
// confirmed, and the item in that confirmation's plan.  by names the --by
// value for the errors.
func featureConfirmation(root, recipeID, by string) (*feature.Feature, feature.Confirmation, string, error) {
	var none feature.Confirmation
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, none, "", err
	}
	if r.Feature == "" {
		return nil, none, "", standaloneByError(recipeID, by)
	}
	dir, err := feature.Find(r.Feature)
	if err != nil {
		return nil, none, "", err
	}
	f, err := feature.Load(dir)
	if err != nil {
		return nil, none, "", err
	}
	snap, err := feature.ReadConfirmed(dir, f)
	if err != nil {
		return nil, none, "", err
	}
	if snap == nil {
		return nil, none, "", fmt.Errorf("feature %s is not confirmed", f.ID)
	}
	inPlan := false
	for _, p := range snap.Plan {
		inPlan = inPlan || p.ID == r.FeatureItem
	}
	if !inPlan {
		return nil, none, "", fmt.Errorf("item %s is not in confirmation %d of %s", r.FeatureItem, snap.N, f.ID)
	}
	return f, f.Confirmations[len(f.Confirmations)-1], r.FeatureItem, nil
}

var recipeConfirmCmd = &cobra.Command{
	Use:          "confirm <recipe-id> <intent|scope|spec>",
	Short:        "Record the user's confirmation of intent.md, scope.md (and set its Status line to CONFIRMED) or the spec (final.md, or a fix recipe's fix-spec.md)",
	Args:         cobra.ExactArgs(2),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		answer, _ := cmd.Flags().GetString("answer")
		by, _ := cmd.Flags().GetString("by")
		via, _ := cmd.Flags().GetString("via")
		hash, _ := cmd.Flags().GetString("hash")
		which, doc, err := confirmTarget(root, args[0], args[1])
		if err != nil {
			return err
		}
		switch via {
		case "":
			if hash != "" {
				return errors.New("--hash goes with --via review")
			}
			answer, err = confirmAnswer(root, args[0], which, by, answer)
		case "review":
			answer, err = reviewConfirmAnswer(root, args[0], doc, by, hash, answer)
		default:
			return fmt.Errorf("--via takes review, got %q", via)
		}
		if err != nil {
			return err
		}
		key, err := executeRecipeConfirm(root, args[0], which, answer)
		if err != nil {
			return err
		}
		source := "the user's words are"
		if by == "feature" || by == "manager" {
			source = "its source (" + by + ") is recorded in"
		}
		fmt.Printf("[bts] %s CONFIRMED; %s decision %s\n", doc, source, key)
		// A small scope on a full build recipe is the first point where
		// express can be weighed (feature #132).
		if which == "scope" {
			q, err := suggestExpress(root, args[0])
			if err != nil {
				fmt.Fprintf(os.Stderr, "[bts] warning: the express question was not held: %v\n", err)
			} else if q != "" {
				printModeQuestion(args[0], expressModeKey, q)
			}
		}
		return nil
	},
}

// executeRecipeConfirm returns the decision key it recorded.  A document
// confirmed again after a revision gets a new key (scope-confirm-2), since
// a resolved decision is history and is never reopened.
func executeRecipeConfirm(root, recipeID, which, answer string) (string, error) {
	which, doc, err := confirmTarget(root, recipeID, which)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(answer) == "" {
		return "", errors.New("--answer is required: the user's confirmation, in their words")
	}
	path := filepath.Join(state.RecipeDir(root, recipeID), doc)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}

	decisions, err := state.LoadDecisions(root, recipeID)
	if err != nil {
		return "", err
	}
	base := which + "-confirm"
	// A confirmation already held open (the user answers later, in
	// another session) is the one this answer resolves.
	key := ""
	for _, d := range decisions {
		if d.Status == state.DecisionOpen && (d.Key == base || strings.HasPrefix(d.Key, base+"-")) {
			key = d.Key
			break
		}
	}
	if key == "" {
		key = base
		for n := 2; ; n++ {
			taken := false
			for _, d := range decisions {
				if d.Key == key {
					taken = true
					break
				}
			}
			if !taken {
				break
			}
			key = fmt.Sprintf("%s-%d", base, n)
		}
		if _, err := state.HoldDecision(root, recipeID, &state.DecisionEvent{
			Key: key, Doc: doc, Question: fmt.Sprintf("Confirm %s as written?", doc),
		}); err != nil {
			return "", err
		}
	}
	if err := state.ResolveDecision(root, recipeID, key, strings.TrimSpace(answer)); err != nil {
		return "", err
	}
	if which != "spec" {
		if err := os.WriteFile(path, []byte(state.SetDocStatus(string(data), "CONFIRMED")), 0644); err != nil {
			return "", err
		}
	}
	_ = state.AppendChangelog(root, recipeID, &state.ChangelogEntry{
		Action: "confirm",
		Output: doc,
		Result: fmt.Sprintf("CONFIRMED (%s): %s", key, state.TruncateRunes(strings.TrimSpace(answer), 200)),
	})
	return key, nil
}
