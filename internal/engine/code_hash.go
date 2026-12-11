package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// CodeHash fingerprints a recipe's code files for evidence that must name
// the code it ran on. It is state.ImplHash over tasks.json when the recipe
// has one, and otherwise over the files the wireframe's File Structure rows
// will create, modify or delete.
//
// The fallback exists for the build recipe: its skeleton is compiled and its
// falsifiers are run before implementation writes tasks.json, and those runs
// still have to say which code they judged. Implementation derives its tasks
// from the same rows, so both sources name the same files.
//
// When neither source names a file (a fix recipe writes neither), it is
// state.TreeHash over the whole project, so the freshness gates still see
// an edit made after a run; "" only outside a git repository.
func CodeHash(root, recipeID string) (string, error) {
	if h, err := state.ImplHash(root, codeTasks(root, recipeID)); err != nil || h != "" {
		return h, err
	}
	return state.TreeHash(root)
}

// CodeSnapshot is CodeHash with the files behind it, from one read so the
// two cannot disagree: the hash is state.ImplHashOf(files).  files is nil
// when the hash is over the whole tree (no task or wireframe file), or ""
// outside git.
func CodeSnapshot(root, recipeID string) (hash string, files map[string]string, err error) {
	files, err = state.ImplFiles(root, codeTasks(root, recipeID))
	if err != nil {
		return "", nil, err
	}
	if len(files) > 0 {
		return state.ImplHashOf(files), files, nil
	}
	h, err := state.TreeHash(root)
	return h, nil, err
}

// FilesChangedSince names the files of recorded whose content hash under
// root differs now, sorted: what a run recorded with recorded saw that is
// no longer on disk.  A file listed since is not read.
func FilesChangedSince(root string, recorded map[string]string) []string {
	var out []string
	for rel, h := range recorded {
		if now, err := state.FileHashAt(root, rel); err != nil || now != h {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

// GeneratorCodeHash is the code fingerprint the generated check records and
// gate generated_current compares: CodeHash over the recipe's code files
// less the agent's own tooling (state.IsToolingPath: .claude/, .bts/,
// .verify/), which no generator reads, so an edit to a skill's flows does
// not make the generated files stale (bts #96).  With no such file it is
// state.TreeHash, which leaves the same paths out.
func GeneratorCodeHash(root, recipeID string) (string, error) {
	if h, err := state.ImplHash(root, generatorTasks(root, recipeID)); err != nil || h != "" {
		return h, err
	}
	return state.TreeHash(root)
}

// GeneratorCodeFiles is each file behind GeneratorCodeHash with its content
// hash ("absent" when it is gone), so a stale generated check can name the
// files that changed.  nil when the recipe names none (the tree fallback).
func GeneratorCodeFiles(root, recipeID string) (map[string]string, error) {
	tasks := generatorTasks(root, recipeID)
	if len(tasks) == 0 {
		return nil, nil
	}
	files := make(map[string]string, len(tasks))
	for _, t := range tasks {
		rel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(t.File)))
		full := rel
		if !filepath.IsAbs(full) {
			full = filepath.Join(root, full)
		}
		h, ok, err := state.FileContentHash(full)
		if err != nil {
			return nil, fmt.Errorf("hash %s: %w", rel, err)
		}
		if !ok {
			h = "absent"
		}
		files[rel] = h
	}
	return files, nil
}

// generatorTasks is codeTasks less the tasks on the agent's own tooling.
func generatorTasks(root, recipeID string) []state.Task {
	var out []state.Task
	for _, t := range codeTasks(root, recipeID) {
		if f := strings.TrimSpace(t.File); f != "" && !state.IsToolingPath(f) {
			out = append(out, t)
		}
	}
	return out
}

// CodeFiles lists the files CodeHash covers, as written in tasks.json or
// the wireframe (relative to the project root, slash-separated).
func CodeFiles(root, recipeID string) []string {
	var files []string
	seen := map[string]bool{}
	for _, t := range codeTasks(root, recipeID) {
		f := filepath.ToSlash(filepath.Clean(strings.TrimSpace(t.File)))
		if f == "" || f == "." || seen[f] {
			continue
		}
		seen[f] = true
		files = append(files, f)
	}
	return files
}

func codeTasks(root, recipeID string) []state.Task {
	if ts, err := state.LoadTaskState(root, recipeID); err == nil && len(ts.Tasks) > 0 {
		return ts.Tasks
	}
	data, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "wireframe.md"))
	if err != nil {
		return nil
	}
	var tasks []state.Task
	for _, k := range ParseWireframeFileTable(string(data)) {
		switch strings.ToLower(strings.TrimSpace(k.Action)) {
		case "create", "modify", "delete":
			tasks = append(tasks, state.Task{File: k.Path, Action: k.Action})
		}
	}
	return tasks
}

// DomainInvariantIDs lists the invariant ids declared in domain.md § 2, in
// document order, carried ones included (DomainInvariantKinds tells them
// apart). A missing file is an error, and so is a file in which no
// invariant row is found: every gate that reads the list (falsifiers red,
// green, able to fail) would otherwise pass with nothing checked (trial
// problem #53).
func DomainInvariantIDs(domainPath string) ([]string, error) {
	invs, err := domainInvariantRows(domainPath)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(invs))
	for _, inv := range invs {
		ids = append(ids, inv.ID)
	}
	return ids, nil
}

// DomainInvariantKinds splits the ids of domain.md § 2 into the invariants
// this recipe introduces and the ones it carries (`[carried]` in the ID
// cell), each in document order. The falsifier gates treat them in
// opposite ways: an introduced invariant's test must fail on the skeleton
// and be shown able to fail, while a carried one's test already passes and
// must keep passing (trial problem #41). Errors as DomainInvariantIDs does.
func DomainInvariantKinds(domainPath string) (introduced, carried []string, err error) {
	invs, err := domainInvariantRows(domainPath)
	if err != nil {
		return nil, nil, err
	}
	for _, inv := range invs {
		if inv.Carried {
			carried = append(carried, inv.ID)
		} else {
			introduced = append(introduced, inv.ID)
		}
	}
	return introduced, carried, nil
}

// domainInvariantRows is the § 2 rows that carry an id; none is an error.
func domainInvariantRows(domainPath string) ([]Invariant, error) {
	invs, err := parseInvariantsTable(domainPath)
	if err != nil {
		return nil, err
	}
	rows := make([]Invariant, 0, len(invs))
	for _, inv := range invs {
		if inv.ID = strings.TrimSpace(inv.ID); inv.ID != "" {
			rows = append(rows, inv)
		}
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%s: no invariant rows found under a \"## 2. Invariants\" heading", filepath.Base(domainPath))
	}
	return rows, nil
}
