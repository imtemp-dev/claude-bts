package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The shipped rules load into every bts session and declare themselves
// authoritative, so a model aims at the bar they state.  They had fallen
// behind the code: the schema rule's recipe types and phases missed what
// the validator accepts, and the recipe protocol's completion lists named
// four of the twenty-odd gates the stop hook checks (issue #23).  These
// tests hold the rules to the code the way
// TestChangelogActions_TheSchemaRuleListsThemAll holds the action list.

var rulesDir = filepath.Join("..", "template", "templates", ".claude", "rules")

func readRule(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(rulesDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// schemaEnumLine returns the line of bts-schema.md that documents field in
// one file's section: the first "- `field` (string):" line after the
// heading that names file.
func schemaEnumLine(t *testing.T, file, field string) string {
	t.Helper()
	inSection := false
	for _, l := range strings.Split(readRule(t, "bts-schema.md"), "\n") {
		if strings.HasPrefix(l, "#") {
			inSection = strings.Contains(l, file)
			continue
		}
		if inSection && strings.HasPrefix(l, "- `"+field+"` (string):") {
			return l
		}
	}
	t.Fatalf("bts-schema.md has no %s `%s` line", file, field)
	return ""
}

func quotedNames(line string) map[string]bool {
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(line, -1) {
		out[m[1]] = true
	}
	return out
}

func diffSets(want, got map[string]bool) (missing, extra []string) {
	for k := range want {
		if !got[k] {
			missing = append(missing, k)
		}
	}
	for k := range got {
		if !want[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	return missing, extra
}

func TestSchemaRule_RecipeTypesMatchValidator(t *testing.T) {
	missing, extra := diffSets(RecipeTypes, quotedNames(schemaEnumLine(t, "recipe.json", "type")))
	if len(missing)+len(extra) > 0 {
		t.Errorf("bts-schema.md's recipe.json type list differs from engine.RecipeTypes: missing %v, not accepted %v", missing, extra)
	}
}

func TestSchemaRule_RecipePhasesMatchValidator(t *testing.T) {
	missing, extra := diffSets(RecipePhases, quotedNames(schemaEnumLine(t, "recipe.json", "phase")))
	if len(missing)+len(extra) > 0 {
		t.Errorf("bts-schema.md's recipe.json phase list differs from engine.RecipePhases: missing %v, not accepted %v", missing, extra)
	}
}

// The manifest's document types had fallen four behind the validator
// (discover, finalize, domain, architect-decision; issue #164), so an
// agent reading the rule would take accepted types for invalid: three
// that `bts recipe log` records, and the "finalize" older recipes carry
// for final.md.
func TestSchemaRule_ManifestDocTypesMatchValidator(t *testing.T) {
	missing, extra := diffSets(ManifestDocTypes, quotedNames(schemaEnumLine(t, "manifest.json", "type")))
	if len(missing)+len(extra) > 0 {
		t.Errorf("bts-schema.md's manifest.json document type list differs from engine.ManifestDocTypes: missing %v, not accepted %v", missing, extra)
	}
}

func allGates() []HardGate {
	return append(append([]HardGate{}, HardGates...), InvariantGates...)
}

// completionHeadings names the § Completion subsection of
// bts-recipe-protocol.md that states each marker's bar.
var completionHeadings = map[string]string{
	MarkerDone:          "### Spec Completion",
	MarkerBuildDone:     "### Build Spec Completion",
	MarkerImplementDone: "### Implementation Completion",
	MarkerFixDone:       "### Fix Completion",
}

func TestGateRegistry_MarkersAreKnown(t *testing.T) {
	for _, g := range allGates() {
		for _, m := range g.Markers {
			if _, ok := completionHeadings[m]; !ok {
				t.Errorf("%s: unknown marker %q", g.ID, m)
			}
		}
	}
}

// Each marker's subsection lists the gates that can refuse it, one per
// line as "- `gate_id`: ...", and the list is exactly the registry
// entries that carry that marker.  TestGateRegistry_MarkersMatchHandlers
// (internal/hook) holds those entries to the handlers, so the chain runs
// from the code to the registry to the rule.
func TestRecipeProtocol_CompletionListsNameEveryGate(t *testing.T) {
	sections := ruleSections(readRule(t, "bts-recipe-protocol.md"), "## Completion")
	item := regexp.MustCompile("^- `([a-z_]+)`")
	registered := map[string]bool{}
	for _, g := range allGates() {
		registered[g.ID] = true
	}
	for marker, heading := range completionHeadings {
		body, ok := sections[heading]
		if !ok {
			t.Errorf("bts-recipe-protocol.md § Completion has no %q subsection for %s", heading, marker)
			continue
		}
		listed := map[string]bool{}
		for _, l := range strings.Split(body, "\n") {
			if m := item.FindStringSubmatch(l); m != nil {
				listed[m[1]] = true
			}
		}
		want := map[string]bool{}
		for _, g := range allGates() {
			for _, m := range g.Markers {
				if m == marker {
					want[g.ID] = true
				}
			}
		}
		missing, extra := diffSets(want, listed)
		if len(missing) > 0 {
			t.Errorf("%s: the stop hook checks %v, which %q does not list", marker, missing, heading)
		}
		for _, id := range extra {
			if registered[id] {
				t.Errorf("%s: %q lists %s, whose registry entry does not carry this marker", marker, heading, id)
			} else {
				t.Errorf("%s: %q lists %s, which is not in the gate registry", marker, heading, id)
			}
		}
	}
}

// Each § Completion subsection opens by naming the recipe types its marker
// is for ("`<bts>DONE</bts>` on a blueprint, design, analyze or debug
// recipe").  RecipeMarkers is the same map in code, and
// `bts recipe override grant` refuses an override of a gate whose markers
// the recipe's type never reaches (issue #176), so the two must agree.
func TestRecipeProtocol_CompletionNamesEachMarkersTypes(t *testing.T) {
	// The rule is compared over RecipeTypes, so a type the map names that
	// RecipeTypes does not, or the reverse, would escape the comparison.
	mapped := map[string]bool{}
	for typ := range recipeMarkers {
		mapped[typ] = true
	}
	if missing, extra := diffSets(RecipeTypes, mapped); len(missing) > 0 || len(extra) > 0 {
		t.Errorf("recipeMarkers has no entry for %v, and an entry for %v that RecipeTypes does not know", missing, extra)
	}
	sections := ruleSections(readRule(t, "bts-recipe-protocol.md"), "## Completion")
	phrase := regexp.MustCompile(`on an? ([a-z, ]+?) recipe`)
	for marker, heading := range completionHeadings {
		body := sections[heading]
		opening, _, _ := strings.Cut(strings.TrimSpace(body), "\n\n")
		m := phrase.FindStringSubmatch(opening)
		if m == nil {
			t.Errorf("%s: %q does not open by naming the recipe types it is for (\"... on a <type> or <type> recipe\")", marker, heading)
			continue
		}
		named := map[string]bool{}
		for _, part := range strings.Split(m[1], ",") {
			for _, typ := range strings.Split(part, " or ") {
				if typ = strings.TrimSpace(typ); typ != "" {
					named[typ] = true
				}
			}
		}
		want := map[string]bool{}
		for typ := range RecipeTypes {
			for _, mk := range RecipeMarkers(typ) {
				if mk == marker {
					want[typ] = true
				}
			}
		}
		if missing, extra := diffSets(want, named); len(missing) > 0 || len(extra) > 0 {
			t.Errorf("%s: RecipeMarkers gives it to %v, which %q does not name; it names %v, which RecipeMarkers does not give it",
				marker, missing, heading, extra)
		}
	}
}

// ruleSections splits the part of a rule file under the level-2 heading
// parent into its level-3 subsections, keyed by heading line.
func ruleSections(text, parent string) map[string]string {
	out := map[string]string{}
	in := false
	var cur string
	var b strings.Builder
	flush := func() {
		if cur != "" {
			out[cur] = b.String()
		}
		b.Reset()
	}
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "## "):
			flush()
			cur = ""
			in = strings.TrimSpace(l) == parent
		case in && strings.HasPrefix(l, "### "):
			flush()
			cur = strings.TrimSpace(l)
		case in && cur != "":
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	flush()
	return out
}

// The registry cites rules by number ("§Mandatory Rules rule 3"), so a
// renumbered rule list would leave entries pointing at the wrong rule.
func TestGateRegistry_CitedRuleNumbersExist(t *testing.T) {
	cite := regexp.MustCompile(`^(bts-[a-z-]+\.md) §((?:Mandatory|Execution) Rules) rule (\d+)$`)
	for _, g := range allGates() {
		m := cite.FindStringSubmatch(g.Rule)
		if m == nil {
			continue
		}
		section := ""
		in := false
		for _, l := range strings.Split(readRule(t, m[1]), "\n") {
			if strings.HasPrefix(l, "## ") {
				in = strings.TrimSpace(l) == "## "+m[2]
				continue
			}
			if in {
				section += l + "\n"
			}
		}
		if !regexp.MustCompile(`(?m)^` + m[3] + `\. `).MatchString(section) {
			t.Errorf("%s cites %s § %s rule %s, which does not exist", g.ID, m[1], m[2], m[3])
		}
	}
}

// The registry promised a `bts validate --gates` that would check every
// entry maps to real code; it never shipped, and one entry named a file
// by its base name only.  This is that check.  An Enforcement names Go
// code as a repo-relative path, optionally with ":Symbol", or as
// "engine.Symbol"; each must exist.
func TestGateRegistry_EnforcementResolves(t *testing.T) {
	// Entries whose enforcement is a skill's procedure, not Go code.
	proseOnly := map[string]bool{
		"build_verification":      true, // the skill builds per task; the hook's half is test_after_implement
		"midrun_review_scheduled": true, // advisory, run by the bts-implement orchestrator
	}
	root := filepath.Join("..", "..")
	fileRef := regexp.MustCompile(`([A-Za-z0-9_./-]+\.go)(?::([A-Za-z_][A-Za-z0-9_]*))?`)
	engineRef := regexp.MustCompile(`\bengine\.([A-Z][A-Za-z0-9_]*)`)
	engineDecls := packageDecls(t, ".")
	declCache := map[string]map[string]bool{}

	for _, g := range allGates() {
		refs := 0
		for _, m := range fileRef.FindAllStringSubmatch(g.Enforcement, -1) {
			refs++
			path := m[1]
			if !strings.HasPrefix(path, "internal/") && !strings.HasPrefix(path, "cmd/") {
				t.Errorf("%s: %q is not a repo-relative path", g.ID, path)
				continue
			}
			if _, err := os.Stat(filepath.Join(root, path)); err != nil {
				t.Errorf("%s: %s does not exist", g.ID, path)
				continue
			}
			if m[2] == "" {
				continue
			}
			decls, ok := declCache[path]
			if !ok {
				decls = fileDecls(t, filepath.Join(root, path))
				declCache[path] = decls
			}
			if !decls[m[2]] {
				t.Errorf("%s: %s declares no %s", g.ID, path, m[2])
			}
		}
		for _, m := range engineRef.FindAllStringSubmatch(g.Enforcement, -1) {
			refs++
			if !engineDecls[m[1]] {
				t.Errorf("%s: package engine declares no %s", g.ID, m[1])
			}
		}
		if refs == 0 && !proseOnly[g.ID] {
			t.Errorf("%s: Enforcement %q names no Go code", g.ID, g.Enforcement)
		}
		if refs > 0 && proseOnly[g.ID] {
			t.Errorf("%s now names Go code; take it off the prose-only list", g.ID)
		}
	}
}

// fileDecls returns the top-level names a Go file declares: functions,
// methods, types, variables and constants.
func fileDecls(t *testing.T, path string) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			out[d.Name.Name] = true
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					out[s.Name.Name] = true
				case *ast.ValueSpec:
					for _, n := range s.Names {
						out[n.Name] = true
					}
				}
			}
		}
	}
	return out
}

// packageDecls is fileDecls over every non-test Go file in dir.
func packageDecls(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		for k := range fileDecls(t, filepath.Join(dir, n)) {
			out[k] = true
		}
	}
	return out
}
