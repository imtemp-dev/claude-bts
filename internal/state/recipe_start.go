package state

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A recipe's start and the files it changed since (bts #313).  A fix
// recipe writes no tasks.json, so nothing said which files it changed:
// doctor could not answer an amended recipe's drift from it, and the fix's
// own fingerprint was the whole tree.  The start is stamped when the recipe
// is created; the change is computed live while the recipe runs
// (ChangedSinceStart) and recorded at FIX DONE (RecordFixChanges), and
// RecipeChanges reads whichever applies.  Paths are relative to the bts
// root, which may be a subdirectory of the repository.

// FileChange is one file a recipe changed: its state at the recipe's start
// and now, in FileState's form ("absent" for no file).  DirtyAtStart: the
// file already differed from the start commit then, so git cannot give its
// content at the start back, only its hash.
type FileChange struct {
	Path         string `json:"path"`
	Before       string `json:"before"`
	After        string `json:"after"`
	DirtyAtStart bool   `json:"dirty_at_start,omitempty"`
}

var (
	// ErrNoRecipeStart: the recipe has no recorded start (created before
	// bts recorded one, or outside a git repository, or before its first
	// commit).
	ErrNoRecipeStart = errors.New("the recipe has no recorded start")
	// ErrRecipeStartMoved: no diff from the recorded start can be trusted:
	// it is not in HEAD's history (a rebase bts did not record, a squash
	// merge, another clone), or a merge since it brought in others' work.
	ErrRecipeStartMoved = errors.New("the recipe's start is not where its work begins in this checkout")
)

// FileState is what a file is for these records: its content hash, a
// symlink's target, or "absent"; ok=false for what is not a file (a
// directory, a submodule's checkout).
func FileState(root, rel string) (state string, ok bool, err error) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	switch {
	case os.IsNotExist(err):
		return "absent", true, nil
	case err != nil:
		return "", false, err
	case info.Mode()&os.ModeSymlink != 0:
		target, rerr := os.Readlink(full)
		return "symlink:" + target, rerr == nil, rerr
	case !info.Mode().IsRegular():
		return "", false, nil
	}
	h, err := FileHashAt(root, rel)
	return h, err == nil, err
}

// StampRecipeStart records the recipe's start on r: HEAD, and the state of
// each file already differing from HEAD then (staged, unstaged, untracked),
// outside the tooling paths, so someone else's change is not read as the
// recipe's.  Outside a git repository, or before the first commit, it
// records none.
func StampRecipeStart(root string, r *RecipeState) error {
	head, err := gitOut(root, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil || head == "" {
		return nil
	}
	paths, err := differingFrom(root, head)
	if err != nil {
		return err
	}
	dirty := map[string]string{}
	for _, p := range paths {
		st, ok, serr := FileState(root, p)
		if serr != nil {
			return serr
		}
		if ok {
			dirty[p] = st
		}
	}
	r.StartSHA = head
	r.StartDirty = nil
	if len(dirty) > 0 {
		r.StartDirty = dirty
	}
	return nil
}

// differingFrom lists the paths under root whose working copy may differ
// from commit: tracked changes, staged or not, deletions, and untracked
// files git does not ignore; not the tooling paths.
func differingFrom(root, commit string) ([]string, error) {
	diff, err := gitOut(root, "diff", "--name-only", "--no-renames", "--relative", "-z", commit, "--", ".")
	if err != nil {
		return nil, err
	}
	untracked, err := gitOut(root, "ls-files", "-o", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.Split(diff+"\x00"+untracked, "\x00") {
		if p != "" && !IsToolingPath(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// ChangedSinceStart returns the recipe's start and, sorted, the files it
// changed since, computed now: committed, staged, unstaged, deleted and
// untracked files whose state differs from the start (a file already
// differing then is compared with its state then), outside the tooling
// paths and what git ignores.  It works while the recipe runs and at its
// completion.  It returns ErrNoRecipeStart or ErrRecipeStartMoved when no
// diff can be trusted.
func ChangedSinceStart(root, recipeID string) (start string, changes []FileChange, err error) {
	r, err := LoadRecipeState(root, recipeID)
	if err != nil {
		return "", nil, err
	}
	changes, err = changedSince(root, r)
	return r.StartSHA, changes, err
}

func changedSince(root string, r *RecipeState) ([]FileChange, error) {
	if r.StartSHA == "" {
		return nil, ErrNoRecipeStart
	}
	if exec.Command("git", "-C", root, "merge-base", "--is-ancestor", r.StartSHA, "HEAD").Run() != nil {
		return nil, ErrRecipeStartMoved
	}
	// A merge since the start brings others' work into the diff; a
	// fast-forward pull cannot be told apart and is not caught.
	if merges, _ := gitOut(root, "rev-list", "--merges", r.StartSHA+"..HEAD"); merges != "" {
		return nil, fmt.Errorf("%w: a merge since it brought in other work", ErrRecipeStartMoved)
	}
	paths, err := differingFrom(root, r.StartSHA)
	if err != nil {
		return nil, err
	}
	for p := range r.StartDirty {
		if !containsPath(paths, p) {
			paths = append(paths, p)
		}
	}
	// The state at the start of each path not dirty then, in one pass.
	var fromCommit []string
	for _, p := range paths {
		if _, dirty := r.StartDirty[p]; !dirty {
			fromCommit = append(fromCommit, p)
		}
	}
	atStart, err := statesAt(root, r.StartSHA, fromCommit)
	if err != nil {
		return nil, err
	}
	var out []FileChange
	for _, p := range paths {
		before, dirty := r.StartDirty[p]
		if !dirty {
			before = atStart[p]
		}
		after, ok, serr := FileState(root, p)
		if serr != nil {
			return nil, serr
		}
		if !ok || before == "" || before == after {
			continue // not a file (a submodule), or no change
		}
		out = append(out, FileChange{Path: p, Before: before, After: after, DirtyAtStart: dirty})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func containsPath(list []string, p string) bool {
	for _, q := range list {
		if q == p {
			return true
		}
	}
	return false
}

// statesAt is each path's state at commit, in FileState's form: "absent"
// when the commit has no such file, "" for what is not a file there (a
// submodule).  Paths are relative to root; one ls-tree and one cat-file
// pass read them all.
func statesAt(root, commit string, paths []string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range paths {
		out[p] = "absent"
	}
	type entry struct{ mode, blob string }
	entries := map[string]entry{}
	for i := 0; i < len(paths); i += 500 {
		chunk := paths[i:min(i+500, len(paths))]
		args := append([]string{"ls-tree", "-z", commit, "--"}, chunk...)
		ls, err := gitOut(root, args...)
		if err != nil {
			return nil, err
		}
		for _, rec := range strings.Split(ls, "\x00") {
			meta, path, ok := strings.Cut(rec, "\t")
			if !ok {
				continue
			}
			if f := strings.Fields(meta); len(f) == 3 {
				entries[path] = entry{mode: f[0], blob: f[2]}
			}
		}
	}
	var blobs []string
	var blobPaths []string
	for p, e := range entries {
		if _, want := out[p]; !want {
			continue
		}
		switch e.mode {
		case "100644", "100755", "120000":
			blobs = append(blobs, e.blob)
			blobPaths = append(blobPaths, p)
		default:
			out[p] = "" // a submodule, or a tree
		}
	}
	if len(blobs) == 0 {
		return out, nil
	}
	contents, err := catBlobs(root, blobs)
	if err != nil {
		return nil, err
	}
	for i, p := range blobPaths {
		if entries[p].mode == "120000" {
			out[p] = "symlink:" + string(contents[i])
		} else {
			out[p] = ContentHash(contents[i])
		}
	}
	return out, nil
}

// catBlobs reads blobs' contents in one `git cat-file --batch`.
func catBlobs(root string, blobs []string) ([][]byte, error) {
	cmd := exec.Command("git", "-C", root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(blobs, "\n") + "\n")
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	rd := bufio.NewReader(bytes.NewReader(raw))
	out := make([][]byte, 0, len(blobs))
	for range blobs {
		header, err := rd.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		f := strings.Fields(header)
		if len(f) != 3 {
			return nil, fmt.Errorf("git cat-file: %q", strings.TrimSpace(header))
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %q", strings.TrimSpace(header))
		}
		body := make([]byte, n+1) // the content and its newline
		if _, err := io.ReadFull(rd, body); err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		out = append(out, body[:n])
	}
	return out, nil
}

// RecipeChanges is the files the recipe changed: those recorded at its
// completion while it is complete, else ChangedSinceStart now.  Read a
// completed recipe from its record: a live diff would name later edits.
func RecipeChanges(root, recipeID string) ([]FileChange, error) {
	r, err := LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, err
	}
	if r.Phase == "complete" && r.ChangesRecordedAt != "" {
		return r.ChangedFiles, nil
	}
	return changedSince(root, r)
}

// RecordFixChanges records on r the files it changed since its start, for
// FIX DONE and IMPLEMENT DONE (bts #149), before r is saved.  With no start that can be trusted it
// records nothing and says why: the recipe completes as before.
func RecordFixChanges(root string, r *RecipeState) error {
	r.ChangedFiles, r.ChangesRecordedAt = nil, ""
	changes, err := changedSince(root, r)
	if err != nil {
		return err
	}
	r.ChangedFiles = changes
	r.ChangesRecordedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return nil
}

// MoveRecipeStart follows a rebase of the recipe's commits from oldFork to
// newFork: a start at oldFork, or below it, moves to newFork, so the diff
// from it does not take in what the new base brought.  A start inside the
// recipe's own commits is left, and reads as moved afterwards.  A recipe
// already complete keeps its record and its start.
func MoveRecipeStart(root, recipeID, oldFork, newFork string) error {
	if oldFork == "" || newFork == "" || oldFork == newFork {
		return nil
	}
	r, err := LoadRecipeState(root, recipeID)
	if err != nil || r.StartSHA == "" || r.Phase == "complete" {
		return err
	}
	if r.StartSHA != oldFork && exec.Command("git", "-C", root, "merge-base", "--is-ancestor", r.StartSHA, oldFork).Run() != nil {
		return nil
	}
	r.StartSHA = newFork
	return SaveRecipeState(root, r)
}

func gitOut(root string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}
