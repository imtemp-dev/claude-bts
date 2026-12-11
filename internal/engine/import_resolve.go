package engine

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Import resolution for import_drift (#20, #21, #70).
//
// The check used to judge an import by the shape of its string: a slash
// made it local, and its text up to the last slash was compared with the
// wireframe's directories.  So `../../context/a` read as `../context`, a
// package subpath (`aws-cdk-lib/aws-ec2`) or a tsconfig alias (`@/x`) read
// as a project directory, Go's `net/http` read as local while the
// module's own packages never did, and no Python import was ever judged.
//
// An import is now resolved the way its language resolves it, as
// TypeScript, eslint-plugin-import and dependency-cruiser do: a relative
// specifier against the importing file's directory, an alias through the
// project's config (tsconfig `paths` and `baseUrl`, go.mod's module path,
// a Python package found in the project), and everything else is
// external.  External imports (the standard library, packages, anything
// that does not resolve into the project) are never judged: a false
// import_drift costs a session more than a missed one.

// resolvedImport is an import resolved to a module in the project.
type resolvedImport struct {
	spec string
	// target is the module's path from the project root, slash-separated,
	// without a code extension: a file module (`src/a/b`) or a package
	// directory (`gosvc/internal/store`).
	target string
	// dir is the directory the module is in: target itself for a package
	// directory, else target's parent.
	dir string
	// file is the source file the import loads, from the project root:
	// the file itself, a directory's index or __init__.py; "" for a Go
	// package, which is the directory (bts #171).
	file string
}

// importResolver resolves the imports of files in one project, reading
// each config file once.
type importResolver struct {
	root    string // absolute project root
	ts      map[string]*tsResolveConfig
	tsFiles map[string]*tsResolveConfig
	gomods  map[string]goModule
}

func newImportResolver(projectRoot string) *importResolver {
	root := projectRoot
	if root == "" {
		root = "."
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return &importResolver{
		root:    root,
		ts:      map[string]*tsResolveConfig{},
		tsFiles: map[string]*tsResolveConfig{},
		gomods:  map[string]goModule{},
	}
}

// rel is an absolute path as a slash-separated path from the project
// root; ok is false outside the root.
func (r *importResolver) rel(abs string) (string, bool) {
	p, err := filepath.Rel(r.root, abs)
	if err != nil {
		return "", false
	}
	p = filepath.ToSlash(p)
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

func (r *importResolver) abs(rel string) string {
	return filepath.Join(r.root, filepath.FromSlash(rel))
}

func isDir(abs string) bool {
	fi, err := os.Stat(abs)
	return err == nil && fi.IsDir()
}

func isFile(abs string) bool {
	fi, err := os.Stat(abs)
	return err == nil && !fi.IsDir()
}

// resolve resolves spec as imported by importer (a path from the project
// root).  ok is false for an import that is not the project's own module.
func (r *importResolver) resolve(importer, spec string) (resolvedImport, bool) {
	if filepath.IsAbs(importer) {
		rel, ok := r.rel(importer)
		if !ok {
			return resolvedImport{}, false
		}
		importer = rel
	}
	importer = path.Clean(filepath.ToSlash(importer))
	var abs string
	var ok bool
	kind := moduleFileOrPackage
	switch strings.ToLower(path.Ext(importer)) {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		abs, ok = r.resolveTS(importer, spec)
		kind = moduleFileFirst
	case ".go":
		abs, ok = r.resolveGo(importer, spec)
		kind = modulePackage
	case ".py":
		abs, ok = r.resolvePy(importer, spec)
	}
	if !ok {
		return resolvedImport{}, false
	}
	return r.moduleAt(spec, abs, kind)
}

// codeExtRe is a source file's extension as an import may spell it.
var codeExtRe = regexp.MustCompile(`\.(?:d\.ts|tsx?|mts|cts|jsx?|mjs|cjs|py|go)$`)

// How a resolved path is read when both a file and a directory could be
// the module.
type moduleKind int

const (
	// moduleFileOrPackage: a directory is the module (a Python package
	// wins over a module of the same name).
	moduleFileOrPackage moduleKind = iota
	// moduleFileFirst: a file, with the extensions TypeScript tries, wins
	// over a directory of the same name, as TypeScript resolves `./routes`
	// to routes.ts before routes/index.ts.
	moduleFileFirst
	// modulePackage: always a directory (a Go package).
	modulePackage
)

// moduleAt is the module at abs, which a resolution produced.  A package
// directory is its own dir; a file module's dir is its parent.  A path
// outside the project root, or inside node_modules, is no project module.
func (r *importResolver) moduleAt(spec, abs string, kind moduleKind) (resolvedImport, bool) {
	p, ok := r.rel(abs)
	if !ok || p == "." || p == "node_modules" || strings.HasPrefix(p, "node_modules/") || strings.Contains(p, "/node_modules/") {
		return resolvedImport{}, false
	}
	pkg := kind == modulePackage || isDir(abs)
	if kind == moduleFileFirst && tsFileExists(abs) {
		pkg = false
	}
	if pkg {
		ri := resolvedImport{spec: spec, target: p, dir: p}
		switch {
		case kind == modulePackage:
		case kind == moduleFileFirst:
			if f, ok := tsFileFound(filepath.Join(abs, "index")); ok {
				ri.file, _ = r.rel(f)
			}
		case isFile(filepath.Join(abs, "__init__.py")):
			ri.file, _ = r.rel(filepath.Join(abs, "__init__.py"))
		}
		return ri, true
	}
	ri := resolvedImport{spec: spec, target: codeExtRe.ReplaceAllString(p, ""), dir: path.Dir(codeExtRe.ReplaceAllString(p, ""))}
	switch {
	case kind == moduleFileFirst:
		if f, ok := tsFileFound(abs); ok {
			ri.file, _ = r.rel(f)
		}
	case isFile(abs):
		ri.file = p
	case isFile(abs + ".py"):
		ri.file, _ = r.rel(abs + ".py")
	}
	return ri, true
}

func isRelativeSpec(spec string) bool {
	return spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")
}

// --- TypeScript and JavaScript -------------------------------------------

// tsPathRule is one tsconfig `paths` entry, its targets made absolute.
type tsPathRule struct {
	prefix, suffix string
	wildcard       bool
	targets        []string
}

// tsResolveConfig is what a tsconfig (with what it extends) says about
// resolving non-relative specifiers.
type tsResolveConfig struct {
	rules   []tsPathRule
	baseURL string // absolute; "" when unset
}

// assetExtRe is the extension of a stylesheet, image, font, data or other
// file a bundler loads through an import: no module of the design.
var assetExtRe = regexp.MustCompile(`(?i)\.(?:css|scss|sass|less|styl|svg|png|jpe?g|gif|webp|avif|ico|bmp|json5?|md|mdx|html?|txt|ya?ml|toml|csv|woff2?|ttf|otf|eot|mp3|mp4|wav|webm|ogg|glsl|wasm|graphql|gql)$`)

func (r *importResolver) resolveTS(importer, spec string) (string, bool) {
	if bare, _, _ := strings.Cut(spec, "?"); assetExtRe.MatchString(bare) {
		return "", false
	}
	if isRelativeSpec(spec) {
		return r.abs(path.Join(path.Dir(importer), spec)), true
	}
	cfg := r.tsConfigFor(filepath.Dir(r.abs(importer)))
	if cfg == nil {
		return "", false
	}
	if abs, ok := cfg.mapPaths(spec); ok {
		return abs, true
	}
	// baseUrl: TypeScript looks there, and falls back to node_modules
	// when nothing is there, so only a module that exists is local.
	if cfg.baseURL != "" {
		if abs := filepath.Join(cfg.baseURL, filepath.FromSlash(spec)); tsModuleExists(abs) {
			return abs, true
		}
	}
	return "", false
}

// mapPaths maps spec through the `paths` rule with the longest matching
// prefix, as TypeScript picks it, to the first target that exists.
func (c *tsResolveConfig) mapPaths(spec string) (string, bool) {
	best := -1
	for i, rule := range c.rules {
		match := spec == rule.prefix
		if rule.wildcard {
			match = len(spec) >= len(rule.prefix)+len(rule.suffix) &&
				strings.HasPrefix(spec, rule.prefix) && strings.HasSuffix(spec, rule.suffix)
		}
		if match && (best < 0 || len(rule.prefix) > len(c.rules[best].prefix)) {
			best = i
		}
	}
	if best < 0 {
		return "", false
	}
	rule := c.rules[best]
	star := ""
	if rule.wildcard {
		star = spec[len(rule.prefix) : len(spec)-len(rule.suffix)]
	}
	for _, t := range rule.targets {
		abs := strings.Replace(t, "*", filepath.FromSlash(star), 1)
		if tsModuleExists(abs) {
			return abs, true
		}
	}
	return "", false
}

// tsModuleExists reports whether a module specifier resolved to abs names
// a file, or a directory TypeScript can import: one with an index file or
// a package.json.  Any directory would do otherwise, so with `baseUrl: "."`
// a `config/` holding JSON made the `config` package a project module.
func tsModuleExists(abs string) bool {
	if tsFileExists(abs) {
		return true
	}
	if !isDir(abs) {
		return false
	}
	return isFile(filepath.Join(abs, "package.json")) || tsFileExists(filepath.Join(abs, "index"))
}

// tsFileExists reports whether abs names a file, as written or with the
// extensions TypeScript tries, or as a `.js` spelling of a `.ts` file.
func tsFileExists(abs string) bool {
	_, ok := tsFileFound(abs)
	return ok
}

// tsFileFound is the file abs names as tsFileExists reads it: the path as
// written, else with the first extension TypeScript tries that exists (a
// source before its .d.ts declaration), else the .ts file a .js spelling
// stands for.
func tsFileFound(abs string) (string, bool) {
	if isFile(abs) {
		return abs, true
	}
	for _, ext := range []string{".ts", ".tsx", ".d.ts", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"} {
		if isFile(abs + ext) {
			return abs + ext, true
		}
	}
	for _, js := range []string{".js", ".jsx", ".mjs", ".cjs"} {
		tsExts := map[string][]string{".js": {".ts", ".tsx"}, ".jsx": {".tsx"}, ".mjs": {".mts"}, ".cjs": {".cts"}}[js]
		if strings.HasSuffix(abs, js) {
			for _, ext := range tsExts {
				if f := strings.TrimSuffix(abs, js) + ext; isFile(f) {
					return f, true
				}
			}
		}
	}
	return "", false
}

// tsConfigFor is the config of the nearest tsconfig.json or jsconfig.json
// at or above dir, up to the project root; nil when there is none.
func (r *importResolver) tsConfigFor(dir string) *tsResolveConfig {
	if cfg, ok := r.ts[dir]; ok {
		return cfg
	}
	var cfg *tsResolveConfig
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		if f := filepath.Join(dir, name); isFile(f) {
			cfg = r.loadTSConfig(f, 0)
			break
		}
	}
	if cfg == nil {
		if _, inside := r.rel(dir); inside && dir != r.root {
			if parent := filepath.Dir(dir); parent != dir {
				cfg = r.tsConfigFor(parent)
			}
		}
	}
	r.ts[dir] = cfg
	return cfg
}

type tsConfigFile struct {
	Extends         json.RawMessage `json:"extends"`
	CompilerOptions struct {
		BaseURL *string             `json:"baseUrl"`
		Paths   map[string][]string `json:"paths"`
	} `json:"compilerOptions"`
	References []struct {
		Path string `json:"path"`
	} `json:"references"`
}

// loadTSConfig reads a tsconfig and what it extends: a later config's
// `baseUrl` and `paths` replace an earlier one's, `baseUrl` is relative to
// the config that sets it, and `paths` to `baseUrl` when one is set, else
// to the config that sets the `paths`.  A solution-style config (no
// `paths` or `baseUrl` of its own, with `references`) takes the union of
// its references' rules.  Nil when the file cannot be read.
func (r *importResolver) loadTSConfig(file string, depth int) *tsResolveConfig {
	if cfg, ok := r.tsFiles[file]; ok {
		return cfg
	}
	if depth > 8 {
		return nil
	}
	r.tsFiles[file] = nil // a cycle reads as nothing
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var raw tsConfigFile
	if err := json.Unmarshal(stripJSONC(data), &raw); err != nil {
		return nil
	}
	dir := filepath.Dir(file)

	// What it extends, in order: a string, or since TypeScript 5.0 a list.
	var paths map[string][]string
	pathsDir, baseURL := "", ""
	var inherited []tsPathRule
	var extends []string
	if len(raw.Extends) > 0 {
		var one string
		if json.Unmarshal(raw.Extends, &one) == nil {
			extends = []string{one}
		} else {
			_ = json.Unmarshal(raw.Extends, &extends)
		}
	}
	for _, e := range extends {
		base := r.loadTSConfig(resolveTSExtends(dir, e), depth+1)
		if base == nil {
			continue
		}
		inherited = base.rules
		if base.baseURL != "" {
			baseURL = base.baseURL
		}
	}
	if raw.CompilerOptions.BaseURL != nil {
		baseURL = filepath.Join(dir, filepath.FromSlash(*raw.CompilerOptions.BaseURL))
	}
	if raw.CompilerOptions.Paths != nil {
		paths, pathsDir = raw.CompilerOptions.Paths, dir
	}

	cfg := &tsResolveConfig{baseURL: baseURL, rules: inherited}
	if paths != nil {
		base := pathsDir
		if baseURL != "" {
			base = baseURL
		}
		cfg.rules = tsPathRules(paths, base)
	}
	if paths == nil && raw.CompilerOptions.BaseURL == nil && len(inherited) == 0 && len(raw.References) > 0 {
		for _, ref := range raw.References {
			p := filepath.Join(dir, filepath.FromSlash(ref.Path))
			if isDir(p) {
				p = filepath.Join(p, "tsconfig.json")
			}
			if sub := r.loadTSConfig(p, depth+1); sub != nil {
				cfg.rules = append(cfg.rules, sub.rules...)
				if cfg.baseURL == "" {
					cfg.baseURL = sub.baseURL
				}
			}
		}
	}
	r.tsFiles[file] = cfg
	return cfg
}

// tsPathRules turns a `paths` map into rules with absolute targets.
func tsPathRules(paths map[string][]string, base string) []tsPathRule {
	var rules []tsPathRule
	for pattern, targets := range paths {
		rule := tsPathRule{prefix: pattern}
		if i := strings.Index(pattern, "*"); i >= 0 {
			rule = tsPathRule{prefix: pattern[:i], suffix: pattern[i+1:], wildcard: true}
		}
		for _, t := range targets {
			rule.targets = append(rule.targets, filepath.Join(base, filepath.FromSlash(t)))
		}
		rules = append(rules, rule)
	}
	return rules
}

// resolveTSExtends finds the file an `extends` names: a path relative to
// the config, or a package's config under a node_modules at or above it.
func resolveTSExtends(dir, ext string) string {
	withJSON := func(p string) string {
		if isFile(p) {
			return p
		}
		if isDir(p) {
			return filepath.Join(p, "tsconfig.json")
		}
		return p + ".json"
	}
	if strings.HasPrefix(ext, ".") || filepath.IsAbs(ext) {
		if !filepath.IsAbs(ext) {
			ext = filepath.Join(dir, filepath.FromSlash(ext))
		}
		return withJSON(ext)
	}
	for d := dir; ; d = filepath.Dir(d) {
		p := filepath.Join(d, "node_modules", filepath.FromSlash(ext))
		if isFile(p) || isFile(p+".json") || isDir(p) {
			return withJSON(p)
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// stripJSONC removes the comments and trailing commas a tsconfig may
// carry, leaving strings alone: comments first, so that a comment between
// a comma and its closing bracket cannot hide the comma.
func stripJSONC(data []byte) []byte {
	return jsonOutsideStrings(jsonOutsideStrings(data, dropComment), dropTrailingComma)
}

// jsonOutsideStrings copies data, letting drop decide, at each byte
// outside a string, how many bytes to leave out there (0 keeps the byte).
func jsonOutsideStrings(data []byte, drop func(data []byte, i int) int) []byte {
	out := make([]byte, 0, len(data))
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			if c == '\\' && i+1 < len(data) {
				i++
				out = append(out, data[i])
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if n := drop(data, i); n > 0 {
			i += n - 1
			continue
		}
		inString = c == '"'
		out = append(out, c)
	}
	return out
}

// dropComment is the length of a `//` comment (up to its newline, which
// stays) or a `/* */` comment starting at i.
func dropComment(data []byte, i int) int {
	if data[i] != '/' || i+1 >= len(data) {
		return 0
	}
	switch data[i+1] {
	case '/':
		j := i
		for j < len(data) && data[j] != '\n' {
			j++
		}
		return j - i
	case '*':
		j := i + 2
		for j+1 < len(data) && (data[j] != '*' || data[j+1] != '/') {
			j++
		}
		return min(j+2, len(data)) - i
	}
	return 0
}

// dropTrailingComma drops a comma whose next non-space byte closes an
// object or a list.
func dropTrailingComma(data []byte, i int) int {
	if data[i] != ',' {
		return 0
	}
	j := i + 1
	for j < len(data) && strings.ContainsRune(" \t\r\n", rune(data[j])) {
		j++
	}
	if j < len(data) && (data[j] == '}' || data[j] == ']') {
		return 1
	}
	return 0
}

// --- Go -----------------------------------------------------------------

type goModule struct {
	dir, path string // the go.mod's directory, and its module path
}

var goModuleLineRe = regexp.MustCompile(`(?m)^\s*module\s+"?([^\s"]+)"?`)

// goModFor is the module of the nearest go.mod at or above dir.
func (r *importResolver) goModFor(dir string) goModule {
	if m, ok := r.gomods[dir]; ok {
		return m
	}
	var m goModule
	if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		if sub := goModuleLineRe.FindSubmatch(data); sub != nil {
			m = goModule{dir: dir, path: string(sub[1])}
		}
	} else if parent := filepath.Dir(dir); parent != dir {
		m = r.goModFor(parent)
	}
	r.gomods[dir] = m
	return m
}

// resolveGo resolves a package path under the importing file's module.
// Anything else is the standard library (no dot in its first element) or
// another module, and not local.
func (r *importResolver) resolveGo(importer, spec string) (string, bool) {
	m := r.goModFor(filepath.Dir(r.abs(importer)))
	if m.path == "" {
		return "", false
	}
	if spec == m.path {
		return m.dir, true
	}
	if rest, ok := strings.CutPrefix(spec, m.path+"/"); ok {
		return filepath.Join(m.dir, filepath.FromSlash(rest)), true
	}
	return "", false
}

// --- Python -------------------------------------------------------------

// resolvePy resolves a relative import (PEP 328: one leading dot is the
// importing module's package, each further dot one package up), and an
// absolute import whose whole dotted path is a module (`.py`) or a
// regular package (a directory with `__init__.py`) under one of the
// project's import roots, nearest root first.  Requiring the whole path
// keeps a directory that happens to share a top-level name with the
// standard library or a package (an `email/` or `alembic/` directory)
// from claiming `email.mime.text` or `alembic`.
func (r *importResolver) resolvePy(importer, spec string) (string, bool) {
	if strings.HasPrefix(spec, ".") {
		rest := strings.TrimLeft(spec, ".")
		dir := path.Dir(importer)
		for i := 1; i < len(spec)-len(rest); i++ {
			if dir == "." {
				return "", false
			}
			dir = path.Dir(dir)
		}
		return r.abs(path.Join(dir, strings.ReplaceAll(rest, ".", "/"))), true
	}
	rel := filepath.FromSlash(strings.ReplaceAll(spec, ".", "/"))
	for _, root := range r.pyRoots(importer) {
		abs := filepath.Join(r.abs(root), rel)
		if isFile(abs+".py") || isFile(filepath.Join(abs, "__init__.py")) {
			return abs, true
		}
	}
	return "", false
}

// pyRoots are the directories, from the project root, an absolute Python
// import is looked up in, nearest first: where the importing file's
// top-level package sits (the file's own directory when it is in no
// package, as for a script or a test run from there), the nearest
// directory holding pyproject.toml, setup.py or setup.cfg and its src/,
// and the project root.
func (r *importResolver) pyRoots(importer string) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(d string) {
		if !seen[d] {
			seen[d] = true
			roots = append(roots, d)
		}
	}
	dir := path.Dir(importer)
	for dir != "." && isFile(r.abs(path.Join(dir, "__init__.py"))) {
		dir = path.Dir(dir)
	}
	add(dir)
	for d := path.Dir(importer); ; d = path.Dir(d) {
		if isFile(r.abs(path.Join(d, "pyproject.toml"))) || isFile(r.abs(path.Join(d, "setup.py"))) || isFile(r.abs(path.Join(d, "setup.cfg"))) {
			add(d)
			add(path.Join(d, "src"))
			break
		}
		if d == "." || d == path.Dir(d) {
			break
		}
	}
	add(".")
	return roots
}
