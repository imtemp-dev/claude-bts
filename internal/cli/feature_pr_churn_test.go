package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #159: the refusal names the uncommitted files and the way past them.
func TestFeaturePRRefusalListsTheUncommittedFiles(t *testing.T) {
	wt, fid, i1, gh, _ := completedItem(t)
	_ = os.WriteFile(filepath.Join(wt, "package-lock.json"), []byte("{}\n"), 0644)
	_, _, err := feature.OpenDraftPR(wt, fid, i1)
	if err == nil || !strings.Contains(err.Error(), "package-lock.json") || !strings.Contains(err.Error(), "--leave-uncommitted") {
		t.Fatalf("the refusal must name the file and the flag: %v", err)
	}
	if len(gh.created) != 0 {
		t.Fatalf("no draft must open: %v", gh.created)
	}
}

// bts #159: --leave-uncommitted opens the draft with files the item did
// not commit left as they are, and records them.
func TestFeaturePRLeavesUncommittedFilesWhenAsked(t *testing.T) {
	wt, fid, i1, gh, dir := completedItem(t)
	_ = os.WriteFile(filepath.Join(wt, "package-lock.json"), []byte("{}\n"), 0644)
	pr, created, err := feature.OpenDraftPRWith(wt, fid, i1, feature.PROptions{LeaveUncommitted: true})
	if err != nil || !created {
		t.Fatalf("the draft must open: %+v %v %v", pr, created, err)
	}
	if len(gh.created) != 1 {
		t.Fatalf("gh pr create: %v", gh.created)
	}
	if _, err := os.Stat(filepath.Join(wt, "package-lock.json")); err != nil {
		t.Fatalf("the file is left in the worktree: %v", err)
	}
	var rec feature.PRRecord
	if err := state.ReadJSON(filepath.Join(dir, feature.ItemsDir, i1, "a1", feature.PRFile), &rec); err != nil ||
		len(rec.LeftUncommitted) != 1 || rec.LeftUncommitted[0] != "package-lock.json" {
		t.Fatalf("the left files must be recorded: %+v %v", rec, err)
	}
}

// bts #159: the flag does not cover a change to a file the item committed,
// which is most likely the item's own unfinished work.
func TestFeaturePRLeaveUncommittedRefusesTheItemsOwnFiles(t *testing.T) {
	wt, fid, i1, gh, _ := completedItem(t)
	_ = os.WriteFile(filepath.Join(wt, "door.txt"), []byte("door, more\n"), 0644)
	_, _, err := feature.OpenDraftPRWith(wt, fid, i1, feature.PROptions{LeaveUncommitted: true})
	if err == nil || !strings.Contains(err.Error(), "door.txt") || !strings.Contains(err.Error(), "committed") {
		t.Fatalf("the item's own file must refuse: %v", err)
	}
	if len(gh.created) != 0 {
		t.Fatalf("no draft must open: %v", gh.created)
	}
}

// bts #159: the files a template update writes outside .bts/ and .claude/
// are bts's, not the item's.
func TestFeaturePRIgnoresTemplateChurn(t *testing.T) {
	wt, fid, i1, _, _ := completedItem(t)
	_ = os.MkdirAll(filepath.Join(wt, ".vscode"), 0755)
	_ = os.WriteFile(filepath.Join(wt, ".vscode", "markdown.code-snippets"), []byte("{}\n"), 0644)
	_ = os.MkdirAll(filepath.Join(wt, ".claude", "skills", "bts-x"), 0755)
	_ = os.WriteFile(filepath.Join(wt, ".claude", "skills", "bts-x", "SKILL.md"), []byte("x\n"), 0644)
	if _, created, err := feature.OpenDraftPR(wt, fid, i1); err != nil || !created {
		t.Fatalf("template churn must not block the draft: %v %v", created, err)
	}
}

// bts #159: restack names the tracked changes git rebase refuses on, bts's
// own included, instead of reporting a conflict.
func TestRestackNamesTheChangesTheRebaseRefusesOn(t *testing.T) {
	s := stackedPair(t)
	s.mergeDoor(t)
	_ = os.MkdirAll(filepath.Join(s.wb, ".claude"), 0755)
	_ = os.WriteFile(filepath.Join(s.wb, ".claude", "tracked.md"), []byte("a\n"), 0644)
	gitT(t, s.wb, "add", "-f", ".claude/tracked.md")
	gitT(t, s.wb, "commit", "-q", "-m", "tracked claude file")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(s.wb, ".claude", "tracked.md"), []byte("b\n"), 0644)
	_, err := feature.Restack(s.wb, s.fid, s.i2)
	if err == nil || !strings.Contains(err.Error(), ".claude/tracked.md") || strings.Contains(err.Error(), "conflict") {
		t.Fatalf("restack must name the change, not report a conflict: %v", err)
	}
}

// bts #159: after a restack, a file only the base branch changed is not the
// item's, so --leave-uncommitted leaves it.
func TestFeaturePRLeavesABaseFileAfterARestack(t *testing.T) {
	s := stackedPair(t)
	gitT(t, s.main, "checkout", "-q", "master")
	commitFile(t, s.main, "package-lock.json", "{\"v\":1}\n")
	gitT(t, s.main, "push", "-q", "origin", "master")
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	commitFile(t, s.wb, "turn-w.txt", "w\n")
	_ = os.WriteFile(filepath.Join(s.wb, "package-lock.json"), []byte("{\"v\":2}\n"), 0644)
	pr, _, err := feature.OpenDraftPRWith(s.wb, s.fid, s.i2, feature.PROptions{LeaveUncommitted: true})
	if err != nil || len(pr.LeftUncommitted) != 1 || pr.LeftUncommitted[0] != "package-lock.json" {
		t.Fatalf("a file only master changed must be left: %+v %v", pr, err)
	}
}

// bts #159: a fix-forward after a restack still guards the earlier
// attempt's files.
func TestFeaturePRLeaveUncommittedGuardsEveryAttemptsFiles(t *testing.T) {
	s := stackedPair(t)
	s.mergeDoor(t)
	if _, err := feature.Restack(s.wb, s.fid, s.i2); err != nil {
		t.Fatalf("restack: %v", err)
	}
	idFix, err := createFeatureRecipe(s.wb, s.fid, s.i2, "fix", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	complete(t, s.wb, idFix)
	_ = os.WriteFile(filepath.Join(s.wb, "turn-x.txt"), []byte("x, unfinished\n"), 0644)
	if _, _, err := feature.OpenDraftPRWith(s.wb, s.fid, s.i2, feature.PROptions{LeaveUncommitted: true}); err == nil || !strings.Contains(err.Error(), "turn-x.txt") {
		t.Fatalf("a1's file must refuse: %v", err)
	}
}

// bts #159: a name git quotes (non-ASCII) is still matched against the
// item's files.
func TestFeaturePRLeaveUncommittedMatchesQuotedNames(t *testing.T) {
	wt, fid, i1, _, _ := completedItem(t)
	name := "café.txt"
	commitFile(t, wt, name, "1\n")
	_ = os.WriteFile(filepath.Join(wt, name), []byte("2\n"), 0644)
	if _, _, err := feature.OpenDraftPRWith(wt, fid, i1, feature.PROptions{LeaveUncommitted: true}); err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("the item's own file must refuse, named as it is: %v", err)
	}
}
