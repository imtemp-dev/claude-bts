package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #279: a fix outside a feature could not --amends a completed item's
// recipe, and the refusal named one route, for one item, which can be a
// dead end; doctor advised the very command create refused.  While the
// feature is open the refusal names the route for one item and for
// several; once it is closed, --amends is taken.

func TestAmends_OpenFeatureNamesBothRoutes(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	fid, _, items := confirmedFeature(t, a, []string{"Door"}, nil)
	id, _ := createFeatureRecipe(a, fid, items[0], "", "")
	complete(t, a, id)

	_, err := executeRecipeCreate(a, "fix", "patch", id, "", false)
	if err == nil {
		t.Fatal("--amends of an open feature's item is refused")
	}
	for _, want := range []string{"which is open", "bts recipe create --feature " + fid + " --item " + items[0] + " --type fix", "bts feature item add " + fid + " --type fix", "--depends-on", "Nothing was created"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal names %q: %v", want, err)
		}
	}
	// Doctor, on a file the item's wireframe created that is gone, never
	// advises the command create refuses.
	wf := "## File Structure\n\n| Path | Action | Purpose |\n|---|---|---|\n| src/gone.ts | create | x |\n"
	if err := os.WriteFile(filepath.Join(state.RecipeDir(a, id), "wireframe.md"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}
	drift := func() string {
		var fixes []string
		for _, is := range checkCompleteDrift(a, id) {
			fixes = append(fixes, is.fix)
		}
		return strings.Join(fixes, "\n")
	}
	if got := drift(); strings.Contains(got, "--amends "+id) || !strings.Contains(got, "bts feature item add") {
		t.Errorf("doctor never advises the command create refuses: %q", got)
	}

	// An unreadable feature may be open: refused, not taken.
	dir, err := feature.Find(fid)
	if err != nil {
		t.Fatal(err)
	}
	ff := filepath.Join(dir, feature.FeatureFile)
	good, _ := os.ReadFile(ff)
	_ = os.WriteFile(ff, []byte("{"), 0644)
	if _, err := executeRecipeCreate(a, "fix", "patch", id, "", false); err == nil || !strings.Contains(err.Error(), "to see whether it is open") {
		t.Errorf("an unreadable feature refuses --amends: %v", err)
	}
	_ = os.WriteFile(ff, good, 0644)

	// Closed when every item is done: no manager or store is left to see
	// an attempt.
	if err := feature.Close(dir, "done", "all shipped"); err != nil {
		t.Fatal(err)
	}
	if got := drift(); !strings.Contains(got, "--amends "+id) {
		t.Errorf("doctor advises --amends once the feature is closed: %q", got)
	}
	fix, err := executeRecipeCreate(a, "fix", "patch", id, "", false)
	if err != nil {
		t.Fatalf("--amends of a closed feature's item is taken: %v", err)
	}
	if r, _ := state.LoadRecipeState(a, fix); r.Amends != id || r.Feature != "" {
		t.Errorf("the fix records what it amends and stays outside the feature: %+v", r)
	}
}

// A feature not found on this machine leaves no manager here: --amends is
// taken, with a note.
func TestAmends_FeatureNotOnThisMachine(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, wts := featureRepo(t, 1)
	a := wts[0]
	fid, _, items := confirmedFeature(t, a, []string{"Door"}, nil)
	id, _ := createFeatureRecipe(a, fid, items[0], "", "")
	complete(t, a, id)
	dir, err := feature.Find(fid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	var fix string
	stderr := captureStderr(t, func() { fix, err = executeRecipeCreate(a, "fix", "patch", id, "", false) })
	if err != nil {
		t.Fatalf("--amends of an item whose feature is not here is taken: %v", err)
	}
	if r, _ := state.LoadRecipeState(a, fix); r.Amends != id || !strings.Contains(stderr, "not found on this machine") {
		t.Errorf("it records what it amends and says the feature was not found: %+v %q", r, stderr)
	}
}

// bts #280: --by manager on a standalone recipe said only that it was for
// a feature item's recipe, and a coordinator-marked answer without --by
// was told to use --by manager: each refusal pointed at the other.  The
// confirmation stays with the user, and both say how to record it.
func TestConfirm_StandaloneStaysWithTheUser(t *testing.T) {
	root := newModeProject(t)
	id, err := executeRecipeCreate(root, "fix", "a bug", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "fix-spec.md"), []byte("# Fix spec\n"), 0644)

	// Each refusal names the command, mark and hold that the same command
	// then accepts.
	_, err = confirmAnswer(root, id, "spec", "manager", "Spec confirmed within confirmation 1: ok")
	for _, want := range []string{"bound to no feature", "stays with the user", "bts recipe confirm " + id + " spec --answer", "\"Spec confirmed by the user:\"", "--key spec-confirm", "Nothing was recorded"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("confirm's refusal names %q: %v", want, err)
		}
	}
	_, err = resolveAnswer(root, id, "pick-lib", "manager", "Decided within confirmation 1: A")
	for _, want := range []string{"bound to no feature", "stays open", "bts recipe decision resolve " + id + " pick-lib --answer", "\"The user's answer:\"", "Nothing was recorded"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("resolve's refusal names %q: %v", want, err)
		}
	}
	if err != nil && (strings.Contains(err.Error(), "--via") || strings.Contains(err.Error(), "Spec confirmed")) {
		t.Errorf("resolve's refusal names nothing resolve refuses: %v", err)
	}
	for _, call := range []func() error{
		func() error {
			_, err := confirmAnswer(root, id, "spec", "", "Spec confirmed within confirmation 1: ok")
			return err
		},
		func() error {
			_, err := resolveAnswer(root, id, "pick-lib", "", "Decided within confirmation 1: A")
			return err
		},
	} {
		if err := call(); err == nil || strings.Contains(err.Error(), "record it with --by manager") || !strings.Contains(err.Error(), "ask the user") {
			t.Errorf("a coordinator's mark on a standalone recipe does not point at --by manager: %v", err)
		}
	}
	if got, err := resolveAnswer(root, id, "pick-lib", "", "The user's answer: A"); err != nil || got != "The user's answer: A" {
		t.Errorf("the user's answer relayed is still recorded: %q %v", got, err)
	}
	if got, err := confirmAnswer(root, id, "spec", "", "Spec confirmed by the user: yes, go"); err != nil || got != "Spec confirmed by the user: yes, go" {
		t.Errorf("the user's words relayed are still recorded: %q %v", got, err)
	}
}
