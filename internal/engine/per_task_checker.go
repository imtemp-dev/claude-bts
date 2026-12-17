package engine

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// CheckTaskStructure runs the Phase 10 "MINI-CHECK" on a single task:
// deterministic, ~1-second checks that run right after the task's
// build passes. Findings are recorded on tasks.json and surface later
// in the mid-run review (Phase 11) and the final bts-review.
//
// The checks covered (all advisory — none block the task itself; the
// caller decides whether a critical finding should flip the task back
// to blocked):
//
//  1. Import delta — do the project imports the task added name only
//     modules wireframe.md names (its node labels, or its File Structure
//     table's File and Depends On cells)?
//  2. Symbol presence — for create tasks, every symbol named in final.md
//     must exist in the file; for modify tasks, every ModifyScope symbol
//     must still be present (did we accidentally delete one?), and a
//     public symbol outside the scope must not have changed since the
//     file's committed version (scope_violation, a major report).
//  3. Invariant owner delta — when this file is the module domain.md § 2
//     names as an invariant's owner, the member its Enforcement point
//     names (Owner.member()) must still be declared in the file.
//
// projectRoot is the working directory used to resolve the task's file
// path. recipeDir is where wireframe.md / domain.md / final.md live.
// Either may be empty to skip the corresponding check.
func CheckTaskStructure(projectRoot, recipeDir string, task *state.Task) []state.StructureFinding {
	if task == nil {
		return nil
	}
	var findings []state.StructureFinding

	filePath := task.File
	if !filepath.IsAbs(filePath) && projectRoot != "" {
		filePath = filepath.Join(projectRoot, task.File)
	}

	// File may not exist yet (e.g. blocked before IMPLEMENT). Skip
	// everything that needs the source bytes rather than producing
	// noise.
	fileData, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	fileContent := string(fileData)

	// 1. Import delta.
	if f := checkImportDelta(task, projectRoot, filePath, recipeDir); f != nil {
		findings = append(findings, *f)
	}

	// 2. Symbol presence.
	findings = append(findings, checkSymbolPresence(task, fileContent)...)

	// 2b. Modify scope: what the task changed outside its scope, against
	// the file as committed (modify_scope_diff.go, trial problem #47).
	findings = append(findings, checkScopeChanges(projectRoot, recipeDir, task, fileContent)...)

	// 3. Invariant owner delta.
	if f := checkOwnerDelta(task, fileContent, recipeDir); f != nil {
		findings = append(findings, *f)
	}

	return findings
}

// checkImportDelta compares the imports the task added with the paths the
// wireframe names, and reports each project import whose module the
// wireframe does not name as import_drift (major).
//
// Each import is resolved first (import_resolve.go): against the
// importing file's directory, or through the project's config.  An
// import that does not resolve into the project (the standard library, a
// package) is never judged.
//
// Only what the change added is judged (#41): the imports of the file as
// committed at HEAD, before the recipe's change, are not, since a
// wireframe describes the change and not every module the file already
// used.  A file HEAD does not have is new, and all its imports count; a
// modify task whose committed version git cannot read is not judged.  A
// test file is not judged either: it imports the code under test and its
// set-up helpers, which are no part of the design.
//
// When recipeDir or wireframe.md is missing, returns nil. This is a
// best-effort check; absent upstream artifacts fall back silently.
func checkImportDelta(task *state.Task, projectRoot, filePath, recipeDir string) *state.StructureFinding {
	if recipeDir == "" || LoadPathRule(projectRoot).IsTest(task.File) {
		return nil
	}
	wireframePath := filepath.Join(recipeDir, "wireframe.md")
	wireframeData, err := os.ReadFile(wireframePath)
	if err != nil {
		return nil
	}

	graph, err := ExtractImportGraph([]string{filePath})
	if err != nil {
		return nil
	}
	imports, ok := graph[filePath]
	if !ok || len(imports) == 0 {
		return nil
	}

	neighbours := wireframeNeighboursOf(string(wireframeData))
	if neighbours.empty() {
		return nil
	}

	resolver := newImportResolver(projectRoot)
	importer := projectRelPath(resolver.root, task.File)
	before := map[string]bool{}
	switch pre, state := readHeadFile(projectRoot, task.File); state {
	case headPresent:
		preImports, _ := sourceImports(task.File, pre)
		for _, imp := range preImports {
			if m, ok := resolver.resolve(importer, imp); ok {
				before[m.target] = true
			}
		}
	case headUnknown:
		if task.Action == "modify" {
			return nil
		}
	}
	var drifts []string
	for _, imp := range imports {
		m, ok := resolver.resolve(importer, imp)
		if !ok || before[m.target] || neighbours.allow(path.Dir(importer), m) {
			continue
		}
		drifts = append(drifts, m.spec+" (resolves to "+m.target+")")
	}
	if len(drifts) == 0 {
		return nil
	}
	sort.Strings(drifts)
	return &state.StructureFinding{
		TaskID:   task.ID,
		Category: "import_drift",
		Severity: "major",
		Detail: "Task " + task.ID + " adds imports that wireframe.md does not name: " + strings.Join(drifts, ", ") +
			". Neighbours are read from the component diagram's node labels and the File Structure table's File and Depends On cells: " +
			"name the path there, or remove the import.",
	}
}

// projectRelPath is a task's file as a slash-separated path from the
// project root.
func projectRelPath(root, file string) string {
	if filepath.IsAbs(file) {
		if r, err := filepath.Rel(root, file); err == nil {
			file = r
		}
	}
	return path.Clean(filepath.ToSlash(file))
}

// wireframeNeighbours are the paths a wireframe names.  An import is
// authorized by the directory of a path, or by the path itself.
type wireframeNeighbours struct {
	dirs  map[string]bool // directories, from the project root or a layer root
	files map[string]bool // module paths without a code extension
	// names are bare module names (`parser`): each authorizes only a
	// module whose own directory is named so, with no ancestor walk.  As
	// directories they made `agent_server` or `infra` (the first word of
	// a label such as `agent_server tools/x.py`) authorize a whole tree.
	names map[string]bool
}

func newWireframeNeighbours() wireframeNeighbours {
	return wireframeNeighbours{dirs: map[string]bool{}, files: map[string]bool{}, names: map[string]bool{}}
}

func (n wireframeNeighbours) empty() bool {
	return len(n.dirs) == 0 && len(n.files) == 0 && len(n.names) == 0
}

// dottedModuleRe is a Python module written with dots (`runs.cluster.lease`).
var dottedModuleRe = regexp.MustCompile(`^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)+$`)

// addNamed records a token the wireframe names a module with:
//   - a path (`src/auth/oauth.ts`, `pkg/`): its directory, and the module;
//   - a file name (`relay.py`): the module, wherever it sits;
//   - a dotted Python name (`runs.cluster.lease`): as the path
//     `runs/cluster/lease`, and each module above it, since the name may
//     end in a symbol (`tools.policy.classify`, `config.FLAG`);
//   - a bare name (`parser`): a module or module directory of that name.
//
// Names are kept lower-case, and compared so: on a case-insensitive file
// system an import may spell a directory differently from the label.
func (n wireframeNeighbours) addNamed(tok string) {
	p, isDirPath := cleanNamedPath(tok)
	if p == "" {
		return
	}
	p = strings.ToLower(p)
	if !strings.Contains(p, "/") && !isDirPath && dottedModuleRe.MatchString(p) {
		if ext := p[strings.LastIndexByte(p, '.')+1:]; !fileExtensions[ext] {
			parts := strings.Split(p, ".")
			for i := 1; i < len(parts); i++ {
				n.files[strings.Join(parts[:i], "/")] = true
			}
			p = strings.Join(parts, "/")
		}
	}
	switch {
	case isDirPath:
		n.dirs[p] = true
	case strings.Contains(p, "/"):
		n.dirs[path.Dir(p)] = true
		n.files[codeExtRe.ReplaceAllString(p, "")] = true
	case strings.Contains(p, "."):
		n.files[codeExtRe.ReplaceAllString(p, "")] = true
	default:
		n.names[p] = true
	}
}

// cleanNamedPath strips the decoration around a path a wireframe names
// (backticks, bold, quotes, trailing punctuation, a leading ./ or /);
// isDirPath when it ends in a slash.
func cleanNamedPath(tok string) (p string, isDirPath bool) {
	tok = strings.TrimRight(strings.Trim(cleanCell(tok), `"'`), ",;:")
	isDirPath = strings.HasSuffix(tok, "/")
	tok = strings.TrimLeft(strings.TrimPrefix(tok, "./"), "/")
	if tok == "" || strings.HasPrefix(tok, "..") {
		return "", false
	}
	p = path.Clean(tok)
	if p == "." {
		return "", false
	}
	return p, isDirPath
}

// allow reports whether the wireframe authorizes the module m imported
// from a file in importerDir:
//   - m is in the importing file's own directory;
//   - m's directory, or one of its ancestors, is a named directory, or
//     ends with one on a "/" boundary, so a diagram that names paths
//     from a layer root (`context/a.ts`) authorizes the repository path
//     (`infra/app/context/a`);
//   - m itself is a named module, or ends with one on a "/" boundary;
//   - m, or its own directory, has a bare name the wireframe uses;
//   - the import as written is named: a wireframe may list an alias
//     (`@/features/list`) as the code spells it.
func (n wireframeNeighbours) allow(importerDir string, m resolvedImport) bool {
	if m.dir == importerDir || n.specNamed(m.spec) {
		return true
	}
	dir, target := strings.ToLower(m.dir), strings.ToLower(m.target)
	for d := dir; d != "." && d != "/" && d != ""; d = path.Dir(d) {
		if pathNamed(d, n.dirs) {
			return true
		}
	}
	return pathNamed(target, n.files) || n.names[path.Base(dir)] || n.names[path.Base(target)]
}

// specNamed reports whether a non-relative import, as written, is a named
// module or sits under a named directory, compared whole.
func (n wireframeNeighbours) specNamed(spec string) bool {
	if isRelativeSpec(spec) {
		return false
	}
	s := codeExtRe.ReplaceAllString(strings.ToLower(spec), "")
	if n.files[s] {
		return true
	}
	for d := path.Dir(s); d != "." && d != "/"; d = path.Dir(d) {
		if n.dirs[d] {
			return true
		}
	}
	return false
}

// addDependsOn records an entry of a File Structure row's Depends On cell:
// a path is that module and a path ending in a slash is a directory.  A
// bare file name (`types.go`) is skipped: it names another row of the
// table, whose File cell already names its directory.
func (n wireframeNeighbours) addDependsOn(entry string) {
	p, isDirPath := cleanNamedPath(entry)
	if p == "" {
		return
	}
	p = strings.ToLower(p)
	switch {
	case isDirPath:
		n.dirs[p] = true
	case strings.Contains(p, "/"):
		n.files[codeExtRe.ReplaceAllString(p, "")] = true
	}
}

// namedWords are the words of a label or a cell before a parenthesised
// note, at whitespace and line breaks.
func namedWords(text string) []string {
	var out []string
	for _, w := range strings.Fields(labelBreakRe.ReplaceAllString(text, " ")) {
		if strings.HasPrefix(w, "(") {
			break
		}
		out = append(out, w)
	}
	return out
}

// pathNamed reports whether p is in named, or ends with a member on a
// "/" boundary.
func pathNamed(p string, named map[string]bool) bool {
	if named[p] {
		return true
	}
	for i := strings.IndexByte(p, '/'); i >= 0; i = nextSlash(p, i) {
		if named[p[i+1:]] {
			return true
		}
	}
	return false
}

func nextSlash(p string, i int) int {
	j := strings.IndexByte(p[i+1:], '/')
	if j < 0 {
		return -1
	}
	return i + 1 + j
}

// wireframeNodeLabelRe matches a mermaid node with a quoted label,
// `id["label"]`, anywhere in the wireframe.  The wireframe skill's
// `name\n(responsibility)` labels need the quotes, so an unquoted one
// (`list[str]` in prose) is not a node.
var wireframeNodeLabelRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*\[["]([^"\n]+)["]\]`)

// wireframeSubgraphTitleRe matches a subgraph's quoted title,
// `subgraph "runs/"`, which may name the directory its nodes live in.
var wireframeSubgraphTitleRe = regexp.MustCompile(`(?m)^\s*subgraph\s+"([^"\n]+)"`)

// labelBreakRe is a line break inside a label: a literal \n, or HTML.
var labelBreakRe = regexp.MustCompile(`\\n|(?i)<br\s*/?>`)

// wireframeNeighboursOf collects what the wireframe names: its node labels
// and subgraph titles, and its File Structure table's File and Depends On
// cells (#70: listing an import there used to change nothing).  A label
// is the skill's `src/auth/oauth.ts\n(authenticates users)`: each word
// before the parenthesised responsibility is read, so a label that starts
// with a layer name (`agent_server tools/x.py`) still names its path.
func wireframeNeighboursOf(wireframe string) wireframeNeighbours {
	n := newWireframeNeighbours()
	var labels []string
	for _, re := range []*regexp.Regexp{wireframeNodeLabelRe, wireframeSubgraphTitleRe} {
		for _, m := range re.FindAllStringSubmatch(wireframe, -1) {
			labels = append(labels, m[1])
		}
	}
	for _, r := range fileStructureRows(wireframe) {
		labels = append(labels, r.Path)
		for _, entry := range strings.FieldsFunc(r.DependsOn, func(c rune) bool { return c == ',' || c == ';' }) {
			if words := namedWords(entry); len(words) > 0 {
				n.addDependsOn(words[0])
			}
		}
	}
	for _, label := range labels {
		for _, tok := range namedWords(label) {
			n.addNamed(tok)
		}
	}
	return n
}

// checkSymbolPresence enforces that the spec's promised symbols are
// actually present in the file.
func checkSymbolPresence(task *state.Task, fileContent string) []state.StructureFinding {
	var findings []state.StructureFinding

	// For modify tasks, the scope symbols must still exist in the file.
	// CheckModifyScope covers this at validation time, but that check
	// only runs with filesystem access to the project root — per-task
	// check is the right place to catch a symbol that survived
	// declaration but got deleted during implementation.
	if task.Action == "modify" && !isLegacyScope(task.ModifyScope) {
		for _, sym := range presentScope(task.ModifyScope) {
			if !ContainsSymbol(fileContent, sym) && !declaresName(task.File, fileContent, sym) {
				findings = append(findings, state.StructureFinding{
					TaskID:   task.ID,
					Category: "symbol_missing",
					Severity: "critical",
					Detail: "Task " + task.ID + " declares modify_scope symbol '" + sym + "' but " + task.File + " no longer contains it. " +
						"If the task removes it, declare it as `-" + sym + "` in scope= and modify_scope; otherwise restore the symbol, update the scope, or mark the task blocked.",
				})
			}
		}
		// A declared removal still declared in the file: the task said it
		// removes the name.  A report, as every finding below critical is.
		for _, sym := range removalScope(task.ModifyScope) {
			if declaresName(task.File, fileContent, sym) {
				findings = append(findings, state.StructureFinding{
					TaskID:   task.ID,
					Category: "removal_pending",
					Severity: "major",
					Detail:   "Task " + task.ID + " declares that it removes '" + sym + "' (`-" + sym + "` in its scope), but " + task.File + " still declares it. Remove it, or take the removal out of the scope.",
				})
			}
		}
	}
	return findings
}

// checkOwnerDelta flags an invariant whose enforcement left its owner:
// domain.md § 2 names this file's module as the owner, its Enforcement
// point names a member of it (`Arrangement.place()`), and the file no
// longer declares that member.
//
// The owner is matched to the file by module name, the basename without
// extension, ignoring case, "_" and "-" (`ReportEngine` is
// report_engine.py).  The file is then that module, so nothing more is
// asked of its prose: the check used to require the owner's name as a
// word in the source, and a correct engine.py whose source never spelled
// "Engine" was recorded critical (trial problem #134).  An Enforcement
// point that names no member of the owner ("derived, no independent
// store") is not checked.
func checkOwnerDelta(task *state.Task, fileContent, recipeDir string) *state.StructureFinding {
	if recipeDir == "" {
		return nil
	}
	domainPath := filepath.Join(recipeDir, "domain.md")
	if _, err := os.Stat(domainPath); err != nil {
		return nil
	}
	inv, err := parseInvariantsTable(domainPath)
	if err != nil || len(inv) == 0 {
		return nil
	}
	module := moduleKey(strings.TrimSuffix(filepath.Base(task.File), filepath.Ext(task.File)))
	for _, i := range inv {
		if i.Owner == "" || moduleKey(i.Owner) != module {
			continue
		}
		member := enforcementMember(i.Owner, i.Enforcement)
		if member == "" || declaresName(task.File, fileContent, member) {
			continue
		}
		return &state.StructureFinding{
			TaskID:   task.ID,
			Category: "owner_drift",
			Severity: "critical",
			Detail: "domain.md §2 makes '" + i.Owner + "' the owner of " + i.ID + ", enforced at '" + i.Owner + "." + member +
				"', and this task's file is that module, but " + task.File + " no longer declares '" + member +
				"'. Restore it, or, if the enforcement moved, update domain.md and its falsifier.",
		}
	}
	return nil
}

// moduleKey is a module or owner name compared without case, "_" or "-".
func moduleKey(s string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", "`", "").Replace(strings.TrimSpace(s)))
}

// qualifiedNameRe is a dotted pair, Owner.member, in an Enforcement cell.
var qualifiedNameRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)`)

// fileExtensions are suffixes a dotted pair can be a file name with
// (`engine.py`), never a member.
var fileExtensions = map[string]bool{
	"py": true, "pyi": true, "go": true, "ts": true, "tsx": true, "js": true, "jsx": true,
	"mjs": true, "cjs": true, "rs": true, "java": true, "kt": true, "cs": true, "rb": true,
	"swift": true, "php": true, "md": true, "json": true, "yaml": true, "yml": true, "toml": true,
}

// enforcementMember is the member an Enforcement point names on its
// owner: `place` in "Arrangement.place()".  "" when it names none.
func enforcementMember(owner, cell string) string {
	key := moduleKey(owner)
	for _, m := range qualifiedNameRe.FindAllStringSubmatchIndex(cell, -1) {
		if m[2] > 0 && strings.ContainsRune("/.", rune(cell[m[2]-1])) {
			continue // a path segment, not an owner
		}
		left, right := cell[m[2]:m[3]], cell[m[4]:m[5]]
		if moduleKey(left) == key && !fileExtensions[strings.ToLower(right)] {
			return right
		}
	}
	return ""
}
