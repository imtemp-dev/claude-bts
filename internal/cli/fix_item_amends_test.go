package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #311: while a feature is open, a fix across its done items is a fix
// item depending on them (#307), and its recipe recorded no amended
// recipes, so their drift stayed unanswered.  A fix item's recipe now
// records its depends_on items' done recipes.

// fixItemFeature: done items i1 and i2 in worktree a, and a fix item i3
// depending on both, confirmed.
func fixItemFeature(t *testing.T) (a, b, fid, dir string, items []string, done []string) {
	t.Helper()
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 2)
	a, b = wts[0], wts[1]
	fid, dir, items = confirmedFeature(t, a, []string{"Card", "List"}, nil)
	for _, it := range items {
		id, err := createFeatureRecipe(a, fid, it, "", "")
		if err != nil {
			t.Fatal(err)
		}
		complete(t, a, id)
		done = append(done, id)
	}
	title, fix := "Fix card and list", "fix"
	deps := []string{items[0], items[1]}
	i3, err := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &fix, DependsOn: &deps})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "yes, add the fix item"); err != nil {
		t.Fatal(err)
	}
	return a, b, fid, dir, append(items, i3), done
}

func TestFixItem_RecordsItsDependencies(t *testing.T) {
	a, b, fid, _, items, done := fixItemFeature(t)

	// In another worktree, where the done recipes are not: recorded anyway.
	id, err := createFeatureRecipe(b, fid, items[2], "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(b, id)
	if got := strings.Join(r.AmendedRecipes(), ","); got != done[0]+","+done[1] {
		t.Errorf("the fix item's recipe records both done recipes, in depends_on order: %q", got)
	}
	if r.RefRecipe != "" {
		t.Errorf("nothing is restored or referenced: %q", r.RefRecipe)
	}
	if _, err := state.LoadRecipeState(b, done[0]); err == nil {
		t.Error("the done recipes are not restored into the fix's worktree")
	}
	if _, err := state.LoadRecipeState(a, id); err == nil {
		t.Error("the fix's recipe is in its own worktree only")
	}
}

// In the worktree that holds the done recipes, their changelogs say they
// are amended, and doctor names the fix in progress.
func TestFixItem_InTheWorktreeOfItsDependencies(t *testing.T) {
	a, _, fid, _, items, done := fixItemFeature(t)
	id, err := createFeatureRecipe(a, fid, items[2], "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range done {
		if !changelogHas(t, a, d, "amended by "+id) {
			t.Errorf("%s's changelog says it is amended by %s", d, id)
		}
		if got := amendmentsOfFull(a, d).inProgress; strings.Join(got, ",") != id {
			t.Errorf("doctor sees %s as amended by %s in progress: %v", d, id, got)
		}
	}
}

// A build item that depends on others records nothing; neither does a fix
// item whose dependency was never done.
func TestFixItem_OnlyFixItemsAndDoneDependencies(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	fid, dir, items := confirmedFeature(t, a, []string{"Card", "List"}, map[int][]int{1: {0}})
	id1, _ := createFeatureRecipe(a, fid, items[0], "", "")
	complete(t, a, id1)
	id2, err := createFeatureRecipe(a, fid, items[1], "", "")
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(a, id2); len(r.AmendedRecipes()) != 0 {
		t.Errorf("a build item records no amended recipes: %v", r.AmendedRecipes())
	}
	complete(t, a, id2)

	// A fix item depending on i1 and on a skipped item never done.
	title, build, fix := "Unused", "build", "fix"
	i3, _ := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &build})
	if _, err := feature.Confirm(dir, "add it"); err != nil {
		t.Fatal(err)
	}
	if err := feature.DecideItem(dir, i3, "skip", "not needed"); err != nil {
		t.Fatal(err)
	}
	ftitle := "Fix card"
	deps := []string{items[0], i3}
	i4, err := feature.AddItem(dir, feature.ItemSpec{Title: &ftitle, Type: &fix, DependsOn: &deps})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "add the fix"); err != nil {
		t.Fatal(err)
	}
	id4, err := createFeatureRecipe(a, fid, i4, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := state.LoadRecipeState(a, id4); strings.Join(r.AmendedRecipes(), ",") != id1 {
		t.Errorf("only the done dependency is recorded: %v", r.AmendedRecipes())
	}
}

// A fix-forward on a done fix item records its own target first, then the
// fix item's dependencies; its own target's changelog says so once.
func TestFixItem_FixForwardOnAFixItem(t *testing.T) {
	a, _, fid, _, items, done := fixItemFeature(t)
	f1, err := createFeatureRecipe(a, fid, items[2], "", "")
	if err != nil {
		t.Fatal(err)
	}
	complete(t, a, f1)
	ff, err := createFeatureRecipe(a, fid, items[2], "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(a, ff)
	if got, want := strings.Join(r.AmendedRecipes(), ","), f1+","+done[0]+","+done[1]; got != want {
		t.Errorf("its own target first, then the dependencies: %q, want %q", got, want)
	}
	if r.RefRecipe != f1 {
		t.Errorf("it reads its own target: %q", r.RefRecipe)
	}
	data, _ := os.ReadFile(filepath.Join(state.RecipeDir(a, f1), "changelog.jsonl"))
	if n := strings.Count(string(data), "amended by "+ff); n != 1 {
		t.Errorf("its own target's changelog says so once: %d", n)
	}
}

// Every done attempt of a dependency is recorded (a build and its done
// fix-forward), in depends_on order, each item's oldest first.
func TestFixItem_SeveralDoneAttempts(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 2)
	a, b := wts[0], wts[1]
	fid, dir, items := confirmedFeature(t, a, []string{"Card", "List"}, nil)
	c1, _ := createFeatureRecipe(a, fid, items[0], "", "")
	complete(t, a, c1)
	l1, _ := createFeatureRecipe(a, fid, items[1], "", "")
	complete(t, a, l1)
	c2, err := createFeatureRecipe(a, fid, items[0], "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	complete(t, a, c2)
	title, fix := "Fix both", "fix"
	deps := []string{items[1], items[0]} // List first
	i3, err := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &fix, DependsOn: &deps})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "add the fix"); err != nil {
		t.Fatal(err)
	}
	f, err := createFeatureRecipe(b, fid, i3, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(b, f)
	if got, want := strings.Join(r.AmendedRecipes(), ","), l1+","+c1+","+c2; got != want {
		t.Errorf("every done attempt, in depends_on order: %q, want %q", got, want)
	}
}

// A worktree that holds another recipe under a dependency's id leaves that
// id out, with a note, and does not touch the other recipe's changelog.
func TestFixItem_IdCollision(t *testing.T) {
	_, b, fid, _, items, done := fixItemFeature(t)
	other, err := executeRecipeCreate(b, "build", "Card", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if other != done[0] {
		t.Fatalf("the fixture needs the same id: %s vs %s", other, done[0])
	}
	complete(t, b, other)
	var f string
	stderr := captureStderr(t, func() { f, err = createFeatureRecipe(b, fid, items[2], "", "") })
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(b, f)
	if got := strings.Join(r.AmendedRecipes(), ","); got != done[1] || !strings.Contains(stderr, "is another recipe than item") {
		t.Errorf("the colliding id is left out with a note: %q %q", got, stderr)
	}
	if changelogHas(t, b, other, "amended by") {
		t.Error("the other recipe's changelog is not touched")
	}
}

// A fix of a fix answers the first fix's target too: doctor follows amends
// through the chain (bts #311).
func TestFixChanges_AChainAnswersTheTarget(t *testing.T) {
	root, target, fix := fixProject(t)
	writeGraphFile(t, root, "src/card.ts", "v2 (fix 1)\n")
	completeFix(t, root, fix)
	fix2, err := executeRecipeCreate(root, "fix", "card bug again", fix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "src/card.ts", "v3 (fix 2)\n")
	if got := driftText(root, target); !strings.Contains(got, "being amended by "+fix2) {
		t.Errorf("while the fix of the fix runs, the target names it: %q", got)
	}
	completeFix(t, root, fix2)
	if got := driftText(root, target); got != "" {
		t.Errorf("the chain answers the target's file: %q", got)
	}
}
