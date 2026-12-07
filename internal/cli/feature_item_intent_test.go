package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #45 and #92: `bts recipe create --feature --item` wrote no
// intent.md, so the brief's `bts recipe confirm <recipe> intent --by
// feature` failed on the missing file and every worker wrote one by hand.
// The item's recipe now starts with an intent.md made from the feature's
// confirmed intent and the item, which the confirm records as is.
func TestFeatureItemRecipeStartsWithItsIntent(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	repo, err := feature.RepoAt(a)
	if err != nil {
		t.Fatal(err)
	}
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "doors", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	intent := "# Intent: doors\n\nStatus: CONFIRMED\n\n## Problem\n\nDoors open for anyone.\n"
	if err := os.WriteFile(filepath.Join(dir, feature.IntentFile), []byte(intent), 0644); err != nil {
		t.Fatal(err)
	}
	title, build := "Lock the door", "build"
	item, err := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &build})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}

	id, err := createFeatureRecipe(a, f.ID, item, "", "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(state.RecipeDir(a, id), "intent.md"))
	if err != nil {
		t.Fatalf("recipe create for a feature item writes intent.md: %v", err)
	}
	doc := string(data)
	for _, want := range []string{
		"# Intent: Lock the door",
		item + ": Lock the door (build)",
		"Doors open for anyone.",
		"bts recipe confirm " + id + " intent --by feature",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("intent.md lacks %q:\n%s", want, doc)
		}
	}
	if got := state.DocStatus(doc); got != "EXPLORING" {
		t.Errorf("the item's intent is unconfirmed until the confirm records it, got status %q", got)
	}
	if strings.Count(doc, "Status:") != 1 {
		t.Errorf("only the item's own status line, not the feature's:\n%s", doc)
	}

	t.Chdir(a)
	t.Cleanup(func() { resetFlags(recipeConfirmCmd); rootCmd.SetArgs(nil) })
	resetFlags(recipeConfirmCmd) // an earlier test's flags stay set on the shared command
	rootCmd.SetArgs([]string{"recipe", "confirm", id, "intent", "--by", "feature"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("confirm intent --by feature right after create: %v", err)
	}
	data, _ = os.ReadFile(filepath.Join(state.RecipeDir(a, id), "intent.md"))
	if state.DocStatus(string(data)) != "CONFIRMED" {
		t.Fatalf("intent.md reads CONFIRMED after the confirm:\n%s", data)
	}
}
