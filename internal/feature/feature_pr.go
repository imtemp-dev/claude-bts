package feature

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A feature that delivers as one pull request (bts #322) works its items
// one after another on one branch, and `bts feature pr <feature>` opens one
// draft for all of them once every item is done, skipped or deferred.  Its
// record is FeaturePRFile in the feature's directory, written only by that
// command in the worktree, never feature.json; itemPR reads it as each
// delivered item's pull request, so status, merge recording and other
// features' after refs see it as they see an item's own.

// FeaturePRFile is a one-pull-request feature's pull request record.
const FeaturePRFile = "pr.json"

// readFeaturePR returns the feature's pull request record, or nil.  A push
// whose pull request did not open yet is a record with no URL.
func readFeaturePR(dir string) *PRRecord {
	var p PRRecord
	if err := state.ReadJSON(filepath.Join(dir, FeaturePRFile), &p); err != nil || (p.URL == "" && p.HeadSHA == "") {
		return nil
	}
	return &p
}

// featureHolds reports whether the worktree's HEAD holds the commit h: h
// is an ancestor of HEAD, or of a head bts pushed to the feature's pull
// request while the head it last pushed is one of HEAD.  Each push to the
// pull request kept every commit of the push before it (pushItem), so a
// rebase onto the base branch since does not lose the work.  An empty h
// (no head recorded) counts as held.
func featureHolds(root, h string, rec *PRRecord) bool {
	if h == "" {
		return true
	}
	if yes, _ := isAncestor(root, h); yes {
		return true
	}
	if rec == nil || rec.HeadSHA == "" {
		return false
	}
	if yes, _ := isAncestor(root, rec.HeadSHA); !yes {
		return false
	}
	for _, p := range rec.Pushed {
		if gitCmd(root, "merge-base", "--is-ancestor", h, p).Run() == nil {
			return true
		}
	}
	return false
}

// singlePRClaim checks a claim on a one-pull-request feature: its items go
// one at a time, each on top of the ones done before it, so this worktree's
// HEAD must hold every done attempt's work, and no other item may be in
// progress.
func singlePRClaim(dir string, f *Feature, s *Status, item, root string) error {
	rec := readFeaturePR(dir)
	for _, is := range s.Items {
		if is.ID != item && is.latest != nil && is.latest.Open() {
			where := ""
			if c := is.latest.Claim; c != nil && c.Worktree != "" {
				where = " in " + c.Worktree
			}
			return fmt.Errorf("item %s is in progress (attempt a%d%s): feature %s delivers as one pull request, so its items are worked one at a time, on one branch", is.ID, is.latest.N, where, f.ID)
		}
	}
	for _, is := range s.Items {
		for _, a := range is.doneAll {
			if a.Manifest == nil || featureHolds(root, a.Manifest.HeadSHA, rec) {
				continue
			}
			where := ""
			if a.Claim != nil && a.Claim.Worktree != "" {
				where = fmt.Sprintf(" (built in %s, on %s)", a.Claim.Worktree, a.Claim.Branch)
			}
			return fmt.Errorf("this worktree's branch does not hold item %s's done work, attempt a%d at %s%s: feature %s delivers as one pull request, so each item is built on the ones before it, on one branch; start this item in that worktree", is.ID, a.N, short(a.Manifest.HeadSHA), where, f.ID)
		}
	}
	return nil
}

// OpenFeaturePR pushes a one-pull-request feature's branch and opens its
// draft pull request, once every confirmed item is done, skipped or
// deferred; run again, it pushes to the one open.  It runs in the worktree
// that built the items: HEAD must hold every done attempt's work.  The
// draft's title is the feature's; its body closes the delivered items'
// issues and has a section for each.  On a pull request already open, it
// adds the closing lines of items delivered since, and what --closes and
// --body-append name.  It never marks a pull request ready or merges.
func OpenFeaturePR(root, featureID string, o PROptions) (*PRRecord, bool, error) {
	for _, n := range o.Closes {
		if n <= 0 {
			return nil, false, fmt.Errorf("--closes %d is not an issue number", n)
		}
	}
	dir, err := Find(featureID)
	if err != nil {
		return nil, false, err
	}
	f, err := Load(dir)
	if err != nil {
		return nil, false, err
	}
	if !f.SinglePR() {
		return nil, false, fmt.Errorf("feature %s delivers one pull request per item: name the item, bts feature pr %s <item>", f.ID, f.ID)
	}
	if o.FollowUp {
		return nil, false, fmt.Errorf("--follow-up is for an item's own pull request; feature %s delivers as one pull request, and a change after it merged is a new feature, or a pull request the user opens", f.ID)
	}
	if f.Closed != nil {
		return nil, false, fmt.Errorf("feature %s is %s", f.ID, f.Closed.Kind)
	}
	n, plan, err := Confirmed(dir, f)
	if err != nil {
		return nil, false, err
	}
	if n == 0 {
		return nil, false, fmt.Errorf("feature %s is not confirmed yet", f.ID)
	}
	s, err := Derive(dir, f)
	if err != nil {
		return nil, false, err
	}
	var delivered, left, waiting []string
	for _, p := range plan {
		is := s.item(p.ID)
		switch {
		case is == nil:
		case is.State == StateSkipped || is.State == StateDeferred:
			left = append(left, p.ID+" ("+is.State+")")
		case is.State == StateDone && is.latest != nil && is.latest.Open():
			waiting = append(waiting, fmt.Sprintf("%s (fix-forward a%d open)", p.ID, is.latest.N))
		case is.State == StateDone:
			delivered = append(delivered, p.ID)
		default:
			waiting = append(waiting, p.ID+" ("+is.State+")")
		}
	}
	if len(waiting) > 0 {
		return nil, false, fmt.Errorf("feature %s delivers as one pull request, which opens once every item is done, skipped or deferred: %s %s not yet", f.ID, strings.Join(waiting, ", "), isAre(len(waiting)))
	}
	if len(delivered) == 0 {
		return nil, false, fmt.Errorf("feature %s has no done item to deliver", f.ID)
	}

	cur := branch(root)
	if cur == "" {
		return nil, false, fmt.Errorf("the worktree is not on a branch")
	}
	for _, protected := range []string{f.BaseBranch, "main", "master"} {
		if cur == protected {
			return nil, false, fmt.Errorf("the worktree is on %s; the feature's work goes on its own branch", cur)
		}
	}
	rec := readFeaturePR(dir)
	// Every done attempt's work must be in what is pushed.
	firstStart := ""
	firstAt := ""
	for _, id := range delivered {
		is := s.item(id)
		for _, a := range Attempts(dir, f.Item(id)) {
			if a.Claim != nil && a.Claim.StartSHA != "" && (firstAt == "" || a.Claim.ClaimedAt < firstAt) {
				firstStart, firstAt = a.Claim.StartSHA, a.Claim.ClaimedAt
			}
		}
		for _, a := range is.doneAll {
			if a.Manifest != nil && !featureHolds(root, a.Manifest.HeadSHA, rec) {
				return nil, false, fmt.Errorf("this worktree's branch does not hold item %s's done work (attempt a%d at %s): run bts feature pr %s in the worktree that built the items", id, a.N, short(a.Manifest.HeadSHA), f.ID)
			}
		}
	}
	base := f.BaseBranch
	fork := ""
	if rec != nil && rec.Fork != "" {
		fork = rec.Fork
	} else if yes, _ := isAncestor(root, firstStart); yes {
		fork = firstStart
	} else {
		_, _ = gitRun(root, "fetch", "origin", "refs/heads/"+base+":refs/remotes/origin/"+base)
		fork, _ = gitRun(root, "merge-base", "HEAD", "refs/remotes/origin/"+base)
	}
	if fork == "" {
		return nil, false, fmt.Errorf("cannot tell where the feature's commits begin: its first item's start is not in this branch, and origin/%s shares no commit with it", base)
	}
	head := headSHA(root)
	if head == fork {
		return nil, false, fmt.Errorf("no commits since the feature's first item started (%s)", short(fork))
	}
	leftFiles, err := featureUncommitted(root, fork, o.LeaveUncommitted)
	if err != nil {
		return nil, false, err
	}
	var issues []int
	for _, id := range delivered {
		if it := f.Item(id); it != nil && it.Issue > 0 && !slices.Contains(issues, it.Issue) {
			issues = append(issues, it.Issue)
		}
	}

	if rec != nil && rec.URL != "" {
		st, err := prState(rec.URL)
		if err != nil {
			return nil, false, fmt.Errorf("the feature's pull request %s could not be read (%v): nothing was pushed; run this again", rec.URL, err)
		}
		switch st.State {
		case "MERGED":
			return nil, false, fmt.Errorf("the feature's pull request %s has merged into %s, so nothing was pushed; a further change is a new feature, or a pull request the user opens", rec.URL, st.BaseRefName)
		case "CLOSED":
			return nil, false, fmt.Errorf("the feature's pull request %s is closed on GitHub, so nothing was pushed: the user can reopen it, then run this again; otherwise the user decides how the feature goes on", rec.URL)
		}
		if st.BaseRefName != "" {
			base = st.BaseRefName
		}
		newFork, err := pushItem(root, rec.Branch, rec.HeadSHA, fork, base, samePath(rec.PushedFrom, root), false)
		if err != nil {
			return nil, false, fmt.Errorf("the feature's open pull request: %w", err)
		}
		var closes []int
		for _, id := range delivered {
			if it := f.Item(id); it != nil && it.Issue > 0 && !slices.Contains(rec.Items, id) {
				closes = append(closes, it.Issue)
			}
		}
		for _, n := range o.Closes {
			if !slices.Contains(closes, n) {
				closes = append(closes, n)
			}
		}
		next := *rec
		next.HeadSHA, next.UpdatedAt, next.LeftUncommitted, next.PushedFrom, next.GitHubBase = head, now(), leftFiles, root, base
		next.Items, next.Pushed = delivered, appendNew(rec.Pushed, head)
		if newFork != "" {
			next.Fork = newFork
		}
		if err := state.WriteJSON(filepath.Join(dir, FeaturePRFile), &next); err != nil {
			return nil, false, err
		}
		if err := applyBodyOptions(root, &next, closes, PROptions{Closes: closes, BodyAppend: o.BodyAppend}, f.Repo.Key); err != nil {
			return nil, false, err
		}
		return &next, false, nil
	}

	// A push whose pull request did not open is recorded without a URL, so
	// the next try is leased on what bts pushed.
	lease := ""
	if rec != nil && rec.Branch == cur {
		lease = rec.HeadSHA
	}
	newFork, err := pushItem(root, cur, lease, fork, base, rec != nil && samePath(rec.PushedFrom, root), true)
	if err != nil {
		return nil, false, err
	}
	if newFork != "" {
		fork = newFork
	}
	next := &PRRecord{Schema: Schema, Branch: cur, Base: base, HeadSHA: head, OpenedAt: now(), LeftUncommitted: leftFiles,
		PushedFrom: root, Items: delivered, Fork: fork}
	if rec != nil {
		next.Pushed = rec.Pushed
	}
	next.Pushed = appendNew(next.Pushed, head)
	if err := state.WriteJSON(filepath.Join(dir, FeaturePRFile), next); err != nil {
		return nil, false, err
	}
	open := openPROn(root, cur)
	created := false
	if open != nil {
		next.URL, next.Number = open.URL, open.Number
		if open.Base != "" {
			next.Base = open.Base
		}
	} else {
		body := withOptions(featurePRBody(root, dir, f, plan, delivered, left), PROptions{Closes: mergeCloses(issues, o.Closes), BodyAppend: o.BodyAppend})
		out, err := ghRun(root, body, "pr", "create", "--draft", "--base", base, "--head", cur, "--title", prTitle(f.Ticket, f.Title), "--body-file", "-")
		if err != nil {
			return nil, false, err
		}
		next.URL = lastLine(string(out))
		if out, err := ghRun(root, "", "pr", "view", next.URL, "--json", "number"); err == nil {
			var v struct {
				Number int `json:"number"`
			}
			if json.Unmarshal(out, &v) == nil {
				next.Number = v.Number
			}
		}
		created = true
	}
	if err := state.WriteJSON(filepath.Join(dir, FeaturePRFile), next); err != nil {
		return nil, false, err
	}
	// An open pull request bts adopted takes the closing lines and the text
	// a new one would have had.
	if !created {
		closes := mergeCloses(issues, o.Closes)
		if err := applyBodyOptions(root, next, closes, PROptions{Closes: closes, BodyAppend: o.BodyAppend}, f.Repo.Key); err != nil {
			return nil, false, err
		}
	}
	return next, created, nil
}

// mergeCloses is a followed by what b adds, each issue once.
func mergeCloses(a, b []int) []int {
	out := append([]int(nil), a...)
	for _, n := range b {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// featureUncommitted is uncommittedLeft for the feature's branch: files
// bts does not own refuse unless leave is set, and even then a file the
// feature's commits (fork..HEAD) touch refuses.
func featureUncommitted(root, fork string, leave bool) ([]string, error) {
	files := dirtyFiles(root)
	if len(files) == 0 {
		return nil, nil
	}
	if !leave {
		return nil, fmt.Errorf("uncommitted changes: %s; commit the feature's work before its pull request, or, when none of these are its own (a lockfile a tool rewrote), run bts feature pr again with --leave-uncommitted, which leaves them out of the pull request", listFiles(files))
	}
	out, err := gitCmd(root, "diff", "--name-only", "-z", fork, "HEAD").Output()
	if err != nil {
		return nil, fmt.Errorf("--leave-uncommitted cannot tell which files the feature committed: git diff: %w", err)
	}
	committed := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			committed[f] = true
		}
	}
	var own []string
	for _, f := range files {
		if committed[f] {
			own = append(own, f)
		}
	}
	if len(own) > 0 {
		return nil, fmt.Errorf("uncommitted changes to files the feature committed: %s; --leave-uncommitted leaves only files the feature did not touch, so commit these first", listFiles(own))
	}
	return files, nil
}

// featurePRBody is the feature's draft description: a line naming the
// feature, then a section for each delivered item in plan order, each of
// its done attempts' recipes as an item's pull request describes it (a
// fix-forward after the build), and the items left out.  It names no local
// path: other people read it.
func featurePRBody(root, dir string, f *Feature, plan []PlanItem, delivered, left []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "bts feature %s: %s, as one pull request of %s.\n\n", f.ID, f.Title, plural(len(delivered), "item"))
	for _, p := range plan {
		if !slices.Contains(delivered, p.ID) {
			continue
		}
		fmt.Fprintf(&b, "### %s: %s\n\n", p.ID, p.Title)
		for _, a := range Attempts(dir, f.Item(p.ID)) {
			if !a.Done() || a.Claim == nil {
				continue
			}
			r, err := state.LoadRecipeState(root, a.Claim.RecipeID)
			if err != nil || !SameID(r.Feature, f.ID) || r.FeatureItem != p.ID || r.FeatureAttempt != a.N {
				fmt.Fprintf(&b, "Attempt a%d's recipe %s is not in this worktree, so it is not described here.\n\n", a.N, a.Claim.RecipeID)
				continue
			}
			if a.Claim.Kind == "fix-forward" {
				fmt.Fprintf(&b, "Fix-forward a%d:\n\n", a.N)
			}
			b.WriteString(recipeText(root, r, "item "+p.ID+"'s recipe"))
		}
	}
	if len(left) > 0 {
		fmt.Fprintf(&b, "Not in this pull request: %s.\n\n", strings.Join(left, ", "))
	}
	b.WriteString("Draft opened by bts when the feature's last item completed; not ready for review.\n")
	return b.String()
}
