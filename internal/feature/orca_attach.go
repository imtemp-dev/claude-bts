package feature

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// A feature's Run is bound to one Claude session: Orca wakes only that
// session when a worker asks or reports.  A session that is new, resumed
// or in another terminal is a new caller with no Run bound, so the
// coordinator would never hear from the workers (#36).  `bts feature
// attach` binds the Run to this session again, and dispatch binds it
// before it starts or messages a worker.

// ErrOutsideOrca refuses a command that needs the session Orca wakes.
var ErrOutsideOrca = errors.New("run this from a Claude session Orca runs (an Orca terminal or a bot's chat): Orca wakes only the session " +
	"bound to the feature's run when its workers ask or finish, so a session outside Orca would never hear from them")

// AttachOrcaOptions says where AttachOrca runs.
type AttachOrcaOptions struct {
	Dir    string // the session's project directory, where the orca CLI runs
	Switch bool   // bind even when this session coordinates another Run: the user's word
}

// AttachReport is what AttachOrca found and did.
type AttachReport struct {
	Feature     string
	Run         string
	Bound       bool       // this attach bound the session; false when it already held the Run
	Left        string     // with Switch: the Run this session held before, now with no coordinator
	LeftFeature string     // the feature whose Run Left is, if the store has one
	Earlier     *OrcaBound // another session bound to the Run less than an hour ago
	RunSummary
	ReadErr error // the Run's mail or workers could not be read
}

// RunSummary is what the Run's mail and workers say, read-only.
type RunSummary struct {
	// Unhandled counts the coordinator's mail no one has read, by type.
	Unhandled map[string]int `json:"unhandled"`
	// Expected counts the unhandled "Worker stopped without reporting"
	// escalations for a worker that waits on its question: Orca sends one
	// when the coordinator stops to ask the user, and it is no failure.
	Expected int            `json:"expected_escalations,omitempty"`
	Workers  []ItemWorker   `json:"workers"`
	Missed   []MissedAnswer `json:"missed"`
}

// ItemWorker is an item's newest worker in the Run.
type ItemWorker struct {
	Item     string `json:"item"`
	Dispatch string `json:"dispatch"`
	// Started is the worker dispatch started, when Dispatch is a follow-up
	// of it: `send` to a finished worker starts a follow-up Task on the
	// same agent terminal.
	Started string          `json:"follow_up_of,omitempty"`
	Row     *orca.WorkerRow `json:"worker,omitempty"` // nil when Orca does not list it
	// Released says the user released this worker's start before it
	// claimed the item: the next dispatch starts a new one (bts #232).
	Released bool `json:"start_released,omitempty"`
}

// MissedAnswer is an item whose worker reported before its answer reached
// it: Orca refused the reply (dispatch_inactive), or took it and could not
// deliver it ("Mail did not reach the finished worker").  Only a `send`
// with the answer in its body reaches that worker (an Orca gap,
// stablyai/orca#60583).
type MissedAnswer struct {
	Item     string `json:"item"`
	Dispatch string `json:"dispatch"`
	Question string `json:"question,omitempty"` // a preview of its question, when bts saw it
}

const (
	// attachBudget bounds the Orca calls of an attach: a bind and two reads.
	attachBudget = time.Minute
	// mailLimit is how much of the Run's mail an attach reads, newest first.
	mailLimit = 500
	// recentBind is how long a bind by another session may mean that
	// session still runs.
	recentBind = time.Hour

	subjectNotReached = "Mail did not reach the finished worker"
	subjectStopped    = "Worker stopped without reporting"
	subjectAnswer     = "Re: Question"
)

// AttachOrca makes this session the coordinator of the feature's Orca Run
// again: a session that is new, resumed or in another terminal is not the
// one Orca wakes.  It binds the Run unless the session holds it already,
// records the bind, and reports, read-only, the coordinator's unhandled
// mail, each item's worker, and each worker that missed its answer.  It
// never takes mail: the agent's own `check` does.
func AttachOrca(dir string, o AttachOrcaOptions) (*AttachReport, error) {
	f, err := Load(dir)
	if err != nil {
		return nil, err
	}
	switch {
	case f.Closed != nil:
		return nil, fmt.Errorf("feature %s is %s: it has no workers to coordinate", f.ID, f.Closed.Kind)
	case f.Multica != nil && len(f.Multica.Items) > 0:
		return nil, fmt.Errorf("feature %s runs on Multica: its manager agent coordinates it there, not an Orca session", f.ID)
	case f.Orca == nil || f.Orca.Run == "":
		return nil, fmt.Errorf("feature %s has no Orca run: it was never dispatched with --via orca (/bts-feature-orca § Before the first dispatch)", f.ID)
	case !orca.InOrca():
		return nil, ErrOutsideOrca
	}
	ctx, cancel := context.WithTimeout(context.Background(), attachBudget)
	defer cancel()
	run := f.Orca.Run
	rep := &AttachReport{Feature: f.ID, Run: run}
	bound, left, err := bindOrcaRun(ctx, o.Dir, f.ID, run, o.Switch)
	if err != nil {
		return nil, err
	}
	if bound {
		caller := orca.Caller()
		if b := f.Orca.Bound; b != nil && b.Session != caller && bornWithin(b.At, recentBind) {
			rep.Earlier = b
		}
		rep.Bound, rep.Left = true, left
		if left != "" {
			rep.LeftFeature = featureOfRun(left)
		}
		if _, err := Mutate(dir, "attach", func(g *Feature) (string, error) {
			if g.Orca == nil {
				g.Orca = &OrcaLink{}
			}
			g.Orca.Bound = &OrcaBound{Session: caller, At: now()}
			detail := "bound session " + caller + " to Orca run " + run
			if left != "" {
				detail += "; it left run " + left
			}
			return detail, nil
		}); err != nil {
			return nil, fmt.Errorf("bound this session to Orca run %s, but could not record it: %w", run, err)
		}
	}
	mail, merr := orca.RunMail(ctx, o.Dir, run, mailLimit)
	workers, werr := orca.RunWorkers(ctx, o.Dir, run)
	if err := errors.Join(merr, werr); err != nil {
		rep.ReadErr = err
		return rep, nil
	}
	rep.RunSummary = summarize(f, run, mail, workers)
	return rep, nil
}

// bindOrcaRun makes run the Run this session coordinates, unless it does
// already.  A session that holds another Run is refused unless switchRuns:
// run-use keeps only the Run it names, so that Run's workers would wake no
// one.  It returns whether it bound the session, and the Run it left.
func bindOrcaRun(ctx context.Context, dir, fid, run string, switchRuns bool) (bound bool, left string, err error) {
	cur, err := orca.RunCurrent(ctx, dir)
	if err != nil {
		return false, "", explainOrca(err, fid, run)
	}
	if cur == run {
		return false, "", nil
	}
	if cur != "" && !switchRuns {
		who := "Orca run " + cur
		if g := featureOfRun(cur); g != "" {
			who += " (feature " + g + ")"
		}
		return false, "", fmt.Errorf("this session coordinates %s, not %s's run %s: binding it would leave %s's workers waking no one. "+
			"Open another Orca session in this worktree for %s, or, on the user's word, run `bts feature attach %s --switch` to move this session to %s",
			who, fid, run, cur, fid, fid, run)
	}
	if err := orca.RunUse(ctx, dir, run); err != nil {
		return false, "", explainOrca(err, fid, run)
	}
	return true, cur, nil
}

// explainOrca adds bts's reading to Orca's refusal, which keeps its code
// and message.
func explainOrca(err error, fid, run string) error {
	var oe *orca.Error
	if !errors.As(err, &oe) {
		return fmt.Errorf("could not reach Orca: %w", err)
	}
	switch {
	case strings.HasPrefix(oe.Code, "worker_cannot"):
		return fmt.Errorf("%w: a worker cannot coordinate: open a session in the coordinator's worktree", err)
	case oe.Code == "run_not_found":
		return fmt.Errorf("%w: Orca no longer has run %s, so its workers are gone too: release the items' attempts with the user "+
			"(bts feature item release) and dispatch again", err, run)
	case oe.Code == "runtime_unavailable" || oe.Code == "runtime_timeout":
		return fmt.Errorf("%w: run bts feature attach %s again once Orca answers; it reads which run this session holds first, so it never binds twice", err, fid)
	}
	return err
}

// featureOfRun names the feature in the store whose Run is run, or "".
func featureOfRun(run string) string {
	dirs, _ := All()
	for _, d := range dirs {
		if g, err := Load(d); err == nil && g.Orca != nil && g.Orca.Run == run {
			return g.ID
		}
	}
	return ""
}

// bornWithin reports whether the RFC 3339 time at is less than d ago.
func bornWithin(at string, d time.Duration) bool {
	t, err := time.Parse(time.RFC3339, at)
	return err == nil && time.Since(t) < d
}

// isOrcaNotice reports whether a Re: Question message is Orca's notice
// that the coordinator stopped or that no one coordinates the Run, not an
// answer (the worker brief's § Answers).
func isOrcaNotice(body string) bool {
	return strings.HasPrefix(body, "Your coordinator stopped without answering") || strings.HasPrefix(body, "No one coordinates Run")
}

// summarize reads run's mail and workers, each newest first.
// releasedStart says the user released the item's latest worker start and
// that worker has not claimed the item since (bts #232).
func releasedStart(f *Feature, it Item, oi *OrcaItem) bool {
	if oi.Released == nil || oi.Released.Dispatch != oi.Dispatch {
		return false
	}
	dir, err := Find(f.ID)
	if err != nil {
		return true
	}
	return len(Attempts(dir, &it)) <= oi.StartAttempts
}

func summarize(f *Feature, run string, mail []orca.Mail, workers []orca.WorkerRow) RunSummary {
	var rep RunSummary
	coord := "run:" + run
	row := map[string]int{}
	for i, w := range workers {
		row[w.Dispatch] = i
	}
	// open[d] is the newest question worker d asked that no answer
	// followed.  Orca's notice is no answer, and a reply Orca refused
	// (dispatch_inactive) leaves no mail at all.
	open := map[string]orca.Mail{}
	seen := map[string]bool{} // d's newest question or answer was met
	notReached := map[string]bool{}
	for _, m := range mail { // newest first
		switch {
		case m.From == coord && strings.HasPrefix(m.To, "dispatch:") && m.Subject == subjectAnswer && !isOrcaNotice(m.Body):
			seen[strings.TrimPrefix(m.To, "dispatch:")] = true
		case m.To == coord && m.Type == "question" && m.Dispatch != "":
			if !seen[m.Dispatch] {
				open[m.Dispatch] = m
			}
			seen[m.Dispatch] = true
		case m.To == coord && m.Type == "escalation" && m.Subject == subjectNotReached && m.Dispatch != "":
			notReached[m.Dispatch] = true
		}
	}
	settled := func(d string) bool {
		i, ok := row[d]
		return ok && workers[i].Settled()
	}

	rep.Unhandled = map[string]int{}
	for _, m := range mail {
		if m.To != coord || m.Handled {
			continue
		}
		rep.Unhandled[m.Type]++
		if m.Type == "escalation" && m.Subject == subjectStopped {
			if _, waits := open[m.Dispatch]; waits && !settled(m.Dispatch) {
				rep.Expected++
			}
		}
	}

	for _, it := range f.Items {
		oi := f.Orca.Items[it.ID]
		if oi == nil || oi.Dispatch == "" {
			continue // not started, or adopted: no worker bts started
		}
		iw := ItemWorker{Item: it.ID, Dispatch: oi.Dispatch, Released: releasedStart(f, it, oi)}
		if i, ok := row[oi.Dispatch]; ok {
			latest := i
			if term := workers[i].Terminal; term != "" {
				for j := 0; j < i; j++ {
					if workers[j].Terminal == term {
						latest = j
						break
					}
				}
			}
			w := workers[latest]
			iw.Row = &w
			if latest != i {
				iw.Dispatch, iw.Started = w.Dispatch, oi.Dispatch
			}
		}
		rep.Workers = append(rep.Workers, iw)

		d := iw.Dispatch
		q, unanswered := open[d]
		if !iw.Released && (notReached[d] || (unanswered && settled(d))) {
			ma := MissedAnswer{Item: it.ID, Dispatch: d}
			if unanswered {
				ma.Question = q.Body
			}
			rep.Missed = append(rep.Missed, ma)
		}
	}
	return rep
}

// Lines is the report as the command prints it.
func (r *AttachReport) Lines() []string {
	how := "already bound"
	if r.Bound {
		how = "bound now"
	}
	lines := []string{fmt.Sprintf("%s: this session is the coordinator of Orca run %s (%s)", r.Feature, r.Run, how)}
	if r.Left != "" {
		left := r.Left
		if r.LeftFeature != "" {
			left += " (" + r.LeftFeature + ")"
		}
		lines = append(lines, "  It left run "+left+", which now has no coordinator: tell the user.")
	}
	if r.Earlier != nil {
		lines = append(lines, fmt.Sprintf("  Session %s was bound to this run at %s: if it still runs, Orca no longer wakes it; tell the user.", r.Earlier.Session, r.Earlier.At))
	}
	if r.ReadErr != nil {
		return append(lines, "Could not read the run's mail and workers: "+r.ReadErr.Error())
	}
	for _, w := range r.workerLines() {
		lines = append(lines, "  "+w)
	}
	total, kinds := r.mailCount()
	if total == 0 {
		lines = append(lines, "No unhandled coordinator mail.")
	} else {
		lines = append(lines, fmt.Sprintf("Unhandled coordinator mail: %d (%s).", total, kinds))
	}
	if e := r.expectedLine(); e != "" {
		lines = append(lines, "  "+e+"; leave it.")
	}
	if total > 0 {
		lines = append(lines, "Run `orca orchestration check` now and handle the batch as /bts-feature-orca § When Orca wakes you says.")
	}
	return append(lines, r.missedLines()...)
}

// workerLines says each item's worker: its liveness and outcome.
func (s RunSummary) workerLines() []string {
	var lines []string
	for _, w := range s.Workers {
		name := w.Item + " worker " + w.Dispatch
		if w.Released {
			name += " (start released)"
		}
		if w.Started != "" {
			name += " (follow-up of " + w.Started + ")"
		}
		if w.Row == nil {
			lines = append(lines, name+": not in Orca's list")
			continue
		}
		state := w.Row.State
		if w.Row.Outcome != "" {
			state = w.Row.Outcome
		}
		lines = append(lines, fmt.Sprintf("%s: %s, %s", name, orDash(w.Row.Liveness), orDash(state)))
	}
	return lines
}

// mailCount is the unhandled coordinator mail's total and its count by
// type ("question 1, worker_done 1").
func (s RunSummary) mailCount() (int, string) {
	total := 0
	var kinds []string
	for _, k := range sortedKeys(s.Unhandled) {
		total += s.Unhandled[k]
		kinds = append(kinds, fmt.Sprintf("%s %d", k, s.Unhandled[k]))
	}
	return total, strings.Join(kinds, ", ")
}

// expectedLine says which escalations are a waiting worker's, or "".
func (s RunSummary) expectedLine() string {
	switch {
	case s.Expected == 1:
		return fmt.Sprintf("1 is a %q escalation for a worker waiting on its question: expected while the user decides", subjectStopped)
	case s.Expected > 1:
		return fmt.Sprintf("%d are %q escalations for workers waiting on their questions: expected while the user decides", s.Expected, subjectStopped)
	}
	return ""
}

// missedLines names each worker that missed its answer, with the step
// that reaches it.
func (s RunSummary) missedLines() []string {
	var lines []string
	for _, m := range s.Missed {
		what := m.Item + "'s worker reported before an answer reached it"
		if m.Question != "" {
			what += " (its question: " + oneLine(m.Question) + ")"
		}
		lines = append(lines, what+": send the user's answer in the body of orca orchestration send --to dispatch:"+m.Dispatch+" (/bts-feature-orca § When Orca wakes you)")
	}
	return lines
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// oneLine is s on one line, cut to 120 characters.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:119]) + "…"
	}
	return s
}
