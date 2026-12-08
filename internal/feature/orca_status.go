package feature

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// How this session stands to a feature's Orca run, as ReadOrcaRun reads it.
const (
	SessionBound    = "bound"        // Orca wakes this session with the run's mail
	SessionNotBound = "not_bound"    // it holds no run: bts feature attach binds it
	SessionOtherRun = "other_run"    // it coordinates another run
	SessionOutside  = "outside_orca" // it is no session Orca runs
)

// StatusBudget bounds what `bts feature status` asks Orca.
const StatusBudget = 10 * time.Second

// OrcaRunView is a feature's Orca run as this session reads it, read-only:
// whether the session holds it, the coordinator's unhandled mail, each
// item's newest worker, and each worker that missed its answer.
type OrcaRunView struct {
	Run            string `json:"run"`
	Session        string `json:"session"`
	Current        string `json:"current,omitempty"`         // with other_run: the run this session holds
	CurrentFeature string `json:"current_feature,omitempty"` // and its feature, if the store has one
	RunSummary
	Err string `json:"error,omitempty"` // Orca could not be reached
}

// ReadOrcaRun reads the feature's Orca run from dir, the session's project
// directory.  It binds nothing and takes no mail.  It returns nil for a
// feature with no Orca run, and for a closed one, which has no workers to
// coordinate (bts feature attach refuses it too).
func ReadOrcaRun(f *Feature, dir string) *OrcaRunView {
	if f == nil || f.Closed != nil || f.Orca == nil || f.Orca.Run == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), StatusBudget)
	defer cancel()
	run := f.Orca.Run
	v := &OrcaRunView{Run: run, Session: SessionOutside}
	if orca.InOrca() {
		cur, err := orca.RunCurrent(ctx, dir)
		if err != nil {
			v.Err = "could not reach Orca: " + oneLine(err.Error())
			return v
		}
		switch cur {
		case "":
			v.Session = SessionNotBound
		case run:
			v.Session = SessionBound
		default:
			v.Session, v.Current, v.CurrentFeature = SessionOtherRun, cur, featureOfRun(cur)
		}
	}
	mail, merr := orca.RunMail(ctx, dir, run, mailLimit)
	workers, werr := orca.RunWorkers(ctx, dir, run)
	if err := errors.Join(merr, werr); err != nil {
		v.Err = "could not reach Orca: " + oneLine(err.Error())
		return v
	}
	v.RunSummary = summarize(f, run, mail, workers)
	return v
}

// StatusLines is the Orca block of `bts feature status`.
func (v *OrcaRunView) StatusLines(f *Feature) []string {
	if v.Err != "" {
		return []string{fmt.Sprintf("  Orca: run %s (%s)", v.Run, v.Err)}
	}
	head := "  Orca: run " + v.Run
	if f.Orca != nil && f.Orca.Home != "" {
		head += ", coordinated from " + f.Orca.Home
	}
	lines := []string{head}
	switch v.Session {
	case SessionBound:
		lines = append(lines, "    this session: bound")
	case SessionNotBound:
		lines = append(lines, "    this session: not bound: run bts feature attach "+f.ID)
	case SessionOtherRun:
		other := v.Current
		if v.CurrentFeature != "" {
			other += " (" + v.CurrentFeature + ")"
		}
		lines = append(lines, "    this session: coordinates run "+other+", not this one: see bts feature attach "+f.ID)
	default:
		lines = append(lines, "    this session: outside Orca")
	}
	if total, kinds := v.mailCount(); total == 0 {
		lines = append(lines, "    coordinator mail: nothing unhandled")
	} else {
		lines = append(lines, fmt.Sprintf("    coordinator mail: %d unhandled (%s)", total, kinds))
	}
	if e := v.expectedLine(); e != "" {
		lines = append(lines, "      "+e)
	}
	for _, l := range v.workerLines() {
		lines = append(lines, "    "+l)
	}
	for _, l := range v.missedLines() {
		lines = append(lines, "    "+l)
	}
	return lines
}

// Coordinated is an open feature whose Orca run is coordinated from a
// worktree.
type Coordinated struct {
	ID  string
	Run string
}

// CoordinatedFrom lists the open features whose Orca run is coordinated
// from root (their orca.home) and that still have an item to settle.  It
// reads the store only, never Orca.
func CoordinatedFrom(root string) []Coordinated {
	dirs, _ := All()
	var out []Coordinated
	for _, d := range dirs {
		f, err := Load(d)
		if err != nil || f.Closed != nil || f.Orca == nil || f.Orca.Run == "" || f.Orca.Home == "" || !samePath(f.Orca.Home, root) {
			continue
		}
		s, err := Derive(d, f)
		if err != nil {
			continue
		}
		for _, it := range s.Items {
			if it.InConfirmed && it.State != StateDone && it.State != StateSkipped && it.State != StateDeferred {
				out = append(out, Coordinated{ID: f.ID, Run: f.Orca.Run})
				break
			}
		}
	}
	return out
}

// samePath reports whether a and b name the same directory, by another
// path too (macOS's /var is /private/var).
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}
