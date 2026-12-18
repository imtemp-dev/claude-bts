package feature

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/multica"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Attempt files a worker writes beside claim.json.  The snapshot is frozen
// at completion; these record what happens to the item's branch afterwards.
const (
	PRFile      = "pr.json"
	RestackFile = "restack.json"
)

// PRRecord is the item's draft pull request, as its worker opened it.
type PRRecord struct {
	Schema   int    `json:"schema"`
	URL      string `json:"url"`
	Number   int    `json:"number,omitempty"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	HeadSHA  string `json:"head_sha"`
	OpenedAt string `json:"opened_at"`
	// LeftUncommitted are the files the last push left uncommitted in the
	// worktree, with --leave-uncommitted (bts #159).
	LeftUncommitted []string `json:"left_uncommitted,omitempty"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
	// PushedFrom is the worktree bts pushed HeadSHA from: a forced push
	// from it needs no reflog to show it held that head (bts #214).
	PushedFrom string `json:"pushed_from,omitempty"`
	// FollowUpOf is the item's earlier pull request, which merged, when
	// this one follows it up; its Merged is that merge (bts #305).
	FollowUpOf *PRRecord    `json:"follow_up_of,omitempty"`
	Merged     *MergeRecord `json:"merged,omitempty"`
	// Items, Pushed and Fork are a one-pull-request feature's record
	// (FeaturePRFile, bts #322): the items it delivers, in plan order;
	// every head bts pushed to it, oldest first; and where the feature's
	// commits begin on its branch.
	Items  []string `json:"items,omitempty"`
	Pushed []string `json:"pushed,omitempty"`
	Fork   string   `json:"fork,omitempty"`
	// BodyEdited says this push also updated the open pull request's body
	// with what --closes and --body-append named; GitHubBase is the open
	// pull request's base on GitHub when it was read (neither is stored).
	BodyEdited bool   `json:"-"`
	GitHubBase string `json:"-"`
}

// ShownBase is the base to name for the pull request: GitHub's when it was
// read, else the recorded one.
func (p *PRRecord) ShownBase() string {
	if p.GitHubBase != "" {
		return p.GitHubBase
	}
	return p.Base
}

// applyBodyOptions puts into an open pull request's body what the caller's
// --closes (closes) and --body-append name, when it named any, and notes on
// rec whether the body changed.
func applyBodyOptions(root string, rec *PRRecord, closes []int, o PROptions, repoKey string) error {
	if len(closes) == 0 && strings.TrimSpace(o.BodyAppend) == "" {
		return nil
	}
	edited, err := editOpenBody(root, rec.URL, closes, o.BodyAppend, repoKey)
	if err != nil {
		return fmt.Errorf("pushed to %s, but its body could not be updated (run the same command again): %w", rec.URL, err)
	}
	rec.BodyEdited = edited
	return nil
}

// editOpenBody adds to an open pull request's body the closing references
// to closes that it lacks, before it, and extra after it unless the body
// already holds it, so running the same command again changes nothing.
// It reports whether the body changed.
func editOpenBody(root, url string, closes []int, extra, repoKey string) (bool, error) {
	out, err := ghRun(root, "", "pr", "view", url, "--json", "body")
	if err != nil {
		return false, err
	}
	var v struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return false, err
	}
	body := v.Body
	var lead strings.Builder
	for _, n := range closes {
		if !closesIssue(body, n, repoKey) {
			fmt.Fprintf(&lead, "Closes #%d\n", n)
		}
	}
	if lead.Len() > 0 {
		body = lead.String() + "\n" + body
	}
	// GitHub keeps a body edited on the web with CRLF line ends: compare
	// with those, and trailing spaces, set aside.
	norm := func(s string) string {
		lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " \t")
		}
		return strings.Join(lines, "\n")
	}
	if extra = strings.TrimSpace(extra); extra != "" && !strings.Contains(norm(v.Body), norm(extra)) {
		body = strings.TrimRight(body, "\n") + "\n\n" + extra + "\n"
	}
	if body == v.Body {
		return false, nil
	}
	if _, err := ghRun(root, body, "pr", "edit", url, "--body-file", "-"); err != nil {
		return false, err
	}
	return true, nil
}

// priorMerge is the item's merge when this pull request follows up merged
// ones: the oldest merge in the chain, which is when the item's work first
// reached the base branch.  nil when it follows up none.
func (p *PRRecord) priorMerge() *MergeRecord {
	var m *MergeRecord
	for q := p; q != nil; q = q.FollowUpOf {
		if q != p && q.Merged != nil {
			m = q.Merged
		}
	}
	return m
}

// MissingIssue reads the open pull request's body and returns the item's
// issue when no closing keyword names it there: bts writes the body only
// when it opens the pull request, so an issue set later, or a teammate's
// draft the item continued, needs "Closes #n" by hand (bts #136).  It
// returns 0 when the item has no issue or the body closes it, and the
// issue with an error when the body could not be read.
func MissingIssue(root, featureID, item string, pr *PRRecord) (int, error) {
	dir, err := Find(featureID)
	if err != nil || pr == nil || pr.URL == "" {
		return 0, nil
	}
	f, err := Load(dir)
	if err != nil {
		return 0, nil
	}
	it := f.Item(item)
	if it == nil || it.Issue <= 0 {
		return 0, nil
	}
	out, err := ghRun(root, "", "pr", "view", pr.URL, "--json", "body")
	if err != nil {
		return it.Issue, err
	}
	var v struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return it.Issue, err
	}
	if closesIssue(v.Body, it.Issue, f.Repo.Key) {
		return 0, nil
	}
	return it.Issue, nil
}

// closingRef matches a GitHub closing keyword before an issue: #n,
// owner/repo#n, or the issue's URL.
var closingRef = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[ \t]+(?:(?:https?://)?(?:www\.)?github\.com/([\w.-]+/[\w.-]+)/issues/|([\w.-]+/[\w.-]+)#|#)(\d+)\b`)

// closesIssue reports whether body closes issue n of the repository whose
// key is repoKey (github.com/<owner>/<repo>) with a closing keyword; a
// reference to another repository's issue does not count.
func closesIssue(body string, n int, repoKey string) bool {
	own := strings.ToLower(strings.TrimPrefix(repoKey, "github.com/"))
	for _, m := range closingRef.FindAllStringSubmatch(renderedText(body), -1) {
		if m[3] != strconv.Itoa(n) {
			continue
		}
		repo := m[1]
		if repo == "" {
			repo = m[2]
		}
		if repo == "" || strings.EqualFold(repo, own) {
			return true
		}
	}
	return false
}

// hiddenText approximates what GitHub does not read as prose: an HTML
// comment, a fenced code block closed on a later line, and a one-line
// code span.  It is an approximation: fence lengths, a span of two or more
// backticks, an unclosed fence, an indented code block and <pre> are not
// told apart, so the advisory it serves can stay quiet, or speak, where
// GitHub would do otherwise.
var hiddenText = regexp.MustCompile("(?s)<!--.*?-->|(?m)^ {0,3}(```|~~~).*?^ {0,3}(```|~~~)[^\n]*$|`[^`\n]+`")

// renderedText is body without what GitHub does not read as prose, where
// a closing keyword closes nothing (bts #265).  The placeholder is not a
// space, so a keyword before a removed span is not joined to a reference
// after it.
func renderedText(body string) string {
	return hiddenText.ReplaceAllString(body, " · ")
}

// RestackRecord is one rebase of the item's branch that bts pushed: onto
// the base branch after the item it was stacked on merged (Restack), or a
// rebase the worker made onto the pull request's own base (FromRef equals
// ToRef), which feature pr pushed.
type RestackRecord struct {
	Schema  int    `json:"schema"`
	FromRef string `json:"from_base"`
	ToRef   string `json:"to_base"`
	OldFork string `json:"old_fork"`
	NewFork string `json:"new_fork"`
	HeadSHA string `json:"head_sha"`
	At      string `json:"at"`
	// Noop marks a restack that found the branch already on its target
	// and did nothing; it is never recorded.
	Noop bool `json:"-"`
}

// ghTimeout bounds one GitHub CLI call: a gh waiting on an auth prompt or a
// dead network must not hold a feature command, or its lock, for good.
var ghTimeout = 30 * time.Second

// ghRun runs the GitHub CLI in dir.  Tests replace it.  It runs inside bts,
// not as a typed command, so the user's permission asks on gh pr commands
// do not apply; bts runs only the pull-request operations its commands own.
var ghRun = runGH

func runGH(dir, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	name := strings.Join(args[:min(2, len(args))], " ")
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("gh %s: no answer within %s", name, ghTimeout)
	}
	if err != nil {
		return out, fmt.Errorf("gh %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// SetGHRunner replaces the GitHub CLI runner and returns its restore.
func SetGHRunner(f func(dir, stdin string, args ...string) ([]byte, error)) (restore func()) {
	prev := ghRun
	ghRun = f
	return func() { ghRun = prev }
}

// gitRun runs git in dir, returning stdout and git's message on failure.
func gitRun(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// readPR returns an attempt's pull request record, or nil.
func readPR(ad string) *PRRecord {
	var p PRRecord
	if err := state.ReadJSON(filepath.Join(ad, PRFile), &p); err != nil || p.URL == "" {
		return nil
	}
	return &p
}

// latestRestack returns the attempt's last restack, or nil.
func latestRestack(ad string) *RestackRecord {
	var list []RestackRecord
	if err := state.ReadJSON(filepath.Join(ad, RestackFile), &list); err != nil || len(list) == 0 {
		return nil
	}
	return &list[len(list)-1]
}

// itemPR returns the newest pull request any attempt of the item opened,
// or, for an item a one-pull-request feature's pull request delivers, that
// one, with the item's newest done attempt (bts #322).
func itemPR(dir string, it *Item) (*PRRecord, *Attempt) {
	atts := Attempts(dir, it)
	if p := readFeaturePR(dir); p != nil && p.URL != "" && slices.Contains(p.Items, it.ID) {
		for i := len(atts) - 1; i >= 0; i-- {
			if atts[i].Done() {
				return p, atts[i]
			}
		}
		if len(atts) > 0 {
			return p, atts[len(atts)-1]
		}
		return p, nil
	}
	for i := len(atts) - 1; i >= 0; i-- {
		if p := readPR(atts[i].Dir); p != nil {
			return p, atts[i]
		}
	}
	return nil, nil
}

// itemRestack returns the newest restack of the item's pull request, from
// whichever attempt recorded it, or nil.
func itemRestack(atts []*Attempt, pr *PRRecord) *RestackRecord {
	for i := len(atts) - 1; i >= 0; i-- {
		if p := readPR(atts[i].Dir); p == nil || p.URL != pr.URL {
			continue
		}
		if rs := latestRestack(atts[i].Dir); rs != nil {
			return rs
		}
	}
	return nil
}

// itemFork is where the item's commits on its pull request's branch begin:
// the newest restack's new fork, else the start of the attempt that opened
// the pull request.  A fix-forward attempt starts on top of the earlier
// attempts' commits and pushes to the same pull request, so its own start
// would leave theirs out of a rebase.
func itemFork(atts []*Attempt, pr *PRRecord) string {
	if rs := itemRestack(atts, pr); rs != nil {
		return rs.NewFork
	}
	for _, a := range atts {
		if p := readPR(a.Dir); p != nil && p.URL == pr.URL && a.Claim != nil {
			return a.Claim.StartSHA
		}
	}
	return ""
}

// boundRecipe is the worktree's recipe for the item: its newest attempt.
func boundRecipe(root, featureID, item string) (*state.RecipeState, error) {
	recipes, err := state.ListRecipes(root)
	if err != nil {
		return nil, err
	}
	var best *state.RecipeState
	for _, r := range recipes {
		if r.FeatureItem == item && SameID(r.Feature, featureID) && (best == nil || r.FeatureAttempt > best.FeatureAttempt) {
			best = r
		}
	}
	if best == nil {
		return nil, fmt.Errorf("this worktree has no recipe for item %s of %s", item, featureID)
	}
	return best, nil
}

// BranchName is the branch an item's pull request uses:
// <prefix><ticket>-<issue key>-<slug>.  The Multica issue key in it lets
// Multica link the pull request to the item's sub-issue.
func BranchName(prefix, ticket, issueKey, title string) string {
	if ticket == "" {
		ticket = "NA"
	}
	parts := []string{ticket}
	if issueKey != "" {
		parts = append(parts, issueKey)
	}
	parts = append(parts, slugOr(title, "item"))
	return prefix + strings.Join(parts, "-")
}

// prContext gathers what OpenDraftPR and Restack work from.
type prContext struct {
	root  string
	r     *state.RecipeState
	dir   string // feature directory
	f     *Feature
	ad    string // attempt directory
	claim *Claim
	plan  PlanItem
}

func loadPRContext(root, featureID, item string) (*prContext, error) {
	r, err := boundRecipe(root, featureID, item)
	if err != nil {
		return nil, err
	}
	ad, ok := attemptDir(r)
	if !ok {
		return nil, fmt.Errorf("attempt a%d of item %s is not in the feature store", r.FeatureAttempt, item)
	}
	dir := filepath.Dir(filepath.Dir(filepath.Dir(ad)))
	f, err := Load(dir)
	if err != nil {
		return nil, err
	}
	var c Claim
	if err := state.ReadJSON(filepath.Join(ad, ClaimFile), &c); err != nil {
		return nil, err
	}
	// An ended attempt taken up again after later attempts followed it
	// opens and restacks nothing: its sync is refused, and its pull request
	// would stand in for the item's (bts #218).  A done attempt still in
	// the phase it finished in is the record its fix-forward builds on.
	var m Manifest
	if snap := currentSnapshot(ad); snap != "" && state.ReadJSON(filepath.Join(snap, ManifestFile), &m) == nil &&
		(m.Outcome == "cancelled" || m.Phase != r.Phase) {
		if why := supersededText(ad, &m, r); why != "" {
			return nil, errors.New(why)
		}
	}
	pc := &prContext{root: root, r: r, dir: dir, f: f, ad: ad, claim: &c}
	if snap, err := ReadConfirmed(dir, f); err == nil && snap != nil {
		for _, p := range snap.Plan {
			if p.ID == item {
				pc.plan = p
			}
		}
	}
	if pc.plan.ID == "" {
		pc.plan = PlanItem{ID: item, Title: item}
	}
	return pc, nil
}

// baseFor is the branch the item's pull request targets: the base dispatch
// chose (an unmerged dependency's branch when stacked), else the feature's.
// Once that dependency's work reached the base branch, it is the base
// branch (bts #148), as it is once this attempt was restacked onto the
// base branch: a restack in the window before a dispatch records the
// merge reads it from GitHub (parentMerged, bts #214).
func (pc *prContext) baseFor() string {
	if b := branchOf(pc.f, pc.plan.ID); b != nil && b.Base != "" {
		if b.BaseItem != "" && reachedBase(pc.f, b.BaseItem) {
			return pc.f.BaseBranch
		}
		if rs := latestRestack(pc.ad); rs != nil && rs.ToRef == pc.f.BaseBranch {
			return pc.f.BaseBranch
		}
		return b.Base
	}
	return pc.f.BaseBranch
}

// prBody is the draft pull request's description: what the item delivers,
// its invariants with the tests that hold them, the checks bts recorded,
// and which recipe documents the text cites, since those live in .bts/
// and a reviewer of the pull request cannot open them (trial problem
// #158).  It names no local path: other people read it.
func prBody(pc *prContext, issueKey string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Item %s of bts feature %s: %s.\n\n", pc.plan.ID, pc.f.ID, pc.plan.Title)
	b.WriteString(recipeText(pc.root, pc.r, "the item's recipe"))
	b.WriteString("Draft opened by bts when the item's recipe completed; not ready for review.")
	if issueKey != "" {
		fmt.Fprintf(&b, "  Tracked as %s.", issueKey)
	}
	b.WriteString("\n")
	return b.String()
}

// recipeText is what a pull request body says of one recipe: the first
// paragraph of its final.md (with the invariants and the tests that hold
// them) or fix-spec.md, the checks bts recorded, and which of the cited
// documents are bts records of the recipe whose names (e.g. "the item's
// recipe").  Each part ends with a blank line.
func recipeText(root string, r *state.RecipeState, whose string) string {
	rdir := state.RecipeDir(root, r.ID)
	var b strings.Builder
	if text := firstParagraph(filepath.Join(rdir, "final.md")); text != "" {
		b.WriteString(text + "\n\n")
		if table := invariantTable(root, r.ID, rdir); table != "" {
			b.WriteString("Invariants and the tests that hold them:\n\n" + table + "\n\n")
		}
	} else if text := firstParagraph(filepath.Join(rdir, "fix-spec.md")); text != "" {
		b.WriteString(text + "\n\n")
	}
	if checks := recordedChecks(root, r); len(checks) > 0 {
		b.WriteString("Checks bts recorded:\n\n" + strings.Join(checks, "\n") + "\n\n")
	}
	if cited := citedRecords(b.String(), rdir); len(cited) > 0 {
		verb := "is a bts record"
		if len(cited) > 1 {
			verb = "are bts records"
		}
		fmt.Fprintf(&b, "%s %s of %s, kept outside the repository (in the worker's worktree and the bts feature store); not part of this pull request.\n\n",
			joinNames(cited), verb, whose)
	}
	return b.String()
}

// invariantTable is the invariants' table for the pull request body: for a
// build recipe, rendered from its falsifier records as `bts falsifier
// table` renders it, since final.md's copy was written before the
// mutations named their tests (bts #270); else final.md's own table.
func invariantTable(root, recipeID, rdir string) string {
	if ev, err := state.LoadBuildEvidence(root, recipeID); err == nil && ev != nil && len(ev.Falsifiers) > 0 {
		if table, err := engine.RenderFalsifierTable(ev, filepath.Join(rdir, "domain.md")); err == nil && strings.TrimSpace(table) != "" {
			return strings.TrimRight(table, "\n")
		}
	}
	return sectionTable(filepath.Join(rdir, "final.md"), "invariants")
}

// sectionTable is the first table in the section of a Markdown document
// whose heading contains word (any case), or "".
func sectionTable(path, word string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	in := false
	var rows []string
	for _, line := range strings.Split(string(data), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "#") {
			if len(rows) > 0 {
				break
			}
			in = strings.Contains(strings.ToLower(l), strings.ToLower(word))
			continue
		}
		if !in {
			continue
		}
		if strings.HasPrefix(l, "|") {
			rows = append(rows, l)
		} else if len(rows) > 0 {
			break
		}
	}
	return strings.Join(rows, "\n")
}

// recordedChecks summarises what bts recorded about the recipe's tests,
// its interrogate run and its deviation report, one line each.
func recordedChecks(root string, r *state.RecipeState) []string {
	recipeID := r.ID
	var out []string
	if tr, err := state.LoadTestResults(root, recipeID); err == nil && tr != nil && strings.TrimSpace(tr.Command) != "" {
		line := fmt.Sprintf("- Tests: `%s`, %s", tr.Command, tr.Status)
		if tr.Total > 0 {
			line = fmt.Sprintf("- Tests: `%s`, %d passed", tr.Command, tr.Passed)
			if tr.Failed > 0 {
				line += fmt.Sprintf(", %d failed", tr.Failed)
			}
		}
		if tr.TimedOut {
			line += ", " + state.TimedOutText
		}
		out = append(out, line)
	}
	if run, err := state.LoadInterrogateRun(root, recipeID); err == nil && run != nil && run.VerifiedAt != "" {
		var fixed, waived, open int
		for _, f := range run.Findings {
			switch f.Status {
			case state.InterrogateFixed:
				fixed++
			case state.InterrogateWaived:
				waived++
			case state.InterrogateReproduced:
				open++
			}
		}
		line := "- Interrogate: nothing reproduced"
		if n := fixed + waived + open; n > 0 {
			line = fmt.Sprintf("- Interrogate: %d reproduced, %d fixed", n, fixed)
			if waived > 0 {
				line += fmt.Sprintf(", %d left unfixed with the user's agreement", waived)
			}
			if open > 0 {
				line += fmt.Sprintf(", %d open", open)
			}
		}
		out = append(out, line)
	}
	devPath := filepath.Join(state.RecipeDir(root, recipeID), "deviation.md")
	if dev, ok := deviationCounts(devPath); ok {
		out = append(out, fmt.Sprintf("- Deviation report: %s, %d not implemented", plural(dev["Deviations"], "deviation"), dev["Not Implemented"]))
	} else if !fileExists(devPath) {
		if why := noDeviationReport(root, r); why != "" {
			out = append(out, "- Deviation report: none; "+why)
		}
	}
	return out
}

// syncGate is the completion gate that checks the sync step's record,
// deviation.md.
const syncGate = "sync_after_test"

// noDeviationReport says why a recipe past the sync step's gate has no
// deviation.md: an override stood in for the step, the recipe was moved
// past the gate's marker on the command line, or the report is gone
// after the gate passed.  "" when the recipe has not passed that gate, so
// the step has not come up (bts #202).  Other people read it in the pull
// request, so it names no override reason (the operator's words may hold
// a local path, a mention or a closing keyword) and no local path.
func noDeviationReport(root string, r *state.RecipeState) string {
	if !engine.GatePassed(syncGate, r) {
		return ""
	}
	label := "IMPLEMENT DONE"
	if markers := engine.GateMarkersFor(syncGate, r.Type); len(markers) > 0 {
		label = engine.MarkerLabel(markers[0])
	}
	view, err := engine.RecipeOverrides(root, r)
	if err != nil {
		return "the recipe's override ledger could not be read"
	}
	if how := view.StandsIn(syncGate); how != "" {
		return "an override of the sync step is on the record (" + how + ")"
	}
	switch lastPhaseVia(root, r.ID, "complete") {
	case state.PhaseViaCLI:
		why := "the recipe was moved past " + label + " on the command line, without its gate, so the sync step did not run"
		if p, ok := view.PassedUnder(syncGate); ok && p.Forced {
			why += "; an override of the sync step had been granted before"
		}
		return why
	case state.PhaseViaGate:
		return label + " passed through its gate, but the recipe's deviation.md is gone"
	}
	return "how the recipe passed " + label + " was not recorded"
}

// deviationCounts reads the "- Name: N" lines of deviation.md's Summary.
func deviationCounts(path string) (map[string]int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	counts := map[string]int{}
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "#") {
			if in {
				break
			}
			in = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(l, "#")), "summary")
			continue
		}
		i := strings.LastIndex(l, ":")
		if !in || !strings.HasPrefix(l, "- ") || i < 3 {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(l[i+1:]), "%d", &n); err == nil {
			counts[strings.TrimSpace(l[2:i])] = n
		}
	}
	_, ok := counts["Deviations"]
	return counts, ok
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

var backticked = regexp.MustCompile("`([^`\n]+)`")

// citedRecords are the recipe's own files (its documents, probes, records)
// a text names in backticks, in order: a reviewer of the pull request
// cannot open them.
func citedRecords(text, recipeDir string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range backticked.FindAllStringSubmatch(text, -1) {
		name := strings.TrimSpace(m[1])
		if seen[name] || strings.ContainsAny(name, " \t") || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(recipeDir, filepath.FromSlash(name))); err == nil && fi.Mode().IsRegular() {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// joinNames is "`a`", "`a` and `b`" or "`a`, `b` and `c`".
func joinNames(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "`" + n + "`"
	}
	if len(q) == 1 {
		return q[0]
	}
	return strings.Join(q[:len(q)-1], ", ") + " and " + q[len(q)-1]
}

// firstParagraph is the first prose paragraph of a Markdown document,
// skipping headings and status lines.
func firstParagraph(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var para []string
	for _, line := range strings.Split(string(data), "\n") {
		l := strings.TrimSpace(line)
		switch {
		case l == "":
			if len(para) > 0 {
				return strings.Join(para, " ")
			}
		case strings.HasPrefix(l, "#"), strings.HasPrefix(l, "Status:"), strings.HasPrefix(l, "<!--"), strings.HasPrefix(l, "|"):
			continue
		default:
			para = append(para, l)
		}
	}
	return strings.Join(para, " ")
}

// PROptions are what a worker adds to the draft pull request bts opens.
// They apply when bts opens it; a pull request already open keeps the body
// it has (bts #77).
type PROptions struct {
	// Closes are the GitHub issues the pull request closes, written as a
	// "Closes #n" line each at the top of the body: the item's tracking
	// issue, which the coordinator linked by hand before merging.
	Closes []int
	// BodyAppend is text added at the end of the body bts writes.
	BodyAppend string
	// LeaveUncommitted opens or pushes to the pull request while files the
	// item did not commit are uncommitted (a lockfile a tool rewrote): they
	// are never pushed, and are recorded in pr.json (bts #159).
	LeaveUncommitted bool
	// FollowUp opens a new pull request, from a new branch, for an item
	// whose own pull request merged: the user's decision (bts #305).
	FollowUp bool
}

// maxListed caps the files a refusal names.
const maxListed = 10

// listFiles is up to maxListed files, then how many more.
func listFiles(files []string) string {
	if len(files) <= maxListed {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(files[:maxListed], ", "), len(files)-maxListed)
}

// itemCommitted lists the files the item's commits on HEAD change, from
// where its commits begin over all its attempts and restacks (itemStart).
// It fails when that point is unknown, so the guard it serves never opens
// on a guess.
func itemCommitted(pc *prContext) (map[string]bool, error) {
	from := itemStart(pc, "HEAD")
	if from == "" {
		return nil, fmt.Errorf("--leave-uncommitted cannot tell which files the item committed: no record of where its commits begin is in HEAD's history")
	}
	out, err := gitCmd(pc.root, "diff", "--name-only", "-z", from, "HEAD").Output()
	if err != nil {
		return nil, fmt.Errorf("--leave-uncommitted cannot tell which files the item committed: git diff: %w", err)
	}
	files := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files[f] = true
		}
	}
	return files, nil
}

// uncommittedLeft checks the worktree's uncommitted files before the pull
// request (bts #159).  bts's own files never count (dirtyFiles).  Others
// refuse, named, unless leave is set; even then a change to a file the
// item's commits touch refuses, since that is most likely the item's own
// unfinished work.  It returns the files left uncommitted.
func uncommittedLeft(pc *prContext, leave bool) ([]string, error) {
	files := dirtyFiles(pc.root)
	if len(files) == 0 {
		return nil, nil
	}
	if !leave {
		return nil, fmt.Errorf("uncommitted changes: %s; commit the item's work before its pull request, or, when none of these are the item's (a lockfile a tool rewrote), run bts feature pr again with --leave-uncommitted, which leaves them out of the pull request", listFiles(files))
	}
	committed, err := itemCommitted(pc)
	if err != nil {
		return nil, err
	}
	var own []string
	for _, f := range files {
		if committed[f] {
			own = append(own, f)
		}
	}
	if len(own) > 0 {
		return nil, fmt.Errorf("uncommitted changes to files the item committed: %s; --leave-uncommitted leaves only files the item did not touch, so commit these first", listFiles(own))
	}
	return files, nil
}

// OpenDraftPR is OpenDraftPRWith no options.
func OpenDraftPR(root, featureID, item string) (*PRRecord, bool, error) {
	return OpenDraftPRWith(root, featureID, item, PROptions{})
}

// prTitle is the draft's title: the item's, after the feature's ticket in
// brackets when it has one.  With no ticket the title used to start
// "[NA]", which reads as a placeholder left unset (bts #77).
func prTitle(ticket, title string) string {
	if ticket == "" {
		return title
	}
	return fmt.Sprintf("[%s] %s", ticket, title)
}

// withItemIssue is closes with the item's issue first, once (bts #136).
func withItemIssue(it *Item, closes []int) []int {
	if it == nil || it.Issue <= 0 {
		return closes
	}
	out := []int{it.Issue}
	for _, n := range closes {
		if n != it.Issue {
			out = append(out, n)
		}
	}
	return out
}

// withOptions is body with o's closing references before it and o's text
// after it.
func withOptions(body string, o PROptions) string {
	var b strings.Builder
	for _, n := range o.Closes {
		fmt.Fprintf(&b, "Closes #%d\n", n)
	}
	if len(o.Closes) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(body)
	if extra := strings.TrimSpace(o.BodyAppend); extra != "" {
		b.WriteString("\n" + extra + "\n")
	}
	return b.String()
}

// OpenDraftPRWith pushes the item's branch and opens its draft pull
// request, or pushes new commits to the one already open.  It renames a
// branch Multica named (agent/…) to BranchName first, unless that branch
// already has an open pull request, which is then the item's: a teammate's
// draft the item continues (bts #50).  It never marks a pull request ready,
// merges, or pushes any branch but the item's own.
func OpenDraftPRWith(root, featureID, item string, o PROptions) (*PRRecord, bool, error) {
	for _, n := range o.Closes {
		if n <= 0 {
			return nil, false, fmt.Errorf("--closes %d is not an issue number", n)
		}
	}
	pc, err := loadPRContext(root, featureID, item)
	if err != nil {
		return nil, false, err
	}
	if pc.f.SinglePR() {
		return nil, false, fmt.Errorf("feature %s delivers as one pull request, so item %s has none of its own: once every item is done, skipped or deferred, bts feature pr %s (the feature alone) opens the feature's", pc.f.ID, item, pc.f.ID)
	}
	if pc.r.Phase != terminalPhase(pc.r.Type) {
		return nil, false, fmt.Errorf("%s is in phase %s: the pull request opens once the recipe completes", pc.r.ID, pc.r.Phase)
	}
	explicitCloses := o.Closes // what the caller named, for an open pull request's body
	o.Closes = withItemIssue(pc.f.Item(item), o.Closes)
	base := pc.baseFor()
	cur := branch(root)
	protectedNames := []string{base, pc.f.BaseBranch, "main", "master"}
	if b := branchOf(pc.f, item); b != nil && b.Base != "" {
		protectedNames = append(protectedNames, b.Base) // the branch it was stacked on
	}
	for _, protected := range protectedNames {
		if cur == protected {
			return nil, false, fmt.Errorf("the worktree is on %s; an item's work goes on its own branch", cur)
		}
	}
	if cur == "" {
		return nil, false, fmt.Errorf("the worktree is not on a branch")
	}
	left, err := uncommittedLeft(pc, o.LeaveUncommitted)
	if err != nil {
		return nil, false, err
	}
	head := headSHA(root)
	fork := pc.claim.StartSHA
	if rs := latestRestack(pc.ad); rs != nil {
		fork = rs.NewFork
	}
	if head == fork {
		return nil, false, fmt.Errorf("no commits since the item started (%s)", short(fork))
	}

	// A fix-forward pushes to the pull request an earlier attempt opened.
	existing := readPR(pc.ad)
	owner := pc.claim
	if existing == nil {
		if it := pc.f.Item(item); it != nil {
			if p, a := itemPR(pc.dir, it); p != nil {
				existing = p
				owner = nil
				if a != nil {
					owner = a.Claim
				}
			}
		}
	}
	// held: bts pushed the head the record holds from this worktree, as
	// the record's PushedFrom says, or for a record written before it, the
	// worktree of the attempt that owns it (bts #214).
	pushedHere := func(from string, c *Claim) bool {
		if from == "" && c != nil {
			from = c.Worktree
		}
		return from != "" && samePath(from, root)
	}
	held := existing != nil && pushedHere(existing.PushedFrom, owner)
	// The branch it was stacked on is gone from origin before a dispatch
	// recorded the merge of the item under it (GitHub deletes a merged
	// branch): gh pr create would fail on it.  The merge is read from that
	// item's pull request instead (bts #214).
	if b := branchOf(pc.f, item); existing == nil && b != nil && b.BaseItem != "" && base == b.Base && base != pc.f.BaseBranch && remoteBranchGone(root, base) {
		merged, why, err := pc.parentMerged(b)
		switch {
		case err != nil:
			return nil, false, fmt.Errorf("item %s is stacked on %s, whose branch %s is gone from origin, and %s's pull request could not be read to see whether it merged (%v): run bts feature pr again", item, b.BaseItem, base, b.BaseItem, err)
		case !merged:
			return nil, false, fmt.Errorf("item %s is stacked on %s, whose branch %s is gone from origin, and %s; the draft has no branch to target: ask the user how to go on", item, b.BaseItem, base, why)
		}
		base = pc.f.BaseBranch
	}
	// A draft against the base branch, once the item this one was stacked
	// on merged, must not carry that item's commits as they were before the
	// merge (bts #148).
	if b := branchOf(pc.f, item); existing == nil && b != nil && b.BaseItem != "" && base == pc.f.BaseBranch && b.Base != base {
		stale, _, err := onMergedParent(pc, b, base)
		if err != nil {
			return nil, false, fmt.Errorf("cannot tell whether this branch still holds %s's commits from before its merge: %w", b.BaseItem, err)
		}
		if stale {
			return nil, false, fmt.Errorf("%s, which item %s was stacked on, merged into %s, but this branch still holds its commits from before the merge: run bts feature restack %s %s first, then bts feature pr again", b.BaseItem, item, base, pc.f.ID, item)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), multicaBudget)
	defer cancel()
	issueKey := ""
	if pc.claim.MulticaIssue != "" {
		if is, err := multica.GetIssue(ctx, pc.claim.MulticaIssue); err == nil {
			issueKey = is.Identifier
		}
	}

	// A follow-up: the item's newest pull request, from whichever attempt,
	// merged, and the user decided on another (bts #305).  Nothing is
	// recorded until the new one has a URL, so a failed try leaves the
	// merged one the item's, and the retry needs the flag again.
	if o.FollowUp {
		prior, err := followUpPrior(pc, item)
		if err != nil {
			return nil, false, err
		}
		return openFollowUp(pc, o, explicitCloses, prior, cur, head, fork, left, issueKey)
	}

	if existing != nil {
		// GitHub's base, which a coordinator may have moved since bts
		// recorded it (bts #294): the push, the record and the line read it.
		prBase, err := ownPROpen(root, existing)
		if err != nil {
			return nil, false, err
		}
		if prBase != "" {
			base = prBase
		}
		prFork := fork
		if it := pc.f.Item(item); it != nil {
			if f := itemFork(Attempts(pc.dir, it), existing); f != "" {
				prFork = f
			}
		}
		newFork, err := pushItem(root, existing.Branch, existing.HeadSHA, prFork, base, held, false)
		if err != nil {
			return nil, false, fmt.Errorf("the item's open pull request: %w", err)
		}
		// rec.Base stays bts's record of where the item was stacked, which
		// dispatch reads to ask for a restack; GitHub's base is what the
		// line names.
		rec := *existing
		rec.HeadSHA, rec.UpdatedAt, rec.LeftUncommitted, rec.PushedFrom, rec.GitHubBase = head, now(), left, root, base
		if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), &rec); err != nil {
			return nil, false, err
		}
		// The item's commits now begin where the rebase put them; a later
		// restack replays them from there, not from where they began.
		if newFork != "" {
			if err := recordRebase(pc.ad, rec.Base, prFork, newFork, head); err != nil {
				return nil, false, err
			}
			pc.startFollows(prFork, newFork)
		}
		// Last, once the push is recorded: what --closes and --body-append
		// name goes into the open pull request's body (bts #294).
		if err := applyBodyOptions(root, &rec, explicitCloses, o, pc.f.Repo.Key); err != nil {
			return nil, false, err
		}
		return &rec, false, nil
	}

	prefix := ""
	if cfg, err := LoadMulticaConfig(); err == nil {
		prefix = cfg.BranchPrefix
	}
	// An open pull request on the worktree's branch is the item's, so it is
	// looked for before a rename: an item continuing a teammate's draft on
	// agent/<ticket> got a renamed branch and a second draft (bts #50).
	var open *openPR
	if strings.HasPrefix(cur, "agent/") || (prefix != "" && !strings.HasPrefix(cur, prefix)) {
		if open = openPROn(root, cur); open == nil {
			want := BranchName(prefix, pc.f.Ticket, issueKey, pc.plan.Title)
			if _, err := gitRun(root, "branch", "-m", want); err != nil {
				return nil, false, err
			}
			cur = want
		}
	}
	// A push whose pull request did not open is recorded without a URL, so
	// a rebase before the next try is leased on what bts pushed.
	lease := ""
	var pushed PRRecord
	if state.ReadJSON(filepath.Join(pc.ad, PRFile), &pushed) == nil && pushed.URL == "" && pushed.Branch == cur {
		lease = pushed.HeadSHA
	}
	// The pushed head is compared with HEAD from where the item's commits
	// began in it, over all attempts: after a fix-forward, or a restack
	// with no pull request since the push, this attempt's own fork is not
	// in the pushed head.
	leaseFork := fork
	if lease != "" {
		if f := itemStart(pc, lease); f != "" {
			leaseFork = f
		}
	}
	newFork, err := pushItem(root, cur, lease, leaseFork, base, pushedHere(pushed.PushedFrom, pc.claim), true)
	if err != nil {
		return nil, false, err
	}

	rec := &PRRecord{Schema: Schema, Branch: cur, Base: base, HeadSHA: head, OpenedAt: now(), LeftUncommitted: left, PushedFrom: root}
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), rec); err != nil {
		return nil, false, err
	}
	if newFork != "" {
		if err := recordRebase(pc.ad, base, leaseFork, newFork, head); err != nil {
			return nil, false, err
		}
		pc.startFollows(leaseFork, newFork)
	}
	if open == nil {
		open = openPROn(root, cur)
	}
	if open != nil {
		rec.URL, rec.Number = open.URL, open.Number
		if open.Base != "" {
			rec.Base = open.Base
		}
	}
	created := false
	if rec.URL == "" {
		title := prTitle(pc.f.Ticket, pc.plan.Title)
		out, err := ghRun(root, withOptions(prBody(pc, issueKey), o), "pr", "create", "--draft", "--base", base, "--head", cur, "--title", title, "--body-file", "-")
		if err != nil {
			return nil, false, err
		}
		rec.URL = lastLine(string(out))
		if out, err := ghRun(root, "", "pr", "view", rec.URL, "--json", "number"); err == nil {
			var v struct {
				Number int `json:"number"`
			}
			if json.Unmarshal(out, &v) == nil {
				rec.Number = v.Number
			}
		}
		created = true
	}
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), rec); err != nil {
		return nil, false, err
	}
	// A pull request bts adopted (a teammate's draft on the branch, #50)
	// takes what --closes and --body-append name, as one it pushes to does.
	if !created {
		if err := applyBodyOptions(root, rec, explicitCloses, o, pc.f.Repo.Key); err != nil {
			return nil, false, err
		}
	}
	return rec, created, nil
}

// followUpPrior is the pull request a follow-up follows: the item's newest,
// from whichever attempt, which must have merged into the feature's base
// branch.  It returns a copy with that merge recorded.  A later attempt's
// pull request is the item's, so a follow-up from an earlier attempt's
// worktree would open one the item never sees.
func followUpPrior(pc *prContext, item string) (*PRRecord, error) {
	it := pc.f.Item(item)
	if it == nil {
		return nil, fmt.Errorf("item %s is not in feature %s", item, pc.f.ID)
	}
	atts := Attempts(pc.dir, it)
	p, a := itemPR(pc.dir, it)
	if p == nil {
		return nil, fmt.Errorf("--follow-up opens a pull request after the item's own merged, and item %s has none: run bts feature pr without it", item)
	}
	if a != nil && attemptIndex(atts, a.Dir) > attemptIndex(atts, pc.ad) {
		return nil, fmt.Errorf("the item's pull request %s is a later attempt's (%s): open the follow-up from that attempt's worktree", p.URL, filepath.Base(a.Dir))
	}
	s, err := prState(p.URL)
	if err != nil {
		return nil, fmt.Errorf("the item's pull request %s could not be read (%v): nothing was pushed; run this again", p.URL, err)
	}
	if s.State != "MERGED" {
		return nil, fmt.Errorf("--follow-up opens a pull request after the item's own merged, and %s is %s: push to it with bts feature pr, without --follow-up", p.URL, strings.ToLower(s.State))
	}
	if s.BaseRefName != pc.f.BaseBranch {
		return nil, fmt.Errorf("the item's pull request %s merged into %s, not %s: a follow-up targets %s, which does not hold that work yet", p.URL, s.BaseRefName, pc.f.BaseBranch, pc.f.BaseBranch)
	}
	prior := *p
	prior.Merged = &MergeRecord{SHA: s.MergeCommit.OID, At: s.MergedAt, Into: s.BaseRefName}
	return &prior, nil
}

// followUpBranch is name-follow-up, or name-follow-up-<n> for the first n
// that no pull request in prior's chain used and no local or origin branch
// holds.
func followUpBranch(root, name string, prior *PRRecord) string {
	used := map[string]bool{}
	for q := prior; q != nil; q = q.FollowUpOf {
		used[q.Branch] = true
	}
	taken := func(b string) bool {
		return used[b] ||
			gitCmd(root, "show-ref", "--verify", "--quiet", "refs/heads/"+b).Run() == nil ||
			gitCmd(root, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+b).Run() == nil
	}
	want := name + "-follow-up"
	for n := 2; taken(want); n++ {
		want = fmt.Sprintf("%s-follow-up-%d", name, n)
	}
	return want
}

// attemptIndex is the place of the attempt directory ad among atts, or -1.
func attemptIndex(atts []*Attempt, ad string) int {
	for i, a := range atts {
		if samePath(a.Dir, ad) {
			return i
		}
	}
	return -1
}

// openFollowUp opens a draft against the feature's base branch for an item
// whose own pull request, prior, merged (bts #305).  The worktree is on a
// new branch that holds none of prior's commits from before the merge; the
// item's commits on it begin where it left the base branch, which is
// recorded as a restack so later pushes and restacks read it.
func openFollowUp(pc *prContext, o PROptions, explicitCloses []int, prior *PRRecord, cur, head, oldFork string, left []string, issueKey string) (*PRRecord, bool, error) {
	root, base := pc.root, pc.f.BaseBranch
	if _, err := gitRun(root, "fetch", "origin", "refs/heads/"+base+":refs/remotes/origin/"+base); err != nil {
		return nil, false, fmt.Errorf("cannot tell where the follow-up's commits begin: %w", err)
	}
	baseRef := "refs/remotes/origin/" + base
	// prior's commits from before its merge (a squash or rebase merge left
	// them out of the base branch) must not be in the follow-up.
	if gitCmd(root, "cat-file", "-e", prior.HeadSHA+"^{commit}").Run() == nil {
		old, err := gitRun(root, "rev-list", "--no-merges", prior.HeadSHA, "^"+baseRef)
		if err != nil {
			return nil, false, err
		}
		for _, c := range strings.Fields(old) {
			if gitCmd(root, "merge-base", "--is-ancestor", c, "HEAD").Run() == nil {
				return nil, false, fmt.Errorf("this branch still holds the commits of %s from before its merge (%s), which the follow-up would show again: keep only the new commits on origin/%s (git rebase --onto origin/%s %s), then run bts feature pr --follow-up again.  Nothing was pushed", prior.URL, short(c), base, base, short(prior.HeadSHA))
			}
		}
	}
	fork, err := gitRun(root, "merge-base", "HEAD", baseRef)
	if err != nil || fork == "" {
		return nil, false, fmt.Errorf("this branch shares no history with origin/%s", base)
	}
	if fork == head {
		return nil, false, fmt.Errorf("no commits for the follow-up: HEAD is on origin/%s (%s)", base, short(fork))
	}
	prefix := ""
	if cfg, err := LoadMulticaConfig(); err == nil {
		prefix = cfg.BranchPrefix
	}
	var open *openPR
	if strings.HasPrefix(cur, "agent/") || (prefix != "" && !strings.HasPrefix(cur, prefix)) {
		if open = openPROn(root, cur); open == nil {
			// Not the merged pull request's name, which BranchName gives,
			// nor an earlier follow-up's.
			want := followUpBranch(root, BranchName(prefix, pc.f.Ticket, issueKey, pc.plan.Title), prior)
			if _, err := gitRun(root, "branch", "-m", want); err != nil {
				return nil, false, err
			}
			cur = want
		}
	}
	if cur == prior.Branch {
		return nil, false, fmt.Errorf("the worktree is on %s, the branch of %s, which merged: a follow-up goes on a new branch (git switch -c <name> origin/%s, then the new commits).  Nothing was pushed", cur, prior.URL, base)
	}
	// A plain push of a new branch: nothing is recorded until the pull
	// request has a URL, so the merged one stays the item's until then.
	if _, err := pushItem(root, cur, "", fork, base, false, true); err != nil {
		return nil, false, err
	}
	rec := &PRRecord{Schema: Schema, Branch: cur, Base: base, HeadSHA: head, OpenedAt: now(), LeftUncommitted: left, PushedFrom: root, FollowUpOf: prior}
	if open == nil {
		open = openPROn(root, cur)
	}
	created := false
	if open != nil {
		rec.URL, rec.Number = open.URL, open.Number
		if open.Base != "" {
			rec.Base = open.Base
		}
	} else {
		lead := fmt.Sprintf("Follow-up to %s, which merged into %s.  The records below are the item's recipe's; they did not run on this follow-up's commits.\n\n", prior.URL, base)
		title := prTitle(pc.f.Ticket, pc.plan.Title) + " (follow-up)"
		out, err := ghRun(root, withOptions(lead+prBody(pc, issueKey), o), "pr", "create", "--draft", "--base", base, "--head", cur, "--title", title, "--body-file", "-")
		if err != nil {
			return nil, false, err
		}
		rec.URL = lastLine(string(out))
		if out, err := ghRun(root, "", "pr", "view", rec.URL, "--json", "number"); err == nil {
			var v struct {
				Number int `json:"number"`
			}
			if json.Unmarshal(out, &v) == nil {
				rec.Number = v.Number
			}
		}
		created = true
	}
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), rec); err != nil {
		return nil, false, err
	}
	if err := recordRebase(pc.ad, base, oldFork, fork, head); err != nil {
		return nil, false, err
	}
	pc.startFollows(oldFork, fork)
	if !created {
		if err := applyBodyOptions(root, rec, explicitCloses, o, pc.f.Repo.Key); err != nil {
			return nil, false, err
		}
	}
	return rec, created, nil
}

// pushItem pushes HEAD to origin's branch dest, the item's pull request
// branch.  A fast-forward pushes plainly, as before.  When origin refuses
// it because the worker rewrote the branch (rebased it on its base after
// other items merged), it pushes again leased on lease, the head bts last
// pushed there, so commits on origin that bts did not push stop it (bts
// #169).  It forces only a rebase, made in this worktree: the worktree must
// have held lease, and every commit of the item's (lease's, above fork)
// that HEAD lacks must have a rebased copy in HEAD (same author, author
// time and subject).  A stale worktree, a reset or a squash cannot drop
// commits from the pull request.  newFork is where the item's commits
// begin after a forced rebase that moved them, else "".  held says the
// pull request record names this worktree as where bts pushed lease.
// Otherwise the worktree's reflog must hold lease, as in a fix-forward's
// fresh worktree; the reflog alone misread an expired entry as another
// worktree's push (bts #214).  base is the pull request's base branch,
// whose commits are never the item's.
func pushItem(root, dest, lease, fork, base string, held, upstream bool) (newFork string, err error) {
	args := []string{"push"}
	if upstream {
		args = append(args, "-u")
	}
	ref := "HEAD:refs/heads/" + dest
	_, err = gitRunC(root, append(args, "origin", ref)...)
	if err == nil {
		return "", nil
	}
	if !strings.Contains(err.Error(), "[rejected]") {
		return "", fmt.Errorf("push to %s: %w", dest, err)
	}
	_, _ = gitRun(root, "fetch", "origin", dest)
	if lease == "" {
		return "", fmt.Errorf("push to %s refused: origin's branch has commits this branch lacks (git log HEAD..origin/%s), and bts has no record of pushing there from this attempt; bring them into this branch, then run bts feature pr again: %w", dest, dest, err)
	}
	if !held && !inReflog(root, lease) {
		return "", fmt.Errorf("push to %s refused: this worktree never held %s, the head bts last pushed there (another worktree pushed it); bring this branch up to date with origin/%s, then run bts feature pr again", dest, short(lease), dest)
	}
	baseRef := ""
	if base != "" {
		// A stale base ref only holds the fork; the fetch keeps it current.
		// The full ref name keeps a base starting with "-" from reading as
		// an option.
		_, _ = gitRun(root, "fetch", "origin", "refs/heads/"+base+":refs/remotes/origin/"+base)
		baseRef = "refs/remotes/origin/" + base
	}
	lost, newFork, lerr := rebaseOf(root, lease, fork, baseRef)
	if lerr != nil {
		return "", fmt.Errorf("push to %s refused: %w", dest, lerr)
	}
	if len(lost) > 0 {
		return "", fmt.Errorf("push to %s refused: this branch is not a rebase of %s, the head bts last pushed there; it lacks %s.  A rebase keeps each commit's author, time and subject; a squash, a reword or a dropped commit does not.  Bring them back (git reflog shows %s), or ask whoever coordinates the item; after the item this one is stacked on merged, use bts feature restack instead",
			dest, short(lease), strings.Join(lost, ", "), short(lease))
	}
	if _, err := gitRunC(root, append(args, "--force-with-lease="+dest+":"+lease, "origin", ref)...); err != nil {
		if strings.Contains(err.Error(), "stale info") {
			return "", fmt.Errorf("push to %s refused: origin's branch is no longer %s, the head bts last pushed, so it has commits bts did not push (git log %s..origin/%s); bring them into this branch, then run bts feature pr again: %w", dest, short(lease), short(lease), dest, err)
		}
		return "", fmt.Errorf("push to %s: %w", dest, err)
	}
	return newFork, nil
}

// gitRunC is gitRun with git's messages in English, since pushItem reads
// them.
func gitRunC(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	cmd.Env = append(cmd.Env, "LC_ALL=C", "LANGUAGE=C")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// inReflog reports whether this worktree's HEAD ever pointed at sha.
func inReflog(root, sha string) bool {
	out, err := gitRun(root, "rev-list", "-g", "HEAD")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		if l == sha {
			return true
		}
	}
	return false
}

// rebaseOf compares HEAD with old, the head bts last pushed.  lost lists,
// as "<sha> <subject>", the item's commits of old (those above fork, when
// fork is in old) that HEAD neither contains nor holds a rebased copy of:
// one with the same author, author time and subject, which a rebase keeps,
// conflicts or not.  Merge commits are left out.  newFork is the parent of
// the oldest copy when HEAD shares none of the item's commits with old,
// else "": the fork has not moved.
func rebaseOf(root, old, fork, baseRef string) (lost []string, newFork string, err error) {
	const format = "--format=%H%x00%ae%x00%at%x00%s"
	missingArgs := []string{"log", "--no-merges", "--topo-order", format, old, "^HEAD"}
	if fork != "" && gitCmd(root, "merge-base", "--is-ancestor", fork, old).Run() == nil {
		missingArgs = append(missingArgs, "^"+fork)
	}
	missing, err := gitRun(root, missingArgs...)
	if err != nil {
		return nil, "", fmt.Errorf("cannot compare this branch with %s, the head bts last pushed: %w", short(old), err)
	}
	added, err := gitRun(root, "log", "--no-merges", "--topo-order", format, "HEAD", "^"+old)
	if err != nil {
		return nil, "", err
	}
	// copies[key] are HEAD's new commits with that fingerprint, as indexes
	// into addedSHA, newest first.
	copies := map[string][]int{}
	var addedSHA []string
	for _, l := range strings.Split(added, "\n") {
		if f := strings.SplitN(l, "\x00", 2); len(f) == 2 {
			copies[f[1]] = append(copies[f[1]], len(addedSHA))
			addedSHA = append(addedSHA, f[0])
		}
	}
	oldest, n := -1, 0
	for _, l := range strings.Split(missing, "\n") {
		f := strings.SplitN(l, "\x00", 2)
		if len(f) != 2 {
			continue
		}
		if c := copies[f[1]]; len(c) > 0 {
			oldest = max(oldest, c[len(c)-1])
			copies[f[1]] = c[:len(c)-1]
			continue
		}
		if n++; n <= 5 {
			lost = append(lost, short(f[0])+" "+f[1][strings.LastIndex(f[1], "\x00")+1:])
		}
	}
	if n > 5 {
		lost = append(lost, fmt.Sprintf("and %d more", n-5))
	}
	if len(lost) > 0 || oldest < 0 {
		return lost, "", nil
	}
	// Item commits HEAD still shares with old (an amend of the last one)
	// keep the fork where it was.  The item's commits are old's above fork
	// that the base branch lacks (no merges): base commits a merge brought
	// in are not the item's, whichever side of the merge they came from,
	// and sharing them does not hold the fork after the item is rebased
	// onto that base (bts #214).  With no base ref to read, old's first
	// parents stand in for the item's line.
	if fork != "" && gitCmd(root, "merge-base", "--is-ancestor", fork, old).Run() == nil {
		ownArgs := []string{"rev-list", "--no-merges", old, "^" + fork}
		if baseRef != "" && gitCmd(root, "rev-parse", "--verify", "-q", baseRef+"^{commit}").Run() == nil {
			ownArgs = append(ownArgs, "^"+baseRef)
		} else {
			ownArgs = append(ownArgs, "--first-parent")
		}
		own, err := gitRun(root, ownArgs...)
		if err != nil {
			return nil, "", err
		}
		kept, err := gitRun(root, "rev-list", "HEAD", "^"+fork)
		if err != nil {
			return nil, "", err
		}
		inHead := map[string]bool{}
		for _, s := range strings.Fields(kept) {
			inHead[s] = true
		}
		for _, s := range strings.Fields(own) {
			if inHead[s] {
				return nil, "", nil
			}
		}
	}
	newFork, _ = gitRun(root, "rev-parse", addedSHA[oldest]+"^")
	return nil, newFork, nil
}

// recordRebase records a rebase of the item's branch that bts pushed to
// its pull request, as a restack onto the same base: the item's commits
// now begin at newFork, which a later restack replays from (itemFork).
func recordRebase(ad, base, oldFork, newFork, head string) error {
	var list []RestackRecord
	_ = state.ReadJSON(filepath.Join(ad, RestackFile), &list)
	list = append(list, RestackRecord{Schema: Schema, FromRef: base, ToRef: base, OldFork: oldFork, NewFork: newFork, HeadSHA: head, At: now()})
	return state.WriteJSON(filepath.Join(ad, RestackFile), list)
}

// startFollows moves the bound recipe's start along a rebase of its
// commits from oldFork to newFork, so what it changed is not read to take
// in what the new base brought (bts #313).  A failure is said, not fatal.
func (pc *prContext) startFollows(oldFork, newFork string) {
	if err := state.MoveRecipeStart(pc.root, pc.r.ID, oldFork, newFork); err != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: %s's start did not follow the rebase: %v\n", pc.r.ID, err)
	}
}

// openPR is an open pull request whose head is a given branch.
type openPR struct {
	URL, Base string
	Number    int
}

// openPROn returns the open pull request whose head is branch, or nil when
// there is none or gh cannot say.  Its base is the one the pull request
// has, which a pull request bts did not open need not share with the item.
func openPROn(root, branch string) *openPR {
	out, err := ghRun(root, "", "pr", "view", branch, "--json", "url,number,state,baseRefName")
	if err != nil {
		return nil
	}
	var v struct {
		URL         string `json:"url"`
		Number      int    `json:"number"`
		State       string `json:"state"`
		BaseRefName string `json:"baseRefName"`
	}
	if json.Unmarshal(out, &v) != nil || v.URL == "" || v.State != "OPEN" {
		return nil
	}
	return &openPR{URL: v.URL, Base: v.BaseRefName, Number: v.Number}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Restack moves the item's branch onto the feature's base branch after the
// item it was stacked on reached it: `git rebase --onto origin/<base>
// <fork>` on the worktree's HEAD, which must be on the pull request's branch
// and hold its head.  fork is where the item's commits begin, whichever
// attempt made them (itemFork).  A conflict aborts the rebase and is
// reported.  On success it pushes the branch, leased on the head bts last
// pushed, records the restack, then points the pull request at the base
// branch; a retry after a failed retarget only retargets.
func Restack(root, featureID, item string) (*RestackRecord, error) {
	pc, err := loadPRContext(root, featureID, item)
	if err != nil {
		return nil, err
	}
	if pc.f.SinglePR() {
		return nil, fmt.Errorf("feature %s delivers as one pull request, whose items are never stacked: nothing to restack.  To bring its branch up to date with %s, rebase it there and run bts feature pr %s", pc.f.ID, pc.f.BaseBranch, pc.f.ID)
	}
	it := pc.f.Item(item)
	if it == nil {
		return nil, fmt.Errorf("no item %s in %s", item, pc.f.ID)
	}
	b := branchOf(pc.f, item)
	if b == nil || b.BaseItem == "" {
		return nil, fmt.Errorf("item %s was not stacked on another item", item)
	}
	underID := b.BaseItem
	target := pc.f.BaseBranch
	pr, _ := itemPR(pc.dir, it)
	atts := Attempts(pc.dir, it)
	// A retry after a failed retarget: the restack already ran on the
	// merge, so it is not read again.  A pull request that is no longer
	// open is refused first, before a rebase is pushed to it (bts #249).
	if pr != nil {
		if _, err := ownPROpen(root, pr); err != nil {
			return nil, err
		}
		if last := itemRestack(atts, pr); last != nil && last.ToRef == target && last.HeadSHA == pr.HeadSHA && pr.Base != target {
			return retarget(pc, pr, last)
		}
	}
	merged, why, err := pc.parentMerged(b)
	switch {
	case err != nil:
		return nil, fmt.Errorf("item %s is stacked on %s, whose pull request could not be read to see whether it merged (%v): run bts feature restack again", item, underID, err)
	case !merged:
		return nil, fmt.Errorf("item %s is stacked on %s, and %s", item, underID, why)
	}
	if pr == nil {
		return restackUnopened(pc, b, target)
	}
	if err := rebaseReady(root); err != nil {
		return nil, err
	}
	if cur := branch(root); cur != pr.Branch {
		if cur == "" {
			cur = "a detached HEAD"
		}
		return nil, fmt.Errorf("the worktree is on %s; restack runs on the pull request's branch %s (git switch %s)", cur, pr.Branch, pr.Branch)
	}
	if yes, _ := isAncestor(root, pr.HeadSHA); !yes {
		return nil, fmt.Errorf("the worktree's %s does not contain the pull request's head %s: bring it up to date (git pull --ff-only origin %s), then restack again", pr.Branch, short(pr.HeadSHA), pr.Branch)
	}
	fork := itemFork(atts, pr)
	if fork == "" {
		return nil, fmt.Errorf("no record of where item %s's commits begin", item)
	}
	if _, err := gitRun(root, "fetch", "origin", target); err != nil {
		return nil, err
	}
	onto := "origin/" + target
	before := headSHA(root)
	if _, err := gitRun(root, "rebase", "--onto", onto, fork); err != nil {
		_, _ = gitRun(root, "rebase", "--abort")
		return nil, fmt.Errorf("rebase onto %s stopped on a conflict, and was aborted; resolve it by hand: %w", onto, err)
	}
	head := headSHA(root)
	if _, err := gitRun(root, "push", "--force-with-lease="+pr.Branch+":"+pr.HeadSHA, "origin", "HEAD:refs/heads/"+pr.Branch); err != nil {
		_, _ = gitRun(root, "reset", "-q", "--hard", before)
		return nil, fmt.Errorf("rebased, but the push was refused (origin's %s is no longer %s?); the branch is back as it was: %w", pr.Branch, short(pr.HeadSHA), err)
	}
	newFork, _ := gitRun(root, "merge-base", onto, "HEAD")
	rec := RestackRecord{Schema: Schema, FromRef: pr.Base, ToRef: target, OldFork: fork, NewFork: newFork, HeadSHA: head, At: now()}
	var list []RestackRecord
	_ = state.ReadJSON(filepath.Join(pc.ad, RestackFile), &list)
	list = append(list, rec)
	if err := state.WriteJSON(filepath.Join(pc.ad, RestackFile), list); err != nil {
		return nil, err
	}
	pc.startFollows(fork, newFork)
	pr.HeadSHA, pr.UpdatedAt, pr.PushedFrom = head, now(), root
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), pr); err != nil {
		return nil, err
	}
	return retarget(pc, pr, &rec)
}

// parentFork is where a stacked item's own commits begin on the worktree's
// HEAD, the later of two points in HEAD's history: where the item started
// (the newest restack's new fork, else the oldest attempt's start), which
// stays right after the item under it was restacked and rewritten; and the
// merge base with the head that item last pushed, which is later when the
// branch took in that item's newer commits.  It is "" when neither is in
// HEAD's history.
func parentFork(pc *prContext, b *ItemBranch) string {
	inHead := func(sha string) bool {
		return sha != "" && gitCmd(pc.root, "merge-base", "--is-ancestor", sha, "HEAD").Run() == nil
	}
	start := itemStart(pc, "HEAD")
	if start == "" {
		start = pc.claim.StartSHA
	}
	mb := ""
	if under := pc.f.Item(b.BaseItem); under != nil {
		upr, _ := itemPR(pc.dir, under)
		// A follow-up's head is not what this item was built on: the
		// pull request on the branch it was stacked on is (bts #305).
		for q := upr; q != nil && q.FollowUpOf != nil && q.Branch != b.Base; q = q.FollowUpOf {
			upr = q.FollowUpOf
		}
		if upr != nil && upr.HeadSHA != "" {
			mb, _ = gitRun(pc.root, "merge-base", upr.HeadSHA, "HEAD")
		}
	}
	switch {
	case !inHead(start):
		if inHead(mb) {
			return mb
		}
		return ""
	case inHead(mb) && mb != start && gitCmd(pc.root, "merge-base", "--is-ancestor", start, mb).Run() == nil:
		return mb
	}
	return start
}

// itemStart is where the item's commits begin in ref's history, over all
// its attempts: a fix-forward or a reclaim starts above the earlier
// attempts' commits, which are the item's too.  It is the newest restack's
// new fork that is in ref, else the oldest attempt's start that is, else "".
func itemStart(pc *prContext, ref string) string {
	in := func(sha string) bool {
		return sha != "" && gitCmd(pc.root, "merge-base", "--is-ancestor", sha, ref).Run() == nil
	}
	it := pc.f.Item(pc.plan.ID)
	if it == nil {
		return ""
	}
	atts := Attempts(pc.dir, it)
	for i := len(atts) - 1; i >= 0; i-- {
		if rs := latestRestack(atts[i].Dir); rs != nil && in(rs.NewFork) {
			return rs.NewFork
		}
	}
	for _, a := range atts {
		if a.Claim != nil && in(a.Claim.StartSHA) {
			return a.Claim.StartSHA
		}
	}
	return ""
}

// onMergedParent reports whether the worktree's branch still holds the
// commits of the item it was stacked on, which has since reached target,
// as they were before the merge: they are not in origin/<target> (a squash
// or rebase merge rewrote them), so a pull request against target would
// show them again (bts #148).  fork is where the item's own commits begin.
// It fails when origin/<target> cannot be fetched or fork is unknown,
// rather than guess.
func onMergedParent(pc *prContext, b *ItemBranch, target string) (stale bool, fork string, err error) {
	fork = parentFork(pc, b)
	if fork == "" {
		return false, "", fmt.Errorf("no record of where item %s's commits begin on this branch (neither its start nor %s's pushed head is in HEAD's history)", pc.plan.ID, b.BaseItem)
	}
	if _, err := gitRun(pc.root, "fetch", "origin", target); err != nil {
		return false, fork, err
	}
	if gitCmd(pc.root, "merge-base", "--is-ancestor", fork, "origin/"+target).Run() == nil {
		return false, fork, nil
	}
	return true, fork, nil
}

// parentMerged reports whether the item b is stacked on has reached the
// feature's base branch: by the record a dispatch writes (reachedBase),
// or, in the window before one records the merge, by that item's pull
// request on GitHub, merged into the base branch (bts #214).  A worker's
// command reads GitHub and writes nothing to feature.json; the next
// dispatch records the merge.  When it has not, why says so for a
// refusal; err is a failed read of the pull request, which says nothing
// either way.
func (pc *prContext) parentMerged(b *ItemBranch) (merged bool, why string, err error) {
	id, base := b.BaseItem, pc.f.BaseBranch
	if reachedBase(pc.f, id) {
		return true, "", nil
	}
	if under := branchOf(pc.f, id); under != nil && under.Merged != nil {
		return false, fmt.Sprintf("%s merged into %s, not %s", id, under.Merged.Into, base), nil
	}
	it := pc.f.Item(id)
	if it == nil {
		return false, fmt.Sprintf("%s is not an item of %s", id, pc.f.ID), nil
	}
	upr, _ := itemPR(pc.dir, it)
	if upr == nil || upr.URL == "" {
		return false, fmt.Sprintf("%s has not merged (no merge is recorded, and it has no pull request)", id), nil
	}
	// A follow-up's record holds the item's merge (bts #305).
	if m := upr.priorMerge(); m != nil {
		if m.Into == base {
			return true, "", nil
		}
		return false, fmt.Sprintf("%s's pull request merged into %s, not %s", id, m.Into, base), nil
	}
	s, err := prState(upr.URL)
	if err != nil {
		return false, "", err
	}
	switch {
	case s.State == "MERGED" && s.BaseRefName == base:
		return true, "", nil
	case s.State == "MERGED":
		return false, fmt.Sprintf("%s's pull request merged into %s, not %s", id, s.BaseRefName, base), nil
	}
	return false, fmt.Sprintf("%s has not merged (its pull request is %s)", id, strings.ToLower(s.State)), nil
}

// remoteBranchGone reports whether origin has no branch named name.  An
// error other than "no such ref" (no network) is not read as gone.
func remoteBranchGone(root, name string) bool {
	err := gitCmd(root, "ls-remote", "--exit-code", "--heads", "origin", "refs/heads/"+name).Run()
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 2
}

// restackUnopened is Restack for an item that has no pull request yet,
// still building on the branch of the item under it when that item merged
// (bts #141): it rebases the worktree's branch onto origin/<target> from
// where the item's own commits begin, and records it.  Nothing is pushed
// and there is no pull request to retarget; bts feature pr then opens the
// draft against target.
func restackUnopened(pc *prContext, b *ItemBranch, target string) (*RestackRecord, error) {
	root := pc.root
	cur := branch(root)
	if cur == "" {
		return nil, fmt.Errorf("the worktree is not on a branch; restack runs on the item's branch")
	}
	for _, protected := range []string{target, b.Base, "main", "master"} {
		if cur == protected {
			return nil, fmt.Errorf("the worktree is on %s; an item's work goes on its own branch", cur)
		}
	}
	stale, fork, err := onMergedParent(pc, b, target)
	if err != nil {
		return nil, err
	}
	if !stale {
		// Already moved (by hand, or an earlier restack): nothing to do.
		head := headSHA(root)
		return &RestackRecord{Schema: Schema, FromRef: b.Base, ToRef: target, OldFork: fork, NewFork: fork, HeadSHA: head, At: now(), Noop: true}, nil
	}
	if err := rebaseReady(root); err != nil {
		return nil, err
	}
	onto := "origin/" + target
	if _, err := gitRun(root, "rebase", "--onto", onto, fork); err != nil {
		_, _ = gitRun(root, "rebase", "--abort")
		return nil, fmt.Errorf("rebase onto %s stopped on a conflict, and was aborted; resolve it by hand: %w", onto, err)
	}
	newFork, _ := gitRun(root, "merge-base", onto, "HEAD")
	rec := RestackRecord{Schema: Schema, FromRef: b.Base, ToRef: target, OldFork: fork, NewFork: newFork, HeadSHA: headSHA(root), At: now()}
	var list []RestackRecord
	_ = state.ReadJSON(filepath.Join(pc.ad, RestackFile), &list)
	list = append(list, rec)
	if err := state.WriteJSON(filepath.Join(pc.ad, RestackFile), list); err != nil {
		return nil, err
	}
	pc.startFollows(fork, newFork)
	return &rec, nil
}

// rebaseReady refuses, naming them, the tracked files with uncommitted
// changes: git rebase stops on any of them, bts's own churn (.claude/,
// .bts/) included, and that used to read as a conflict (bts #159).
// The item's untracked files (dirtyFiles) refuse too, as before: they are
// its unfinished work.
func rebaseReady(root string) error {
	raw, err := gitCmd(root, "status", "--porcelain", "-z", "--untracked-files=no").Output()
	if err != nil {
		return fmt.Errorf("git status: %w", err)
	}
	files := dirtyFiles(root)
	seen := map[string]bool{}
	for _, f := range files {
		seen[f] = true
	}
	for _, f := range porcelainZ(raw) {
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil
	}
	// Not a bare stash: every worktree of the clone shares one stash list,
	// so a pop can take another worker's entry.
	return fmt.Errorf("uncommitted changes: %s; git rebase needs them committed first (bts's own files under .claude/ or .bts/ included), or stashed under a message of your own and applied back by that entry's SHA (git stash apply <sha>), never by a bare pop", listFiles(files))
}

// retarget points the item's pull request at the restack's target branch
// and records it.
func retarget(pc *prContext, pr *PRRecord, rec *RestackRecord) (*RestackRecord, error) {
	if _, err := ghRun(pc.root, "", "pr", "edit", pr.URL, "--base", rec.ToRef); err != nil {
		return nil, fmt.Errorf("rebased and pushed, but retargeting the pull request to %s failed; run bts feature restack again to retarget it: %w", rec.ToRef, err)
	}
	pr.Base, pr.UpdatedAt = rec.ToRef, now()
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), pr); err != nil {
		return nil, err
	}
	return rec, nil
}

// ownPROpen reads the item's own pull request before bts pushes to it or
// retargets it, and refuses one that is not open, before anything is
// pushed (bts #249).  GitHub closes a stacked item's pull request when its
// base branch is deleted outside the merge flow; a retarget then fails on
// every retry, and a forced push to its branch can keep it from being
// reopened.  A pull request that cannot be read is not pushed to either.
// It returns the open pull request's base on GitHub, which someone may
// have moved since bts recorded it (bts #294).
func ownPROpen(root string, pr *PRRecord) (string, error) {
	s, err := prState(pr.URL)
	if err != nil {
		return "", fmt.Errorf("the item's pull request %s could not be read (%v): nothing was pushed; run this again", pr.URL, err)
	}
	// GitHub's base, not the record's: GitHub retargets a stacked pull
	// request when its parent merges, before bts records it.
	base := s.BaseRefName
	if base == "" {
		base = pr.Base
	}
	switch s.State {
	case "MERGED":
		return "", fmt.Errorf("the item's pull request %s has merged into %s, so nothing was pushed.  A further change needs its own pull request, which the user decides: with their go, bts feature pr --follow-up opens it from a new branch off origin/%s", pr.URL, base, base)
	case "CLOSED":
		reopen := "The user can reopen it on GitHub, then run this again"
		why := ""
		if base != "" && remoteBranchGone(root, base) {
			why = fmt.Sprintf(": its base branch %s is no longer on origin, the usual reason GitHub closes one", base)
			reopen = fmt.Sprintf("The user can put %s back on origin and reopen it on GitHub (GitHub may still refuse), then run this again", base)
		}
		return "", fmt.Errorf("the item's pull request %s is closed on GitHub%s.  bts pushes only to an open pull request, so nothing was pushed.  %s; otherwise the user decides how the item goes on", pr.URL, why, reopen)
	}
	return base, nil
}

// PRState is a pull request's state on GitHub.
type PRState struct {
	State       string `json:"state"` // OPEN, CLOSED, MERGED
	BaseRefName string `json:"baseRefName"`
	MergedAt    string `json:"mergedAt"`
	MergeCommit struct {
		OID string `json:"oid"`
	} `json:"mergeCommit"`
}

func prState(url string) (*PRState, error) {
	out, err := ghRun("", "", "pr", "view", url, "--json", "state,baseRefName,mergedAt,mergeCommit")
	if err != nil {
		return nil, err
	}
	var s PRState
	if err := json.Unmarshal(out, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// sortedKeys returns a map's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
