package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #282: the coordinator's mark was recorded after bts's own prefix
// ("... confirmation 1: Scope confirmed within confirmation 1: ..."), its
// confirmation number went unchecked, and recipe confirm on a feature item
// still took the user's words by default.

func TestParseMark(t *testing.T) {
	for in, want := range map[string]string{
		"Decided within confirmation 1: 5 minutes":          "manager decided 1 5 minutes",
		"  decided within confirmation 12. keep it":         "manager decided 12 keep it",
		"Scope confirmed within confirmation 2: fits i1":    "manager scope 2 fits i1",
		"Spec confirmed within confirmation 3:\nline\nmore": "manager spec 3 line\nmore",
		"Scope confirmed by the user: yes, as written":      "user scope 0 yes, as written",
		"Spec confirmed by the user. go":                    "user spec 0 go",
		"Decided within confirmation <n>: x":                "",
		"Yes. Scope confirmed within confirmation 1: x":     "",
		"The user's answer: 5 minutes":                      "user decided 0 5 minutes",
		"**Decided within confirmation 9:** x":              "manager decided 9 x",
		"`Scope confirmed within confirmation 2`: fits":     "manager scope 2 fits",
		"> Scope confirmed by the user: ok":                 "user scope 0 ok",
		"plain words":                                       "",
	} {
		got := ""
		if m := parseMark(in); m != nil {
			got = strings.Join([]string{m.who, m.kind, strconv.Itoa(m.n), m.rest}, " ")
		}
		if got != want {
			t.Errorf("parseMark(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnswerMarks_RecordedOnceAndChecked(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	fid, dir, items := confirmedFeature(t, a, []string{"Door"}, nil)
	id, err := createFeatureRecipe(a, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"intent.md", "scope.md"} {
		_ = os.WriteFile(filepath.Join(state.RecipeDir(a, id), doc), []byte("# Doc\n\nStatus: DRAFT\n\nx\n"), 0644)
	}
	t.Chdir(a)
	t.Cleanup(func() { resetFlags(recipeConfirmCmd); resetFlags(recipeDecisionResolveCmd); rootCmd.SetArgs(nil) })
	confirm := func(args ...string) error {
		resetFlags(recipeConfirmCmd)
		rootCmd.SetArgs(append([]string{"recipe", "confirm"}, args...))
		var err error
		captureStdout(t, func() { err = rootCmd.Execute() })
		return err
	}
	decisions := func() int {
		ds, _ := state.LoadDecisions(a, id)
		return len(ds)
	}
	scopeDraft := func() bool {
		b, _ := os.ReadFile(filepath.Join(state.RecipeDir(a, id), "scope.md"))
		return state.DocStatus(string(b)) == "DRAFT"
	}
	refused := func(want string, args ...string) {
		t.Helper()
		n := decisions()
		if err := confirm(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: refused naming %q: %v", args, want, err)
		}
		if decisions() != n || !scopeDraft() {
			t.Errorf("%v: a refusal records nothing", args)
		}
	}

	// No --by on a feature item: refused, naming the --by for each document.
	refused("--by manager", id, "scope", "--answer", "fine")
	refused("intent --by feature", id, "intent", "--answer", "fine")
	// The mark must fit whose answer it is and what it answers.
	refused("record it with --by manager", id, "scope", "--by", "user", "--answer", "Scope confirmed within confirmation 1: fits")
	refused("record it with --by user", id, "scope", "--by", "manager", "--answer", "Scope confirmed by the user: yes")
	refused("does not answer this scope confirmation", id, "scope", "--by", "manager", "--answer", "Spec confirmed within confirmation 1: fits")
	refused("does not answer this scope confirmation", id, "scope", "--by", "manager", "--answer", "Decided within confirmation 1: fits")
	// The coordinator confirms in so many words: an unmarked answer is a
	// change to make, and a mark bts cannot read is not recorded unchecked.
	refused("it is a change to make", id, "scope", "--by", "manager", "--answer", "Drop the audit log from the scope and ask again")
	refused("names confirmation 9, but bts cannot read its mark", id, "scope", "--by", "manager", "--answer", "Yes. Scope confirmed within confirmation 9: fits")
	refused("names confirmation N", id, "scope", "--by", "manager", "--answer", "Scope confirmed within confirmation N: fits")
	// A relayed change is not the user's confirmation, and the user's mark
	// needs their words.
	refused("does not answer this scope confirmation", id, "scope", "--by", "user", "--answer", "The user's answer: drop the audit log")
	refused("with no words after it", id, "scope", "--by", "user", "--answer", "Scope confirmed by the user:")

	// A second confirmation of the feature: an answer within the first, or
	// a number that never was, is refused, naming both.
	if err := os.WriteFile(filepath.Join(dir, feature.ContractsFile), []byte("# Contracts\n\nC1 changed.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "again"); err != nil {
		t.Fatal(err)
	}
	refused("within confirmation 1, but the feature's latest confirmation is 2", id, "scope", "--by", "manager", "--answer", "Scope confirmed within confirmation 1: fits")
	refused("within confirmation 7, but the feature's latest confirmation is 2", id, "scope", "--by", "manager", "--answer", "Scope confirmed within confirmation 7: fits")

	// The current number passes, recorded once, after bts's own prefix.
	if err := confirm(id, "scope", "--by", "manager", "--answer", "Scope confirmed within confirmation 2: fits i1"); err != nil {
		t.Fatal(err)
	}
	ds, _ := state.LoadDecisions(a, id)
	got := ds[len(ds)-1].Answer
	if got != "Confirmed by the feature manager within feature "+fid+", confirmation 2: fits i1" {
		t.Fatalf("the mark is said once: %q", got)
	}

	// A decision: the coordinator's mark once, and its number checked.
	if _, err := state.HoldDecision(a, id, &state.DecisionEvent{Key: "cache-ttl", Question: "How long?"}); err != nil {
		t.Fatal(err)
	}
	if err := resolveBy(t, id, "cache-ttl", "--by", "manager", "--answer", "Decided within confirmation 1: 5 minutes"); err == nil || !strings.Contains(err.Error(), "latest confirmation is 2") {
		t.Errorf("a decision within an old confirmation is refused: %v", err)
	}
	if err := resolveBy(t, id, "cache-ttl", "--by", "user", "--answer", "Decided within confirmation 2: 5 minutes"); err == nil || !strings.Contains(err.Error(), "--by manager") {
		t.Errorf("the coordinator's mark under --by user is refused: %v", err)
	}
	if err := resolveBy(t, id, "cache-ttl", "--by", "manager", "--answer", "The user's answer: 5 minutes"); err == nil || !strings.Contains(err.Error(), "--by user") {
		t.Errorf("the user's relayed answer under --by manager is refused: %v", err)
	}
	if _, err := state.HoldDecision(a, id, &state.DecisionEvent{Key: codeEditGoKey, Question: "Start?"}); err != nil {
		t.Fatal(err)
	}
	if err := resolveBy(t, id, codeEditGoKey, "--by", "user", "--answer", "Decided within confirmation 2: go"); err == nil || !strings.Contains(err.Error(), "cannot give: ask the user") {
		t.Errorf("the coordinator cannot give the go-ahead to write code: %v", err)
	}
	if err := resolveBy(t, id, "cache-ttl", "--by", "manager", "--answer", "**Decided within confirmation 2:** 5 minutes"); err != nil {
		t.Fatal(err)
	}
	if _, ans := decisionAnswer(t, a, id, "cache-ttl"); ans != "Resolved by the feature manager within feature "+fid+", confirmation 2: 5 minutes" {
		t.Errorf("the decision's mark is said once: %q", ans)
	}

	// The user's relayed confirmation keeps its mark, showing the relay.
	_ = os.WriteFile(filepath.Join(state.RecipeDir(a, id), "scope.md"), []byte("# Doc\n\nStatus: DRAFT\n\nx\n"), 0644)
	if err := confirm(id, "scope", "--by", "user", "--answer", "Scope confirmed by the user: yes, as written"); err != nil {
		t.Fatal(err)
	}
	ds, _ = state.LoadDecisions(a, id)
	if got := ds[len(ds)-1].Answer; got != "Scope confirmed by the user: yes, as written" {
		t.Errorf("the user's relayed words are recorded whole: %q", got)
	}

	// A recipe of no feature confirms with no --by, as before.
	plain, _ := executeRecipeCreate(a, "fix", "other", "", "", false)
	_ = os.WriteFile(filepath.Join(state.RecipeDir(a, plain), "intent.md"), []byte("# Intent\n\nStatus: DRAFT\n\nx\n"), 0644)
	if err := confirm(plain, "intent", "--answer", "yes"); err != nil {
		t.Errorf("a recipe of no feature needs no --by: %v", err)
	}
	if def := recipeConfirmCmd.Flags().Lookup("by").DefValue; def != "" {
		t.Errorf("--by has no default: %q", def)
	}
}
