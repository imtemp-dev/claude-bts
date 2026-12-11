package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #279: a fix across three completed recipes could record only one
// with --amends.  --amends repeats: the first stays `amends` (a string, so
// an older binary still reads the recipe), the rest go to `amends_also`,
// and each target's records are answered once the fix completes.

func completedRecipe(t *testing.T, root, topic string) string {
	t.Helper()
	id, err := executeRecipeCreate(root, "fix", topic, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	complete(t, root, id)
	return id
}

func TestAmendsMany_RecordsEveryTarget(t *testing.T) {
	root := newModeProject(t)
	a, b, c := completedRecipe(t, root, "new card"), completedRecipe(t, root, "onboarding"), completedRecipe(t, root, "clip review")
	fix, err := executeRecipeCreateList(root, "fix", "navigation", []string{a, b, " " + c, b}, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, fix)
	if r.Amends != a || strings.Join(r.AmendsAlso, ",") != b+","+c || r.RefRecipe != a {
		t.Errorf("the first is amends, the rest amends_also, duplicates once, ref the first: %+v", r)
	}
	for _, target := range []string{a, b, c} {
		if !changelogHas(t, root, target, "amended by "+fix) {
			t.Errorf("%s's changelog says it is amended", target)
		}
	}
	// An explicit --ref wins.
	fix2, err := executeRecipeCreateList(root, "fix", "again", []string{a, b}, c, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(root, fix2); r.RefRecipe != c {
		t.Errorf("--ref wins: %q", r.RefRecipe)
	}

	// One target writes no amends_also; a recipe written before it reads
	// back as one target.
	one, _ := executeRecipeCreateList(root, "fix", "one", []string{a}, "", false, nil)
	data, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, one), "recipe.json"))
	if strings.Contains(string(data), "amends_also") {
		t.Errorf("one target writes no amends_also: %s", data)
	}
	var old state.RecipeState
	if err := json.Unmarshal([]byte(`{"id":"r-x","amends":"`+a+`"}`), &old); err != nil || strings.Join(old.AmendedRecipes(), ",") != a {
		t.Errorf("a recipe from before reads as one target: %v %v", old.AmendedRecipes(), err)
	}
}

// One target that does not qualify refuses the whole create: no recipe,
// no changelog line on the others.
func TestAmendsMany_AllOrNothing(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	root := wts[0]
	fid, _, items := confirmedFeature(t, root, []string{"Door"}, nil)
	item, _ := createFeatureRecipe(root, fid, items[0], "", "")
	complete(t, root, item)
	good := completedRecipe(t, root, "good")
	open, err := executeRecipeCreate(root, "fix", "open", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := state.ListRecipes(root)
	for _, c := range []struct {
		targets []string
		want    string
	}{
		{[]string{good, open}, "--amends " + open + ": it is in phase"},
		{[]string{good, "r-999-nope"}, "--amends r-999-nope: no such recipe"},
		{[]string{good, item}, "which is open"},
	} {
		if _, err := executeRecipeCreateList(root, "fix", "mixed", c.targets, "", false, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v is refused naming the bad target (%q): %v", c.targets, c.want, err)
		}
	}
	if after, _ := state.ListRecipes(root); len(after) != len(before) {
		t.Errorf("no recipe was created: %d before, %d after", len(before), len(after))
	}
	if changelogHas(t, root, good, "amended by") {
		t.Error("the good target gets no changelog line")
	}
}

// The #279 shape: three completed recipes (standalone here; a closed
// feature's items take --amends the same way, amends_standalone_test.go),
// one fix across them.  While it runs, each one's drift names it; once it
// completes with its tasks, each one's files are answered.
func TestAmendsMany_AnswersEachTargetsDrift(t *testing.T) {
	root := newModeProject(t)
	var targets []string
	for _, name := range []string{"card", "onboarding", "clip"} {
		id := completedRecipe(t, root, name)
		wf := "## File Structure\n\n| Path | Action | Purpose |\n|---|---|---|\n| src/" + name + ".ts | create | x |\n"
		_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(wf), 0644)
		targets = append(targets, id)
	}
	fix, err := executeRecipeCreateList(root, "fix", "navigation", targets, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range targets {
		if got := driftText(root, id); !strings.Contains(got, "being amended by "+fix) {
			t.Errorf("%s's drift names the fix in progress: %q", id, got)
		}
	}
	tasks := `{"recipe_id": "` + fix + `", "tasks": [{"id": "t1", "file": "src/card.ts"}, {"id": "t2", "file": "src/onboarding.ts"}, {"id": "t3", "file": "src/clip.ts"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "tasks.json"), []byte(tasks), 0644)
	complete(t, root, fix)
	for _, id := range targets {
		if got := driftText(root, id); got != "" {
			t.Errorf("%s's gone file is answered by the completed fix: %q", id, got)
		}
	}
}

func driftText(root, id string) string {
	var out []string
	for _, is := range checkCompleteDrift(root, id) {
		out = append(out, is.message)
	}
	return strings.Join(out, "\n")
}

// A target whose feature is not on this machine is taken with a note, but
// the note is not printed when another target refuses the create.
func TestAmendsMany_NoNoteBeforeARefusal(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	root := wts[0]
	fid, _, items := confirmedFeature(t, root, []string{"Door"}, nil)
	item, _ := createFeatureRecipe(root, fid, items[0], "", "")
	complete(t, root, item)
	dir, err := feature.Find(fid)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(dir)
	var stderr string
	stderr = captureStderr(t, func() {
		_, err = executeRecipeCreateList(root, "fix", "mixed", []string{item, "r-999-nope"}, "", false, nil)
	})
	if err == nil || strings.Contains(stderr, "not found on this machine") {
		t.Errorf("refused, with no note printed first: %v %q", err, stderr)
	}
	stderr = captureStderr(t, func() {
		_, err = executeRecipeCreateList(root, "fix", "fine", []string{item}, "", false, nil)
	})
	if err != nil || !strings.Contains(stderr, "not found on this machine") {
		t.Errorf("taken, with the note: %v %q", err, stderr)
	}
}

// Through cobra: --amends repeats, takes commas, and takes a list one per
// line; an item's recipe still refuses it.
func TestAmendsMany_Flag(t *testing.T) {
	root := newModeProject(t)
	a, b := completedRecipe(t, root, "one"), completedRecipe(t, root, "two")
	t.Chdir(root)
	t.Cleanup(func() { resetFlags(recipeCreateCmd); rootCmd.SetArgs(nil) })
	resetFlags(recipeCreateCmd)
	rootCmd.SetArgs([]string{"recipe", "create", "--feature", "f-001-x", "--item", "i1", "--amends", a})
	if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "drop --amends") {
		t.Errorf("an item's recipe refuses --amends: %v", err)
	}
	for _, args := range [][]string{{"--amends", a, "--amends", b}, {"--amends", a + "," + b}, {"--amends", a + "\n" + b + "\n"}} {
		t.Cleanup(func() { resetFlags(recipeCreateCmd); rootCmd.SetArgs(nil) })
		resetFlags(recipeCreateCmd)
		rootCmd.SetArgs(append([]string{"recipe", "create", "--type", "fix", "--topic", "both"}, args...))
		out := captureStdout(t, func() {
			if err := rootCmd.Execute(); err != nil {
				t.Fatal(err)
			}
		})
		id := strings.TrimSpace(out)
		if r, _ := state.LoadRecipeState(root, id); strings.Join(r.AmendedRecipes(), ",") != a+","+b {
			t.Errorf("%v records both: %+v", args, r)
		}
	}
}
