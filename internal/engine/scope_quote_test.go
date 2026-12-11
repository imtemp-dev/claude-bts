package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #86: bts check task reported a scope_violation on a symbol whose code
// was the same as the committed one.  The line reader took a multi-line
// literal to open on any line with an odd count of its delimiter, so a
// delimiter inside an ordinary string, a rune or a trailing comment opened
// one: every declaration up to the next such line was read into the one
// holding it, and the scoped change below was blamed on that symbol.

func TestCheckTaskStructure_ADelimiterInAStringOpensNoLiteral(t *testing.T) {
	bt := "`"
	cases := []struct {
		lang, rel, before, scope, old, new string
	}{
		{"Go string", "fence/fence.go",
			"package fence\n\nfunc Fence() string {\n\treturn \"" + bt + bt + bt + "\"\n}\n\nfunc Other() int {\n\treturn 1\n}\n\nfunc Scoped() int {\n\treturn 2\n}\n",
			"Scoped", "return 2", "return 3"},
		{"Go rune", "fence/fence.go",
			"package fence\n\nfunc Tick() rune {\n\treturn '" + bt + "'\n}\n\nfunc Other() int {\n\treturn 1\n}\n\nfunc Scoped() int {\n\treturn 2\n}\n",
			"Scoped", "return 2", "return 3"},
		{"Go trailing comment", "fence/fence.go",
			"package fence\n\nfunc Note() int {\n\treturn 0 // a " + bt + " in prose\n}\n\nfunc Other() int {\n\treturn 1\n}\n\nfunc Scoped() int {\n\treturn 2\n}\n",
			"Scoped", "return 2", "return 3"},
		{"TypeScript string", "src/fence.ts",
			"export const FENCE = \"" + bt + "\";\n\nexport function other(): number {\n  return 1;\n}\n\nexport function scoped(): number {\n  return 2;\n}\n",
			"scoped", "return 2;", "return 3;"},
		{"Python string", "pkg/fence.py",
			"MARK = '\"\"\"'\n\n\ndef other():\n    return 1\n\n\ndef scoped():\n    return 2\n",
			"scoped", "return 2", "return 3"},
		{"TypeScript regex", "src/strip.ts",
			"export function strip(s: string): string {\n  return s.replace(/" + bt + "([^" + bt + "]*)" + bt + "/g, '$1');\n}\n\nexport function other(): number {\n  return 1;\n}\n\nexport function scoped(): number {\n  return 2;\n}\n",
			"scoped", "return 2;", "return 3;"},
		{"Go block comment mid-line", "fence/fence.go",
			"package fence\n\nfunc Note() int {\n\treturn 0 /* a " + bt + " */\n}\n\nfunc Other() int {\n\treturn 1\n}\n\nfunc Scoped() int {\n\treturn 2\n}\n",
			"Scoped", "return 2", "return 3"},
		{"TSX self-closing tag before a template", "src/view.test.tsx",
			"export function renderIt() {\n  render(<Panel id={C2} />, { route: " + bt + "/clients/${C2}" + bt + " });\n}\n\nexport function other(): number {\n  return 1;\n}\n\nexport function scoped(): number {\n  return 2;\n}\n",
			"scoped", "return 2;", "return 3;"},
		{"TSX closing tag in a nested template", "src/table.tsx",
			"export const toHtml = (rows: string[]) => " + bt + "<table>${rows.map((r) => " + bt + "<tr>${r}</tr>" + bt + ").join('')}</table>" + bt + ";\n\nexport function other(): number {\n  return 1;\n}\n\nexport function scoped(): number {\n  return 2;\n}\n",
			"scoped", "return 2;", "return 3;"},
	}
	for _, c := range cases {
		t.Run(c.lang, func(t *testing.T) {
			root, recipeDir := scopeRepo(t, c.rel, c.before)
			writeScopeFile(t, root, c.rel, strings.Replace(c.before, c.old, c.new, 1))
			task := &state.Task{ID: "t-1", File: c.rel, Action: "modify", ModifyScope: []string{c.scope}}
			if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); len(got) != 0 {
				t.Fatalf("only %s changed, in scope; reported %v", c.scope, got)
			}
		})
	}
}

// A real literal that spans lines still holds its lines: a column-0 line
// inside a Go raw string or a Python docstring starts no declaration.
func TestParseScopeDecls_AMultiLineLiteralStillHoldsItsLines(t *testing.T) {
	goSrc := "package p\n\nvar Usage = `first\nfunc NotADecl() {}\n`\n\nfunc After() {}\n"
	if got := declNames(parseScopeDecls(scopeLangs[".go"], goSrc)); got != "Usage,After" {
		t.Errorf("Go raw string: %s", got)
	}
	pySrc := "def f():\n    \"\"\"Doc.\ndef not_a_decl():\n\"\"\"\n    return 1\n\n\ndef g():\n    return 2\n"
	if got := declNames(parseScopeDecls(scopeLangs[".py"], pySrc)); got != "f,g" {
		t.Errorf("Python docstring: %s", got)
	}
	// Escapes inside a literal that spans lines, and a raw string ending
	// in a backslash.
	goRaw := "package p\n\nvar A = `x\\`\n\nfunc B() {}\n"
	if got := declNames(parseScopeDecls(scopeLangs[".go"], goRaw)); got != "A,B" {
		t.Errorf("Go raw string ending in a backslash: %s", got)
	}
	tsTmpl := "const t = `a\\`\nfunction notADecl() {}\n`;\n\nexport function after() {}\n"
	if got := declNames(parseScopeDecls(scopeLangs[".ts"], tsTmpl)); got != "t,after" {
		t.Errorf("TypeScript template with an escaped backtick: %s", got)
	}
	pyEsc := "X = \"\"\"a \\\"\"\" b\ndef not_a_decl():\n\"\"\"\n\n\ndef g():\n    return 2\n"
	if got := declNames(parseScopeDecls(scopeLangs[".py"], pyEsc)); got != "X,g" {
		t.Errorf("Python triple-quoted string with an escaped delimiter: %s", got)
	}
	// A block comment opened mid-line holds the lines it spans.
	goBlock := "package p\n\nvar A = 1 /* a note\nfunc NotADecl() {}\n*/\n\nfunc B() {}\n"
	if got := declNames(parseScopeDecls(scopeLangs[".go"], goBlock)); got != "A,B" {
		t.Errorf("Go block comment opened mid-line: %s", got)
	}
}

// Every language the line reader knows is one the code scanner reads, so
// none goes without string and comment state.
func TestScopeLangs_EachHasACodeSyntax(t *testing.T) {
	for ext := range scopeLangs {
		if syntaxFor("x"+ext) == nil {
			t.Errorf("%s has no code syntax", ext)
		}
	}
}

func declNames(ds []scopeDecl) string {
	var out []string
	for _, d := range ds {
		if d.name != "" {
			out = append(out, d.name)
		}
	}
	return strings.Join(out, ",")
}

// Every function and method go/parser finds in bts's own Go files is a
// declaration the line reader finds too: a literal it misread would swallow
// the ones after it.
func TestParseScopeDecls_FindsEveryGoFunctionInThisRepository(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, dir := range []string{"internal", "cmd", "pkg"} {
		_ = filepath.Walk(filepath.Join(root, dir), func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && strings.HasSuffix(p, ".go") {
				files = append(files, p)
			}
			return nil
		})
	}
	if len(files) < 100 {
		t.Fatalf("found only %d Go files under %s", len(files), root)
	}
	missing := 0
	for _, p := range files {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		got := map[string]bool{}
		for _, d := range parseScopeDecls(scopeLangs[".go"], string(src)) {
			got[d.name] = true
		}
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			name := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				name = recvName(fd.Recv.List[0].Type) + "." + name
			}
			if !got[name] {
				if missing++; missing <= 10 {
					t.Errorf("%s: %s not read as a declaration", p, name)
				}
			}
		}
	}
	if missing > 10 {
		t.Errorf("and %d more", missing-10)
	}
}

func recvName(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.StarExpr:
		return recvName(v.X)
	case *ast.IndexExpr:
		return recvName(v.X)
	case *ast.IndexListExpr:
		return recvName(v.X)
	case *ast.Ident:
		return v.Name
	}
	return ""
}
