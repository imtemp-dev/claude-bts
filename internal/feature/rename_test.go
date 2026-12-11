package feature

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #135: a feature's id took its slug from the title, with no way to
// choose it or to fix it afterwards.  create takes --slug, and a draft can
// be renamed while nothing outside the store has its id yet.

func TestCreate_SlugNamesTheFeature(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	_, f, _, err := Create(CreateOptions{Title: "A long title nobody wants", Slug: "ask", Repo: &Repo{Key: "github.com/org/app"}})
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != "f-001-ask" {
		t.Fatalf("id = %q, want f-001-ask", f.ID)
	}
	for _, bad := range []string{"Ask", "two words", "ask_all", "-ask", "ask--all", "a-slug-far-longer-than-twenty"} {
		if _, _, _, err := Create(CreateOptions{Title: "x", Slug: bad, Repo: &Repo{Key: "github.com/org/app"}}); err == nil {
			t.Errorf("slug %q must be refused", bad)
		}
	}
	// A refused slug takes no number.
	_, g, _, err := Create(CreateOptions{Title: "Next", Repo: &Repo{Key: "github.com/org/app"}})
	if err != nil || g.ID != "f-002-next" {
		t.Fatalf("next feature: %+v %v", g, err)
	}
}

func TestRename_DraftMovesItsDirectory(t *testing.T) {
	dir, f := newFeature(t)
	if _, err := AddItem(dir, ItemSpec{Title: ptr("screens"), Type: ptr("build")}); err != nil {
		t.Fatal(err)
	}
	before, _ := Load(dir)
	newDir, g, err := Rename(dir, "ask")
	if err != nil {
		t.Fatal(err)
	}
	if g.ID != "f-001-ask" || filepath.Base(newDir) != "f-001-ask" || filepath.Dir(newDir) != filepath.Dir(dir) {
		t.Fatalf("renamed to %q in %q, want f-001-ask beside %q", g.ID, newDir, dir)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the old directory must be gone: %v", err)
	}
	for _, id := range []string{"f-001", "f-001-ask", f.ID} {
		if got, err := Find(id); err != nil || got != newDir {
			t.Errorf("Find(%q) = %q, %v; want %q", id, got, err, newDir)
		}
	}
	h, err := Load(newDir)
	if err != nil || h.ID != "f-001-ask" || h.Rev != before.Rev+1 || h.Item("i1") == nil {
		t.Fatalf("feature.json after the rename: %+v %v", h, err)
	}
	log, _ := os.ReadFile(filepath.Join(newDir, ChangelogFile))
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, `"action":"rename"`) || !strings.Contains(last, f.ID+" → f-001-ask") {
		t.Fatalf("the changelog must log the rename: %s", last)
	}
	// It can still change under its lock.
	if err := SetSetup(newDir, "make deps"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Rename(newDir, "ask"); err != nil {
		t.Fatalf("the same slug again is no change, not an error: %v", err)
	}
}

func TestRename_RefusedOnceTheIdIsOutside(t *testing.T) {
	for name, set := range map[string]func(f *Feature){
		"confirmed": func(f *Feature) { f.Confirmations = []Confirmation{{N: 1}} },
		"closed":    func(f *Feature) { f.Closed = &Decision{} },
		"multica":   func(f *Feature) { f.Multica = &MulticaLink{} },
		"orca":      func(f *Feature) { f.Orca = &OrcaLink{} },
	} {
		t.Run(name, func(t *testing.T) {
			dir, f := newFeature(t)
			if _, err := Mutate(dir, "test", func(f *Feature) (string, error) { set(f); return "", nil }); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Rename(dir, "ask"); err == nil {
				t.Fatal("must be refused")
			}
			if g, err := Load(dir); err != nil || g.ID != f.ID {
				t.Fatalf("a refused rename leaves the feature: %+v %v", g, err)
			}
		})
	}
}

func TestRename_RefusedWhileAnotherFeatureWaitsForIt(t *testing.T) {
	a, b, fa, _ := twoFeatures(t)
	if err := EditItem(b, "i2", ItemSpec{DependsOn: &[]string{fa.ID + "/i1"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Rename(a, "ask"); err == nil || !strings.Contains(err.Error(), "f-002") {
		t.Fatalf("a feature another one waits for keeps its id, naming the waiter: %v", err)
	}
	// The waiting feature names the other by its id, so it can move.
	if _, g, err := Rename(b, "video"); err != nil || g.ID != "f-002-video" {
		t.Fatalf("the waiter itself can be renamed: %+v %v", g, err)
	}
}

func TestRename_RefusesABadSlugAndATakenPath(t *testing.T) {
	dir, f := newFeature(t)
	if _, _, err := Rename(dir, "Two Words"); err == nil {
		t.Fatal("a bad slug must be refused")
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(dir), "f-001-taken"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Rename(dir, "taken"); err == nil {
		t.Fatal("a path already there must be refused")
	}
	if got, err := Find("f-001"); err != nil || got != dir {
		t.Fatalf("a refused rename leaves the store: %q %v (%s)", got, err, f.ID)
	}
}
