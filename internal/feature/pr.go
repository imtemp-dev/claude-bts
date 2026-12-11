package feature

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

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
	Schema    int    `json:"schema"`
	URL       string `json:"url"`
	Number    int    `json:"number,omitempty"`
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	HeadSHA   string `json:"head_sha"`
	OpenedAt  string `json:"opened_at"`
	UpdatedAt string `json:"updated_at,omitempty"`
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

// itemPR returns the newest pull request any attempt of the item opened.
func itemPR(dir string, it *Item) (*PRRecord, *Attempt) {
	atts := Attempts(dir, it)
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
func (pc *prContext) baseFor() string {
	if b := branchOf(pc.f, pc.plan.ID); b != nil && b.Base != "" {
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
	rdir := state.RecipeDir(pc.root, pc.r.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "Item %s of bts feature %s: %s.\n\n", pc.plan.ID, pc.f.ID, pc.plan.Title)
	if text := firstParagraph(filepath.Join(rdir, "final.md")); text != "" {
		b.WriteString(text + "\n\n")
		if table := sectionTable(filepath.Join(rdir, "final.md"), "invariants"); table != "" {
			b.WriteString("Invariants and the tests that hold them:\n\n" + table + "\n\n")
		}
	} else if text := firstParagraph(filepath.Join(rdir, "fix-spec.md")); text != "" {
		b.WriteString(text + "\n\n")
	}
	if checks := recordedChecks(pc.root, pc.r.ID); len(checks) > 0 {
		b.WriteString("Checks bts recorded:\n\n" + strings.Join(checks, "\n") + "\n\n")
	}
	if cited := citedRecords(b.String(), rdir); len(cited) > 0 {
		verb := "is a bts record"
		if len(cited) > 1 {
			verb = "are bts records"
		}
		fmt.Fprintf(&b, "%s %s of the item's recipe, kept outside the repository (in the worker's worktree and the bts feature store); not part of this pull request.\n\n",
			joinNames(cited), verb)
	}
	b.WriteString("Draft opened by bts when the item's recipe completed; not ready for review.")
	if issueKey != "" {
		fmt.Fprintf(&b, "  Tracked as %s.", issueKey)
	}
	b.WriteString("\n")
	return b.String()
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
func recordedChecks(root, recipeID string) []string {
	var out []string
	if tr, err := state.LoadTestResults(root, recipeID); err == nil && tr != nil && strings.TrimSpace(tr.Command) != "" {
		line := fmt.Sprintf("- Tests: `%s`, %s", tr.Command, tr.Status)
		if tr.Total > 0 {
			line = fmt.Sprintf("- Tests: `%s`, %d passed", tr.Command, tr.Passed)
			if tr.Failed > 0 {
				line += fmt.Sprintf(", %d failed", tr.Failed)
			}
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
	if dev, ok := deviationCounts(filepath.Join(state.RecipeDir(root, recipeID), "deviation.md")); ok {
		out = append(out, fmt.Sprintf("- Deviation report: %s, %d not implemented", plural(dev["Deviations"], "deviation"), dev["Not Implemented"]))
	}
	return out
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
	if pc.r.Phase != terminalPhase(pc.r.Type) {
		return nil, false, fmt.Errorf("%s is in phase %s: the pull request opens once the recipe completes", pc.r.ID, pc.r.Phase)
	}
	base := pc.baseFor()
	cur := branch(root)
	for _, protected := range []string{base, pc.f.BaseBranch, "main", "master"} {
		if cur == protected {
			return nil, false, fmt.Errorf("the worktree is on %s; an item's work goes on its own branch", cur)
		}
	}
	if cur == "" {
		return nil, false, fmt.Errorf("the worktree is not on a branch")
	}
	if dirty(root) {
		return nil, false, fmt.Errorf("uncommitted changes: commit the item's work before its pull request")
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
	if existing == nil {
		if it := pc.f.Item(item); it != nil {
			if p, _ := itemPR(pc.dir, it); p != nil {
				existing = p
			}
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

	if existing != nil {
		prFork := fork
		if it := pc.f.Item(item); it != nil {
			if f := itemFork(Attempts(pc.dir, it), existing); f != "" {
				prFork = f
			}
		}
		newFork, err := pushItem(root, existing.Branch, existing.HeadSHA, prFork, false)
		if err != nil {
			return nil, false, fmt.Errorf("the item's open pull request: %w", err)
		}
		rec := *existing
		rec.HeadSHA, rec.UpdatedAt = head, now()
		if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), &rec); err != nil {
			return nil, false, err
		}
		// The item's commits now begin where the rebase put them; a later
		// restack replays them from there, not from where they began.
		if newFork != "" {
			if err := recordRebase(pc.ad, rec.Base, prFork, newFork, head); err != nil {
				return nil, false, err
			}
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
	newFork, err := pushItem(root, cur, lease, fork, true)
	if err != nil {
		return nil, false, err
	}

	rec := &PRRecord{Schema: Schema, Branch: cur, Base: base, HeadSHA: head, OpenedAt: now()}
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), rec); err != nil {
		return nil, false, err
	}
	if newFork != "" {
		if err := recordRebase(pc.ad, base, fork, newFork, head); err != nil {
			return nil, false, err
		}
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
// begin after a forced rebase that moved them, else "".
func pushItem(root, dest, lease, fork string, upstream bool) (newFork string, err error) {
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
	if !inReflog(root, lease) {
		return "", fmt.Errorf("push to %s refused: this worktree never held %s, the head bts last pushed there (another worktree pushed it); bring this branch up to date with origin/%s, then run bts feature pr again", dest, short(lease), dest)
	}
	lost, newFork, lerr := rebaseOf(root, lease, fork)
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
func rebaseOf(root, old, fork string) (lost []string, newFork string, err error) {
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
	// keep the fork where it was.
	if mb, _ := gitRun(root, "merge-base", old, "HEAD"); fork != "" && mb != "" && mb != fork &&
		gitCmd(root, "merge-base", "--is-ancestor", fork, mb).Run() == nil {
		return nil, "", nil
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
	it := pc.f.Item(item)
	if it == nil {
		return nil, fmt.Errorf("no item %s in %s", item, pc.f.ID)
	}
	pr, _ := itemPR(pc.dir, it)
	if pr == nil {
		return nil, fmt.Errorf("item %s has no pull request to restack", item)
	}
	b := branchOf(pc.f, item)
	if b == nil || b.BaseItem == "" {
		return nil, fmt.Errorf("item %s was not stacked on another item", item)
	}
	underID := b.BaseItem
	if !reachedBase(pc.f, underID) {
		if under := branchOf(pc.f, underID); under != nil && under.Merged != nil {
			return nil, fmt.Errorf("item %s is stacked on %s, which merged into %s, not %s", item, underID, under.Merged.Into, pc.f.BaseBranch)
		}
		return nil, fmt.Errorf("item %s is stacked on %s, which has not merged", item, underID)
	}
	target := pc.f.BaseBranch
	atts := Attempts(pc.dir, it)
	if last := itemRestack(atts, pr); last != nil && last.ToRef == target && last.HeadSHA == pr.HeadSHA && pr.Base != target {
		return retarget(pc, pr, last)
	}
	if dirty(root) {
		return nil, fmt.Errorf("uncommitted changes: restack needs a clean worktree")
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
	pr.HeadSHA, pr.UpdatedAt = head, now()
	if err := state.WriteJSON(filepath.Join(pc.ad, PRFile), pr); err != nil {
		return nil, err
	}
	return retarget(pc, pr, &rec)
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
