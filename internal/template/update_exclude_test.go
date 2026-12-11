package template

import (
	"os"
	"path/filepath"
	"testing"
)

// bts #159: an update in a repository set up with `bts init --exclude`
// writes none of the files that mode leaves out (a .vscode/ file at the
// root of a product repository showed as untracked and blocked feature pr).
func TestUpdate_InExcludeModeLeavesOutWhatInitLeftOut(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	if _, err := EnsureExclude(repo); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(repo, "v-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".vscode", "markdown.code-snippets")); !os.IsNotExist(err) {
		t.Fatalf("an exclude-mode update must not write .vscode/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".claude", "skills", "bts-implement", "SKILL.md")); err != nil {
		t.Fatalf("the update still deploys the skills: %v", err)
	}
}

// bts #159: without exclude mode the update still writes it.
func TestUpdate_OutsideExcludeModeWritesTheSnippets(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	if _, err := Update(repo, "v-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".vscode", "markdown.code-snippets")); err != nil {
		t.Fatalf("a regular update writes the snippets: %v", err)
	}
}

// bts #159: the files an update force-writes outside .bts/ and .claude/
// are the ones feature pr does not count as the item's uncommitted work;
// user-owned ones (.mcp.json, .gitignore) are not among them.
func TestForceWrittenOutsideBTSAndClaude(t *testing.T) {
	got := ForceWrittenOutside()
	want := map[string]bool{".vscode/markdown.code-snippets": true}
	if len(got) != len(want) {
		t.Fatalf("ForceWrittenOutside() = %v", got)
	}
	for _, p := range got {
		if !want[p] {
			t.Fatalf("ForceWrittenOutside() = %v", got)
		}
	}
}
