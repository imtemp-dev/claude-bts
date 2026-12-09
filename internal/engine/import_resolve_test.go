package engine

import (
	"path/filepath"
	"testing"
)

// resolveCase is one import resolved from importer in a project of files.
type resolveCase struct {
	name     string
	files    map[string]string
	importer string
	spec     string
	target   string // "" when the import is not local
	dir      string
}

func runResolveCases(t *testing.T, cases []resolveCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for rel, body := range c.files {
				writeScopeFile(t, root, rel, body)
			}
			m, ok := newImportResolver(root).resolve(c.importer, c.spec)
			if c.target == "" {
				if ok {
					t.Fatalf("%q from %s: want not local, got %+v", c.spec, c.importer, m)
				}
				return
			}
			if !ok {
				t.Fatalf("%q from %s: want %s, got not local", c.spec, c.importer, c.target)
			}
			if m.target != c.target || m.dir != c.dir {
				t.Errorf("%q from %s: want target %s dir %s, got target %s dir %s", c.spec, c.importer, c.target, c.dir, m.target, m.dir)
			}
		})
	}
}

func TestResolveImport_TypeScript(t *testing.T) {
	runResolveCases(t, []resolveCase{
		{name: "relative climb", importer: "src/a/b/x.ts", spec: "../../c/y", target: "src/c/y", dir: "src/c"},
		{name: "relative with extension", importer: "src/a/x.ts", spec: "./y.ts", target: "src/a/y", dir: "src/a"},
		{name: "js spelling of a ts file", importer: "src/a/x.ts", spec: "./y.js",
			files: map[string]string{"src/a/y.ts": ""}, target: "src/a/y", dir: "src/a"},
		{name: "directory index", importer: "src/a/x.ts", spec: "./components",
			files: map[string]string{"src/a/components/index.ts": ""}, target: "src/a/components", dir: "src/a/components"},
		{name: "above the project root", importer: "x.ts", spec: "../shared/y"},
		{name: "package", importer: "src/x.ts", spec: "react-native"},
		{name: "package subpath", importer: "src/x.ts", spec: "aws-cdk-lib/aws-ec2"},
		{name: "scoped package", importer: "src/x.ts", spec: "@scope/pkg/sub"},
		{name: "bare path with no config", importer: "src/x.ts", spec: "src/y",
			files: map[string]string{"src/y.ts": ""}},
		{name: "paths alias", importer: "src/app/x.tsx", spec: "@/lib/y",
			files:  map[string]string{"tsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`, "src/lib/y.ts": ""},
			target: "src/lib/y", dir: "src/lib"},
		{name: "paths alias relative to baseUrl", importer: "app/x.ts", spec: "~lib/y",
			files:  map[string]string{"tsconfig.json": `{"compilerOptions":{"baseUrl":"./src","paths":{"~lib/*":["lib/*"]}}}`, "src/lib/y.ts": ""},
			target: "src/lib/y", dir: "src/lib"},
		{name: "longest paths prefix wins", importer: "x.ts", spec: "@/ui/button",
			files: map[string]string{
				"tsconfig.json":    `{"compilerOptions":{"paths":{"@/*":["./src/*"],"@/ui/*":["./design/*"]}}}`,
				"src/ui/button.ts": "", "design/button.ts": "",
			},
			target: "design/button", dir: "design"},
		{name: "paths target missing is not local", importer: "x.ts", spec: "@/gone",
			files: map[string]string{"tsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`}},
		{name: "baseUrl module that exists", importer: "src/a/x.ts", spec: "lib/y",
			files:  map[string]string{"tsconfig.json": `{"compilerOptions":{"baseUrl":"src"}}`, "src/lib/y.ts": ""},
			target: "src/lib/y", dir: "src/lib"},
		{name: "baseUrl falls back to a package", importer: "src/a/x.ts", spec: "lodash/fp",
			files: map[string]string{"tsconfig.json": `{"compilerOptions":{"baseUrl":"."}}`}},
		{name: "nearest config wins", importer: "apps/web/src/x.ts", spec: "@/y",
			files: map[string]string{
				"tsconfig.json":          `{"compilerOptions":{"paths":{"@/*":["./other/*"]}}}`,
				"apps/web/tsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`,
				"apps/web/src/y.ts":      "", "other/y.ts": "",
			},
			target: "apps/web/src/y", dir: "apps/web/src"},
		{name: "extends a package config", importer: "src/x.ts", spec: "@/y",
			files: map[string]string{
				"tsconfig.json":                         `{"extends":"@acme/tsconfig/base"}`,
				"node_modules/@acme/tsconfig/base.json": `{"compilerOptions":{"paths":{"@/*":["../../../src/*"]}}}`,
				"src/y.ts":                              "",
			},
			target: "src/y", dir: "src"},
		{name: "solution-style config", importer: "src/x.ts", spec: "@/y",
			files: map[string]string{
				"tsconfig.json":     `{"files":[],"references":[{"path":"./tsconfig.app.json"},{"path":"./tsconfig.node.json"}]}`,
				"tsconfig.app.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`,
				"src/y.ts":          "",
			},
			target: "src/y", dir: "src"},
		{name: "jsconfig", importer: "src/x.js", spec: "@/y",
			files:  map[string]string{"jsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`, "src/y.js": ""},
			target: "src/y", dir: "src"},
		{name: "catch-all paths into node_modules is a package", importer: "src/x.ts", spec: "lodash",
			files: map[string]string{
				"tsconfig.json":                `{"compilerOptions":{"paths":{"*":["src/types/*","node_modules/*"]}}}`,
				"node_modules/lodash/index.js": "",
			}},
		{name: "paths alias to an @types package", importer: "src/x.ts", spec: "react",
			files: map[string]string{
				"tsconfig.json":                        `{"compilerOptions":{"paths":{"react":["./node_modules/@types/react"]}}}`,
				"node_modules/@types/react/index.d.ts": "",
			}},
		{name: "a file wins over a directory of the same name", importer: "src/x.ts", spec: "./routes",
			files:  map[string]string{"src/routes.ts": "", "src/routes/index.ts": ""},
			target: "src/routes", dir: "src"},
		{name: "stylesheet", importer: "src/a/x.ts", spec: "../styles/theme.css"},
		{name: "data file", importer: "src/a/x.ts", spec: "./fixtures/data.json"},
		{name: "image through an alias, with a loader query", importer: "src/x.tsx", spec: "@/assets/logo.svg?react",
			files: map[string]string{"tsconfig.json": `{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}`, "src/assets/logo.svg": ""}},
		{name: "baseUrl directory with no index is a package", importer: "src/x.ts", spec: "config",
			files: map[string]string{"tsconfig.json": `{"compilerOptions":{"baseUrl":"."}}`, "config/default.json": "{}"}},
		{name: "baseUrl directory with an index", importer: "src/x.ts", spec: "lib",
			files:  map[string]string{"tsconfig.json": `{"compilerOptions":{"baseUrl":"src"}}`, "src/lib/index.ts": ""},
			target: "src/lib", dir: "src/lib"},
	})
}

// An importer given as an absolute path resolves as its path from the
// root, and one outside the root resolves nothing (it used to loop
// forever looking for a pyproject.toml above "/").
func TestResolveImport_AbsoluteImporter(t *testing.T) {
	root := t.TempDir()
	writeScopeFile(t, root, "pkg/__init__.py", "")
	writeScopeFile(t, root, "pkg/util.py", "")
	r := newImportResolver(root)
	if m, ok := r.resolve(filepath.Join(root, "pkg", "main.py"), "pkg.util"); !ok || m.target != "pkg/util" {
		t.Errorf("absolute importer inside the root: want pkg/util, got %+v %v", m, ok)
	}
	if m, ok := r.resolve(filepath.Join(filepath.Dir(root), "elsewhere", "main.py"), "tools.x"); ok {
		t.Errorf("importer outside the root: want not local, got %+v", m)
	}
}

func TestResolveImport_Go(t *testing.T) {
	gomod := map[string]string{"go.mod": "module github.com/acme/app\n\ngo 1.22\n"}
	runResolveCases(t, []resolveCase{
		{name: "standard library", importer: "cmd/main.go", spec: "net/http", files: gomod},
		{name: "another module", importer: "cmd/main.go", spec: "github.com/spf13/cobra", files: gomod},
		{name: "module package", importer: "cmd/main.go", spec: "github.com/acme/app/internal/store", files: gomod,
			target: "internal/store", dir: "internal/store"},
		{name: "module path prefix is not enough", importer: "cmd/main.go", spec: "github.com/acme/application", files: gomod},
		{name: "no go.mod", importer: "cmd/main.go", spec: "github.com/acme/app/internal/store"},
		{name: "nested module", importer: "tools/gen/main.go", spec: "example.com/tools/internal/x",
			files:  map[string]string{"go.mod": "module github.com/acme/app\n", "tools/go.mod": "module example.com/tools\n"},
			target: "tools/internal/x", dir: "tools/internal/x"},
	})
}

func TestResolveImport_Python(t *testing.T) {
	pkg := map[string]string{"app/__init__.py": "", "app/core/__init__.py": "", "app/core/db.py": "", "app/web/views.py": ""}
	runResolveCases(t, []resolveCase{
		{name: "sibling module", importer: "app/core/models.py", spec: ".db", files: pkg, target: "app/core/db", dir: "app/core"},
		{name: "own package", importer: "app/core/models.py", spec: ".", files: pkg, target: "app/core", dir: "app/core"},
		{name: "parent package module", importer: "app/core/models.py", spec: "..web.views", files: pkg, target: "app/web/views", dir: "app/web"},
		{name: "above the project root", importer: "models.py", spec: "..x"},
		{name: "absolute project import", importer: "app/core/models.py", spec: "app.web.views", files: pkg, target: "app/web/views", dir: "app/web"},
		{name: "package directory", importer: "app/core/models.py", spec: "app.core", files: pkg, target: "app/core", dir: "app/core"},
		{name: "src layout", importer: "src/app/main.py", spec: "app.util",
			files: map[string]string{"src/app/__init__.py": "", "src/app/util.py": ""}, target: "src/app/util", dir: "src/app"},
		{name: "standard library", importer: "app/core/models.py", spec: "os.path", files: pkg},
		{name: "installed package", importer: "app/core/models.py", spec: "requests", files: pkg},
		// A project in a monorepo subdirectory imports its own packages
		// by their top-level name, while the repository root has an
		// unrelated `tools/` directory: the nearest root wins.
		{name: "nearest root first", importer: "agent_server/routers/agui.py", spec: "tools.policy",
			files: map[string]string{
				"agent_server/pyproject.toml": "", "agent_server/tools/__init__.py": "", "agent_server/tools/policy.py": "",
				"tools/policy/README.md": "",
			},
			target: "agent_server/tools/policy", dir: "agent_server/tools"},
		{name: "script outside any package", importer: "agent_server/scripts/run.py", spec: "helpers",
			files:  map[string]string{"agent_server/scripts/helpers.py": ""},
			target: "agent_server/scripts/helpers", dir: "agent_server/scripts"},
		{name: "a directory sharing a stdlib name", importer: "app/core/models.py", spec: "email.mime.text",
			files: map[string]string{"app/__init__.py": "", "app/core/__init__.py": "", "email/templates/a.html": ""}},
		{name: "a directory that is no package", importer: "app/core/models.py", spec: "alembic",
			files: map[string]string{"app/__init__.py": "", "app/core/__init__.py": "", "alembic/env.py": ""}},
	})
}

func TestWireframeNeighbours_Labels(t *testing.T) {
	wf := "```mermaid\nflowchart TD\n" +
		`  A["agent_server tools/browser/tools.py\n(drives the browser)"]` + "\n" +
		`  B["runs.cluster.lease<br/>(holds the lease)"]` + "\n" +
		`  C["relay.py\n(relays)"]` + "\n" +
		`  D["parser\n(parses config/env files)"]` + "\n" +
		`  E["src/app.ts,\n(entry)"]` + "\n" +
		"```\n"
	n := wireframeNeighboursOf(wf)
	cases := []struct {
		importerDir string
		m           resolvedImport
		want        bool
	}{
		// The path after a layer word authorizes its directory, from the
		// layer root.
		{"agent_server/x", resolvedImport{target: "agent_server/tools/browser/session", dir: "agent_server/tools/browser"}, true},
		// The layer word alone authorizes no tree under it.
		{"agent_server/x", resolvedImport{target: "agent_server/runs/other/y", dir: "agent_server/runs/other"}, false},
		// A dotted module, after an HTML break, is a path.
		{"x", resolvedImport{target: "agent_server/runs/cluster/lease", dir: "agent_server/runs/cluster"}, true},
		// A bare file name is that module anywhere.
		{"x", resolvedImport{target: "svc/relay", dir: "svc"}, true},
		// A bare name is a module directory of that name, not its subtree.
		{"x", resolvedImport{target: "lib/parser/grammar", dir: "lib/parser"}, true},
		{"x", resolvedImport{target: "lib/parser/ast/node", dir: "lib/parser/ast"}, false},
		// Words in the responsibility are not paths.
		{"x", resolvedImport{target: "config/env/vars", dir: "config/env"}, false},
		// Trailing punctuation is not part of the path.
		{"x", resolvedImport{target: "src/util", dir: "src"}, true},
	}
	more := wireframeNeighboursOf("```mermaid\nflowchart TD\n" +
		`  subgraph "runs/"` + "\n" +
		`  A["tools.coverage_policy.classify\n(classifies)"]` + "\n" +
		`  B["executor\n(executes)"]` + "\n" +
		`  C["src/Features/list.ts\n(lists)"]` + "\n" +
		"  end\n```\n")
	for _, c := range []struct {
		importerDir string
		m           resolvedImport
		want        bool
	}{
		// A subgraph title names a directory.
		{"x", resolvedImport{target: "agent_server/runs/queue", dir: "agent_server/runs"}, true},
		// A dotted name ending in a symbol names the module above it.
		{"x", resolvedImport{target: "agent_server/tools/coverage_policy", dir: "agent_server/tools"}, true},
		// ...but not the module's siblings.
		{"x", resolvedImport{target: "agent_server/tools/other", dir: "agent_server/tools"}, false},
		// A bare name is also a file module of that name.
		{"x", resolvedImport{target: "agent_server/sched/executor", dir: "agent_server/sched"}, true},
		// Case does not separate a label from an import.
		{"x", resolvedImport{target: "src/features/list", dir: "src/features"}, true},
	} {
		if got := more.allow(c.importerDir, c.m); got != c.want {
			t.Errorf("allow(%s, %s): want %v, got %v (neighbours %+v)", c.importerDir, c.m.target, c.want, got, more)
		}
	}
	for _, c := range cases {
		if got := n.allow(c.importerDir, c.m); got != c.want {
			t.Errorf("allow(%s, %s): want %v, got %v (neighbours %+v)", c.importerDir, c.m.target, c.want, got, n)
		}
	}
}

func TestStripJSONC(t *testing.T) {
	in := "{\n  // a comment\n  \"a\": \"http://x/*y*/\", /* block */\n  \"b\": [1, 2,],\n  \"c\": \"keep ,}\",\n}\n"
	want := "{\n  \n  \"a\": \"http://x/*y*/\", \n  \"b\": [1, 2],\n  \"c\": \"keep ,}\"\n}\n"
	if got := string(stripJSONC([]byte(in))); got != want {
		t.Errorf("stripJSONC:\n got %q\nwant %q", got, want)
	}
}

// A path from the project root with OS separators resolves the same.
func TestResolveImport_ImporterPathForms(t *testing.T) {
	root := t.TempDir()
	r := newImportResolver(root)
	for _, importer := range []string{"src/a/x.ts", "./src/a/x.ts", filepath.Join("src", "a", "x.ts")} {
		if m, ok := r.resolve(importer, "../b/y"); !ok || m.target != "src/b/y" {
			t.Errorf("%s: want src/b/y, got %+v %v", importer, m, ok)
		}
	}
}
