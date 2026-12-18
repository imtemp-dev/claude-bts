package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #321: a fresh worktree with bts git-excluded has no .bts/ until
// `bts init`.  The walk went on up to ~/.bts, bts's own user store, and
// `bts recipe create` made the recipe there and claimed the feature item
// for the home directory.

// A worktree (its .git is a file) under a directory holding .bts/ does not
// resolve to that directory: the walk stops at the repository's top level
// and says to run bts init there.
func TestFindRoot_StopsAtTheRepositorysTopLevel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	if err := os.MkdirAll(filepath.Join(parent, ".bts", "features"), 0755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(parent, "work", "wt")
	sub := filepath.Join(wt, "src")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere/.git/worktrees/wt\n"), 0644); err != nil {
		t.Fatal(err)
	}
	root, err := FindRoot(sub)
	if err == nil {
		t.Fatalf("a worktree with no .bts/ resolved to %s", root)
	}
	if !strings.Contains(err.Error(), "bts init") || !strings.Contains(err.Error(), wt) {
		t.Errorf("the error names the top level and bts init: %v", err)
	}

	// Initialised, it resolves to itself.
	if err := os.MkdirAll(filepath.Join(wt, ".bts"), 0755); err != nil {
		t.Fatal(err)
	}
	if root, err := FindRoot(sub); err != nil || root != wt {
		t.Errorf("an initialised worktree resolves to itself: %s %v", root, err)
	}
}

// Outside any repository, the walk never takes the home directory's .bts/
// (the user store) for a project.
func TestFindRoot_NeverTheHomeStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".bts", "pages"), 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "scratch", "x")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if root, err := FindRoot(dir); err == nil {
		t.Fatalf("a directory under home resolved to the user store at %s", root)
	}
	if root, err := FindRoot(home); err == nil {
		t.Fatalf("the home directory resolved to its own user store at %s", root)
	}
}
