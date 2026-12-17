package engine

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// SeeCode records the recipe's code as an interrogate round's adversaries
// copy it: the files CodeHash covers, or the git tree when the recipe
// names none (a fix recipe). nil outside a git repository for the latter.
func SeeCode(root, recipeID string) (*state.CodeSeen, error) {
	if files := CodeFiles(root, recipeID); len(files) > 0 {
		return state.SeeFiles(root, files)
	}
	return state.SeeTree(root)
}

// InterrogateDrift is what changed in the recipe's code since the current
// interrogate round's adversaries took their copies, counting only files
// that can carry behaviour: tests are left out (the interrogate skill asks
// for a regression test per fix) and so are documentation files and the
// agent's own tooling (.claude/, .bts/, .verify/).  When the
// run kept the code it saw (a git repository, bts 0.25 on), a file whose
// change is comments only, or only what a rebase or merge brought in from
// upstream, is set aside in CommentOnly or Upstream and does not count
// (trial problems #139 and #140); a file the round did not list is
// compared with the commit it recorded (bts #56).  Each counted file
// carries the line ranges that changed.  ok=false when the run recorded
// nothing to compare
// with: a run written before the record existed, or one taken outside a
// git repository for a recipe that names no code files.
func InterrogateDrift(root, recipeID string, run *state.InterrogateRun) (state.CodeChange, bool, error) {
	if run == nil || run.Seen == nil {
		return state.CodeChange{}, false, nil
	}
	c, err := run.Seen.Since(root, CodeFiles(root, recipeID))
	if err != nil {
		return state.CodeChange{}, false, err
	}
	rule := LoadPathRule(root)
	raw := state.CodeChange{Added: rescopeCounted(rule, c.Added), Changed: rescopeCounted(rule, c.Changed)}
	return refineDrift(root, run.Seen, raw), true, nil
}

// RescopeVerdict is what the freshness half of interrogate_clean says
// about a run.  Block is set when a scoped round must attack the change
// before the gate passes; Notice when the change is as large but the
// recipe has held its budget of scoped rounds, so the gate passes without
// one and says so.  Both are "" for a small change.
type RescopeVerdict struct {
	Block  string
	Notice string
}

// CheckInterrogateRescope is the freshness half of gate interrogate_clean
// (trial problem #52): when the code changed beyond the rule since the
// current round's copies were made, a scoped round must attack the change
// before the gate passes. The rule: a code file the adversaries did not
// see (a new one), or more than interrogate.rescope_files changed code
// files. A smaller change keeps the cheap path, the tests, falsifiers and
// drives rerun on the current code.
//
// interrogate.max_rescope_rounds is the budget: once the run has held that
// many scoped rounds, a large change no longer requires another (trial
// problem #140: every fix round touched the same three files, so each
// forced the next and the recipe did not converge).  The tests, falsifiers
// and drives still rerun on the current code, and the Notice says that the
// budget, not a round, let the change through.  s is taken as LoadSettings
// gives it: a field of 0 or less reads as no budget and as no file allowed.
func CheckInterrogateRescope(change state.CodeChange, run *state.InterrogateRun, s InterrogateSettings, recipeID string) RescopeVerdict {
	limit, budget := s.RescopeFiles, s.MaxRescopeRounds
	if len(change.Added) == 0 && len(change.Changed) <= limit {
		return RescopeVerdict{}
	}
	var parts []string
	if len(change.Added) > 0 {
		parts = append(parts, fmt.Sprintf("new code file(s) the adversaries never saw: %s", strings.Join(change.Added, ", ")))
	}
	if len(change.Changed) > limit {
		parts = append(parts, fmt.Sprintf("%d changed code files (more than %d): %s",
			len(change.Changed), limit, strings.Join(change.Changed, ", ")))
	}
	what := strings.Join(parts, "; ") + notCounted(change)
	round := 1
	if run != nil {
		round = run.CurrentRound()
	}
	if held := round - 1; budget > 0 && held >= budget {
		return RescopeVerdict{Notice: fmt.Sprintf("The code changed beyond the rescope rule since round %d's copies (%s), "+
			"but %s has held %d scoped round(s), its budget (interrogate.max_rescope_rounds: %d), so no further round is required: "+
			"the tests, falsifiers and drives rerun on the current code instead. A scoped round is still open to you: "+
			"`bts interrogate prepare %s --rescope`.", round, what, recipeID, held, budget, recipeID)}
	}
	return RescopeVerdict{Block: fmt.Sprintf("The code changed too much since the adversaries' copies to rely on that interrogate run: %s. "+
		"Run a scoped one on the changed files: `bts interrogate prepare %s --rescope` (one adversary), spawn it, "+
		"then `bts interrogate verify %s`.", what, recipeID, recipeID)}
}

// notCounted names the files a change set aside, for a message.
func notCounted(c state.CodeChange) string {
	var parts []string
	if len(c.CommentOnly) > 0 {
		parts = append(parts, "comments only: "+strings.Join(c.CommentOnly, ", "))
	}
	if len(c.Upstream) > 0 {
		parts = append(parts, "changed only upstream: "+strings.Join(c.Upstream, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (not counted, " + strings.Join(parts, "; ") + ")"
}

// InterrogateRescope reads a run's drift and the project's budget and
// applies the rule.  ok=false when the run recorded nothing to compare
// with, as InterrogateDrift.
func InterrogateRescope(root, recipeID string, run *state.InterrogateRun) (RescopeVerdict, bool, error) {
	change, ok, err := InterrogateDrift(root, recipeID, run)
	if err != nil || !ok {
		return RescopeVerdict{}, ok, err
	}
	s := DefaultSettings().Interrogate
	if st, serr := LoadSettings(root); serr == nil {
		s = st.Interrogate
	}
	return CheckInterrogateRescope(change, run, s, recipeID), true, nil
}

// rescopeCounted keeps the paths that count toward a rescope: code under
// the project's PathRule, documentation left out, and so is the agent's
// own tooling (state.IsToolingPath: .claude/, .bts/, .verify/), such as a
// drive's flows under .claude/skills, which no adversary attacks (bts
// #167: one edited flow started a scoped round).
func rescopeCounted(rule PathRule, paths []string) []string {
	var out []string
	for _, p := range paths {
		if !rule.IsTest(p) && !isDocPath(p) && !state.IsToolingPath(p) {
			out = append(out, p)
		}
	}
	return out
}

// isDocPath reports whether a path is documentation, not code.
func isDocPath(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".md", ".mdx", ".markdown", ".rst", ".adoc", ".txt":
		return true
	}
	return false
}

// PathRule tells a test from code for every check that asks: the
// interrogate rescope count, `bts falsifier mutate` and `bts interrogate
// pin`, interrogate's scope and repro checks, the import and modify-scope
// checks, and the spec-phase hook.  One rule, so they cannot disagree.
//
// By default a path is a test when it looks like one (looksLikeTest): a
// test-named directory such as tests/ anywhere in it, or a test file name.
// implement.code_paths names directories that hold code although they sit
// under such a directory, such as a test-only simulator kept in tests/ so
// that it never ships (bts #324).  Under the longest code path that holds
// it, a path is judged by the rest of its path only: tests/sim/conductor.py
// is code, while tests/sim/test_conductor.py and tests/sim/tests/a.py are
// still tests.  A code path that names a file is judged by its file name.
// The zero PathRule is the default.
type PathRule struct {
	codePaths []string
}

// NewPathRule makes the rule for the code paths given, relative to the
// project root.
func NewPathRule(codePaths []string) PathRule {
	var r PathRule
	for _, c := range codePaths {
		c = strings.Trim(filepath.ToSlash(filepath.Clean(strings.TrimSpace(c))), "/")
		if c != "" && c != "." {
			r.codePaths = append(r.codePaths, c)
		}
	}
	return r
}

// LoadPathRule reads implement.code_paths from the project's settings.
// Without a root or a readable settings file it is the default rule.
func LoadPathRule(root string) PathRule {
	if root == "" {
		return PathRule{}
	}
	s, err := LoadSettings(root)
	if err != nil {
		return PathRule{}
	}
	return NewPathRule(s.Implement.CodePaths)
}

// IsTest reports whether a project-relative path is a test or test
// support file under the rule.
func (r PathRule) IsTest(p string) bool {
	p = filepath.ToSlash(filepath.Clean(p))
	rest, under := p, ""
	for _, c := range r.codePaths {
		switch {
		case p == c && len(c) > len(under):
			rest, under = filepath.Base(p), c
		case strings.HasPrefix(p, c+"/") && len(c) > len(under):
			rest, under = strings.TrimPrefix(p, c+"/"), c
		}
	}
	return looksLikeTest(rest)
}

// looksLikeTest reports whether a path looks like a test or test support
// file.  Every check reads it through a PathRule.
//
// A directory counts when one of its dot-separated parts is a test word in
// any case, or a PascalCase name ending in Tests: .NET test projects are
// named `Work.Module.Tests.Unit` or `MyApp.UnitTests`, and Carepatron keeps
// its suites under `tests.component`.  A C# file named `*Tests.cs` counts
// too; `*Test.cs` does not, since `ABTest.cs` is ordinary code.  Without
// these, .NET unit tests read as production code to interrogate and
// mutation (trial problem #79, AGEN-53).
func looksLikeTest(p string) bool {
	base := filepath.Base(p)
	for _, seg := range strings.Split(filepath.ToSlash(filepath.Dir(p)), "/") {
		for _, part := range strings.Split(seg, ".") {
			switch strings.ToLower(part) {
			case "test", "tests", "__tests__", "spec", "specs", "testdata":
				return true
			}
			if len(part) > len("Tests") && strings.HasSuffix(part, "Tests") {
				return true
			}
		}
	}
	switch {
	case base == "conftest.py",
		strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"),
		strings.HasSuffix(base, "_test.py"),
		strings.HasSuffix(base, "_test.go"),
		strings.HasSuffix(base, "Tests.cs"):
		return true
	}
	for _, mid := range []string{".test.", ".spec."} {
		if strings.Contains(base, mid) {
			return true
		}
	}
	return false
}

// RecheckStale says whether a recorded run of a finding's command no
// longer describes the code, and which of the files it covered changed.
// With no fingerprint now (outside git, no task file) nothing is stale;
// with none recorded, or another fingerprint than now, it is, unless the
// run recorded the files behind its fingerprint (run.CodeFiles) and root
// is given: then only a change to one of those files makes it stale.
func RecheckStale(root string, run *state.InterrogateRun, rc *state.CommandRun, currentHash string) (bool, []string) {
	switch {
	case currentHash == "":
		return false, nil
	case rc == nil:
		return true, nil
	case rc.CodeHash == currentHash:
		return false, nil
	}
	files := run.CodeFiles[rc.CodeHash]
	if root == "" || len(files) == 0 {
		return true, nil
	}
	changed := FilesChangedSince(root, files)
	return len(changed) > 0, changed
}

// CheckInterrogateClean is gate interrogate_clean on the project at root:
// an interrogate run was prepared and verified, and every finding that
// failed again on a fresh copy is fixed on the current code or waived with
// a reason. It returns "" when the gate is met.
//
// A fixed finding's recheck whose run recorded the files behind its
// fingerprint (state.InterrogateRun.CodeFiles) is stale only when one of
// those files changed, and the message names them: a task list that names
// one more file moves the fingerprint, and read alone it said "the code
// changed" with nothing changed (bts #162).  A recheck with no such
// record, or root "" (no project to read), keeps the fingerprint rule.
func CheckInterrogateClean(root string, run *state.InterrogateRun, currentHash, recipeID string) string {
	if run == nil {
		return fmt.Sprintf("No interrogate run. Adversaries must try to break the change before it is done: "+
			"run /bts-interrogate %s (bts interrogate prepare, the adversaries, then bts interrogate verify).", recipeID)
	}
	if run.VerifiedAt == "" {
		return fmt.Sprintf("The interrogate run was prepared but not verified. Run `bts interrogate verify %s` once every adversary has written its report.", recipeID)
	}
	var open, stale, placed []string
	changed := map[string]bool{}
	for _, f := range run.Findings {
		switch f.Status {
		case state.InterrogateReproduced:
			open = append(open, f.ID)
		case state.InterrogateFixed:
			// A pin whose revert was placed with less context, before bts
			// #268, may have reverted other lines than the fix, so it shows
			// nothing about the fix (bts #299).  A recheck reruns its test,
			// which passes, and cannot clear it: only a new pin does, and
			// that refreshes the recheck too, so it is told as placed only.
			if f.Pin != nil && f.Pin.Revert.Placed() {
				placed = append(placed, f.ID)
				continue
			}
			if isStale, files := RecheckStale(root, run, f.Recheck, currentHash); isStale {
				stale = append(stale, f.ID)
				for _, c := range files {
					changed[c] = true
				}
			}
		}
	}
	which := ""
	if len(changed) > 0 {
		names := make([]string, 0, len(changed))
		for c := range changed {
			names = append(names, c)
		}
		sort.Strings(names)
		which = " (" + strings.Join(names, ", ") + ")"
	}
	var msgs []string
	switch {
	case len(open) == 0 && len(stale) > 0:
		// Nothing is open: the fixes stand until a recheck says otherwise,
		// so the step is the recheck alone, not a fix.
		msgs = append(msgs, fmt.Sprintf("The code changed after %s was rechecked%s, so the recheck no longer describes it; nothing is open to fix. "+
			"Run `bts interrogate verify %s --recheck`.", strings.Join(stale, ", "), which, recipeID))
	case len(open) > 0:
		parts := []string{fmt.Sprintf("%s reproduced and not fixed", strings.Join(open, ", "))}
		if len(stale) > 0 {
			parts = append(parts, fmt.Sprintf("the code changed after %s was rechecked%s", strings.Join(stale, ", "), which))
		}
		msgs = append(msgs, fmt.Sprintf("Interrogate findings are open: %s. Fix each and run `bts interrogate verify %s --recheck`; "+
			"a fix that refuses the input another way than the finding's command asserts is closed by its regression test, through "+
			"`bts interrogate pin %s --finding <id> --cmd \"<test>\" --revert <file> --expect \"<test id>\"`; "+
			"leave one unfixed only with the user's agreement, through `bts interrogate waive %s --finding <id> --reason \"...\"`.",
			strings.Join(parts, "; "), recipeID, recipeID, recipeID))
	}
	if len(placed) > 0 {
		msgs = append(msgs, fmt.Sprintf("The pin that closed %s placed its revert with less context (git apply -C1 or -C0, before bts #268), "+
			"so it may have reverted other lines than the fix and shows nothing about it; a recheck cannot clear that. "+
			"Pin each again with a revert that applies as written, through "+
			"`bts interrogate pin %s --finding <id> --cmd \"<its test>\" --revert <file> --expect \"<its test id>\"`, "+
			"starting from the revert stored for it, interrogate/pins/<id>.patch in the recipe's directory.", strings.Join(placed, ", "), recipeID))
	}
	return strings.Join(msgs, " ")
}
