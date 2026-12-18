package feature

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/orca"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A feature can run on Orca instead of Multica: the user's own Claude
// session, in an Orca terminal, coordinates it, and each item runs as an
// Orca orchestration worker (an interactive Claude Code session) in a
// child worktree of the coordinator's (docs/research/orca-orchestration-
// design.md, Delegate).  bts keeps deciding what is ready and where an
// item starts; Orca keeps the sessions, worktrees and mail.

// OrcaLink is where a feature runs on Orca: the orchestration Run that the
// coordinator's session holds, and one worker per item.
type OrcaLink struct {
	Run string `json:"run,omitempty"`
	// Home is the coordinator's project directory: where the dispatch that
	// made the Run ran.
	Home string `json:"home,omitempty"`
	// Bound is the session bts last bound to the Run: the one whose dispatch
	// made it, or the last that ran an attach or a dispatch that bound it.
	// Orca wakes only the session bound to the Run.
	Bound *OrcaBound           `json:"bound,omitempty"`
	Items map[string]*OrcaItem `json:"items,omitempty"`
}

// OrcaBound is a session bts bound to the feature's Run.
type OrcaBound struct {
	Session string `json:"session"` // Orca's caller: the agent session id, else the terminal handle
	At      string `json:"at"`
}

// OrcaItem is the worker an item runs in, and what the dispatcher decided
// and saw about its branch.
type OrcaItem struct {
	Dispatch  string `json:"dispatch"`
	Task      string `json:"task,omitempty"`
	Workspace string `json:"workspace,omitempty"` // Orca's id of the worker's child worktree
	Starts    int    `json:"starts,omitempty"`    // workers started for the item, a restart included
	// StartAttempts is how many attempts the item had when its latest
	// worker started: until one more appears, that worker has not claimed
	// it yet (bts #147).
	StartAttempts int    `json:"start_attempts,omitempty"`
	At            string `json:"at"`
	// Released is the user's release of this start, when its worker never
	// claimed the item: it holds no slot, and the next dispatch starts a
	// new worker (bts #232).  It names the dispatch it released, so a
	// worker that claims after all keeps the record its own.
	Released *StartRelease `json:"released,omitempty"`
	ItemBranch
}

// StartRelease is a worker start the user released before it claimed.
type StartRelease struct {
	Dispatch string `json:"dispatch"`
	Answer   string `json:"answer"`
	At       string `json:"at"`
}

// OrcaDispatchOptions says how DispatchOrca starts workers.
type OrcaDispatchOptions struct {
	Dir    string // the coordinator's project directory, where the orca CLI runs
	Agent  string // Orca agent id for workers; "" is claude
	Model  string // "" for the person's own settings
	DryRun bool   // decide and report; start nothing, send nothing, save nothing
}

//go:embed orca_worker.md
var orcaWorkerBrief string

var orcaBriefTmpl = template.Must(template.New("orca-worker").Parse(orcaWorkerBrief))

// OrcaBriefFile is the task each item's worker gets, written beside the
// item's attempts.
const OrcaBriefFile = "orca-brief.md"

// writeOrcaBrief renders an item's worker task into the store and returns
// its path.
func writeOrcaBrief(dir string, f *Feature, p PlanItem, base, baseItem string) (string, error) {
	var b bytes.Buffer
	if err := orcaBriefTmpl.Execute(&b, map[string]any{
		"Feature": f.ID, "Item": p.ID, "Title": p.Title, "Type": p.Type, "Express": p.Express,
		"Base": base, "BaseItem": baseItem, "SinglePR": f.SinglePR(),
	}); err != nil {
		return "", err
	}
	idir := filepath.Join(dir, ItemsDir, p.ID)
	if err := os.MkdirAll(idir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(idir, OrcaBriefFile)
	return path, os.WriteFile(path, b.Bytes(), 0644)
}

// orcaWorktreeName names an item's child worktree f-NNN-<item>.  The whole
// feature id would be cut to its first words, and the item id with it: the
// smoke's two items came out f-004-greeting and f-004-greeting-2.
func orcaWorktreeName(f *Feature, item string) string {
	if n := idPrefix.FindString(f.ID); n != "" {
		return n + "-" + item
	}
	return slugOr(f.ID, "feature") + "-" + item
}

// orcaBudget bounds a dispatch: each worker start makes a worktree and
// waits for the agent to take its task.
const orcaBudget = 10 * time.Minute

// DispatchOrca keeps a feature's Orca workers in step with the confirmed
// plan: it records merged pull requests, starts a worker for each ready
// item on the base chooseBase picks (a restarted one for an item whose
// attempt was released), asks a stacked item's worker to restack once the
// item under it reached the base, and says when every item is settled with
// its draft pull request.  Running it again changes nothing already in
// step.  A feature dispatched to Multica is refused.
//
// A feature that delivers as one pull request (bts #322) runs one item at
// a time, in start order, all in one worktree: the first worker starts in
// a new child worktree on the base branch, and each later one in the
// worktree of the feature's newest claim.  Nothing is stacked or
// restacked, and the workers' brief has the last item open the feature's
// pull request.
func DispatchOrca(dir string, o OrcaDispatchOptions) ([]Action, error) {
	if o.Agent == "" {
		o.Agent = "claude"
	}
	ctx, cancel := context.WithTimeout(context.Background(), orcaBudget)
	defer cancel()
	prs := readPRStates(dir)
	afterMerged := readAfterMerges(dir)
	var actions []Action
	_, err := MutateWait(dir, "dispatch", multicaLockWait, func(f *Feature) (string, error) {
		changed := false
		summary := func() string {
			var what []string
			for _, a := range actions {
				if !a.Note {
					what = append(what, strings.TrimSpace(a.Item+" "+a.What))
				}
			}
			return strings.Join(what, "; ")
		}
		fail := func(err error) (string, error) {
			if changed {
				return summary(), saveAnd(err)
			}
			return "", err
		}

		if f.Multica != nil && len(f.Multica.Items) > 0 {
			return "", fmt.Errorf("feature %s runs on Multica (%d items dispatched there); a feature runs on one backend", f.ID, len(f.Multica.Items))
		}
		if f.Closed != nil {
			return "", fmt.Errorf("feature %s is %s", f.ID, f.Closed.Kind)
		}
		snap, err := ReadConfirmed(dir, f)
		if err != nil {
			return "", err
		}
		if snap == nil {
			return "", fmt.Errorf("feature %s is not confirmed", f.ID)
		}
		if f.Orca == nil {
			f.Orca = &OrcaLink{}
		}
		if f.Orca.Items == nil {
			f.Orca.Items = map[string]*OrcaItem{}
		}
		link := f.Orca
		// Another feature's merges first, so what waited for them starts
		// now (bts #158).
		after, did := recordAfterMerges(f, afterMerged)
		actions = append(actions, after...)
		changed = changed || did
		ready, s, err := Next(dir, f)
		if err != nil {
			return fail(err)
		}
		isReady := map[string]bool{}
		for _, r := range ready {
			isReady[r.ID] = true
		}
		actions = append(actions, afterWaitActions(s, snap.Plan)...)

		// An item whose worker was started by hand has a pull request but no
		// worker bts started: it is linked here, so its merge is recorded and
		// its dependents leave its branch once it merged.
		adopted := adoptOpened(dir, f)
		for _, id := range adopted {
			oi := link.Items[id]
			what := "adopted: its pull request is on " + oi.Base
			if oi.BaseItem != "" {
				what += " (stacked on " + oi.BaseItem + ")"
			}
			actions = append(actions, Action{Item: id, What: what + "; bts started no worker for it, so it can message none"})
		}
		changed = changed || len(adopted) > 0

		// Merges first, so a merge seen now frees what waited for it.
		merged, did := recordMerges(dir, f, prs, func(string) string { return "" })
		actions = append(actions, merged...)
		changed = changed || did

		repo := ""
		if !o.DryRun {
			repo = orcaRepo(o.Dir, f)
		}
		// Before its first worker-start or send, this session must hold
		// the feature's Run: Orca wakes only the session bound to it, and
		// a new, resumed or other session holds none (#36).  The session
		// whose start makes the Run holds it already.
		bindChecked := false
		ensureBound := func() error {
			if bindChecked || link.Run == "" {
				return nil
			}
			bindChecked = true
			bound, _, err := bindOrcaRun(ctx, o.Dir, f.ID, link.Run, false)
			if err != nil {
				return err
			}
			if bound {
				link.Bound = &OrcaBound{Session: orca.Caller(), At: now()}
				changed = true
				actions = append(actions, Action{What: "bound this session to Orca run " + link.Run})
			}
			return nil
		}
		start := func(p PlanItem, attempts int, base, baseItem, verb string) error {
			what := verb + " on " + base
			if baseItem != "" {
				what += " (stacked on " + baseItem + ")"
			}
			// A one-pull-request feature's later items start in the
			// worktree that holds the earlier ones' work.
			shared := ""
			if f.SinglePR() {
				shared = singlePRWorktree(dir, f)
				if shared != "" {
					what = verb + " in " + shared + ", on the feature's branch"
				}
			}
			if o.DryRun {
				actions = append(actions, Action{Item: p.ID, What: "would be " + what})
				return nil
			}
			if err := ensureBound(); err != nil {
				return err
			}
			brief, err := writeOrcaBrief(dir, f, p, base, baseItem)
			if err != nil {
				return err
			}
			spec := orca.WorkerSpec{
				SpecFile: brief, Title: fmt.Sprintf("%s %s: %s", f.ID, p.ID, p.Title),
				Name: orcaWorktreeName(f, p.ID), Base: base, Agent: o.Agent, Model: o.Model, Run: link.Run,
				Repo: repo,
			}
			if shared != "" {
				spec.Worktree = "path:" + shared
			}
			w, err := orca.WorkerStart(ctx, o.Dir, spec)
			if err != nil {
				if repo == "" && strings.Contains(err.Error(), "--repo") {
					err = fmt.Errorf("%w (run the dispatch from inside a checkout of %s, which bts names to Orca as the worker's repository)", err, f.Repo.Key)
				}
				return fmt.Errorf("start the worker for %s: %w", p.ID, err)
			}
			if link.Run == "" {
				// The start made the Run and bound it to this session.
				link.Run, link.Home, bindChecked = w.Run, orcaHome(o.Dir), true
				link.Bound = &OrcaBound{Session: orca.Caller(), At: now()}
			}
			prev := link.Items[p.ID]
			oi := &OrcaItem{Dispatch: w.Dispatch, Task: w.Task, Workspace: w.Workspace, At: now(), Starts: 1,
				StartAttempts: attempts, ItemBranch: ItemBranch{Base: base, BaseItem: baseItem}}
			if prev != nil {
				oi.Starts = prev.Starts + 1
				oi.Merged = prev.Merged
				// A restart on the base branch once the item it was stacked
				// on reached it keeps the stacked record, as Multica's does:
				// if Orca gives it the old worktree, restack still runs
				// there and feature pr still checks for that item's
				// commits from before its merge (bts #214).  The worker
				// starts on the base, so it is not asked to restack: an old
				// worktree is still caught by feature pr's check.
				if baseItem == "" && prev.BaseItem != "" && reachedBase(f, prev.BaseItem) {
					oi.ItemBranch = prev.ItemBranch
					oi.RestackFor = prev.BaseItem
				}
			}
			link.Items[p.ID] = oi
			changed = true
			what = verb + " worker " + w.Dispatch + " " + strings.TrimPrefix(what, verb+" ")
			if w.State != "" && w.State != "ready" {
				what += " (state " + w.State + ")"
			}
			actions = append(actions, Action{Item: p.ID, What: what})
			if w.Next != "" {
				actions = append(actions, Action{Item: p.ID, What: "Orca: " + w.Next, Note: true})
			}
			return nil
		}

		for _, p := range snap.Plan {
			is := s.item(p.ID)
			if is == nil || is.Removed {
				continue
			}
			if oi := link.Items[p.ID]; (is.State == StateSkipped || is.State == StateDeferred) && oi != nil && oi.Dispatch != "" {
				actions = append(actions, Action{Item: p.ID, Note: true,
					What: fmt.Sprintf("%s by the user; its worker %s is left for the user to close", is.State, oi.Dispatch)})
			}
		}
		// The ready items start by stage, then plan order, at most
		// max_active in flight (bts #147); a restart not claimed yet is not
		// made again.
		for _, c := range orcaStarts(dir, f, s, snap.Plan, isReady) {
			switch {
			case c.note != "":
				actions = append(actions, Action{Item: c.p.ID, What: c.note, Note: true})
			case c.wait != "":
				actions = append(actions, Action{Item: c.p.ID, What: "waits: " + c.wait, Note: true})
			case c.queued != "":
				actions = append(actions, Action{Item: c.p.ID, What: c.queued, Note: true})
			default:
				if err := start(c.p, s.item(c.p.ID).Attempts, c.base, c.baseItem, c.verb); err != nil {
					return fail(err)
				}
			}
		}

		// A stacked item whose item underneath reached the base branch is
		// asked, through its worker, to restack onto it.
		for _, id := range sortedKeys(link.Items) {
			oi := link.Items[id]
			if oi.BaseItem == "" || oi.Merged != nil || oi.RestackFor == oi.BaseItem {
				continue
			}
			// A released start's worker was stopped: the new one starts on
			// the base, and asking the old one would fail (bts #232).  One
			// that claimed after all is asked as any other.
			if is := s.item(id); is != nil && startReleased(oi, is) {
				continue
			}
			under := link.Items[oi.BaseItem]
			it := f.Item(id)
			if under == nil || under.Merged == nil || it == nil {
				continue
			}
			if !hasStackToMove(dir, f, it) {
				continue
			}
			if !reachedBase(f, oi.BaseItem) {
				actions = append(actions, Action{Item: id, Note: true,
					What: fmt.Sprintf("restack waits: %s merged into %s, not %s", oi.BaseItem, under.Merged.Into, f.BaseBranch)})
				continue
			}
			if oi.Dispatch == "" {
				actions = append(actions, Action{Item: id, Note: true,
					What: fmt.Sprintf("%s merged: restack this item onto %s with bts feature restack %s %s in its worktree; bts started no worker for it to ask", oi.BaseItem, f.BaseBranch, f.ID, id)})
				continue
			}
			if o.DryRun {
				actions = append(actions, Action{Item: id, What: "would be asked to restack onto " + f.BaseBranch})
				continue
			}
			body := fmt.Sprintf("%s merged (%s). Restack this item onto %s: in this worktree, `bts feature restack %s %s`, then rerun the recipe's tests and report worker_done with them.",
				oi.BaseItem, short(under.Merged.SHA), f.BaseBranch, f.ID, id)
			if err := ensureBound(); err != nil {
				return fail(err)
			}
			if err := orca.Send(ctx, o.Dir, oi.Dispatch, "restack "+id, body); err != nil {
				return fail(fmt.Errorf("ask %s to restack: %w", id, err))
			}
			oi.RestackFor = oi.BaseItem
			changed = true
			actions = append(actions, Action{Item: id, What: "asked to restack onto " + f.BaseBranch})
		}

		// Every item settled, each done one with its draft pull request:
		// the feature is ready for the user's review.
		allPRs := true
		if f.SinglePR() {
			// One pull request: the feature's, opened by the last item's
			// worker (its brief says so), else by hand in its worktree.
			if s.State == FeatureReady {
				if rec := readFeaturePR(dir); rec == nil || rec.URL == "" {
					where := ""
					if wt := singlePRWorktree(dir, f); wt != "" {
						where = " in " + wt
					}
					actions = append(actions, Action{Note: true,
						What: fmt.Sprintf("every item is settled without the feature's pull request: run bts feature pr %s%s, or ask the last item's worker to", f.ID, where)})
				} else if rd, ok := prs[firstDelivered(rec)]; ok && rd.URL == rec.URL && rd.Err == nil && rd.State != nil && rd.State.State == "CLOSED" {
					actions = append(actions, Action{Note: true,
						What: fmt.Sprintf("the feature's pull request %s was closed without merging: reopen it, or settle the feature with the user", rec.URL)})
				} else {
					actions = append(actions, Action{Note: true, What: "every item is settled with the feature's draft pull request " + rec.URL + ": the feature is ready for the user's review"})
				}
			}
			allPRs = false // said above
		}
		for _, is := range s.Items {
			if is.State != StateDone || f.SinglePR() {
				continue
			}
			pr, _ := itemPR(dir, f.Item(is.ID))
			if pr == nil {
				allPRs = false
				actions = append(actions, Action{Item: is.ID, Note: true,
					What: fmt.Sprintf("done without a draft pull request: ask its worker to run bts feature pr %s %s", f.ID, is.ID)})
				continue
			}
			if rd, ok := prs[is.ID]; ok && rd.URL == pr.URL && rd.Err == nil && rd.State != nil && rd.State.State == "CLOSED" {
				allPRs = false
				actions = append(actions, Action{Item: is.ID, Note: true,
					What: fmt.Sprintf("its pull request %s was closed without merging: reopen it, or settle the item with the user", pr.URL)})
			}
		}
		if s.State == FeatureReady && allPRs {
			actions = append(actions, Action{Note: true, What: "every item is settled with its draft pull request: the feature is ready for the user's review"})
		}

		if o.DryRun {
			return "", ErrNoChange
		}
		detail := summary()
		if !changed && detail == "" {
			return "", ErrNoChange
		}
		return detail, nil
	})
	return actions, err
}

// singlePRWorktree is the worktree a one-pull-request feature's items are
// worked in: that of its newest claim, or "" before any.
func singlePRWorktree(dir string, f *Feature) string {
	wt, at := "", ""
	for i := range f.Items {
		for _, a := range Attempts(dir, &f.Items[i]) {
			if a.Claim != nil && a.Claim.Worktree != "" && a.Claim.ClaimedAt >= at {
				wt, at = a.Claim.Worktree, a.Claim.ClaimedAt
			}
		}
	}
	return wt
}

// firstDelivered is the first item a feature's pull request delivers,
// under which readPRStates keys its state, or "".
func firstDelivered(rec *PRRecord) string {
	if rec == nil || len(rec.Items) == 0 {
		return ""
	}
	return rec.Items[0]
}

// orcaHome is the coordinator's home: the bts project that holds dir, or
// dir itself outside one (a bot's chat in a folder workspace).
func orcaHome(dir string) string {
	if root, err := state.FindRoot(dir); err == nil {
		return root
	}
	return dir
}

// orcaRepo is the Orca repo selector for the worker's new worktree: the
// checkout the dispatch runs in, when it is the feature's repository (by
// its key, or by its local key for a feature created before it had an
// origin).
// Orca needs it only from a folder workspace (orca.WorkerSpec.Repo).
func orcaRepo(dir string, f *Feature) string {
	if r, err := RepoAt(dir); err != nil || !r.Matches(f.Repo.Key) {
		return ""
	}
	return orca.RepoSelector(dir)
}

// adoptOpened links each item that has a pull request but no backend link
// (its worker was started by hand, not by a dispatch) as an Orca item with
// no dispatch: its base is the pull request's base, stacked on the item
// whose pull request's branch that is.  It returns the items it linked.
// Linked, the item's merge is recorded like any other, and chooseBase stops
// stacking its dependents on its branch once it reached the base.
func adoptOpened(dir string, f *Feature) []string {
	if f.Multica != nil && len(f.Multica.Items) > 0 {
		return nil
	}
	var adopted []string
	for i := range f.Items {
		it := &f.Items[i]
		if branchOf(f, it.ID) != nil {
			continue
		}
		pr, _ := itemPR(dir, it)
		if pr == nil {
			continue
		}
		oi := &OrcaItem{At: now(), ItemBranch: ItemBranch{Base: pr.Base}}
		if oi.Base == "" {
			oi.Base = f.BaseBranch
		}
		if oi.Base != f.BaseBranch {
			for j := range f.Items {
				o := &f.Items[j]
				if o.ID == it.ID {
					continue
				}
				if op, _ := itemPR(dir, o); op != nil && op.Branch == oi.Base {
					oi.BaseItem = o.ID
					break
				}
			}
		}
		if f.Orca == nil {
			f.Orca = &OrcaLink{}
		}
		if f.Orca.Items == nil {
			f.Orca.Items = map[string]*OrcaItem{}
		}
		f.Orca.Items[it.ID] = oi
		adopted = append(adopted, it.ID)
	}
	return adopted
}

// recordMerges records each dispatched item's pull request that the read
// before the lock saw merged, and reports what it recorded.  key names the
// item on the backend, for the action.
func recordMerges(dir string, f *Feature, prs map[string]prRead, key func(id string) string) ([]Action, bool) {
	var actions []Action
	changed := false
	for _, id := range branchIDs(f) {
		b := branchOf(f, id)
		it := f.Item(id)
		if it == nil || b.Merged != nil {
			continue
		}
		pr, _ := itemPR(dir, it)
		// A follow-up's record holds the merge of the pull request it
		// follows: that is the item's merge (bts #305).
		if m := pr.priorMerge(); m != nil {
			b.Merged = m
			changed = true
			actions = append(actions, Action{Item: id, Issue: key(id), What: "merged " + short(m.SHA) + " (its pull request " + pr.URL + " is a follow-up)"})
			continue
		}
		rd, ok := prs[id]
		if pr == nil || !ok || rd.URL != pr.URL {
			continue // opened since the read: the next dispatch reads it
		}
		if rd.Err != nil {
			actions = append(actions, Action{Item: id, Issue: key(id), What: "could not read its pull request's state: " + rd.Err.Error(), Note: true})
			continue
		}
		if rd.State.State != "MERGED" {
			continue
		}
		ps := rd.State
		b.Merged = &MergeRecord{SHA: ps.MergeCommit.OID, At: ps.MergedAt, Into: ps.BaseRefName}
		changed = true
		what := "merged " + short(ps.MergeCommit.OID)
		if ps.BaseRefName != "" && ps.BaseRefName != f.BaseBranch {
			what += " into " + ps.BaseRefName
		}
		actions = append(actions, Action{Item: id, Issue: key(id), What: what})
	}
	return actions, changed
}
