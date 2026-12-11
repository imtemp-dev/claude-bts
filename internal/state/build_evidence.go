package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// BuildEvidence is what the build recipe's executables recorded, in the
// recipe's tracked directory as build-evidence.json. The build recipe takes
// its truth from runs, not from rounds of reading prose: whether the
// skeleton compiles, and whether each invariant's falsifier fails on the
// skeleton and passes on the finished code.
//
// Only the CLI writes it (`bts skeleton check`, `bts falsifier run|check`,
// `bts check generated`).
// The stop hook reads it. A hand edit is detectable: every run carries the
// code hash it ran on, and the gates recompute that hash.
type BuildEvidence struct {
	Skeleton   *CommandRun           `json:"skeleton,omitempty"`
	Falsifiers map[string]*Falsifier `json:"falsifiers,omitempty"` // by invariant id, e.g. INV-003
	// Generated is the last `bts check generated`. Unlike the rest it is
	// recorded for any recipe type whose wireframe has `generate` rows,
	// not only a build recipe (trial problem #66).
	Generated *GeneratedRun `json:"generated,omitempty"`
}

// GeneratedRun is one `bts check generated`: each generator the
// wireframe's `generate` rows name, run in row order on the code as it
// was, and the fingerprint of the files they wrote. The stop hook compares
// both with the disk, so the generated files count as current only while
// neither the code they come from nor the files themselves have changed.
type GeneratedRun struct {
	Runs  []*CommandRun `json:"runs"`  // one per distinct generator; stops at the first failure
	Files []string      `json:"files"` // the generate rows' paths
	// FilesHash is engine.GeneratedFiles over Files after the runs.
	FilesHash string   `json:"files_hash"`
	Changed   []string `json:"changed,omitempty"` // paths the runs rewrote
	Missing   []string `json:"missing,omitempty"` // paths absent after the runs
	// CodeHash is engine.GeneratorCodeHash after the last run: the recipe's
	// code files less the agent's tooling (.claude/, .bts/, .verify/).
	CodeHash string `json:"code_hash,omitempty"`
	// CodeFiles is each of those files with its hash, so a stale check can
	// name what changed (engine.GeneratorCodeFiles); absent on the tree
	// fallback and on records written before it.
	CodeFiles map[string]string `json:"code_files,omitempty"`
	RunAt     string            `json:"run_at"`
}

// Passed reports whether every generator ran and exited 0, and every
// generated path exists afterwards.
func (g *GeneratedRun) Passed() bool {
	if g == nil || len(g.Runs) == 0 || len(g.Missing) > 0 {
		return false
	}
	for _, r := range g.Runs {
		if !r.Passed() {
			return false
		}
	}
	return true
}

// CommandRun is one execution of a recorded command.
type CommandRun struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
	// CodeHash is engine.CodeHash when the command ran: the recipe's code
	// files as they were, so a gate can tell whether the run still
	// describes the code on disk.
	CodeHash string `json:"code_hash,omitempty"`
	// CodeHashAtStart is the fingerprint when the command started, set only
	// when the code changed while it ran; CodeHash is the code it ended on.
	// A prove drive with it set does not pass (state.Journey.Passed, bts
	// #166); other records only keep it.
	CodeHashAtStart string `json:"code_hash_at_start,omitempty"`
	// Setup is the command the run's copy ran first, when it ran in a copy
	// that needed one.
	Setup string `json:"setup,omitempty"`
	RunAt string `json:"run_at"`
	// NoTests is set when the run executed no test, in its runner's own
	// words (engine.RanNoTest): a filter that matches nothing, a test file
	// that is gone (bts #28).  Such a run is neither green nor red,
	// whatever its exit code; the gates read it before Passed.
	NoTests string `json:"no_tests,omitempty"`
}

// TimedOutText names a run the timeout killed wherever bts reports one: it
// was still running, so it neither passed nor failed on its own (bts #107,
// #191, #224).
const TimedOutText = "timed out (killed while still running)"

// ExitText is a run's exit as a summary or changelog states it: "exit=1",
// or "exit=137 (timed out)" for a run the timeout killed.
func ExitText(exitCode int, timedOut bool) string {
	if timedOut {
		return fmt.Sprintf("exit=%d (timed out)", exitCode)
	}
	return fmt.Sprintf("exit=%d", exitCode)
}

// Passed reports whether the run exited 0 without timing out.  It reads
// the exit code only; a run with NoTests set passed nothing either way.
func (r *CommandRun) Passed() bool { return r != nil && r.ExitCode == 0 && !r.TimedOut }

// Falsifier is one invariant's test: the command that runs it, its run on
// the skeleton (expected to fail, for the invariant's own reason), and its
// latest run on the implementation (expected to pass).
type Falsifier struct {
	Command string      `json:"command"`
	Red     *CommandRun `json:"red,omitempty"`
	Green   *CommandRun `json:"green,omitempty"`
	// Mutation is the falsifier run on a copy of the code with the
	// invariant's guard broken on purpose (`bts falsifier mutate`). A green
	// falsifier proves nothing until it has been seen failing for the
	// invariant's own reason; the red run on the skeleton fails at "not
	// implemented" and so cannot show that.
	Mutation *MutationRun `json:"mutation,omitempty"`
	// NotMutable is the reason an invariant has no code guard to break (a
	// type or a configuration holds it). It stands in for a mutation.
	NotMutable string `json:"not_mutable,omitempty"`
	// Expect is the test's id, given with `bts falsifier run --expect` for
	// a runner whose own count bts does not read: a run whose output never
	// names it is read as one that ran no test (engine.NoTestFor, bts #28).
	Expect string `json:"expect,omitempty"`
	// Retired is set when the invariant's test is gone for a reason the
	// user accepted (`bts falsifier retire`, bts #28): the falsifier gates
	// skip it and name it.  Its earlier runs stay as history.
	Retired *Retirement `json:"retired,omitempty"`
}

// Retirement is why a falsifier stopped counting, and what it was then.
type Retirement struct {
	Reason string `json:"reason"`
	// Answer is the user's words; required before the recipe completes,
	// where retiring an invariant changes what the confirmed spec promised.
	Answer   string `json:"answer,omitempty"`
	Phase    string `json:"phase"`   // the recipe's phase when it was retired
	Command  string `json:"command"` // the falsifier's command at the time
	CodeHash string `json:"code_hash,omitempty"`
	At       string `json:"at"`
}

// IsRetired reports whether f is a retired falsifier.
func (f *Falsifier) IsRetired() bool { return f != nil && f.Retired != nil }

// Placed reports whether m placed its patch with less context, before bts
// #268 (AppliedWith).  The gates, doctor and the session hint read it.
func (m *MutationRun) Placed() bool { return m != nil && m.AppliedWith != "" }

// MutationRun is one falsifier run against a broken variant of the code.
type MutationRun struct {
	// Patch is the stored mutation, relative to the recipe directory, so
	// `bts falsifier mutate --rerun` can apply it to later code.
	Patch     string   `json:"patch"`
	PatchHash string   `json:"patch_hash"`
	Files     []string `json:"files"` // the files the patch changes
	// AppliedWith is set only on runs before bts #268: the git apply option
	// ("-C1", "-C0") that placed a patch which no longer applied with its
	// full context, wherever git first matched the lines left, so such a
	// run may have broken other lines than the ones the patch was written
	// for.  Gate falsifiers_able_to_fail does not count such a run, nor
	// gate interrogate_clean a pin whose revert was placed so (bts #299).
	// A patch is now applied only as written, and this stays empty.
	AppliedWith string `json:"applied_with,omitempty"`
	// Setup runs in the copy before the falsifier (e.g. dependency install).
	Setup string `json:"setup,omitempty"`
	// Teardown runs in the copy after the run, with the mutation undone,
	// to undo what the run changed outside the copy (a shared database
	// rebuilt from a mutated migration, bts #78).  --rerun repeats it.
	Teardown string `json:"teardown,omitempty"`
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
	// Expect is the text the failing run must print (the invariant's own
	// test id), so a run that failed at import or in another test does not
	// count. Matched records whether it did.
	Expect  string `json:"expect"`
	Matched bool   `json:"matched"`
	// MissingDependency is what a failed run's output shows the copy
	// lacked (a module, a package, the command), when it stopped before
	// the guard for want of the environment (engine.MissingDependency).
	MissingDependency string `json:"missing_dependency,omitempty"`
	// BaseHash is the code hash of the unmutated tree the copy was taken
	// from: the gate compares it with the code on disk.
	BaseHash  string `json:"base_hash"`
	Isolation string `json:"isolation"` // "git-ls-files" or "walk"
	RunAt     string `json:"run_at"`
}

// Killed reports whether the broken variant made the falsifier fail in the
// expected test: a non-zero exit, no timeout, and the expected text printed.
func (m *MutationRun) Killed() bool {
	return m != nil && m.ExitCode != 0 && !m.TimedOut && m.Matched
}

// BuildEvidencePath is the evidence file for a recipe.
func BuildEvidencePath(root, recipeID string) string {
	return filepath.Join(RecipeDir(root, recipeID), "build-evidence.json")
}

// LoadBuildEvidence reads a recipe's evidence. A missing file is an empty
// record, not an error: a recipe that has run nothing yet has no evidence.
func LoadBuildEvidence(root, recipeID string) (*BuildEvidence, error) {
	var ev BuildEvidence
	if err := ReadJSON(BuildEvidencePath(root, recipeID), &ev); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &BuildEvidence{Falsifiers: map[string]*Falsifier{}}, nil
		}
		return nil, err
	}
	if ev.Falsifiers == nil {
		ev.Falsifiers = map[string]*Falsifier{}
	}
	return &ev, nil
}

// SaveBuildEvidence writes a recipe's evidence.
func SaveBuildEvidence(root, recipeID string, ev *BuildEvidence) error {
	return WriteJSON(BuildEvidencePath(root, recipeID), ev)
}
