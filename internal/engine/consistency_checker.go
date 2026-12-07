package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Issue represents a finding from consistency checking.
type Issue struct {
	Category string `json:"category"` // consistency, level, file_ref, symbol_ref
	Claim    string `json:"claim"`
	Severity string `json:"severity"` // critical, major, minor, info
	Detail   string `json:"detail"`
}

// LevelScore represents the assessed document level.
type LevelScore struct {
	Level     float64         `json:"level"`     // 0.0 ~ 3.0
	Checklist map[string]bool `json:"checklist"` // each criterion: met or not
	Missing   []string        `json:"missing"`   // what's needed for next level
}

// VerifyResult contains all verification results.
type VerifyResult struct {
	File    string     `json:"file"`
	Issues  []Issue    `json:"issues"`
	Level   LevelScore `json:"level"`
	Summary Summary    `json:"summary"`
}

// Summary counts issues by severity.
type Summary struct {
	Critical int `json:"critical"`
	Major    int `json:"major"`
	Minor    int `json:"minor"`
	Info     int `json:"info"`
	Checked  int `json:"checked"`
}

// Level criteria checklists
var level1Criteria = []string{
	"components_listed",       // 주요 컴포넌트 나열
	"relationships_described", // 컴포넌트 간 관계 설명
	"tech_stack_specified",    // 기술 스택 명시
}

var level2Criteria = []string{
	"data_flow_defined",      // 데이터 흐름 명시 (입력→처리→출력)
	"error_strategy_defined", // 에러 처리 전략
	"interfaces_described",   // 주요 인터페이스 설명
	"tech_choices_rationale", // 기술 선택 근거
}

// Level 3 is structural, not lexical.
//
// The old checklist scored by keyword presence: one code fence met
// "scaffolding_included", the substring "()" met "function_signatures",
// the word "test" met "test_scenarios". Every criterion was reachable by
// writing more text and by nothing else — and `bts verify` hands the
// unmet ones to /bts-assess, which turns each into an IMPROVE
// instruction. A 250-line skeleton therefore scored BELOW a 2,000-line
// transcription of the same design, and the loop was pointed at length.
//
// Measured consequence: one recipe's draft reached 2,184 lines and 17
// verify rounds against a budget of 3, and 46.5% of its findings arrived
// after round 4 — the round by which every finding that named the
// design's direction had already been raised. See
// docs/bts-flow-metrics.md indicators 15-19.
//
// These criteria ask for structure instead, and every threshold is
// BOUNDED: once three files are named, or every invariant has an owner,
// writing more cannot raise the score. That is the whole point. This
// file stops rewarding length; section_span_checker.go is what makes
// length cost something.
//
// What a Level 3 document owes its reader is the part code cannot cheaply
// falsify — what is always true and who keeps it true, what shape crosses
// a boundary, what cannot be undone, and what is still unknown. Function
// signatures, type definitions and scaffolding are not on the list
// because a compiler produces them for free and settles them faster than
// a verify round can argue about them.
var level3Criteria = []string{
	"file_paths_specified",   // the units this spec touches are named
	"invariants_owned",       // every invariant names the file that keeps it
	"boundary_contracts",     // what crosses a boundary has a declared shape
	"irreversible_order",     // ordered steps, and what undoes them
	"falsifiers_assigned",    // every invariant names what would prove it false
	"uncertainties_declared", // what is not yet known, and what would settle it
}

// Level predicates. Every criterion is judged on the document's shape.
//
// See level3_structural.go for why none of these is a keyword count: a
// threshold over an unbounded text is cleared by length, and the level
// score is what /bts-assess turns into IMPROVE instructions.
var structuralCriteria = map[string]func(string) bool{
	// Level 1 — is this an understanding of a system?
	// These have a canonical home upstream (wireframe.md, scope.md), so
	// naming it counts. See "Delegation" in level3_structural.go.
	"components_listed":       orDelegated(hasNamedComponents),
	"relationships_described": orDelegated(hasRelationships),
	"tech_stack_specified":    orDelegated(hasTechStack),

	// Level 2 — is this a design?
	// The flow and the recorded decision live in wireframe.md; error
	// disposition and the boundary shapes are the document's own.
	"data_flow_defined":      orDelegated(hasDataFlow),
	"error_strategy_defined": hasErrorStrategy,
	"interfaces_described":   hasInterfaces,
	"tech_choices_rationale": orDelegated(hasTechRationale),

	// Level 3 — is this a blueprint? See level3Criteria.
	"file_paths_specified":   hasNamedUnits,
	"invariants_owned":       invariantsOwned,
	"falsifiers_assigned":    func(c string) bool { return invariantsCarry(c, lineNamesFalsifier) },
	"boundary_contracts":     hasBoundaryContract,
	"irreversible_order":     hasIrreversibleOrder,
	"uncertainties_declared": hasDeclaredUncertainties,
}

// VerifyDocument checks a document for internal consistency and assesses its level.
// checkCode selects whether references into the codebase are resolved.
// It is separate from projectRoot because the two questions are separate:
// a from-scratch spec has no code to check against, but it still lives in
// a bts project whose settings apply. Folding them together — passing ""
// as the root to mean "skip code checks" — turned --no-code into a
// blanket "skip everything that needs the project", and the section-span
// check went with it, on exactly the from-scratch documents where span
// discipline matters most.
func VerifyDocument(docPath string, projectRoot string, checkCode bool) (*VerifyResult, error) {
	data, err := os.ReadFile(docPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", docPath, err)
	}

	content := string(data)
	result := &VerifyResult{File: docPath}

	// 1. Assess document level
	result.Level = assessLevel(content)

	// 2. Check internal consistency
	checkInternalConsistency(content, result)

	// 3. If project has code, optionally check file/symbol references
	if projectRoot != "" && checkCode {
		checkCodeReferences(content, projectRoot, filepath.Dir(docPath), result)
	}

	// 4. Domain-specific structural checks.
	// domain.md: every invariant must have exactly one owner (Phase 4.4).
	base := filepath.Base(docPath)
	if strings.EqualFold(base, "domain.md") {
		appendIssues(result, CheckInvariantOwnership(docPath))
	}

	// 5. Wireframe anchor matching (Phase 3.3) + YAGNI gate (Phase 5.4).
	// draft.md: every wireframe path-id must have a corresponding
	// `<!-- path: wireframe.md#id -->` anchor, and every draft anchor
	// must resolve to a wireframe id. Enforced 1:1.
	// Separately, single-implementation interfaces without
	// `// YAGNI-justified:` raise major.
	if strings.EqualFold(base, "draft.md") {
		appendIssues(result, WireframeAnchorsForDraft(docPath))
		appendIssues(result, CheckInterfaceJustification(docPath))
	}

	// 5a. Falsifier coverage (draft.md / final.md). Every invariant the
	// spec declares must name what would prove it false. Runs on final.md
	// too because that is the document /bts-implement reads.
	if strings.EqualFold(base, "draft.md") || strings.EqualFold(base, "final.md") {
		appendIssues(result, CheckFalsifierCoverage(docPath))
		// Each ILLEGAL cell of domain.md § 4 beside it needs a tagged
		// test row.  Checked on draft.md too, so an untagged cell is
		// fixed in the loop, not first found once final.md exists and a
		// change means another round (bts #57).
		appendIssues(result, CheckIllegalCellFalsifiers(filepath.Join(filepath.Dir(docPath), "domain.md"), docPath))
	}
	// 5a'. A build recipe's final.md maps every In Scope item of scope.md
	// to what holds it (trial problem #103).
	if strings.EqualFold(base, "final.md") {
		appendIssues(result, CheckScopeCoverage(docPath))
	}
	// 5a''. A Known Uncertainty's Opens-with has to be rerunnable after the
	// session ends (trial problem #89).
	appendIssues(result, CheckEvidenceLocation(docPath, projectRoot))

	// 5b. Section span (draft.md / final.md). Findings scale with
	// section length at r=+0.95, so length is the one lever on the
	// loop's cost that is knowable before the loop runs. Settings are
	// read from the project the document belongs to; without a project
	// root there is nothing to read, so the check stands down.
	if strings.EqualFold(base, "draft.md") || strings.EqualFold(base, "final.md") {
		if projectRoot != "" {
			if st, serr := LoadSettings(projectRoot); serr == nil {
				appendIssues(result, CheckSectionSpan(docPath,
					st.Verify.MaxSectionLines, st.Verify.SectionSpanSeverity))
				appendIssues(result, CheckDocumentSpan(docPath,
					st.Verify.MaxDocumentLines, st.Verify.SectionSpanSeverity))
			}
		}
	}

	// 6. wireframe.md: responsibility line conjunction check (Phase 5.1).
	// Each node's responsibility must be a single-job sentence — "and",
	// "&", "및" signal two jobs that should split into two nodes.
	// Also check architect-decision header presence (Phase 5.3), and that
	// every `generate` row names its generator (trial problem #66), and that
	// every row's action is one bts knows (trial problem #104).
	if strings.EqualFold(base, "wireframe.md") {
		appendIssues(result, CheckWireframeResponsibilities(docPath))
		appendIssues(result, CheckArchitectDecisionHeader(docPath))
		appendIssues(result, CheckArchitectInvariantCoverage(docPath))
		appendIssues(result, CheckWireframeGenerateRows(docPath))
		appendIssues(result, CheckWireframeFileActions(docPath))
	}

	// A clean document is the common case at a stage's end, and its lists
	// print as [] rather than null, so a reader can loop over them (trial
	// problem #110: neat-wolf's reader failed twice on "issues": null).
	if result.Issues == nil {
		result.Issues = []Issue{}
	}
	if result.Level.Missing == nil {
		result.Level.Missing = []string{}
	}
	return result, nil
}

// appendIssues merges issues into the VerifyResult, incrementing the
// summary counters so the CLI exit code (which gates on critical/major)
// reflects all checker outputs, not just consistency.
func appendIssues(result *VerifyResult, issues []Issue) {
	for _, issue := range issues {
		result.Issues = append(result.Issues, issue)
		switch issue.Severity {
		case "critical":
			result.Summary.Critical++
		case "major":
			result.Summary.Major++
		case "minor":
			result.Summary.Minor++
		case "info":
			result.Summary.Info++
		}
		result.Summary.Checked++
	}
}

// assessLevel evaluates the document against the level criteria.
//
// Levels 1 and 2 are lexical: they ask whether the document reads like an
// understanding or a design, and keyword presence is a fair proxy for
// that. Level 3 is structural (see level3Criteria), so it needs the
// original text — identifiers, paths and table rows do not survive
// lower-casing intact.
func assessLevel(content string) LevelScore {
	checklist := make(map[string]bool)
	var missing []string

	// Check Level 1 criteria
	l1Met := 0
	for _, c := range level1Criteria {
		met := checkCriterion(content, c)
		checklist[c] = met
		if met {
			l1Met++
		} else {
			missing = append(missing, fmt.Sprintf("[L1] %s", c))
		}
	}

	// Check Level 2 criteria
	l2Met := 0
	for _, c := range level2Criteria {
		met := checkCriterion(content, c)
		checklist[c] = met
		if met {
			l2Met++
		} else {
			missing = append(missing, fmt.Sprintf("[L2] %s", c))
		}
	}

	// Check Level 3 criteria
	l3Met := 0
	for _, c := range level3Criteria {
		met := checkCriterion(content, c)
		checklist[c] = met
		if met {
			l3Met++
		} else {
			missing = append(missing, fmt.Sprintf("[L3] %s", c))
		}
	}

	// Calculate level as weighted score
	l1Score := float64(l1Met) / float64(len(level1Criteria))
	l2Score := float64(l2Met) / float64(len(level2Criteria))
	l3Score := float64(l3Met) / float64(len(level3Criteria))

	level := l1Score
	if l1Score >= 0.7 {
		level = 1.0 + l2Score
	}
	if l1Score >= 0.7 && l2Score >= 0.7 {
		level = 2.0 + l3Score
	}

	return LevelScore{
		Level:     level,
		Checklist: checklist,
		Missing:   missing,
	}
}

// checkCriterion reports whether the document satisfies one criterion.
// An unknown criterion is not met: with no predicate there is nothing to
// judge it by, and answering "met" would drop it from the Missing list
// without anyone having addressed it.
func checkCriterion(content string, criterion string) bool {
	predicate, ok := structuralCriteria[criterion]
	if !ok {
		return false
	}
	return predicate(content)
}

// checkInternalConsistency finds contradictions within the document.
func checkInternalConsistency(content string, result *VerifyResult) {
	lines := strings.Split(content, "\n")

	// Check for term inconsistency: same concept called different names
	terms := extractDefinedTerms(content)
	for _, conflict := range findTermConflicts(terms) {
		result.Issues = append(result.Issues, Issue{
			Category: "consistency",
			Claim:    conflict,
			Severity: SeverityMajor,
			Detail:   "Same concept appears to be called different names",
		})
		result.Summary.Major++
		result.Summary.Checked++
	}

	// Check for duplicated sections
	headers := extractHeaders(lines)
	for _, dup := range findDuplicateHeaders(headers) {
		result.Issues = append(result.Issues, Issue{
			Category: "consistency",
			Claim:    dup,
			Severity: SeverityMinor,
			Detail:   "Duplicate section header",
		})
		result.Summary.Minor++
		result.Summary.Checked++
	}
}

// trackedFiles lists the repository's tracked files once, on the first
// missing path, for checkCodeReferences' tail match.
type trackedFiles struct {
	loaded bool
	files  []string
}

// withTail returns the tracked files whose path ends with "/"+rel, so a
// module-relative path in a monorepo can be told from a missing file.
// Outside a git repository it returns nothing and the old rule stands.
func (t *trackedFiles) withTail(root, rel string) []string {
	if !t.loaded {
		t.loaded = true
		cmd := exec.Command("git", "-C", root, "ls-files")
		if out, err := cmd.Output(); err == nil {
			t.files = strings.Split(strings.TrimSpace(string(out)), "\n")
		}
	}
	tail := "/" + strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
	var out []string
	for _, f := range t.files {
		if strings.HasSuffix("/"+f, tail) {
			out = append(out, f)
		}
	}
	return out
}

// checkCodeReferences verifies file/symbol references against actual code.
// Only runs when projectRoot has code files.
//
// A path is looked up under the project root and, failing that, beside the
// document (a recipe's own `research/v1.md`).  A path that starts at `~/`
// or `/` is outside the project and not checked, and so is one through a
// node_modules directory.  A dot-prefixed path (`.bts/...`) keeps its dot.
// A missing path named only inside a fenced code block other than a
// mermaid diagram is an example or test data, info (bts #27).  A file the
// document or the recipe's wireframe says will be created is info, not a
// missing file (trial problem #4: four of five domain-verify criticals on
// true-shark, three of five on r-003, were these), and so is a file a
// wireframe `delete` row removes, once it is gone (bts #55).  In a build
// or blueprint recipe whose wireframe does not exist yet, nothing can plan
// a file, so a missing one is info until the wireframe decides (bts #19,
// #60).
func checkCodeReferences(content string, projectRoot, docDir string, result *VerifyResult) {
	planned := plannedFiles(docDir)
	deleted := deletedFiles(docDir)
	completed := docDir != "" && recipePhaseOf(docDir) == "complete"
	beforeWireframe := wireframePending(docDir)
	var tracked trackedFiles
	filePaths := extractFilePaths(content)
	inProse := map[string]bool{}
	for _, fp := range extractFilePaths(outsideFences(content)) {
		inProse[fp] = true
	}
	for _, fp := range filePaths {
		if strings.HasPrefix(fp, "~/") || strings.HasPrefix(fp, "/") || underNodeModules(fp) {
			continue
		}
		result.Summary.Checked++
		absPath := filepath.Join(projectRoot, fp)
		if _, err := os.Stat(absPath); os.IsNotExist(err) && docDir != "" {
			if _, derr := os.Stat(filepath.Join(docDir, fp)); derr == nil {
				continue
			}
		}
		if _, err := os.Stat(absPath); os.IsNotExist(err) {
			key := filepath.ToSlash(filepath.Clean(fp))
			if deleted[key] && !planned[key] {
				// A delete row's file is meant to be gone once the change
				// is made (bts #55).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   "Removed, as the wireframe's delete row plans",
				})
				result.Summary.Info++
			} else if completed && planned[key] {
				// In a completed recipe a planned file that is gone is drift,
				// not a file to be created: after true-shark completed, a PR
				// review deleted one and verify still called it "to be
				// created" (trial problem #92).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityMajor,
					Detail:   "Planned (create) in the wireframe, and gone after the recipe completed: the code moved on without the spec",
				})
				result.Summary.Major++
			} else if isCreateReference(content, fp) || planned[filepath.ToSlash(filepath.Clean(fp))] {
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   "File to be created (not yet existing)",
				})
				result.Summary.Info++
			} else if matches := tracked.withTail(projectRoot, fp); len(matches) == 1 {
				// A module-relative path in a monorepo: loop/x.py for
				// agent_server/loop/x.py (trial problem #95).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   fmt.Sprintf("Resolves to %s, the one tracked file with this tail", matches[0]),
				})
				result.Summary.Info++
			} else if len(matches) > 1 {
				shown := matches
				if len(shown) > 5 {
					shown = shown[:5]
				}
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityMajor,
					Detail:   fmt.Sprintf("%d tracked files end with this path (%s): name the one meant from the project root", len(matches), strings.Join(shown, ", ")),
				})
				result.Summary.Major++
			} else if cands := plannedByTail(planned, fp); len(cands) == 1 && completed {
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityMajor,
					Detail:   fmt.Sprintf("Planned (create) in the wireframe as %s, and gone after the recipe completed: the code moved on without the spec", cands[0]),
				})
				result.Summary.Major++
			} else if len(cands) == 1 {
				// A shorter name for a file the wireframe plans to create:
				// a diagram label (trial problem #129).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   fmt.Sprintf("File to be created (not yet existing): %s in the wireframe", cands[0]),
				})
				result.Summary.Info++
			} else if len(cands) > 1 {
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityMajor,
					Detail:   fmt.Sprintf("%d files the wireframe plans to create match this path (%s): name the one meant from the project root", len(cands), strings.Join(cands, ", ")),
				})
				result.Summary.Major++
			} else if beforeWireframe {
				// The domain model comes before the wireframe, and names
				// the files the change will create (bts #19, #60).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   "Not found, and the recipe has no wireframe yet to plan it: once wireframe.md exists, its File Structure must create it or the reference counts as missing",
				})
				result.Summary.Info++
			} else if !inProse[fp] {
				// Named only in a fenced code block: an example or test
				// data, such as the href cases of a debug spec (bts #27).
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityInfo,
					Detail:   "Not found, and named only inside a fenced code block, read as an example or test data rather than a project file",
				})
				result.Summary.Info++
			} else {
				result.Issues = append(result.Issues, Issue{
					Category: "file_ref",
					Claim:    fp,
					Severity: SeverityCritical,
					Detail: fmt.Sprintf("Referenced file does not exist: %s (if the path is an example or test data, "+
						"not a project file, put it in a fenced code block rather than rewording it)", absPath),
				})
				result.Summary.Critical++
			}
		}
	}

	// Symbol references
	symbols := extractSymbolRefs(content)
	for _, sym := range symbols {
		if sym.File == "" {
			continue
		}
		result.Summary.Checked++
		absFile := filepath.Join(projectRoot, sym.File)
		if _, err := os.Stat(absFile); os.IsNotExist(err) {
			continue
		}
		if !grepSymbol(absFile, sym.Name) {
			result.Issues = append(result.Issues, Issue{
				Category: "symbol_ref",
				Claim:    fmt.Sprintf("%s in %s", sym.Name, sym.File),
				Severity: SeverityCritical,
				Detail:   fmt.Sprintf("Symbol '%s' not found in %s", sym.Name, sym.File),
			})
			result.Summary.Critical++
		}
	}
}

// isCreateReference checks if a file path is mentioned as "to be created" rather than existing.
// isCreateReference reports whether the document says filePath will be
// created, with the path bare or in backticks ("`src/x.cs` (new)").
func isCreateReference(content, filePath string) bool {
	return createPhrase(content, filePath) || createPhrase(content, "`"+filePath+"`")
}

// plannedFiles are the files the recipe's wireframe will create, from its
// File Structure rows, and the files its `generate` rows' generators write
// (one may not exist yet: trial problem #66); empty when the document is
// not in a recipe.
// plannedByTail finds the planned (create or generate) files a shorter
// reference names: those whose path ends with it by segments, or failing
// that, those with the same file name whose directories hold the
// reference's directories in order.  A diagram names files briefly, and an
// exact match missed the very files a design is about: on cool-crow
// `Tests/SwapLinkTests.swift` named the planned
// `app/Tests/SlackPRRelayKitTests/SwapLinkTests.swift` (trial problem #129).
func plannedByTail(planned map[string]bool, ref string) []string {
	ref = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(ref)), "./")
	var refDirs []string
	if d := path.Dir(ref); d != "." {
		refDirs = strings.Split(d, "/")
	}
	var tails, names []string
	for p := range planned {
		switch {
		case strings.HasSuffix("/"+p, "/"+ref):
			tails = append(tails, p)
		case path.Base(p) == path.Base(ref) && dirsInOrder(strings.Split(path.Dir(p), "/"), refDirs):
			names = append(names, p)
		}
	}
	out := tails
	if len(out) == 0 {
		out = names
	}
	sort.Strings(out)
	return out
}

// dirsInOrder reports whether want's directories appear in have in order,
// not necessarily side by side.
func dirsInOrder(have, want []string) bool {
	i := 0
	for _, h := range have {
		if i < len(want) && h == want[i] {
			i++
		}
	}
	return i == len(want)
}

func plannedFiles(docDir string) map[string]bool {
	out := map[string]bool{}
	if docDir == "" {
		return out
	}
	data, err := os.ReadFile(filepath.Join(docDir, "wireframe.md"))
	if err != nil {
		return out
	}
	for _, k := range ParseWireframeFileTable(string(data)) {
		if strings.EqualFold(strings.TrimSpace(k.Action), "create") {
			out[filepath.ToSlash(filepath.Clean(strings.TrimSpace(k.Path)))] = true
		}
	}
	for _, g := range ParseWireframeGenerateRows(string(data)) {
		out[filepath.ToSlash(filepath.Clean(strings.TrimSpace(g.Path)))] = true
	}
	return out
}

// wireframePending reports whether docDir is a build or blueprint recipe,
// the types that plan their files in a wireframe, whose wireframe.md does
// not exist yet.
func wireframePending(docDir string) bool {
	if docDir == "" {
		return false
	}
	switch recipeTypeOf(docDir) {
	case "build", "blueprint":
	default:
		return false
	}
	_, err := os.Stat(filepath.Join(docDir, "wireframe.md"))
	return os.IsNotExist(err)
}

// deletedFiles are the files the recipe's wireframe removes, from its File
// Structure `delete` rows; empty when the document is not in a recipe.
func deletedFiles(docDir string) map[string]bool {
	out := map[string]bool{}
	if docDir == "" {
		return out
	}
	data, err := os.ReadFile(filepath.Join(docDir, "wireframe.md"))
	if err != nil {
		return out
	}
	for _, k := range ParseWireframeFileTable(string(data)) {
		if strings.EqualFold(strings.TrimSpace(k.Action), "delete") {
			out[filepath.ToSlash(filepath.Clean(strings.TrimSpace(k.Path)))] = true
		}
	}
	return out
}

func createPhrase(content, filePath string) bool {
	createPatterns := []string{
		filePath + "를 생성",
		filePath + " 생성",
		"create " + filePath,
		"Create " + filePath,
		"생성:" + filePath,
		filePath + " (create)",
		filePath + " (new)",
		filePath + " action=\"create\"",
	}
	for _, p := range createPatterns {
		if strings.Contains(content, p) {
			return true
		}
	}
	return false
}

// --- Helper functions ---

// filePathRe captures a path with its prefix: `~/` and `/` (outside the
// project), `./`, `../` and a leading dot (`.bts/...`), which the old
// pattern dropped, turning `.bts/specs/x.md` into a missing `bts/specs/x.md`.
// `~/` and `/` keep a dot segment after them: without it `~/.claude/x.md`
// matched from `.claude/`, lost its `~/` and was looked up in the project
// (bts #27).
var filePathRe = regexp.MustCompile(`(?:` + "`" + `)?((?:~/\.?|/\.?|\.\./|\./|\.)?[a-zA-Z0-9_][a-zA-Z0-9_./-]*\.[a-zA-Z0-9]{1,10})(?:` + "`" + `)?`)

type symbolRef struct {
	Name string
	File string
}

// extractFilePaths lists the paths content names, each once.  A match
// followed by a letter or digit is a dotted name cut short, not a path:
// `com.example/.MainActivity` matched as `com.example/.MainActivi`, its
// class name read as a ten-letter extension (bts #91).
func extractFilePaths(content string) []string {
	matches := filePathRe.FindAllStringSubmatchIndex(content, -1)
	seen := make(map[string]bool)
	var paths []string
	for _, m := range matches {
		fp := content[m[2]:m[3]]
		if m[3] < len(content) && isWordByte(content[m[3]]) {
			continue
		}
		if !strings.Contains(fp, "/") {
			continue
		}
		if strings.HasPrefix(fp, "http") {
			continue
		}
		if strings.Contains(fp, ".com/") || strings.Contains(fp, ".io/") || strings.Contains(fp, ".in/") || strings.Contains(fp, ".org/") {
			continue
		}
		if !seen[fp] {
			seen[fp] = true
			paths = append(paths, fp)
		}
	}
	return paths
}

// outsideFences returns content with the lines of each fenced code block
// blanked, except a mermaid block: a diagram names the files of a design,
// which must exist or be planned, while other fenced blocks hold examples
// and test data (bts #27).
func outsideFences(content string) string {
	lines := strings.Split(content, "\n")
	inFence, keep := false, false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			if !inFence {
				keep = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(t, "`~")), "mermaid")
			}
			inFence = !inFence
			if !keep {
				lines[i] = ""
			}
			continue
		}
		if inFence && !keep {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// underNodeModules reports a path through a node_modules directory, which
// is never tracked and is relative to a package directory, not to the
// project root (bts #27).
func underNodeModules(fp string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(fp), "/") {
		if seg == "node_modules" {
			return true
		}
	}
	return false
}

func extractSymbolRefs(content string) []symbolRef {
	colonRe := regexp.MustCompile("`([a-zA-Z0-9_./-]+\\.[a-zA-Z]+):([a-zA-Z_][a-zA-Z0-9_]*)`")
	var refs []symbolRef
	for _, line := range strings.Split(content, "\n") {
		for _, m := range colonRe.FindAllStringSubmatch(line, -1) {
			refs = append(refs, symbolRef{File: m[1], Name: m[2]})
		}
	}
	return refs
}

func extractDefinedTerms(content string) map[string][]int {
	// Simple: find **bold** terms and track line numbers
	boldRe := regexp.MustCompile(`\*\*([^*]+)\*\*`)
	terms := make(map[string][]int)
	for i, line := range strings.Split(content, "\n") {
		for _, m := range boldRe.FindAllStringSubmatch(line, -1) {
			term := strings.ToLower(strings.TrimSpace(m[1]))
			terms[term] = append(terms[term], i+1)
		}
	}
	return terms
}

func findTermConflicts(terms map[string][]int) []string {
	// Placeholder: in future, use edit distance to find similar but different terms
	return nil
}

func extractHeaders(lines []string) []string {
	var headers []string
	for _, line := range lines {
		if strings.HasPrefix(line, "#") {
			headers = append(headers, strings.TrimSpace(line))
		}
	}
	return headers
}

func findDuplicateHeaders(headers []string) []string {
	seen := make(map[string]bool)
	var dups []string
	for _, h := range headers {
		if seen[h] {
			dups = append(dups, h)
		}
		seen[h] = true
	}
	return dups
}

func grepSymbol(filePath, symbol string) bool {
	cmd := exec.Command("grep", "-q", symbol, filePath)
	return cmd.Run() == nil
}

// FormatResult formats verify result as human-readable JSON.
func FormatResult(result *VerifyResult) (string, error) {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
