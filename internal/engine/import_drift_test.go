package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Tests for import_drift (#20, #21, #41, #70): an import is resolved
// against the importing file and the project's config before it is
// compared with the wireframe, a package or standard-library import is
// never judged, and only the imports a change added are judged.

// driftWireframe is a wireframe whose component diagram names nodes, and
// whose File Structure table holds rows of File, Action and Depends On.
func driftWireframe(nodes []string, rows ...[3]string) string {
	var b strings.Builder
	b.WriteString("# Wireframe\n\n## Component Diagram\n\n```mermaid\nflowchart TD\n")
	for i, n := range nodes {
		b.WriteString("    N")
		b.WriteByte(byte('A' + i))
		b.WriteString(`["` + n + `\n(a job)"]` + "\n")
	}
	b.WriteString("```\n")
	if len(rows) > 0 {
		b.WriteString("\n## File Structure\n\n| File | Action | Depends On | Responsibility |\n|------|--------|------------|----------------|\n")
		for _, r := range rows {
			b.WriteString("| `" + r[0] + "` | " + r[1] + " | " + r[2] + " | a job |\n")
		}
	}
	return b.String()
}

// driftProject writes files (path → body) under a fresh project root and
// the wireframe into its recipe directory.
func driftProject(t *testing.T, wireframe string, files map[string]string) (root, recipeDir string) {
	t.Helper()
	root = t.TempDir()
	recipeDir = filepath.Join(root, ".bts", "specs", "recipes", "r-001")
	if err := os.MkdirAll(recipeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeDir, "wireframe.md"), []byte(wireframe), 0644); err != nil {
		t.Fatal(err)
	}
	for rel, body := range files {
		writeScopeFile(t, root, rel, body)
	}
	return root, recipeDir
}

// importDriftDetail is the import_drift finding's detail, "" when there
// is none.
func importDriftDetail(findings []state.StructureFinding) string {
	for _, f := range findings {
		if f.Category == "import_drift" {
			return f.Detail
		}
	}
	return ""
}

func driftCheck(root, recipeDir, file, action string) string {
	task := &state.Task{ID: "t-001", File: file, Action: action}
	if action == "modify" {
		task.ModifyScope = []string{"legacy"}
	}
	return importDriftDetail(CheckTaskStructure(root, recipeDir, task))
}

// wantDrift fails unless detail reports every name in want and none in
// notWant; with nothing wanted, there must be no finding at all.
func wantDrift(t *testing.T, detail string, want, notWant []string) {
	t.Helper()
	if len(want) == 0 {
		if detail != "" {
			t.Errorf("want no import_drift finding, got: %s", detail)
		}
		return
	}
	if detail == "" {
		t.Fatalf("want an import_drift finding naming %v, got none", want)
	}
	for _, w := range want {
		if !strings.Contains(detail, w) {
			t.Errorf("the finding should name %q: %s", w, detail)
		}
	}
	for _, n := range notWant {
		if strings.Contains(detail, n) {
			t.Errorf("the finding should not name %q: %s", n, detail)
		}
	}
}

// #20: a relative import is joined with the importing file's directory,
// so one that climbs two levels to a node the diagram names is not
// drift, and one to a module the wireframe omits still is.
func TestImportDrift_RelativeClimbResolvesAgainstImporter(t *testing.T) {
	wf := driftWireframe([]string{"src/context/config.ts", "src/config/staging/b.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/context/config.ts":   "export const cfg = 1;\n",
		"src/enums.ts":            "export enum E { A }\n",
		"src/config/staging/b.ts": "import { cfg } from '../../context/config';\nimport { E } from '../../enums';\nexport const b = [cfg, E];\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/config/staging/b.ts", "create"),
		[]string{"../../enums"}, []string{"../../context/config"})
}

// #20: a relative import into a sub-directory the diagram names.
func TestImportDrift_RelativeIntoSubdirectory(t *testing.T) {
	wf := driftWireframe([]string{"src/context/config.ts", "src/context/helpers/getConfig.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/context/helpers/getConfig.ts": "export function get() { return 1; }\n",
		"src/context/config.ts":            "import { get } from './helpers/getConfig';\nexport const cfg = get();\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/context/config.ts", "create"), nil, nil)
}

// #20: the diagram names nodes relative to a layer root
// (`context/a.ts`), and the import resolves to the repository path
// `infra/app/context/a`; a match on a "/" boundary authorizes it.
func TestImportDrift_LayerRelativeLabel(t *testing.T) {
	wf := driftWireframe([]string{"context/a.ts", "config/staging/b.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"infra/app/context/a.ts":        "export const a = 1;\n",
		"infra/app/config/staging/b.ts": "import { a } from '../../context/a';\nexport const b = a;\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "infra/app/config/staging/b.ts", "create"), nil, nil)
}

// #21: package subpaths, scoped packages and bare packages are not the
// project's modules, so they are never judged.
func TestImportDrift_PackagesAreNotJudged(t *testing.T) {
	wf := driftWireframe([]string{"src/lib/stack.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/lib/stack.ts": "import * as ec2 from 'aws-cdk-lib/aws-ec2';\n" +
			"import fp from 'lodash/fp';\n" +
			"import { x } from '@scope/pkg';\n" +
			"import { Ionicons } from '@expo/vector-icons';\n" +
			"import { View } from 'react-native';\n" +
			"export const s = [ec2, fp, x, Ionicons, View];\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/stack.ts", "create"), nil, nil)
}

// #70: a tsconfig `paths` alias resolves through the config, which may
// carry comments and trailing commas and inherit `paths` through
// `extends`; an alias into a directory the wireframe omits is reported
// with the path it resolves to.
func TestImportDrift_TsconfigPathsAlias(t *testing.T) {
	wf := driftWireframe([]string{"src/app/screen.tsx", "src/features/list.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"tsconfig.json": "{\n  // the app's config\n  \"extends\": \"./tsconfig.base.json\",\n" +
			"  \"compilerOptions\": { \"strict\": true, },\n}\n",
		"tsconfig.base.json":   "{ \"compilerOptions\": { /* aliases */ \"paths\": { \"@/*\": [\"./src/*\"] } } }\n",
		"src/features/list.ts": "export const list = [];\n",
		"src/unlisted/x.ts":    "export const x = 1;\n",
		"src/app/screen.tsx":   "import { list } from '@/features/list';\nimport { x } from '@/unlisted/x';\nexport const screen = [list, x];\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/app/screen.tsx", "create"),
		[]string{"@/unlisted/x", "src/unlisted/x"}, []string{"@/features/list"})
}

// #70: a path the File Structure table names in a Depends On cell is a
// neighbour, though no diagram node names it.
func TestImportDrift_DependsOnCountsAsNeighbour(t *testing.T) {
	wf := driftWireframe([]string{"src/app/screen.tsx"},
		[3]string{"src/app/screen.tsx", "create", "src/shared/types.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/shared/types.ts": "export type T = number;\n",
		"src/app/screen.tsx":  "import type { T } from '../shared/types.ts';\nexport const n: T = 1;\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/app/screen.tsx", "create"), nil, nil)
}

// #70 (2026-12-09): a session listed its `@/` imports in Depends On, as
// the code spells them, and they were still reported.  An alias, a
// directory and a File cell each name a neighbour; an import the table
// does not name is still reported.
func TestImportDrift_AliasNamedInFileStructure(t *testing.T) {
	wf := driftWireframe([]string{"app/screen.tsx"},
		[3]string{"app/screen.tsx", "modify", "`@/features/list`, `@/lib/` (helpers)"},
		[3]string{"hooks/useDrill.ts", "create", "—"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"tsconfig.json":     `{"compilerOptions":{"paths":{"@/*":["./*"]}}}`,
		"features/list.ts":  "export const list = [];\n",
		"lib/util.ts":       "export const u = 1;\n",
		"hooks/useDrill.ts": "export const useDrill = () => 1;\n",
		"other/x.ts":        "export const x = 1;\n",
		"app/screen.tsx": "import { list } from '@/features/list';\nimport { u } from '@/lib/util';\n" +
			"import { useDrill } from '@/hooks/useDrill';\nimport { x } from '@/other/x';\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "app/screen.tsx", "create"),
		[]string{"@/other/x"}, []string{"@/features/list", "@/lib/util", "@/hooks/useDrill"})
}

// #41: a modify task is judged on the imports it added since the file's
// committed version, not on the ones the file already had (here one into
// a directory the wireframe does not name).
func TestImportDrift_ModifyTaskJudgesOnlyAddedImports(t *testing.T) {
	const before = "import { filters } from '../shared/metric-filters';\nexport function keep() { return filters; }\n"
	root, recipeDir := scopeRepo(t, "src/lib/old.ts", before)
	wf := driftWireframe([]string{"src/lib/old.ts"})
	if err := os.WriteFile(filepath.Join(recipeDir, "wireframe.md"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}

	writeScopeFile(t, root, "src/lib/old.ts", strings.Replace(before, "return filters;", "return filters + 1;", 1))
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.ts", "modify"), nil, nil)

	writeScopeFile(t, root, "src/lib/old.ts", "import { u } from '../unlisted/x';\n"+before)
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.ts", "modify"),
		[]string{"../unlisted/x"}, []string{"../shared/metric-filters"})
}

// The same holds for a project rooted in a subdirectory of its git
// repository, whose files git reads from that directory.
func TestImportDrift_ProjectInRepositorySubdirectory(t *testing.T) {
	const before = "import { filters } from '../shared/metric-filters';\nexport function keep() { return filters; }\n"
	repo, _ := scopeRepo(t, "app/src/lib/old.ts", before)
	root, recipeDir := filepath.Join(repo, "app"), filepath.Join(repo, "app", ".bts", "specs", "recipes", "r-001")
	if err := os.MkdirAll(recipeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeDir, "wireframe.md"), []byte(driftWireframe([]string{"src/lib/old.ts"})), 0644); err != nil {
		t.Fatal(err)
	}
	if pre, ok := headFile(root, "src/lib/old.ts"); !ok || pre != before {
		t.Fatalf("headFile from the project's subdirectory: want the committed file, got %q %v", pre, ok)
	}
	writeScopeFile(t, root, "src/lib/old.ts", strings.Replace(before, "return filters;", "return filters + 1;", 1))
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.ts", "modify"), nil, nil)
}

// A modify task whose committed version git cannot read (no repository)
// is not judged: every import would read as added.  A new file is.
func TestImportDrift_NoBaselineJudgesOnlyNewFiles(t *testing.T) {
	wf := driftWireframe([]string{"src/lib/old.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/lib/old.ts": "import { u } from '../unlisted/x';\nexport const k = u;\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.ts", "modify"), nil, nil)
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.ts", "create"), []string{"../unlisted/x"}, nil)
}

// A test file imports the code under test and its set-up helpers, which
// the wireframe does not describe; it is not judged.
func TestImportDrift_TestFilesNotJudged(t *testing.T) {
	wf := driftWireframe([]string{"src/lib/old.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/lib/old.test.ts":  "import { setup } from '../testing/setup';\nimport { keep } from './old';\n",
		"tests/test_old.py":    "from fixtures.db import session\n",
		"fixtures/db.py":       "session = None\n",
		"fixtures/__init__.py": "",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/lib/old.test.ts", "create"), nil, nil)
	wantDrift(t, driftCheck(root, recipeDir, "tests/test_old.py", "create"), nil, nil)
}

// Go's standard library has no dot in its first path element; it is
// never the project's module.
func TestImportDrift_GoStandardLibraryNotJudged(t *testing.T) {
	wf := driftWireframe([]string{"gosvc/server.go"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"go.mod":          "module example.com/demo\n\ngo 1.22\n",
		"gosvc/server.go": "package gosvc\n\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n\t\"path/filepath\"\n)\n\nvar _ = json.Marshal\nvar _ = http.Get\nvar _ = filepath.Join\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "gosvc/server.go", "create"), nil, nil)
}

// A Go import under go.mod's module path is the project's own package,
// and is judged like any other local import, also when the module path
// has no dot.
func TestImportDrift_GoModulePackageJudged(t *testing.T) {
	for _, module := range []string{"example.com/demo", "demo"} {
		t.Run(module, func(t *testing.T) {
			wf := driftWireframe([]string{"gosvc/server.go", "gosvc/internal/store/store.go"})
			root, recipeDir := driftProject(t, wf, map[string]string{
				"go.mod":                        "module " + module + "\n\ngo 1.22\n",
				"gosvc/internal/store/store.go": "package store\n\nvar X = 1\n",
				"gosvc/server.go": "package gosvc\n\nimport (\n\t\"" + module + "/gosvc/internal/store\"\n\t\"" +
					module + "/internal/unlisted\"\n)\n\nvar _ = store.X\n",
			})
			wantDrift(t, driftCheck(root, recipeDir, "gosvc/server.go", "create"),
				[]string{module + "/internal/unlisted"}, []string{"gosvc/internal/store"})
		})
	}
}

// Python relative imports (leading dots) and absolute imports of the
// project's own packages are judged; the standard library and a module
// in the importing file's own package are not drift.
func TestImportDrift_PythonProjectImportsJudged(t *testing.T) {
	wf := driftWireframe([]string{"pyapp/pkg/main.py"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"pyapp/__init__.py":       "",
		"pyapp/pkg/__init__.py":   "",
		"pyapp/pkg/helper.py":     "z = 1\n",
		"pyapp/other/mod.py":      "x = 1\n",
		"pyapp/elsewhere/mod.py":  "y = 1\n",
		"pyapp/pkg/main.py":       "from ..other.mod import x\nfrom pyapp.elsewhere.mod import y\nimport os.path\nfrom .helper import z\n",
		"pyapp/other/__init__.py": "",
	})
	wantDrift(t, driftCheck(root, recipeDir, "pyapp/pkg/main.py", "create"),
		[]string{"..other.mod", "pyapp.elsewhere.mod"}, []string{"os.path", ".helper"})
}

// #70: the finding says where neighbours are read from, and what the
// import resolved to.
func TestImportDrift_MessageNamesNeighbourSources(t *testing.T) {
	wf := driftWireframe([]string{"src/a/x.ts"})
	root, recipeDir := driftProject(t, wf, map[string]string{
		"src/b/y.ts": "export const y = 1;\n",
		"src/a/x.ts": "import { y } from '../b/y';\nexport const x = y;\n",
	})
	wantDrift(t, driftCheck(root, recipeDir, "src/a/x.ts", "create"),
		[]string{"../b/y", "src/b/y", "component diagram", "File Structure", "Depends On"}, nil)
}
