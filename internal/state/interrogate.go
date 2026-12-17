package state

import (
	"errors"
	"os"
	"path/filepath"
)

// InterrogateRun is P3 of the prove stage (docs/research/prove-stage-design.md):
// adversaries, each in its own copy of the project, try to break the
// change, and a finding counts only when bts reran its command in a fresh
// copy of the current code and the command failed, or, when it passed
// there, failed on the code the adversaries saw (fixed before verify,
// bts #80). Written by `bts
// interrogate prepare|verify|waive`; read by the gate interrogate_clean.
type InterrogateRun struct {
	Adversaries []*Adversary          `json:"adversaries"`
	Findings    []*InterrogateFinding `json:"findings,omitempty"`
	PreparedAt  string                `json:"prepared_at"`
	// VerifiedAt is set once `bts interrogate verify` has read every
	// adversary's report; until then the run proves nothing.
	VerifiedAt string `json:"verified_at,omitempty"`
	// Round numbers the rounds held on this record: 1 for the first, one
	// more per `bts interrogate prepare --rescope`. A seat belongs to the
	// round in its own Round field. 0 is a run written before rescopes
	// existed, read as 1 (CurrentRound).
	Round int `json:"round,omitempty"`
	// Scope is the files a rescoped round attacks: what changed since the
	// round before it. Empty for a first round, whose scope is the
	// recipe's code files.
	Scope []string `json:"scope,omitempty"`
	// ScopeLines gives, for a file of Scope that was changed rather than
	// added, the line ranges of the change ("12-30, 58"), when the round
	// before kept the code it saw (trial problem #139: an adversary was
	// told by hand that a rebased file was in scope for two docstrings).
	ScopeLines map[string]string `json:"scope_lines,omitempty"`
	// Seen is the code the current round's adversaries took their copies
	// of, so interrogate_clean can tell a small change after them from a
	// large one (trial problem #52: a clean run never went stale, so code
	// reworked after it was never attacked again). Nil on a run written
	// before the field existed, which never asks for a rescope.
	Seen *CodeSeen `json:"seen,omitempty"`
	// CodeFiles is, for each code fingerprint a finding's verify or
	// recheck run recorded, the files behind it with their content hashes
	// (ImplFiles), so interrogate_clean judges a recheck by the files it
	// covered: a file the task list names later moves the fingerprint but
	// was never part of what the recheck ran on (bts #162).  None for a
	// fingerprint over the whole tree, which keeps the fingerprint rule,
	// and none on a run written before the field existed.
	CodeFiles map[string]map[string]string `json:"code_files,omitempty"`
	// Setup is the command the current round's adversary copies ran first
	// (prepare's or a rescope's --setup, else the project's default).
	// verify, recheck and pin run it in their copies when no --setup is
	// given (bts #167).  Empty when none ran.
	Setup string `json:"setup,omitempty"`
}

// KeepCodeFiles records files as what fingerprint hash covered, and drops
// the files of every fingerprint no finding's verify or recheck names any
// more, so the record holds one entry per fingerprint in use.
func (r *InterrogateRun) KeepCodeFiles(hash string, files map[string]string) {
	if hash != "" && len(files) > 0 {
		if r.CodeFiles == nil {
			r.CodeFiles = map[string]map[string]string{}
		}
		r.CodeFiles[hash] = files
	}
	named := map[string]bool{hash: true}
	for _, f := range r.Findings {
		for _, cr := range []*CommandRun{f.Verify, f.Recheck} {
			if cr != nil {
				named[cr.CodeHash] = true
			}
		}
	}
	for h := range r.CodeFiles {
		if !named[h] {
			delete(r.CodeFiles, h)
		}
	}
	if len(r.CodeFiles) == 0 {
		r.CodeFiles = nil
	}
}

// CurrentRound is the round the run's latest seats belong to.
func (r *InterrogateRun) CurrentRound() int {
	if r.Round < 1 {
		return 1
	}
	return r.Round
}

// Adversary is one seat: the angle it attacks from, the copy of the
// project it works in, and where it writes its report.
type Adversary struct {
	Name   string `json:"name"`
	Angle  string `json:"angle"`
	Copy   string `json:"copy"`   // absolute path of its private copy
	Report string `json:"report"` // relative to the recipe directory
	Round  int    `json:"round,omitempty"`
}

// InRound reports whether the seat belongs to round n; a seat written
// before rounds existed belongs to round 1.
func (a *Adversary) InRound(n int) bool {
	r := a.Round
	if r < 1 {
		r = 1
	}
	return r == n
}

// Finding statuses.
const (
	InterrogateReproduced = "reproduced" // failed again on a fresh copy, or timed out there (bts #229): open until fixed or waived
	InterrogateDropped    = "dropped"    // did not fail again, or had no command
	InterrogateFixed      = "fixed"      // its command passes on the current code
	InterrogateWaived     = "waived"     // left unfixed with a reason the user accepted
)

// InterrogateFinding is one adversary claim and what bts made of it.
type InterrogateFinding struct {
	ID        string `json:"id"` // F-001
	Adversary string `json:"adversary"`
	Title     string `json:"title"`
	// Command exits non-zero while the code is wrong (a failing test or an
	// assertion script); it runs from the project root of a copy.
	Command  string `json:"command"`
	Expected string `json:"expected,omitempty"` // what the intent requires
	Observed string `json:"observed,omitempty"` // what the adversary saw
	// Expect is text Command prints only when it fails at its assertion
	// (a test id, the assertion's message).  When set, a rerun that fails
	// without it stopped before the assertion and proves nothing either
	// way (engine.CouldNotRun, bts #34).
	Expect string `json:"expect,omitempty"`
	// ReproFiles are files the adversary wrote for the command, relative to
	// the project root; bts keeps them under interrogate/repro/<id>/.
	ReproFiles []string    `json:"repro_files,omitempty"`
	Status     string      `json:"status"`
	DropReason string      `json:"drop_reason,omitempty"`
	Verify     *CommandRun `json:"verify,omitempty"`  // the rerun on a fresh copy
	Recheck    *CommandRun `json:"recheck,omitempty"` // the rerun after a fix
	// FixedBeforeVerify marks a finding whose command passed on the current
	// code at verify and failed on the code the adversaries saw: a defect
	// fixed before verify ran (bts #80).  Its Verify is the run on the code
	// they saw, with no CodeHash, and its Recheck the run that passed.
	FixedBeforeVerify bool   `json:"fixed_before_verify,omitempty"`
	WaiveReason       string `json:"waive_reason,omitempty"`
	// Pin is the regression test that closed this finding when its fix
	// refuses the input another way than Command asserts (`bts
	// interrogate pin`, trial problem #83).  A recheck reruns it in place
	// of Command.
	Pin *InterrogatePin `json:"pin,omitempty"`
}

// InterrogatePin is a regression test shown to pin a finding's fix: it
// passes on the code, and in a copy with the fix reverted it fails and
// prints Expect.
type InterrogatePin struct {
	Command string       `json:"command"`
	Expect  string       `json:"expect"`
	Revert  *MutationRun `json:"revert"`
}

// InterrogatePath is the run record for a recipe.
func InterrogatePath(root, recipeID string) string {
	return filepath.Join(RecipeDir(root, recipeID), "interrogate.json")
}

// LoadInterrogateRun reads a recipe's run; a missing file is (nil, nil).
func LoadInterrogateRun(root, recipeID string) (*InterrogateRun, error) {
	var run InterrogateRun
	if err := ReadJSON(InterrogatePath(root, recipeID), &run); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &run, nil
}

// SaveInterrogateRun writes a recipe's run.
func SaveInterrogateRun(root, recipeID string, run *InterrogateRun) error {
	return WriteJSON(InterrogatePath(root, recipeID), run)
}
