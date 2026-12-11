package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #171: bts graph --import keyed each import by its specifier and each
// file by its absolute path, while bts check task resolved imports: a
// relative import, a tsconfig alias and the file they load were three
// nodes.  The graph now resolves imports the same way.

func graphTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		abs := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func edges(g ResolvedImportGraph, from string) string {
	return strings.Join(append(append([]string{}, g.Local[from]...), g.External[from]...), ",")
}

func TestBuildImportGraph_OneNodePerModule(t *testing.T) {
	root := graphTree(t, map[string]string{
		"tsconfig.json":             `{"compilerOptions": {"baseUrl": ".", "paths": {"@/*": ["src/*"]}}}`,
		"src/app/page.tsx":          "import Card from '@/components/Card'\nimport { x } from '../components/Card'\nimport { db } from '../lib/db.js'\nimport './page.css'\nimport React from 'react'\nimport { y } from './missing'\n",
		"src/components/Card.tsx":   "export default function Card() {}\n",
		"src/lib/db.ts":             "export const db = 1\n",
		"src/lib/db.d.ts":           "export declare const db: number\n",
		"src/admin/page.tsx":        "import Card from '@/components/Card'\n",
		"src/ui/index.ts":           "export {}\n",
		"src/app/uses_dir.ts":       "import '../ui'\n",
		"pkg/__init__.py":           "",
		"pkg/mod.py":                "from . import helpers\nimport os\n",
		"pkg/helpers.py":            "",
		"go.mod":                    "module example.com/svc\n",
		"gosvc/main.go":             "package main\n\nimport (\n\t\"fmt\"\n\t\"example.com/svc/gosvc/store\"\n)\n",
		"gosvc/store/store.go":      "package store\n",
		"gosvc/store/store_util.go": "package store\n",
	})
	files := []string{"src/app/page.tsx", "src/components/Card.tsx", "src/admin/page.tsx", "src/app/uses_dir.ts", "pkg/mod.py", "gosvc/main.go", "src/gone.ts"}
	g := BuildImportGraph(root, files)

	if got := edges(g, "src/app/page.tsx"); got != "src/components/Card.tsx,src/lib/db.ts,react" {
		t.Errorf("an alias, a relative import and a .js spelling resolve to their files; the stylesheet and an unresolved relative import are left out: %q", got)
	}
	if got := edges(g, "src/app/uses_dir.ts"); got != "src/ui/index.ts" {
		t.Errorf("a directory import is its index: %q", got)
	}
	if got := edges(g, "pkg/mod.py"); got != "pkg/__init__.py,os" {
		t.Errorf("a Python relative package import is its __init__.py: %q", got)
	}
	if got := edges(g, "gosvc/main.go"); got != "gosvc/store/,fmt" {
		t.Errorf("a Go import is its package directory: %q", got)
	}
	for _, f := range g.Files {
		if f == "src/gone.ts" {
			t.Error("a missing file is left out")
		}
	}

	out := g.RenderMermaid()
	if strings.Contains(out, root) {
		t.Errorf("no absolute path in the graph:\n%s", out)
	}
	for _, want := range []string{`["src/app/page.tsx"]`, `["src/admin/page.tsx"]`, `[["src/lib/db.ts"]]`, `(["react"])`} {
		if !strings.Contains(out, want) {
			t.Errorf("the graph shows %s:\n%s", want, out)
		}
	}
	if strings.Count(out, "Card.tsx\"]") != 1 {
		t.Errorf("Card.tsx is one node:\n%s", out)
	}

	// The same project at another path draws the same graph.
	other := t.TempDir()
	if err := os.CopyFS(other, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
	if again := BuildImportGraph(other, files).RenderMermaid(); again != out {
		t.Errorf("the graph does not depend on where the project is:\n%s\n---\n%s", out, again)
	}
}

// Node ids that sanitize alike get distinct suffixes.
func TestResolvedGraph_IDsDoNotCollide(t *testing.T) {
	root := graphTree(t, map[string]string{"a-b.ts": "import './a_b'\n", "a_b.ts": "export {}\n"})
	out := BuildImportGraph(root, []string{"a-b.ts", "a_b.ts"}).RenderMermaid()
	if !strings.Contains(out, `f_a_b_ts["a-b.ts"]`) || !strings.Contains(out, `f_a_b_ts_2["a_b.ts"]`) || !strings.Contains(out, "f_a_b_ts --> f_a_b_ts_2") {
		t.Errorf("colliding ids are suffixed:\n%s", out)
	}
}
