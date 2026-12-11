package engine

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// ResolvedImportGraph is a recipe's import graph read the way bts check
// task reads imports (bts #171): each import is resolved with the
// import_drift resolver, so a relative import, a tsconfig alias and the
// file they both load are one edge to one node, keyed by its path from the
// project root.  Imports that leave the project stay module nodes.
type ResolvedImportGraph struct {
	// Files are the recipe's files found on disk, by repository path.
	Files []string
	// Local maps a file to the project modules it imports: a file path,
	// or a Go package's directory with a trailing slash.
	Local map[string][]string
	// External maps a file to the imports that leave the project.
	External map[string][]string
	// Skipped lists the files that could not be read, "path: why".
	Skipped []string
}

// tsImporter reports whether a file is TypeScript or JavaScript, the only
// languages that import assets through a bundler.
func tsImporter(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

// BuildImportGraph reads files (paths from root, or absolute) and resolves
// their imports.  A missing file is left out; one that cannot be read is
// left out and named in Skipped.
func BuildImportGraph(root string, files []string) ResolvedImportGraph {
	r := newImportResolver(root)
	g := ResolvedImportGraph{Local: map[string][]string{}, External: map[string][]string{}}
	seen := map[string]bool{}
	for _, f := range files {
		abs := f
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(r.root, f)
		}
		rel, ok := r.rel(abs)
		if !ok {
			g.Skipped = append(g.Skipped, f+": outside the project")
			continue
		}
		if seen[rel] {
			continue
		}
		var specs []string
		if importLanguage(rel) {
			data, err := os.ReadFile(abs)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				g.Skipped = append(g.Skipped, fmt.Sprintf("%s: %v", rel, err))
				continue
			}
			if specs, err = sourceImports(rel, string(data)); err != nil {
				g.Skipped = append(g.Skipped, fmt.Sprintf("%s: %v", rel, err))
				continue
			}
		} else if !isFile(abs) {
			continue
		}
		seen[rel] = true
		g.Files = append(g.Files, rel)
		local, external := map[string]bool{}, map[string]bool{}
		for _, spec := range specs {
			if bare, _, _ := strings.Cut(spec, "?"); tsImporter(rel) && assetExtRe.MatchString(bare) {
				continue // a stylesheet or an image is no module edge
			}
			if ri, ok := r.resolve(rel, spec); ok {
				key := ri.file
				switch {
				case key != "":
				case strings.HasSuffix(rel, ".go") && ri.target == ri.dir:
					key = ri.dir + "/" // a Go package is its directory
				default:
					continue // resolved by its directory, but no file is there
				}
				if key != rel {
					local[key] = true
				}
				continue
			}
			// An unresolved relative import names nothing on disk.
			if isRelativeSpec(spec) || strings.HasPrefix(spec, ".") {
				continue
			}
			external[spec] = true
		}
		g.Local[rel] = sortedSet(local)
		g.External[rel] = sortedSet(external)
	}
	sort.Strings(g.Files)
	return g
}

// mermaidLabel escapes a double quote, which would end a quoted label.
func mermaidLabel(s string) string {
	return strings.ReplaceAll(s, `"`, "#quot;")
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RenderMermaid draws the graph: the recipe's files as boxes, the other
// project modules they import as double boxes, and imports that leave
// the project as rounded module nodes, each labelled with its repository
// path or import specifier; nodes and edges in sorted order.  A Go
// package is linked by a dotted line to the recipe's files in it, since a
// Go import names the package, not a file.
func (g ResolvedImportGraph) RenderMermaid() string {
	inRecipe := map[string]bool{}
	for _, f := range g.Files {
		inRecipe[f] = true
	}
	ids := map[string]string{}
	used := map[string]bool{}
	id := func(key string) string {
		if v, ok := ids[key]; ok {
			return v
		}
		base := sanitizeNode(key)
		v := base
		for n := 2; used[v]; n++ {
			v = fmt.Sprintf("%s_%d", base, n)
		}
		used[v] = true
		ids[key] = v
		return v
	}
	var others, externals []string
	seenOther, seenExt := map[string]bool{}, map[string]bool{}
	for _, f := range g.Files {
		for _, t := range g.Local[f] {
			if !inRecipe[t] && !seenOther[t] {
				seenOther[t] = true
				others = append(others, t)
			}
		}
		for _, m := range g.External[f] {
			if !seenExt[m] {
				seenExt[m] = true
				externals = append(externals, m)
			}
		}
	}
	sort.Strings(others)
	sort.Strings(externals)

	lines := []string{"```mermaid", "flowchart LR",
		"    %% boxes: the recipe's files; double boxes: other project modules; rounded: imports from outside the project; dotted: a Go package's files in the recipe"}
	for _, f := range g.Files {
		lines = append(lines, fmt.Sprintf(`    %s["%s"]`, id("f:"+f), mermaidLabel(f)))
	}
	for _, t := range others {
		lines = append(lines, fmt.Sprintf(`    %s[["%s"]]`, id("f:"+t), mermaidLabel(t)))
	}
	for _, m := range externals {
		lines = append(lines, fmt.Sprintf(`    %s(["%s"])`, id("m:"+m), mermaidLabel(m)))
	}
	for _, t := range others {
		if !strings.HasSuffix(t, "/") {
			continue
		}
		for _, f := range g.Files {
			if path.Dir(f) == strings.TrimSuffix(t, "/") {
				lines = append(lines, fmt.Sprintf("    %s -.- %s", id("f:"+t), id("f:"+f)))
			}
		}
	}
	for _, f := range g.Files {
		for _, t := range g.Local[f] {
			lines = append(lines, fmt.Sprintf("    %s --> %s", id("f:"+f), id("f:"+t)))
		}
		for _, m := range g.External[f] {
			lines = append(lines, fmt.Sprintf("    %s --> %s", id("f:"+f), id("m:"+m)))
		}
	}
	lines = append(lines, "```")
	return strings.Join(lines, "\n")
}

// RecipeGraphFiles is the files a recipe's import graph reads: its
// tasks.json's files, else the wireframe's File Structure rows that create
// or modify one (bts #170).  source names which; a tasks.json that cannot
// be read is an error, and a recipe with neither returns no files.
func RecipeGraphFiles(root, recipeID string) (files []string, source string, err error) {
	ts, err := state.LoadTaskState(root, recipeID)
	switch {
	case err == nil && len(ts.Tasks) > 0:
		for _, t := range ts.Tasks {
			if t.File != "" {
				files = append(files, t.File)
			}
		}
		return files, "tasks.json", nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, "", fmt.Errorf("read tasks.json of %s: %w", recipeID, err)
	}
	data, rerr := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "wireframe.md"))
	if rerr != nil {
		return nil, "", nil
	}
	for _, k := range ParseWireframeFileTable(string(data)) {
		switch strings.ToLower(strings.TrimSpace(k.Action)) {
		case "create", "modify":
			files = append(files, k.Path)
		}
	}
	return files, "wireframe.md", nil
}
