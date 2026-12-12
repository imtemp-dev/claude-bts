package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #313: what a recipe changed since its start, while it runs and at
// FIX DONE, for doctor and for lane 1's #235.

// startRepoAt makes a repository, with the bts root at sub inside it ("" for
// the top), commits base files, leaves someone else's work behind (an
// untracked file, a staged change, a staged new file), and starts a recipe.
func startRepoAt(t *testing.T, sub string) (top, root string, r *RecipeState) {
	t.Helper()
	top = thRepo(t)
	root = filepath.Join(top, sub)
	for _, f := range []string{"src/a.go", "src/b.go", "src/gone.go", "src/old.go", "src/staged.go"} {
		thWrite(t, root, f, f+"\n")
	}
	thWrite(t, top, "outside.go", "outside the bts root\n")
	thWrite(t, root, ".gitignore", "build/\n")
	thGit(t, top, "add", "-A")
	thGit(t, top, "commit", "-q", "-m", "base")
	thWrite(t, root, "src/dirty.go", "someone else's\n") // untracked
	thWrite(t, root, "src/staged.go", "someone else's staged change\n")
	thWrite(t, root, "src/staged_new.go", "someone else's staged file\n")
	thGit(t, top, "add", "-A")
	r = &RecipeState{ID: "r-001-x", Type: "fix", Phase: "implement"}
	if err := StampRecipeStart(root, r); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(RecipeDir(root, r.ID), 0755); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	return top, root, r
}

func paths(cs []FileChange) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return strings.Join(out, ",")
}

func changed(t *testing.T, root, id string) []FileChange {
	t.Helper()
	_, got, err := ChangedSinceStart(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestChangedSinceStart(t *testing.T) {
	for _, sub := range []string{"", "app"} {
		top, root, r := startRepoAt(t, sub)
		for _, p := range []string{"src/dirty.go", "src/staged.go", "src/staged_new.go"} {
			if r.StartDirty[p] == "" {
				t.Errorf("%q: %s, someone else's at the start, is recorded as dirty then: %v", sub, p, r.StartDirty)
			}
		}
		if got := changed(t, root, r.ID); len(got) != 0 {
			t.Errorf("%q: nothing the recipe did: %s", sub, paths(got))
		}
		thWrite(t, root, "src/a.go", "a2\n") // committed
		thGit(t, top, "commit", "-qam", "fix a")
		thWrite(t, root, "src/b.go", "b2\n") // unstaged
		thGit(t, top, "rm", "-q", filepath.Join(sub, "src/gone.go"))
		thGit(t, top, "mv", filepath.Join(sub, "src/old.go"), filepath.Join(sub, "src/new.go"))
		thWrite(t, root, "src/fresh.go", "fresh\n") // untracked
		thWrite(t, root, "build/out.bin", "x")      // ignored
		thWrite(t, root, ".bts/local/x", "x")       // tooling
		if sub != "" {
			thWrite(t, top, "outside.go", "edited\n") // outside the root
		}
		got := changed(t, root, r.ID)
		if p := paths(got); p != "src/a.go,src/b.go,src/fresh.go,src/gone.go,src/new.go,src/old.go" {
			t.Errorf("%q: committed, unstaged, deleted, both sides of a rename and untracked; not ignored, tooling, outside the root, or someone else's: %s", sub, p)
		}
		for _, c := range got {
			if c.Path == "src/gone.go" && c.After != "absent" || c.Path == "src/fresh.go" && c.Before != "absent" {
				t.Errorf("%q: a delete reads absent after, a new file absent before: %+v", sub, c)
			}
		}
		// An edit put back is no change; someone else's file the recipe
		// changes is, marked as dirty at the start.
		thWrite(t, root, "src/b.go", "src/b.go\n")
		thWrite(t, root, "src/dirty.go", "the fix's\n")
		got = changed(t, root, r.ID)
		if p := paths(got); strings.Contains(p, "src/b.go") || !strings.Contains(p, "src/dirty.go") {
			t.Errorf("%q: a reverted edit drops out, a dirty file the fix changed counts: %s", sub, p)
		}
		for _, c := range got {
			if c.Path == "src/dirty.go" && !c.DirtyAtStart || c.Path == "src/a.go" && c.DirtyAtStart {
				t.Errorf("%q: DirtyAtStart marks only a file dirty at the start: %+v", sub, c)
			}
		}
	}
}

// A directory or a symlink to one (a submodule's checkout) is not a file:
// it neither breaks the start nor the record.
func TestChangedSinceStart_NotAFile(t *testing.T) {
	_, root, r := startRepoAt(t, "")
	if err := os.MkdirAll(filepath.Join(root, "vendor", "lib"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "vendor"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/a.go", filepath.Join(root, "alias.go")); err != nil {
		t.Fatal(err)
	}
	if err := StampRecipeStart(root, r); err != nil {
		t.Fatalf("a symlink to a directory does not break the start: %v", err)
	}
	_ = SaveRecipeState(root, r)
	thWrite(t, root, "src/a.go", "a2\n")
	if p := paths(changed(t, root, r.ID)); p != "src/a.go" {
		t.Errorf("the file the recipe changed, not the links: %s", p)
	}
}

func TestChangedSinceStart_NoTrustedStart(t *testing.T) {
	top, root, r := startRepoAt(t, "")
	r.StartSHA = ""
	_ = SaveRecipeState(root, r)
	if _, _, err := ChangedSinceStart(root, r.ID); !errors.Is(err, ErrNoRecipeStart) {
		t.Errorf("no start: %v", err)
	}
	r.StartSHA = "0123456789abcdef0123456789abcdef01234567"
	_ = SaveRecipeState(root, r)
	if _, _, err := ChangedSinceStart(root, r.ID); !errors.Is(err, ErrRecipeStartMoved) {
		t.Errorf("a start not in HEAD's history: %v", err)
	}
	// A merge since the start brings others' work in.
	_ = StampRecipeStart(root, r)
	_ = SaveRecipeState(root, r)
	thGit(t, top, "commit", "-qm", "staged work")
	thGit(t, top, "switch", "-q", "-c", "other", "HEAD~1")
	thWrite(t, root, "src/theirs.go", "theirs\n")
	thGit(t, top, "add", "-A")
	thGit(t, top, "commit", "-qm", "theirs")
	thGit(t, top, "switch", "-q", "-")
	thGit(t, top, "merge", "-q", "--no-edit", "other")
	if _, _, err := ChangedSinceStart(root, r.ID); !errors.Is(err, ErrRecipeStartMoved) {
		t.Errorf("a merge since the start: %v", err)
	}
}

// A rebase onto a base that moved: without the move, the new base's file
// reads as the recipe's; MoveRecipeStart follows the fork.
func TestMoveRecipeStart(t *testing.T) {
	top, root, r := startRepoAt(t, "")
	thGit(t, top, "commit", "-qm", "staged work")
	r.StartSHA = ""
	_ = StampRecipeStart(root, r)
	_ = SaveRecipeState(root, r)
	base := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	thGit(t, top, "switch", "-q", "-c", "fix")
	thWrite(t, root, "src/a.go", "a2\n")
	thGit(t, top, "commit", "-qam", "fix a")
	thGit(t, top, "switch", "-q", "-")
	thWrite(t, root, "src/upstream.go", "up\n")
	thGit(t, top, "add", "-A")
	thGit(t, top, "commit", "-q", "-m", "upstream")
	newBase := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	thGit(t, top, "switch", "-q", "fix")
	thGit(t, top, "rebase", "-q", newBase)
	if !strings.Contains(paths(changed(t, root, r.ID)), "src/upstream.go") {
		t.Fatal("without the move the new base's file reads as the recipe's")
	}
	if err := MoveRecipeStart(root, r.ID, base, newBase); err != nil {
		t.Fatal(err)
	}
	if p := paths(changed(t, root, r.ID)); p != "src/a.go" {
		t.Errorf("after the move only the recipe's own file: %s", p)
	}
}

// At FIX DONE the record is kept; RecipeChanges reads it while the recipe
// is complete, and a live diff once it is reopened.
func TestRecordFixChanges(t *testing.T) {
	_, root, r := startRepoAt(t, "")
	thWrite(t, root, "src/a.go", "a2\n")
	if err := RecordFixChanges(root, r); err != nil {
		t.Fatal(err)
	}
	r.Phase = "complete"
	_ = SaveRecipeState(root, r)
	thWrite(t, root, "src/later.go", "later\n")
	got, err := RecipeChanges(root, r.ID)
	if err != nil || paths(got) != "src/a.go" {
		t.Errorf("the record, not later edits: %s %v", paths(got), err)
	}
	r.Phase = "test" // reopened
	_ = SaveRecipeState(root, r)
	if got, _ := RecipeChanges(root, r.ID); paths(got) != "src/a.go,src/later.go" {
		t.Errorf("a reopened recipe reads live: %s", paths(got))
	}
	// An empty record is still a record.
	_, root2, r2 := startRepoAt(t, "")
	_ = RecordFixChanges(root2, r2)
	if r2.ChangesRecordedAt == "" || len(r2.ChangedFiles) != 0 {
		t.Errorf("no change is recorded as none: %+v", r2)
	}
	data, _ := os.ReadFile(filepath.Join(RecipeDir(root, r.ID), "recipe.json"))
	if !strings.Contains(string(data), `"start_sha"`) {
		t.Errorf("recipe.json holds the start: %s", data)
	}
}

func runGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := gitOut(root, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
