package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #151: `bts recipe decision resolve` had no --by, so a decision the
// feature manager answered from the confirmed plan read as the owner's.
// --by manager records where the answer came from, as `recipe confirm
// --by manager` does.

func resolveBy(t *testing.T, args ...string) error {
	t.Helper()
	resetFlags(recipeDecisionResolveCmd)
	rootCmd.SetArgs(append([]string{"recipe", "decision", "resolve"}, args...))
	var err error
	captureStdout(t, func() { err = rootCmd.Execute() })
	return err
}

func decisionAnswer(t *testing.T, root, id, key string) (string, string) {
	t.Helper()
	ds, err := state.LoadDecisions(root, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Key == key {
			return d.Status, d.Answer
		}
	}
	t.Fatalf("no decision %s", key)
	return "", ""
}

func TestRecipeDecisionResolveBy(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	fid, _, items := confirmedFeature(t, a, []string{"Door"}, nil)
	id, err := createFeatureRecipe(a, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	hold := func(key string) {
		t.Helper()
		if _, err := state.HoldDecision(a, id, &state.DecisionEvent{Key: key, Question: "Which store?"}); err != nil {
			t.Fatal(err)
		}
	}
	events := func() int {
		ds, _ := state.LoadDecisions(a, id)
		return len(ds)
	}
	t.Chdir(a)
	t.Cleanup(func() { resetFlags(recipeDecisionResolveCmd); rootCmd.SetArgs(nil) })

	// The manager's answer says so.
	hold("token-storage")
	if err := resolveBy(t, id, "token-storage", "--by", "manager", "--answer", "the contracts name the session store"); err != nil {
		t.Fatal(err)
	}
	st, ans := decisionAnswer(t, a, id, "token-storage")
	if st != state.DecisionResolved || ans != "Resolved by the feature manager within feature "+fid+", confirmation 1: the contracts name the session store" {
		t.Fatalf("the manager's answer is recorded as the manager's: %s %q", st, ans)
	}

	// On a feature item's recipe the answer must say whose it is: with no
	// --by nothing is recorded, and the refusal names the --by that fits.
	hold("cache-ttl")
	n := events()
	if err := resolveBy(t, id, "cache-ttl", "--answer", "five minutes"); err == nil ||
		!strings.Contains(err.Error(), "--by user") || !strings.Contains(err.Error(), "--by manager") || !strings.Contains(err.Error(), "Decided within confirmation") {
		t.Fatalf("no --by on a feature item's recipe is refused, naming both: %v", err)
	}
	if st, _ := decisionAnswer(t, a, id, "cache-ttl"); st != state.DecisionOpen || events() != n {
		t.Fatal("the refusal records nothing")
	}
	// --by user records the words as given.
	if err := resolveBy(t, id, "cache-ttl", "--by", "user", "--answer", "five minutes"); err != nil {
		t.Fatal(err)
	}
	if _, ans := decisionAnswer(t, a, id, "cache-ttl"); ans != "five minutes" {
		t.Fatalf("the user's words stand alone: %q", ans)
	}

	// Refusals leave the decision open and the ledger as it was.
	hold("log-level")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{id, "log-level", "--by", "manager", "--answer", " "}, "--answer"},
		{[]string{id, "log-level", "--by", "feature", "--answer", "x"}, "user or manager"},
		{[]string{id, "log-level", "--by", "bogus", "--answer", "x"}, "user or manager"},
	} {
		n := events()
		if err := resolveBy(t, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v must be refused, naming %q: %v", c.args, c.want, err)
		}
		if st, _ := decisionAnswer(t, a, id, "log-level"); st != state.DecisionOpen || events() != n {
			t.Errorf("%v: the decision stays open and nothing is written", c.args)
		}
	}

	// A confirmation goes through `recipe confirm`, and the go-ahead to
	// write code is the user's.
	for key, want := range map[string]string{
		"spec-confirm":          "confirm " + id + " spec --by manager",
		"scope-confirm-2":       "confirm " + id + " scope --by manager",
		"spec-confirm-again":    "confirm " + id + " spec --by manager",
		"scope-confirm-revised": "confirm " + id + " scope --by manager",
		"intent-confirm":        "confirm " + id + " intent --by feature",
	} {
		hold(key)
		if err := resolveBy(t, id, key, "--by", "manager", "--answer", "fits"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s --by manager points at `bts recipe %s`: %v", key, want, err)
		}
		if st, _ := decisionAnswer(t, a, id, key); st != state.DecisionOpen {
			t.Errorf("%s stays open", key)
		}
	}
	// The manager's words are trimmed, and a prefix already there is not
	// written twice.
	hold("cache-key")
	if err := resolveBy(t, id, "cache-key", "--by", "manager", "--answer", "  Resolved by the feature manager within feature "+fid+", confirmation 1: the path  "); err != nil {
		t.Fatal(err)
	}
	if _, ans := decisionAnswer(t, a, id, "cache-key"); ans != "Resolved by the feature manager within feature "+fid+", confirmation 1: the path" {
		t.Errorf("one prefix, trimmed: %q", ans)
	}
	hold("code-edit-go")
	if err := resolveBy(t, id, "code-edit-go", "--by", "manager", "--answer", "go"); err == nil || !strings.Contains(err.Error(), "user") {
		t.Errorf("code-edit-go is the user's: %v", err)
	}
	n = events()
	if err := resolveBy(t, id, "code-edit-go", "--answer", "go ahead"); err == nil || !strings.Contains(err.Error(), "--by user") || strings.Contains(err.Error(), "--by manager") {
		t.Errorf("code-edit-go with no --by names --by user only: %v", err)
	}
	if events() != n {
		t.Error("the refused go-ahead records nothing")
	}
	if err := resolveBy(t, id, "code-edit-go", "--by", "user", "--answer", "go ahead"); err != nil {
		t.Errorf("the user's go-ahead resolves it: %v", err)
	}
	// A confirmation with no --by points at recipe confirm, for the
	// manager's words and for the user's, which also sets the Status line.
	hold("spec-confirm-3")
	n = events()
	if err := resolveBy(t, id, "spec-confirm-3", "--answer", "fits"); err == nil ||
		!strings.Contains(err.Error(), "confirm "+id+" spec --by manager") || !strings.Contains(err.Error(), "confirm "+id+" spec --answer") || strings.Contains(err.Error(), "--by user") {
		t.Errorf("a confirmation with no --by points at recipe confirm: %v", err)
	}
	if events() != n {
		t.Error("a refused confirmation records nothing")
	}
	hold("intent-confirm-2")
	n = events()
	if err := resolveBy(t, id, "intent-confirm-2", "--answer", "fits"); err == nil || !strings.Contains(err.Error(), "confirm "+id+" intent --by feature") {
		t.Errorf("an intent confirmation with no --by points at --by feature: %v", err)
	}
	if events() != n {
		t.Error("a refused confirmation records nothing")
	}
	// The resolve commands bts prints on a feature item's recipe name --by.
	resetFlags(recipeDecisionHoldCmd)
	rootCmd.SetArgs([]string{"recipe", "decision", "hold", id, "--key", "queue-size", "--question", "How many?"})
	var herr error
	out := captureStdout(t, func() { herr = rootCmd.Execute() })
	resetFlags(recipeDecisionHoldCmd)
	if herr != nil || !strings.Contains(out, "resolve "+id+" queue-size --by user|manager --answer") {
		t.Errorf("the hold output names --by: %v\n%s", herr, out)
	}
	resetFlags(recipeStatusCmd)
	rootCmd.SetArgs([]string{"recipe", "status", id})
	out = captureStdout(t, func() { herr = rootCmd.Execute() })
	resetFlags(recipeStatusCmd)
	if herr != nil || !strings.Contains(out, "<key> --by user|manager --answer") {
		t.Errorf("recipe status names --by: %v\n%s", herr, out)
	}
	// A printed resolve command names the --by it needs.
	if got := byHint(a, id, "token-storage"); got != " --by user|manager" {
		t.Errorf("hint on a feature item's recipe: %q", got)
	}
	if got := byHint(a, id, codeEditGoKey); got != " --by user" {
		t.Errorf("code-edit-go hint: %q", got)
	}

	// The manager answers the express question from the plan.
	hold(expressModeKey)
	if err := resolveBy(t, id, expressModeKey, "--by", "manager", "--answer", "the plan marks i1 express"); err != nil {
		t.Errorf("express-mode --by manager: %v", err)
	}

	// A recipe bound to no feature has no manager.
	plain, _ := executeRecipeCreate(a, "fix", "other", "", "", false)
	if _, err := state.HoldDecision(a, plain, &state.DecisionEvent{Key: "k", Question: "q?"}); err != nil {
		t.Fatal(err)
	}
	// With no feature, the answer is the user's, with no --by, and hints
	// name none.
	if _, err := state.HoldDecision(a, plain, &state.DecisionEvent{Key: "plain-k", Question: "q?"}); err != nil {
		t.Fatal(err)
	}
	if err := resolveBy(t, plain, "plain-k", "--answer", "yes"); err != nil {
		t.Errorf("a recipe of no feature resolves with no --by: %v", err)
	}
	if got := byHint(a, plain, "plain-k"); got != "" {
		t.Errorf("no hint on a recipe of no feature: %q", got)
	}
	for _, key := range []string{"k", "spec-confirm"} {
		if key != "k" {
			if _, err := state.HoldDecision(a, plain, &state.DecisionEvent{Key: key, Question: "Confirm?"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := resolveBy(t, plain, key, "--by", "manager", "--answer", "x"); err == nil || !strings.Contains(err.Error(), "bound to no feature") {
			t.Errorf("%s: --by manager on an unbound recipe says why first: %v", key, err)
		}
	}
}
