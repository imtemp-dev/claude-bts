package state

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// ImplHash fingerprints the code a recipe's tasks name, so a verdict can
// record what it judged and a gate can tell whether that code is still
// what is on disk.
//
// It is ContentHash over the sorted lines "path NUL content-hash" of every
// distinct task file, with "absent" for a file that does not exist (a
// delete task, or a create task not yet written). Using the task files
// rather than git keeps it working in repositories with no commits, and
// keeps changes outside the recipe (.bts/local, unrelated work) from
// reading as drift.
//
// Test files are deliberately left out: `bts test run` records the hash
// before the orchestrator fills in test-results.json's test_files, so a
// fingerprint that included them would never match at the gate.
//
// It returns "" when no task names a file.
func ImplHash(root string, tasks []Task) (string, error) {
	files, err := ImplFiles(root, tasks)
	if err != nil {
		return "", err
	}
	return ImplHashOf(files), nil
}

// ImplFiles is what ImplHash fingerprints: each distinct task file, by
// its clean slash path, with its content hash, or "absent" when it does
// not exist.  nil when no task names a file.
func ImplFiles(root string, tasks []Task) (map[string]string, error) {
	var files map[string]string
	for _, t := range tasks {
		if strings.TrimSpace(t.File) == "" {
			continue
		}
		rel := filepath.ToSlash(filepath.Clean(t.File))
		if _, seen := files[rel]; seen {
			continue
		}
		h, err := FileHashAt(root, rel)
		if err != nil {
			return nil, err
		}
		if files == nil {
			files = make(map[string]string, len(tasks))
		}
		files[rel] = h
	}
	return files, nil
}

// FileHashAt is the content hash of the file at rel under root, as
// ImplFiles records it: "absent" when it does not exist.
func FileHashAt(root, rel string) (string, error) {
	full := filepath.FromSlash(rel)
	if !filepath.IsAbs(full) {
		full = filepath.Join(root, full)
	}
	h, ok, err := FileContentHash(full)
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", rel, err)
	}
	if !ok {
		h = "absent"
	}
	return h, nil
}

// ImplHashOf is ImplHash over files as ImplFiles gives them: "" for none.
func ImplHashOf(files map[string]string) string {
	if len(files) == 0 {
		return ""
	}
	lines := make([]string, 0, len(files))
	for rel, h := range files {
		lines = append(lines, rel+"\x00"+h)
	}
	sort.Strings(lines)
	return ContentHash([]byte(strings.Join(lines, "\n")))
}

// RecipeImplHash is ImplHash over the recipe's tasks.json. When the recipe
// has no tasks.json, or its tasks name no file (normal before decomposition
// and for a fix recipe, which never writes one), it is TreeHash over the
// whole project, and "" only outside a git repository.
func RecipeImplHash(root, recipeID string) (string, error) {
	if ts, err := LoadTaskState(root, recipeID); err == nil {
		if h, herr := ImplHash(root, ts.Tasks); herr != nil || h != "" {
			return h, herr
		}
	}
	return TreeHash(root)
}
