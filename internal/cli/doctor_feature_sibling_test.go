package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #149: a later item of the same feature (i2) changed files of a
// completed item's recipe (r-010, the component kit) on purpose, and
// doctor reported r-010 as drifted and advised a fix recipe amending it.
// A sibling's record of what it changed, made at its completion, now
// answers for those files; listing them says nothing.

// kitFixture is r-010 (item i1 of feature f-001), complete, its tests run
// on src/layout.tsx and src/button.tsx as they are now.
func kitFixture(t *testing.T) (root string) {
	t.Helper()
	root = newModeProject(t)
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/layout.tsx", "layout v1\n")
	write("src/button.tsx", "button v1\n")
	r := &state.RecipeState{ID: "r-010", Type: "build", Phase: "implement", Feature: "f-001-kit", FeatureItem: "i1"}
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(root, "r-010")
	write(filepath.Join(".bts", "specs", "recipes", "r-010", "tasks.json"),
		`{"tasks":[{"id":"t1","file":"src/layout.tsx","action":"create","status":"done"},{"id":"t2","file":"src/button.tsx","action":"create","status":"done"}]}`)
	h, err := state.RecipeImplHash(root, "r-010")
	if err != nil || h == "" {
		t.Fatalf("impl hash: %q %v", h, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(`{"status":"pass","recorded_by":"bts","impl_hash":"`+h+`"}`), 0644)
	complete(t, root, "r-010")
	return root
}

// sibling is a recipe of item i2 (of feature feat) that completed after
// r-010, having changed rel to body; record says whether bts recorded the
// files it changed.
func sibling(t *testing.T, root, id, feat, rel, body string, record bool) {
	t.Helper()
	before, _, _ := state.FileState(root, rel)
	if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	after, _, _ := state.FileState(root, rel)
	s := &state.RecipeState{ID: id, Type: "build", Phase: "complete", Feature: feat, FeatureItem: "i2"}
	if record {
		s.ChangedFiles = []state.FileChange{{Path: rel, Before: before, After: after}}
		s.ChangesRecordedAt = time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	}
	if err := state.SaveRecipeState(root, s); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(`{"tasks":[{"id":"t1","file":"`+rel+`","action":"modify","status":"done"}]}`), 0644)
}

func driftIssues(root, id string) (warn, info string) {
	var w, i []string
	for _, is := range checkCompleteDrift(root, id) {
		if is.level == "info" {
			i = append(i, is.message)
		} else {
			w = append(w, is.message+" | fix: "+is.fix)
		}
	}
	return strings.Join(w, "\n"), strings.Join(i, "\n")
}

func TestCompleteDrift_ALaterItemsRecordAnswersForTheFilesItChanged(t *testing.T) {
	root := kitFixture(t)
	sibling(t, root, "r-011", "f-1", "src/layout.tsx", "layout v2\n", true)
	warn, info := driftIssues(root, "r-010")
	if warn != "" {
		t.Fatalf("the change is r-011's, as its record says: no warning, got %q", warn)
	}
	if !strings.Contains(info, "r-011 (item i2): src/layout.tsx") {
		t.Errorf("doctor says which item changed it, got %q", info)
	}

	// Moved again after r-011's record: drift.
	_ = os.WriteFile(filepath.Join(root, "src", "layout.tsx"), []byte("layout v3\n"), 0644)
	if warn, _ := driftIssues(root, "r-010"); !strings.Contains(warn, "src/layout.tsx") {
		t.Errorf("a file that moved after the sibling's record is drift, got %q", warn)
	}
}

// A file the sibling did not change, changed too, is still drift.
func TestCompleteDrift_ALaterItemAnswersOnlyForItsOwnChange(t *testing.T) {
	root := kitFixture(t)
	sibling(t, root, "r-011", "f-001-kit", "src/layout.tsx", "layout v2\n", true)
	_ = os.WriteFile(filepath.Join(root, "src", "button.tsx"), []byte("button edited by hand\n"), 0644)
	if warn, _ := driftIssues(root, "r-010"); !strings.Contains(warn, "changed after") {
		t.Errorf("button.tsx moved outside r-011's change: drift, got %q", warn)
	}
}

// A sibling that recorded nothing answers for nothing, and is named.
func TestCompleteDrift_ALaterItemWithNoRecordIsNamedNotTrusted(t *testing.T) {
	root := kitFixture(t)
	sibling(t, root, "r-011", "f-001-kit", "src/layout.tsx", "layout v2\n", false)
	warn, _ := driftIssues(root, "r-010")
	if !strings.Contains(warn, "changed after it completed") || !strings.Contains(warn, "r-011 (item i2)") || !strings.Contains(warn, "no record") {
		t.Errorf("the warning stays and names the unrecorded item, got %q", warn)
	}
}

// Another feature's recipe answers for nothing.
func TestCompleteDrift_AnotherFeaturesRecipeDoesNotAnswer(t *testing.T) {
	root := kitFixture(t)
	sibling(t, root, "r-011", "f-002-other", "src/layout.tsx", "layout v2\n", true)
	if warn, _ := driftIssues(root, "r-010"); !strings.Contains(warn, "changed after it completed") {
		t.Errorf("another feature's change is drift here, got %q", warn)
	}
}
