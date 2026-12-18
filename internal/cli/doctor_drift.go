package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Config-drift checks. settings.yaml and .mcp.json are user-owned
// (preserved by `bts update`), so template-default changes never reach
// existing projects — doctor is where that drift becomes visible.

// activeReviewerSecurityRe matches an UNCOMMENTED reviewer_security
// override inside the agents block (two-space indent per template).
var activeReviewerSecurityRe = regexp.MustCompile(`(?m)^\s+reviewer_security\s*:\s*\S`)

// activeForkModelRe matches an UNCOMMENTED model key for an agent that runs
// as a skill fork (skill `agent:`). Those keys never did anything: the fork
// runs on the agent file's `model:`, and `bts update` rewrites agent files.
var activeForkModelRe = regexp.MustCompile(`(?m)^\s+(verifier|auditor|simulator|defender)\s*:\s*\S`)

// checkConfigDrift inspects user-owned config files for stale defaults.
// All findings are warnings — the user may have set them intentionally.
func checkConfigDrift(root string) []doctorIssue {
	var issues []doctorIssue

	settingsPath := filepath.Join(root, ".bts", "config", "settings.yaml")
	if data, err := os.ReadFile(settingsPath); err == nil {
		if activeReviewerSecurityRe.Match(data) {
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "config",
				message: "settings.yaml has an active `reviewer_security:` override — the default moved to the session model in v0.9.x (security review is recall-bound; sonnet misses semantic flaws the rebuttal can't rescue)",
				fix:     "comment the line out to adopt the session-model default, or keep it if the override is intentional",
			})
		}
		if matches := activeForkModelRe.FindAllSubmatch(data, -1); len(matches) > 0 {
			names := make([]string, 0, len(matches))
			for _, m := range matches {
				names = append(names, string(m[1]))
			}
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "config",
				message: fmt.Sprintf("settings.yaml sets a model for %s, which runs as a skill fork on its agent file's `model:` — the key has no effect", strings.Join(names, ", ")),
				fix:     "delete the line; a fork's model is the agent file's `model:` (.claude/agents/bts-<name>.md), and bts update rewrites that file",
			})
		}
	}

	mcpPath := filepath.Join(root, ".mcp.json")
	if data, err := os.ReadFile(mcpPath); err == nil {
		content := string(data)
		if strings.Contains(content, "context7") && !strings.Contains(content, "CONTEXT7_API_KEY") {
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "config",
				message: ".mcp.json runs Context7 without the CONTEXT7_API_KEY passthrough — anonymous free tier only (IP rate limits)",
				fix:     "copy the ${CONTEXT7_API_KEY:+--api-key ...} args from the current template .mcp.json; export the key in your shell profile to raise limits",
			})
		}
	}

	return issues
}

// checkCompleteDrift reports a completed recipe whose code moved on: a
// file its wireframe planned to create that is gone, and a code
// fingerprint unlike the one its last test run covered.  After true-shark
// completed, a PR review deleted WorkItemNumber.cs and changed the code,
// and doctor and validate stayed clean (trial problem #92).
func checkCompleteDrift(root, recipeID string) []doctorIssue {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil || r == nil || r.Phase != "complete" {
		return nil
	}
	// Fix recipes that amend this one (trial problem #90): a completed one
	// answers for the files it touched; one in progress is named.
	am := amendmentsOfFull(root, recipeID)
	answered, inProgress := am.answered, am.inProgress
	fix := "the code moved on after completion; " + amendAdvice(root, recipeID)
	note := ""
	if len(inProgress) > 0 {
		note = fmt.Sprintf(" (being amended by %s)", strings.Join(inProgress, ", "))
		fix = "finish the amending fix recipe; its records then answer for the files it touches"
	}
	// Other items of its feature (bts #149).
	if len(am.siblingsRunning) > 0 {
		note += fmt.Sprintf(" (being changed by %s, of the same feature)", strings.Join(am.siblingsRunning, ", "))
		fix = "if the change is that item's, finish it: the files it changed are recorded at its completion and then answer for these; " + amendAdvice(root, recipeID)
	}
	if len(am.unrecorded) > 0 {
		note += fmt.Sprintf(" (%s, of the same feature, changes its files but completed with no record of what it changed, so bts cannot tell whether this is that change)", strings.Join(am.unrecorded, ", "))
	}

	var issues []doctorIssue
	if data, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "wireframe.md")); err == nil {
		var gone []string
		for _, k := range engine.ParseWireframeFileTable(string(data)) {
			if k.Action != "create" || answered[k.Path] {
				continue
			}
			if _, serr := os.Stat(filepath.Join(root, k.Path)); os.IsNotExist(serr) {
				gone = append(gone, k.Path)
			}
		}
		if len(gone) > 0 {
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "drift",
				message: fmt.Sprintf("%s is complete, but files its wireframe created are gone%s: %s", recipeID, note, strings.Join(gone, ", ")),
				fix:     fix,
			})
		}
	}
	tr, _ := state.LoadTestResults(root, recipeID)
	msg, judged := fingerprintDrift(root, r, tr, am)
	if msg != "" {
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "drift",
			message: msg + note,
			fix:     fix,
		})
	}
	// Changed later by another item, as its record says: history, not a
	// fix to make.
	if msg == "" && judged && len(am.siblings) > 0 && len(issues) == 0 {
		issues = append(issues, doctorIssue{
			level:   "info",
			section: "drift",
			message: fmt.Sprintf("files of %s changed later by %s, as its record says", recipeID, strings.Join(am.siblings, "; ")),
		})
	}
	return issues
}

// amendments is what the fix recipes amending a recipe say about it: the
// files the completed ones changed, those still in progress, the completed
// ones whose changed files bts recorded (bts #313), oldest first, and
// whether any answers only through its tasks.json.
type amendments struct {
	answered   map[string]bool
	inProgress []string
	recorded   []*state.RecipeState
	byTasks    bool
	// Other items of the recipe's feature (bts #149): those whose record
	// answers for its files ("r-011 (item i2): a, b"), those in progress
	// that change them, and those complete that change them with no record.
	siblings        []string
	siblingsRunning []string
	unrecorded      []string
}

func amendmentsOfFull(root, recipeID string) amendments {
	a := amendments{answered: map[string]bool{}}
	recipes, err := state.ListRecipes(root)
	if err != nil {
		return a
	}
	// The fixes that amend it, and those that amend them in turn: a fix
	// of a fix changes the same recipe's files (bts #311).
	amending := map[string]bool{recipeID: true}
	var fixes []*state.RecipeState
	for grew := true; grew; {
		grew = false
		for _, r := range recipes {
			if r == nil || amending[r.ID] {
				continue
			}
			for _, t := range r.AmendedRecipes() {
				if amending[t] {
					amending[r.ID], grew = true, true
					fixes = append(fixes, r)
					break
				}
			}
		}
	}
	// This recipe's own files: its code files and every file its wireframe
	// plans (a task list does not name a file the wireframe created and a
	// fix deleted).
	own := map[string]bool{}
	for _, f := range engine.CodeFiles(root, recipeID) {
		own[f] = true
	}
	if data, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "wireframe.md")); err == nil {
		for _, k := range engine.ParseWireframeFileTable(string(data)) {
			if f := filepath.ToSlash(filepath.Clean(strings.TrimSpace(k.Path))); f != "" && f != "." {
				own[f] = true
			}
		}
	}
	for _, r := range fixes {
		if r.Phase != "complete" {
			if r.Phase != "cancelled" {
				a.inProgress = append(a.inProgress, r.ID)
			}
			continue
		}
		// What bts recorded at FIX DONE, else the fix's tasks.json.
		if r.ChangesRecordedAt != "" {
			for _, c := range r.ChangedFiles {
				a.answered[c.Path] = true
			}
			a.recorded = append(a.recorded, r)
			continue
		}
		// A fix that answers by its tasks.json answers for this recipe only
		// when one of its task files is this recipe's: one that named it
		// and touched none of its files leaves its drift as it was (bts
		// #312).
		// It answers only for those of its files that are this recipe's,
		// and with no hashes to judge them by, for the whole fingerprint
		// (byTasks): the residual a recorded fix does not have.
		if ts, terr := state.LoadTaskState(root, r.ID); terr == nil {
			for _, t := range ts.Tasks {
				f := filepath.ToSlash(filepath.Clean(strings.TrimSpace(t.File)))
				if f != "" && f != "." && own[f] {
					a.answered[f] = true
					a.byTasks = true
				}
			}
		}
	}
	featureSiblings(root, recipeID, recipes, amending, &a)
	sort.Strings(a.inProgress)
	sort.SliceStable(a.recorded, func(i, j int) bool { return a.recorded[i].ChangesRecordedAt < a.recorded[j].ChangesRecordedAt })
	return a
}

// featureSiblings adds what the other items of recipeID's feature say about
// its files (bts #149).  A later item changes an earlier one's files on
// purpose, and no fix amends it: an open feature refuses --amends on its
// items.  A sibling that completed after this recipe, with the files it
// changed recorded at its completion, answers for those of them that are
// this recipe's, judged by the same per-file chain as a recorded fix.  One
// that recorded nothing is named and answers for nothing: listing a file
// says nothing about what is in it now.  One in progress is named.
func featureSiblings(root, recipeID string, recipes []*state.RecipeState, amending map[string]bool, a *amendments) {
	var target *state.RecipeState
	for _, r := range recipes {
		if r != nil && r.ID == recipeID {
			target = r
		}
	}
	if target == nil || target.Feature == "" {
		return
	}
	doneAt, ok := completedAt(root, target)
	if !ok {
		return // no order to judge by: a sibling done before it is not its drift
	}
	own := ownFiles(root, recipeID)
	for _, s := range recipes {
		if s == nil || s.ID == recipeID || amending[s.ID] || s.Feature == "" || !feature.SameID(s.Feature, target.Feature) {
			continue
		}
		label := s.ID
		if s.FeatureItem != "" {
			label += " (item " + s.FeatureItem + ")"
		}
		switch s.Phase {
		case "cancelled":
		case "complete":
			if s.ChangesRecordedAt == "" {
				for _, f := range engine.CodeFiles(root, s.ID) {
					if own[f] {
						a.unrecorded = append(a.unrecorded, label)
						break
					}
				}
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, s.ChangesRecordedAt)
			if err != nil || at.Before(doneAt) {
				continue
			}
			var mine []string
			for _, c := range s.ChangedFiles {
				if own[c.Path] {
					mine = append(mine, c.Path)
				}
			}
			if len(mine) == 0 {
				continue
			}
			for _, p := range mine {
				a.answered[p] = true
			}
			a.recorded = append(a.recorded, s)
			a.siblings = append(a.siblings, label+": "+strings.Join(mine, ", "))
		default:
			for _, f := range engine.CodeFiles(root, s.ID) {
				if own[f] {
					a.siblingsRunning = append(a.siblingsRunning, label)
					break
				}
			}
		}
	}
}

// ownFiles is a recipe's own files: its code files and every file its
// wireframe plans.
func ownFiles(root, recipeID string) map[string]bool {
	own := map[string]bool{}
	for _, f := range engine.CodeFiles(root, recipeID) {
		own[f] = true
	}
	if data, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "wireframe.md")); err == nil {
		for _, k := range engine.ParseWireframeFileTable(string(data)) {
			if f := filepath.ToSlash(filepath.Clean(strings.TrimSpace(k.Path))); f != "" && f != "." {
				own[f] = true
			}
		}
	}
	return own
}

// completedAt is when r completed: its recorded changes' time, else its
// last phase change to complete.
func completedAt(root string, r *state.RecipeState) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, r.ChangesRecordedAt); err == nil {
		return t, true
	}
	entries, _ := state.ReadChangelog(root, r.ID)
	for i := len(entries) - 1; i >= 0; i-- {
		if e := entries[i]; e.Action == "phase" && strings.HasSuffix(e.Result, "→ complete") {
			t, err := time.Parse(time.RFC3339Nano, e.Timestamp)
			return t, err == nil
		}
	}
	return time.Time{}, false
}

// fingerprintDrift reports how recipeID's code moved since the test run
// that completed it (tr), naming files when it can, or "" when it did not.
// A fix recipe with recorded changes is judged on those files alone, so a
// later edit elsewhere is not its drift (bts #313).  A recipe that recorded
// fixes amend is judged file by file: each file a fix changed counts as it
// was before the first such fix, unless it moved again after the last one.
// ok=false: no judgement could be made, and nothing is said.
func fingerprintDrift(root string, r *state.RecipeState, tr *state.TestResults, a amendments) (msg string, ok bool) {
	// A build recipe records its changes too (bts #149), but its
	// fingerprint stays its task files and the test run that covered them.
	if r.ChangesRecordedAt != "" && r.Type == "fix" {
		// A file a later recorded fix amending this one changed is judged
		// against that fix's record.
		var moved []string
		for _, c := range r.ChangedFiles {
			want := c.After
			for _, fx := range a.recorded {
				for _, fc := range fx.ChangedFiles {
					if fc.Path == c.Path {
						want = fc.After
					}
				}
			}
			if h, ok, err := state.FileState(root, c.Path); err == nil && ok && h != want {
				moved = append(moved, c.Path)
			}
		}
		if len(moved) == 0 {
			return "", true
		}
		return fmt.Sprintf("files %s changed after it completed: %s", r.ID, strings.Join(moved, ", ")), true
	}
	if tr == nil || tr.ImplHash == "" {
		return "", false
	}
	if len(a.answered) == 0 {
		current, err := state.RecipeImplHash(root, r.ID)
		if err != nil || current == "" || current == tr.ImplHash {
			return "", err == nil
		}
		return fmt.Sprintf("the code under %s changed after it completed: its last test run covered %s, the code is now %s", r.ID, shortHash(tr.ImplHash), shortHash(current)), true
	}
	// Only recorded fixes, and a recipe fingerprinted by its task files.  A
	// fix that answers by its tasks.json and touched one of this recipe's
	// files has no hashes to judge by, so no verdict is given: that residual
	// stays (bts #312).  One that touched none of its files never reaches
	// here (amendmentsOfFull).
	ts, err := state.LoadTaskState(root, r.ID)
	if a.byTasks || err != nil {
		return "", false
	}
	files, err := state.ImplFiles(root, ts.Tasks)
	if err != nil || len(files) == 0 {
		return "", false
	}
	var moved []string
	for path := range files {
		var first, last *state.FileChange
		for _, fx := range a.recorded {
			for i := range fx.ChangedFiles {
				if fx.ChangedFiles[i].Path == path {
					if first == nil {
						first = &fx.ChangedFiles[i]
					}
					last = &fx.ChangedFiles[i]
				}
			}
		}
		if first == nil {
			continue
		}
		if files[path] != last.After {
			moved = append(moved, path)
			continue
		}
		files[path] = first.Before
	}
	sort.Strings(moved)
	if len(moved) > 0 {
		return fmt.Sprintf("files under %s changed after the fixes amending it completed: %s", r.ID, strings.Join(moved, ", ")), true
	}
	if state.ImplHashOf(files) != tr.ImplHash {
		return fmt.Sprintf("the code under %s changed after it completed, outside what the fixes amending it changed", r.ID), true
	}
	return "", true
}

func shortHash(h string) string {
	h = strings.TrimPrefix(h, "sha256:")
	if len(h) > 12 {
		h = h[:12]
	}
	return h
}

// checkTestResultsProvenance warns when test-results.json was written
// by hand instead of `bts test run` — the DONE gates trust its status
// field, and only recorded_by=="bts" means the status came from the
// actual exit code.
func checkTestResultsProvenance(root, recipeID string) []doctorIssue {
	tr, err := state.LoadTestResults(root, recipeID)
	if err != nil {
		return nil // no test results yet — nothing to check
	}
	if tr.RecordedBy == "bts" {
		// A machine-written result with no code fingerprint predates
		// impl_hash. The tests_cover_current_code gate lets it through, so
		// say so here rather than nowhere.
		if tr.ImplHash == "" {
			if current, err := state.RecipeImplHash(root, recipeID); err == nil && current != "" {
				return []doctorIssue{{
					level:   "warning",
					section: "tests",
					message: "test-results.json records no code fingerprint (impl_hash), so the completion gate cannot tell whether the tests ran on the current code",
					fix:     fmt.Sprintf("re-run `bts test run %s --cmd \"<test command>\"` to record one", recipeID),
				}}
			}
		}
		return nil
	}
	return []doctorIssue{{
		level:   "warning",
		section: "tests",
		message: fmt.Sprintf("test-results.json is hand-recorded (status=%s without recorded_by:\"bts\") — the DONE gates are trusting a transcription, not an exit code", tr.Status),
		fix:     fmt.Sprintf("re-run via `bts test run %s --cmd \"<test command>\"` so status is machine-derived", recipeID),
	}}
}

// checkReviewFindingsBlock reports a review.md the completion gate cannot
// check: one with no <bts-review-findings> block (written before the block
// existed, which the gate lets through) or one whose block is invalid
// (which the gate refuses).
func checkReviewFindingsBlock(root, recipeID string) []doctorIssue {
	data, err := os.ReadFile(filepath.Join(state.RecipeDir(root, recipeID), "review.md"))
	if err != nil {
		return nil
	}
	_, perr := engine.ParseReviewFindingsBlock(data)
	switch {
	case perr == nil:
		return nil
	case errors.Is(perr, engine.ErrNoReviewFindingsBlock):
		return []doctorIssue{{
			level:   "warning",
			section: "review",
			message: "review.md has no <bts-review-findings> block, so nothing checks that its critical findings were shown by a run",
			fix:     fmt.Sprintf("re-run /bts-review for %s with the current templates", recipeID),
		}}
	default:
		return []doctorIssue{{
			level:   "error",
			section: "review",
			message: fmt.Sprintf("review.md block is invalid: %v", perr),
			fix:     "run each critical's falsifier and record the output, or downgrade it to major (bts-review Step 4.2)",
		}}
	}
}

// checkDirtyVerifiedDocs surfaces rule-3 violations (doc modified after
// its last verification) in doctor output, same detection as the stop
// hook's DONE gate, and only in the phases rule 3 holds in: after
// /bts-sync it warned about the final.md sync is meant to rewrite (trial
// problem #84).  A recipe whose phase cannot be read is checked.
func checkDirtyVerifiedDocs(root, recipeID string) []doctorIssue {
	if r, err := state.LoadRecipeState(root, recipeID); err == nil && r != nil && !state.Rule3Applies(r.Phase) {
		return nil
	}
	dirty, err := state.DirtyVerifiedDocs(root, recipeID)
	if err != nil || len(dirty) == 0 {
		return nil
	}
	// The way back for a doc that is gone (issue #199), and a round for one
	// that changed: only what docs need.
	fix := func(docs []string) string {
		verify := "run /bts-verify on the modified doc(s), then `bts recipe log " + recipeID + " --from-verification ... --doc <path>`"
		restore := strings.TrimSpace(engine.RestoreMissingDocs(root, recipeID, docs))
		switch {
		case restore == "":
			return verify
		case len(state.MissingVerifiedDocs(root, recipeID, docs)) == len(docs):
			return restore
		}
		return restore + " For a changed doc, " + verify + "."
	}
	held, open := state.HeldUnverified(root, recipeID, dirty)
	var issues []doctorIssue
	if len(open) > 0 {
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "verification",
			message: fmt.Sprintf("%s (rule 3)", state.DescribeDirty(root, recipeID, open)),
			fix:     fix(open),
		})
	}
	// Left unverified on purpose (bts recipe leave-unverified): still
	// stale, and completion still needs the round, so it stays a warning
	// with the recorded reason.
	for _, l := range held {
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "verification",
			message: fmt.Sprintf("%s (rule 3), left unverified on purpose: %s", state.DescribeDirty(root, recipeID, []string{l.Doc}), l.Reason),
			fix:     fix([]string{l.Doc}),
		})
	}
	return issues
}

// checkUnenforceableRule3 reports documents whose rule-3 gate is
// currently inert.
//
// A document is enforceable when its last full pass recorded a content
// hash, or when its local snapshot is still on disk. Neither holds for a
// round logged before hashes existed and then carried into a fresh clone
// or worktree — .bts/local/ is gitignored, so nothing came across. The
// gate does not fire, and silence there reads exactly like "verified and
// unchanged". This check is what makes the difference visible; one full
// pass re-arms it.
func checkUnenforceableRule3(root, recipeID string) []doctorIssue {
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil || len(entries) == 0 {
		return nil
	}
	hashed := state.LastFullPassHashes(entries)

	seen := map[string]bool{}
	var gaps []string
	for i := range entries {
		doc := entries[i].Doc
		if doc == "" || !entries[i].FullPass || seen[doc] {
			continue
		}
		seen[doc] = true
		if _, ok := hashed[doc]; ok {
			continue
		}
		if _, serr := os.Stat(state.VerifySnapshotPath(root, recipeID, doc)); serr == nil {
			continue
		}
		gaps = append(gaps, doc)
	}
	if len(gaps) == 0 {
		return nil
	}
	sort.Strings(gaps)
	return []doctorIssue{{
		level:   "warning",
		section: "verification",
		message: fmt.Sprintf(
			"rule 3 is unenforceable for %s: the round that verified it recorded no content hash and its local snapshot is absent, so an edit since then would pass every gate unnoticed",
			strings.Join(gaps, ", ")),
		fix: "run one full pass to re-arm it: /bts-verify, then `bts recipe log " + recipeID + " --from-verification ... --doc <path> --scope full`",
	}}
}

// checkUnrecordedRevisions reports rounds that recorded no doc_hash.
//
// checkUnenforceableRule3 above asks whether the LAST FULL PASS left a
// hash, which is the right question for whether the gate can fire at
// all. It is the wrong question for whether the gate has been firing.
// A measured recipe recorded hashes for iterations 1-27 and none for
// 28-34: the last full pass still had one, so nothing reported a
// problem, while rule 3 sat inert for the final seven rounds — 21% of
// the run — because stampContentHashes fails to stderr and both gates
// fall back rather than manufacture a verdict.
//
// Falling back is right. Falling back silently is not.
func checkUnrecordedRevisions(root, recipeID string) []doctorIssue {
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		return nil
	}
	// Only the recent tail matters: an old gap is history, a current one
	// means the next completion check has nothing to stand on.
	const window = 5
	start := len(entries) - window
	if start < 0 {
		start = 0
	}
	examined := len(entries) - start
	missing := 0
	var last int
	for i := start; i < len(entries); i++ {
		if entries[i].Doc == "" {
			continue // unscoped legacy round; nothing to hash against
		}
		if entries[i].DocHash == "" {
			missing++
			last = entries[i].Iteration
		}
	}
	if missing == 0 {
		return nil
	}
	return []doctorIssue{{
		level:   "warning",
		section: "verification",
		message: fmt.Sprintf(
			"%d of the last %d verify rounds recorded no doc_hash (most recently iteration %d), so rule 3 was not enforced on them and completion has no revision to confirm against",
			missing, examined, last),
		fix: "run `bts recipe log` from the project root with a --doc path that resolves from there — a relative --doc resolved against another directory hashes nothing and only warns on stderr",
	}}
}

// checkActiveOverrides surfaces every hard gate this recipe is currently
// bypassing.
//
// An override is a legitimate operator decision, so this is not an error
// — but it must never be invisible. A measured recipe finalized past two
// hard gates with seven majors open, and `bts doctor` reported a healthy
// recipe, because the decisions lived only as prose in changelog.jsonl.
func checkActiveOverrides(root, recipeID string) []doctorIssue {
	recipe, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil
	}
	view, err := engine.RecipeOverrides(root, recipe)
	if err != nil {
		return nil
	}
	var issues []doctorIssue
	// An override the recipe's completion gates never read must not read
	// as one in force.  grant refuses these now (issue #176); a ledger may
	// still hold ones granted before, or written by hand, and revoking is
	// how to clear them.  Only the ones pinned to the document or code as
	// it is are named, the ones doctor reported in force before: a stale
	// one would not apply even where a gate read it.  A cancelled recipe's
	// are not: nothing reads it again, so there is nothing to clear.
	if len(view.Inapplicable) > 0 && recipe.Phase != "cancelled" {
		current := state.CurrentDocHashes(root, recipeID, view.Inapplicable)
		for _, r := range state.LiveOverrides(view.Inapplicable, current) {
			why := engine.GateUncheckedWhy(r.Gate, recipe.Type)
			if !engine.IsOverridableGate(r.Gate) {
				why = "it is not a gate an override can pass"
			}
			issues = append(issues, doctorIssue{
				level:   "warning",
				section: "verification",
				message: fmt.Sprintf("override of %s%s has no effect: %s, so the recipe's completion gates never read it", r.Gate, docSuffix(r.Doc), why),
				fix: "`bts recipe override revoke " + recipeID + " --gate " + r.Gate +
					" --reason \"no completion gate of this recipe reads it\"` clears it",
			})
		}
	}
	for _, r := range view.InForce {
		what := r.Gate
		if r.Doc != "" {
			what += " on " + r.Doc
		}
		if n := len(r.Findings); n > 0 {
			what += fmt.Sprintf(", excusing %d finding(s)", n)
		}
		pin := "not pinned to a revision — it keeps applying as the document changes"
		if r.DocHash != "" {
			pin = "pinned to the revision it was granted on"
		}
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "verification",
			message: fmt.Sprintf("gate override in force: %s (%s) — %s",
				what, pin, state.TruncateRunes(strings.ReplaceAll(r.Reason, "\n", " "), 120)),
			fix: "keep it if the judgement still holds, or `bts recipe override revoke " + recipeID +
				" --gate " + r.Gate + " --reason \"...\"` to put the gate back",
		})
	}
	// A marker passed under an override stays on the record (issue #174).
	// It is history, with nothing to fix, so it is info: a warning would
	// fail `bts doctor --strict` for good, and revoking no longer removes
	// it.
	for _, p := range view.Passed {
		msg := fmt.Sprintf("override of %s%s: %s", p.Gate, docSuffix(p.Doc), p.How())
		if p.Reason != "" {
			msg += " — " + state.TruncateRunes(strings.ReplaceAll(p.Reason, "\n", " "), 120)
		}
		issues = append(issues, doctorIssue{level: "info", section: "verification", message: msg})
	}
	return issues
}

// checkDoneMovedPast names a move past DONE that no gate made
// (engine.DoneMovedPast), granted overrides or none: doctor saw it only
// as the open findings it left, and a recipe moved past with a clean
// round and no grant showed nothing (issue #218).  DONE's gate still
// takes the recipe after the move, and its pass is then the record, so
// the fix is the marker; a completed recipe has no turn left for it, so
// there it is history.
func checkDoneMovedPast(root string, recipe *state.RecipeState) []doctorIssue {
	how := engine.DoneMovedPast(root, recipe)
	if how == "" {
		return nil
	}
	msg := "DONE: moved past without its gate (" + how + "), so no gate checked the spec"
	if recipe.Phase == "complete" {
		return []doctorIssue{{level: "info", section: "flow", message: msg}}
	}
	done := engine.MarkerLabel(engine.MarkerDone)
	fix := "end a turn with the " + done + " completion marker: its gate runs on the spec in this phase too, and its pass becomes the record"
	if back := engine.DoneWayBack(root, recipe); back != "" {
		// No marker reaches a recipe in finalize: the hooks decide one
		// only for an active recipe.
		fix = "run `" + back + "` to put it back in its spec loop, then end a turn with the " + done +
			" completion marker: no marker reaches a recipe in finalize, and in the loop its gate runs on the spec and its pass becomes the record"
	}
	return []doctorIssue{{level: "warning", section: "flow", message: msg, fix: fix}}
}

// checkLedgerAgreesWithVerifyLog compares the two counts of the same
// thing.
//
// verify-log.jsonl carries a round's severity totals; findings.jsonl
// carries the individual findings behind them. Nothing reconciled the
// two, and they drifted: at one recipe's finalization the folded ledger
// held 8 open majors and 22 resolvable minors while the last verify
// round recorded 7 and 18. Both numbers were quoted as authoritative in
// different places, and the gap is exactly the size of a false closure
// nobody noticed.
func checkLedgerAgreesWithVerifyLog(root, recipeID string) []doctorIssue {
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil || len(entries) == 0 {
		return nil
	}
	last := entries[len(entries)-1]
	if last.Doc == "" {
		return nil // legacy unscoped round; the ledger is not doc-scoped either
	}
	states, ferr := state.LoadFindings(root, recipeID, last.Doc)
	if ferr != nil || len(states) == 0 {
		return nil // no ledger for this document; nothing to reconcile
	}
	var critical, major, minorR int
	for _, st := range states {
		// `open` only. An `unreported` finding is one the round did not
		// report — that is what the status means — so counting it
		// against the round's totals made this check fire on the very
		// behaviour absence_is_not_closure exists to produce. It would
		// have warned on any recipe where a single finding went quiet
		// for one round.
		if st.Status != state.FindingOpen {
			continue
		}
		switch st.Severity {
		case "critical":
			critical++
		case "major":
			major++
		case "minor_resolvable":
			minorR++
		}
	}
	if critical == last.Critical && major == last.Major && minorR == last.EffectiveResolvable() {
		return nil
	}
	return []doctorIssue{{
		level:   "warning",
		section: "verification",
		message: fmt.Sprintf(
			"the findings ledger and verify-log disagree about %s: ledger has %d critical / %d major / %d minor_resolvable still owed, round %d recorded %d / %d / %d",
			last.Doc, critical, major, minorR,
			last.Iteration, last.Critical, last.Major, last.EffectiveResolvable()),
		fix: "the ledger is the itemised record and the log is the round total — reconcile with `bts recipe findings list " +
			recipeID + " --doc " + last.Doc + " --open`. A gap usually means a round was logged without its " +
			"<bts-findings> array, so the ledger never saw the findings the totals claim",
	}}
}

// checkDebateTreeDivergence reports debates that exist in both the
// project-level and recipe-level trees with different content.
//
// `bts debate log` writes rounds to .bts/specs/debates/{id}/, while
// /bts-debate writes its round markdown under the recipe and the
// manifest references it there. Both trees are legitimate; two copies of
// the SAME debate that disagree are not. A measured project carried both
// for two debates and all six round files differed, with the machine
// state (debate.json) in one tree and a prep round in the other — so
// "what was decided" depended on which copy the reader opened.
func checkDebateTreeDivergence(root, recipeID string) []doctorIssue {
	recipeTree := filepath.Join(state.RecipeDir(root, recipeID), "debates")
	projectTree := filepath.Join(state.SpecsPath(root), "debates")

	entries, err := os.ReadDir(recipeTree)
	if err != nil {
		return nil
	}
	var issues []doctorIssue
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		a := filepath.Join(recipeTree, e.Name())
		b := filepath.Join(projectTree, e.Name())
		if _, serr := os.Stat(b); serr != nil {
			continue // only one copy — nothing to disagree with
		}
		diverged := divergentFiles(a, b)
		if len(diverged) == 0 {
			continue
		}
		sort.Strings(diverged)
		issues = append(issues, doctorIssue{
			level:   "warning",
			section: "documents",
			message: fmt.Sprintf(
				"debate %q exists in both %s and %s, and %s differ — which copy records what was decided depends on which one is opened",
				e.Name(), recipeTree, projectTree, strings.Join(diverged, ", ")),
			fix: "keep one. The manifest references the recipe-level copy; `bts debate list` reads the project-level one. " +
				"Reconcile them, then delete the copy you are not keeping",
		})
	}
	return issues
}

// checkOrphanedProjectDebates validates debates that live ONLY in the
// project tree.
//
// `bts validate <recipe>` takes its debate IDs from the recipe's own
// tree, so one recipe is never held to another's. That leaves a hole at
// the other end: `bts debate log` writes only to
// .bts/specs/debates/{id}/, and a debate recorded that way and never
// touched by /bts-debate belongs to no recipe — so nothing validated it
// at all, which is the same "passes by finding nothing" outcome the
// recipe-side fix removed. The project is the right scope for a
// project-level tree.
func checkOrphanedProjectDebates(root string) []doctorIssue {
	projectTree := filepath.Join(state.SpecsPath(root), "debates")
	entries, err := os.ReadDir(projectTree)
	if err != nil {
		return nil
	}

	// Every debate ID any recipe already answers for.
	claimed := map[string]bool{}
	recipes, rerr := state.ListRecipes(root)
	if rerr == nil {
		for _, r := range recipes {
			rd, derr := os.ReadDir(filepath.Join(state.RecipeDir(root, r.ID), "debates"))
			if derr != nil {
				continue
			}
			for _, e := range rd {
				if e.IsDir() {
					claimed[e.Name()] = true
				}
			}
		}
	}

	var orphans []string
	for _, e := range entries {
		if !e.IsDir() || claimed[e.Name()] {
			continue
		}
		dir := filepath.Join(projectTree, e.Name())
		for _, errv := range engine.ValidateDebateDir(dir) {
			orphans = append(orphans, fmt.Sprintf("%s (%s)", e.Name(), errv.Message))
		}
	}
	if len(orphans) == 0 {
		return nil
	}
	sort.Strings(orphans)
	return []doctorIssue{{
		level:   "warning",
		section: "documents",
		message: fmt.Sprintf("%d debate(s) in %s belong to no recipe and do not adjudicate: %s",
			len(orphans), projectTree, strings.Join(orphans, ", ")),
		fix: "`bts validate <recipe>` only sees debates under that recipe's own tree. Record the conclusion with " +
			"`bts debate log`, or move the debate under the recipe that owns it",
	}}
}

// divergentFiles returns the names present in both directories whose
// contents differ. A file present in only one tree is not a divergence:
// the normal arrangement puts the round markdown beside the recipe and
// the machine state in the project tree.
func divergentFiles(a, b string) []string {
	entries, err := os.ReadDir(a)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		// state.ContentHash, not bytes.Equal: it normalises line endings,
		// and every other content comparison in bts goes through it. A
		// raw byte compare reports two copies as divergent when the only
		// difference is CRLF, which is noise on a checkout, not a
		// disagreement about what was decided.
		ha, oka, erra := state.FileContentHash(filepath.Join(a, e.Name()))
		hb, okb, errb := state.FileContentHash(filepath.Join(b, e.Name()))
		if erra != nil || errb != nil || !oka || !okb {
			continue
		}
		if ha != hb {
			out = append(out, e.Name())
		}
	}
	return out
}
