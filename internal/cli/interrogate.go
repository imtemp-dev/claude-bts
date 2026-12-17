package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts interrogate: P3 of the prove stage, after pstack's interrogate.
// Adversaries, each in a private copy of the project, try to break the
// change; a finding counts only when bts reruns its command in a fresh
// copy of the current code and the command fails again.
//
//   bts interrogate prepare <id> [--adversaries 2]   copies + seats
//   bts interrogate prepare <id> --rescope           one seat on what changed since the last round
//   bts interrogate prepare <id> --setup "<cmd>"     each copy runs it first (both forms)
//   bts interrogate verify <id>                      rerun every finding the current round reported
//   bts interrogate verify <id> --recheck            rerun open and fixed findings after fixes
//   bts interrogate waive <id> --finding F-001 --reason "..."
//   bts interrogate pin <id> --finding F-001 --cmd "<test>" --revert <file> --expect "<test id>"
//                                                    a fix that refuses it another way, pinned by a test

// adversaryAngles seed independence: one model family, separate contexts,
// different angles of attack.
var adversaryAngles = []string{
	"invariants and state: order, idempotence, retries, an effect done twice or not at all",
	"inputs and boundaries: malformed or hostile input, auth, errors and odd output from external tools",
	"operations: restart, a crash mid-step, configuration and environment",
}

// rescopeAngle is the first seat of a rescoped round: it attacks what
// changed since the round before, which that round could not have seen.
const rescopeAngle = "the change since the last interrogate round (the scope lists its files, and the changed lines where bts could tell them): what it broke, or let through, that the earlier round could not have seen"

// expressAngle is the one seat of an express recipe's round (feature
// #132): what the change promises, attacked from the angles two or three
// seats split between them.
const expressAngle = "the change's scope: each In Scope item of scope.md and the invariants that hold it, broken by order, retries, malformed or hostile input, errors from external tools, or a restart mid-step"

func init() {
	rootCmd.AddCommand(interrogateCmd)
	interrogateCmd.AddCommand(interrogatePrepareCmd, interrogateVerifyCmd, interrogateWaiveCmd)
	interrogatePrepareCmd.Flags().Int("adversaries", 2, "Adversary seats: 2, or 3 for a contested or security-sensitive change; an express recipe takes 1 by default, up to 3 (with --rescope: 1 by default, up to 3)")
	interrogatePrepareCmd.Flags().Bool("rescope", false, "After a large change to a verified run: a new round on the files changed since the last one")
	interrogatePrepareCmd.Flags().String("setup", "", "Command run in each adversary's copy first, e.g. a dependency install (default: implement.setup_cmd, else the feature's setup)")
	interrogateVerifyCmd.Flags().Bool("recheck", false, "After fixes: rerun open and fixed findings on the current code")
	interrogateVerifyCmd.Flags().Int("timeout", 600, "Seconds before each run is killed")
	interrogateVerifyCmd.Flags().String("setup", "", "Command run in each rerun's copy first, e.g. a dependency install (default: implement.setup_cmd, else the feature's setup)")
	interrogateWaiveCmd.Flags().String("finding", "", "Finding id, e.g. F-002 (required)")
	interrogateWaiveCmd.Flags().String("reason", "", "Why it is left unfixed, as the user agreed (required)")
	_ = interrogateWaiveCmd.MarkFlagRequired("finding")
	_ = interrogateWaiveCmd.MarkFlagRequired("reason")
	interrogateCmd.AddCommand(interrogatePinCmd)
	interrogatePinCmd.Flags().String("finding", "", "Finding id, e.g. F-003 (required)")
	interrogatePinCmd.Flags().String("cmd", "", "Command that runs the regression test only (required)")
	interrogatePinCmd.Flags().String("revert", "", "Path to a file holding a git-style unified diff (a/ and b/ paths) that reverts the fix in the code, never a test; not the diff text itself (required)")
	interrogatePinCmd.Flags().String("expect", "", "The regression test's id, which its failing run must print (required)")
	interrogatePinCmd.Flags().String("setup", "", "Command run in the copy before the test, e.g. a dependency install (default: implement.setup_cmd, else the feature's setup)")
	interrogatePinCmd.Flags().Int("timeout", 600, "Seconds before each run is killed")
	for _, f := range []string{"finding", "cmd", "revert", "expect"} {
		_ = interrogatePinCmd.MarkFlagRequired(f)
	}
}

var interrogateCmd = &cobra.Command{
	Use:     "interrogate",
	Short:   "Adversaries try to break the change; only findings a rerun proves survive (prove stage)",
	GroupID: "tools",
}

var interrogatePrepareCmd = &cobra.Command{
	Use:          "prepare <recipe-id>",
	Short:        "Make a private copy of the project for each adversary and record the seats",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		n, _ := cmd.Flags().GetInt("adversaries")
		rescope, _ := cmd.Flags().GetBool("rescope")
		setup, _ := cmd.Flags().GetString("setup")
		var run *state.InterrogateRun
		if rescope {
			if !cmd.Flags().Changed("adversaries") {
				n = 1
			}
			run, err = executeInterrogateRescopeWith(root, args[0], n, setup, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			fmt.Printf("[bts] interrogate round %d prepared for %s. Scope (the code changed since the last round):\n", run.CurrentRound(), args[0])
			for _, f := range run.Scope {
				if lines := run.ScopeLines[f]; lines != "" {
					fmt.Printf("  %s (lines %s; the rest of the file is context, not scope)\n", f, lines)
				} else {
					fmt.Printf("  %s\n", f)
				}
			}
		} else {
			if !cmd.Flags().Changed("adversaries") {
				n = 0 // the recipe's own default: 1 for express, else 2
			}
			run, err = executeInterrogatePrepareWith(root, args[0], n, setup, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			fmt.Printf("[bts] interrogate prepared for %s. Scope (the recipe's code files; tests marked):\n", args[0])
			rule := engine.LoadPathRule(root)
			for _, f := range engine.CodeFiles(root, args[0]) {
				if rule.IsTest(f) {
					fmt.Printf("  %s (test)\n", f)
				} else {
					fmt.Printf("  %s\n", f)
				}
			}
		}
		fmt.Println("[bts] seats:")
		for _, a := range run.Adversaries {
			if !a.InRound(run.CurrentRound()) {
				continue
			}
			fmt.Printf("  %s\n    angle:  %s\n    copy:   %s\n    report: %s\n", a.Name, a.Angle, a.Copy,
				filepath.Join(state.RecipeDir(root, args[0]), a.Report))
		}
		return nil
	},
}

var interrogateVerifyCmd = &cobra.Command{
	Use:          "verify <recipe-id>",
	Short:        "Rerun each reported finding in a fresh copy of the current code; keep only those that fail again",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		recheck, _ := cmd.Flags().GetBool("recheck")
		timeout, _ := cmd.Flags().GetInt("timeout")
		setup, _ := cmd.Flags().GetString("setup")
		var run *state.InterrogateRun
		if recheck {
			run, err = executeInterrogateRecheckWith(root, args[0], setup, timeout, os.Stdout)
		} else {
			run, err = executeInterrogateVerifyWith(root, args[0], setup, timeout, os.Stdout)
		}
		if err != nil {
			return err
		}
		printInterrogateFindings(run)
		hash, _ := engine.CodeHash(root, args[0])
		if reason := engine.CheckInterrogateClean(root, run, hash, args[0]); reason != "" {
			fmt.Printf("[bts] %s\n", reason)
		} else if v, ok, derr := engine.InterrogateRescope(root, args[0], run); derr == nil && ok {
			switch {
			case v.Block != "":
				fmt.Printf("[bts] %s\n", v.Block)
			case v.Notice != "":
				fmt.Printf("[bts] %s\n", v.Notice)
				appendEvidenceChangelog(root, args[0], "interrogate",
					fmt.Sprintf("rescope budget spent after round %d: a large change passes without a scoped round", run.CurrentRound()), hash)
			}
		}
		return nil
	},
}

var interrogateWaiveCmd = &cobra.Command{
	Use:          "waive <recipe-id>",
	Short:        "Leave a reproduced finding unfixed, with the reason the user agreed to",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		id, _ := cmd.Flags().GetString("finding")
		reason, _ := cmd.Flags().GetString("reason")
		if err := executeInterrogateWaive(root, args[0], id, reason); err != nil {
			return err
		}
		fmt.Printf("[bts] %s waived → interrogate.json\n", id)
		return nil
	},
}

var interrogatePinCmd = &cobra.Command{
	Use:          "pin <recipe-id>",
	Short:        "Close a finding by a regression test that passes now and fails with the fix reverted: one whose fix refuses it another way, or a fixed one whose repro can no longer run",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		var o pinOptions
		o.Finding, _ = cmd.Flags().GetString("finding")
		o.Command, _ = cmd.Flags().GetString("cmd")
		o.RevertFile, _ = cmd.Flags().GetString("revert")
		o.Expect, _ = cmd.Flags().GetString("expect")
		o.Setup, _ = cmd.Flags().GetString("setup")
		o.TimeoutSec, _ = cmd.Flags().GetInt("timeout")
		f, err := executeInterrogatePin(root, args[0], o, os.Stdout)
		if err != nil {
			return err
		}
		fmt.Printf("\n[bts] %s fixed, pinned by %q (fails with the fix reverted) → interrogate.json\n", f.ID, f.Pin.Command)
		return nil
	},
}

type pinOptions struct {
	Finding, Command, RevertFile, Expect, Setup string
	TimeoutSec                                  int
}

// executeInterrogatePin closes a reproduced finding whose fix refuses the
// input another way than the adversary's command asserts, so that command
// keeps failing (trial problem #83), or re-points a fixed finding whose
// command can no longer run (bts #109, checkCannotRecheck).  The regression test must pass on the
// current code and, in a copy with the revert patch applied, fail and print
// its own id: that is what shows it pins this fix, not merely passes.  The
// patch changes code files only, never a test.  A refused pin writes
// nothing; a recheck afterwards reruns the pinned test.
func executeInterrogatePin(root, recipeID string, o pinOptions, sink io.Writer) (*state.InterrogateFinding, error) {
	o.Expect = strings.TrimSpace(o.Expect)
	if strings.TrimSpace(o.Command) == "" || o.RevertFile == "" || o.Expect == "" {
		return nil, errors.New("--cmd, --revert and --expect are required")
	}
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("no interrogate run for %s", recipeID)
	}
	o.Setup = interrogateSetup(root, recipeID, o.Setup, run)
	var f *state.InterrogateFinding
	for _, cand := range run.Findings {
		if cand.ID == o.Finding {
			f = cand
		}
	}
	if f == nil {
		return nil, fmt.Errorf("no finding %s in %s's interrogate run", o.Finding, recipeID)
	}
	// A fixed finding can be pinned too: its repro may no longer run (a
	// refactor removed what it drove), and the regression test then
	// replaces it in later rechecks (bts #109).
	if f.Status != state.InterrogateReproduced && f.Status != state.InterrogateFixed {
		return nil, fmt.Errorf("%s is %s; only a reproduced or fixed finding can be pinned", f.ID, f.Status)
	}
	// The pin this one starts from: a fixed finding pinned anew meanwhile
	// keeps its status, so the status alone does not tell (bts #299).
	status, startPin := f.Status, f.Pin
	if status == state.InterrogateFixed {
		if err := checkCannotRecheck(root, recipeID, f, o, sink); err != nil {
			return nil, err
		}
	}
	patch, err := os.ReadFile(o.RevertFile)
	if err != nil {
		// Diff text in place of the path would otherwise fail as a file
		// name that does not exist, with no word on why (bts #192, #139).
		if looksLikeDiffText(o.RevertFile) {
			return nil, fmt.Errorf("--revert takes the path of a file holding the diff, not the diff text: write the diff to a file, e.g. $TMPDIR/%s.patch, and pass its path", f.ID)
		}
		return nil, fmt.Errorf("read the --revert file: %w", err)
	}
	files, err := checkMutationPatch(root, recipeID, patch)
	if err != nil {
		return nil, fmt.Errorf("--revert: %w", err)
	}
	cr, err := runRecorded(root, recipeID, o.Command, o.TimeoutSec, "interrogate-pin-"+f.ID+".log", sink)
	if err != nil {
		return nil, err
	}
	pinFiles := snapshotOf(root, recipeID, cr)
	if cr.TimedOut {
		return nil, fmt.Errorf("%s: the regression test %s on the current code after %ds, so it shows nothing yet; pin it again with a larger --timeout if it needs one",
			f.ID, state.TimedOutText, runTimeout(o.TimeoutSec))
	}
	if !cr.Passed() {
		return nil, fmt.Errorf("%s: the regression test fails on the current code (exit %d); pin a test that passes with the fix in place", f.ID, cr.ExitCode)
	}
	rel := filepath.ToSlash(filepath.Join("interrogate", "pins", f.ID+".patch"))
	// A pin's revert runs with no teardown: bts #78's teardown is for
	// falsifier mutations only.
	res, err := runMutation(context.Background(), root, recipeID, mutationSpec{
		Inv: f.ID, Command: o.Command, Patch: patch, PatchRel: rel, Files: files,
		Expect: o.Expect, Setup: o.Setup, TimeoutSec: o.TimeoutSec,
	}, sink)
	if err != nil {
		return nil, err
	}
	m := res.Run
	switch {
	case m.TimedOut:
		return nil, fmt.Errorf("%s: the regression test %s with the fix reverted after %ds; it must fail, not hang (a larger --timeout helps only if it was still on its way to the assertion)",
			f.ID, state.TimedOutText, runTimeout(o.TimeoutSec))
	case m.ExitCode == 0:
		return nil, fmt.Errorf("%s: the regression test still passes with the fix reverted, so it does not pin this fix", f.ID)
	case !m.Matched:
		return nil, fmt.Errorf("%s: the regression test failed with the fix reverted, but %q was not in its output; name the test's own id with --expect, and revert only the fix", f.ID, o.Expect)
	}
	// Read again after the runs (trial problem #117): what another command
	// recorded meanwhile is kept, and a finding waived or pinned meanwhile
	// is no longer the one this pin was checked against.  The revert is
	// stored only with the pin that records it, so a refused pin leaves the
	// stored revert of an earlier one as it was (bts #304, as #268 did for
	// a mutation's patch).
	findingID := f.ID
	err = state.UpdateInterrogateRun(root, recipeID, func(cur *state.InterrogateRun) error {
		f = nil
		for _, cand := range cur.Findings {
			if cand.ID == findingID {
				f = cand
			}
		}
		if f == nil || f.Status != status || !reflect.DeepEqual(f.Pin, startPin) {
			return fmt.Errorf("%s changed while its pin ran; nothing was recorded", findingID)
		}
		if err := os.MkdirAll(filepath.Join(state.RecipeDir(root, recipeID), "interrogate", "pins"), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, recipeID), filepath.FromSlash(rel)), patch, 0644); err != nil {
			return fmt.Errorf("store the revert patch: %w", err)
		}
		f.Status, f.Recheck = state.InterrogateFixed, cr
		f.Pin = &state.InterrogatePin{Command: o.Command, Expect: o.Expect, Revert: m}
		cur.KeepCodeFiles(cr.CodeHash, pinFiles)
		return nil
	})
	if err != nil {
		return nil, err
	}
	appendEvidenceChangelog(root, recipeID, "interrogate", fmt.Sprintf("pinned %s by %s (fix reverted: exit=%d)", f.ID, o.Command, m.ExitCode), cr.CodeHash)
	return f, nil
}

// adversaryReport is what an adversary writes: findings it proved by a
// run in its own copy.
type adversaryReport struct {
	Adversary string `json:"adversary"`
	Findings  []struct {
		Title      string   `json:"title"`
		Command    string   `json:"command"`
		Expected   string   `json:"expected"`
		Observed   string   `json:"observed"`
		Expect     string   `json:"expect"`
		ReproFiles []string `json:"repro_files"`
	} `json:"findings"`
}

func executeInterrogatePrepare(root, recipeID string, n int) (*state.InterrogateRun, error) {
	return executeInterrogatePrepareWith(root, recipeID, n, "", os.Stderr)
}

// executeInterrogatePrepareWith seats n adversaries; n 0 is the recipe's
// default, one seat for an express recipe and two for any other.  Each
// copy first runs copySetup(setupFlag); what that says goes to sink.
func executeInterrogatePrepareWith(root, recipeID string, n int, setupFlag string, sink io.Writer) (*state.InterrogateRun, error) {
	recipe, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	least := 2
	if recipe.IsExpress() {
		least = 1
	}
	if n == 0 {
		n = least
	}
	if n < least || n > len(adversaryAngles) {
		if recipe.IsExpress() {
			return nil, fmt.Errorf("--adversaries must be 1 to 3 for an express recipe, got %d", n)
		}
		return nil, fmt.Errorf("--adversaries must be 2 or 3, got %d; one seat is for an express build recipe", n)
	}
	if existing, err := state.LoadInterrogateRun(root, recipeID); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, fmt.Errorf("%s already has an interrogate run (prepared %s); verify it, recheck it after fixes, "+
			"or after a large change run `bts interrogate prepare %s --rescope`", recipeID, existing.PreparedAt, recipeID)
	}
	run := &state.InterrogateRun{PreparedAt: time.Now().UTC().Format(time.RFC3339), Round: 1}
	angles := adversaryAngles[:n]
	if n == 1 {
		angles = []string{expressAngle}
	}
	if err := seatAdversaries(root, recipeID, run, angles, setupFlag, sink); err != nil {
		return nil, err
	}
	if err := state.SaveInterrogateRun(root, recipeID, run); err != nil {
		return nil, err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "interrogate", fmt.Sprintf("prepared %d adversaries", n), hash)
	return run, nil
}

func executeInterrogateRescope(root, recipeID string, n int) (*state.InterrogateRun, error) {
	return executeInterrogateRescopeWith(root, recipeID, n, "", os.Stderr)
}

// executeInterrogateRescopeWith opens a new round on a verified run, scoped
// to the files changed since the round before (trial problem #52): one
// seat by default, attacking the change. The run's earlier findings stay,
// so a fix they needed still has to hold on the current code.  The new
// seats' copies run copySetup(setupFlag) first.
func executeInterrogateRescopeWith(root, recipeID string, n int, setupFlag string, sink io.Writer) (*state.InterrogateRun, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	if n < 1 || n > len(adversaryAngles) {
		return nil, fmt.Errorf("--adversaries with --rescope must be 1 to 3, got %d", n)
	}
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("no interrogate run to rescope; start with `bts interrogate prepare %s`", recipeID)
	}
	if run.VerifiedAt == "" {
		return nil, fmt.Errorf("round %d is prepared but not verified; run `bts interrogate verify %s` first", run.CurrentRound(), recipeID)
	}
	change, ok, err := engine.InterrogateDrift(root, recipeID, run)
	if err != nil {
		return nil, fmt.Errorf("what changed since round %d: %w", run.CurrentRound(), err)
	}
	if !ok {
		return nil, fmt.Errorf("round %d recorded no copy of the code to compare with, so bts cannot tell what changed; "+
			"interrogate_clean does not ask this run for a rescope", run.CurrentRound())
	}
	scope := change.Files()
	if len(scope) == 0 {
		var aside []string
		if len(change.CommentOnly) > 0 {
			aside = append(aside, "comments only in "+strings.Join(change.CommentOnly, ", "))
		}
		if len(change.Upstream) > 0 {
			aside = append(aside, "upstream changes only in "+strings.Join(change.Upstream, ", "))
		}
		if len(aside) > 0 {
			return nil, fmt.Errorf("no code changed since round %d's copies were made (%s); no rescope is needed",
				run.CurrentRound(), strings.Join(aside, "; "))
		}
		return nil, fmt.Errorf("no code file changed since round %d's copies were made; no rescope is needed", run.CurrentRound())
	}
	angles := append([]string{rescopeAngle}, adversaryAngles...)[:n]
	run.Round = run.CurrentRound() + 1
	run.Scope = scope
	run.ScopeLines = nil
	for f, ranges := range change.Hunks {
		parts := make([]string, len(ranges))
		for i, r := range ranges {
			parts[i] = r.String()
		}
		if run.ScopeLines == nil {
			run.ScopeLines = map[string]string{}
		}
		run.ScopeLines[f] = strings.Join(parts, ", ")
	}
	run.VerifiedAt = ""
	if err := seatAdversaries(root, recipeID, run, angles, setupFlag, sink); err != nil {
		return nil, err
	}
	if err := state.SaveInterrogateRun(root, recipeID, run); err != nil {
		return nil, err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "interrogate",
		fmt.Sprintf("rescoped round %d: %d seat(s) on %s", run.Round, n, strings.Join(scope, ", ")), hash)
	return run, nil
}

// interrogateSetup is the setup an interrogate command's copies run: the
// --setup flag, else the setup the run's adversaries' copies ran (given to
// prepare, or to a rescope, bts #167), else copySetup's default.  Before,
// verify, recheck and pin read only the flag and the default, so a setup
// given to prepare alone left the rerun copies without the project's
// dependencies, and real findings were dropped.
func interrogateSetup(root, recipeID, flag string, run *state.InterrogateRun) string {
	if s := strings.TrimSpace(flag); s != "" {
		return s
	}
	if run != nil {
		if s := strings.TrimSpace(run.Setup); s != "" {
			return s
		}
	}
	return copySetup(root, recipeID, "")
}

// seatAdversaries records what the code is now (CodeSeen) and gives each
// angle a seat in run.CurrentRound() with its own copy of the project,
// which first runs copySetup(setupFlag).  With no setup it names the
// project's ignored dependency directories the copies lack (bts #33).
func seatAdversaries(root, recipeID string, run *state.InterrogateRun, angles []string, setupFlag string, sink io.Writer) error {
	if err := os.MkdirAll(filepath.Join(state.RecipeDir(root, recipeID), "interrogate"), 0755); err != nil {
		return err
	}
	seen, err := engine.SeeCode(root, recipeID)
	if err != nil {
		return fmt.Errorf("record the code the adversaries see: %w", err)
	}
	run.Seen = seen
	setup := interrogateSetup(root, recipeID, setupFlag, run)
	run.Setup = setup
	if setup == "" {
		warnNoSetup(root, sink)
	}
	for _, angle := range angles {
		name := fmt.Sprintf("a%d", len(run.Adversaries)+1)
		dir, err := os.MkdirTemp("", "bts-adversary-"+recipeID+"-"+name+"-")
		if err != nil {
			return err
		}
		if _, err := copyProjectTo(root, dir); err != nil {
			return fmt.Errorf("copy project for %s: %w", name, err)
		}
		if err := runCopySetup(dir, setup, 600, io.Discard); err != nil {
			_ = os.RemoveAll(dir)
			return fmt.Errorf("copy for %s: %w", name, err)
		}
		if setup != "" {
			fmt.Fprintf(sink, "[bts] %s's copy ran setup: %s\n", name, setup)
		}
		run.Adversaries = append(run.Adversaries, &state.Adversary{
			Name: name, Angle: angle, Copy: dir, Round: run.CurrentRound(),
			Report: filepath.ToSlash(filepath.Join("interrogate", name+".json")),
		})
	}
	return nil
}

func executeInterrogateVerify(root, recipeID string, timeoutSec int, sink io.Writer) (*state.InterrogateRun, error) {
	return executeInterrogateVerifyWith(root, recipeID, "", timeoutSec, sink)
}

// executeInterrogateVerifyWith reruns the current round's findings, each in
// a fresh copy that first runs the setup (copySetup).  A rerun that stopped
// on a missing dependency is no reproduction when the recipe's own tests
// fail in such a copy too: then nothing is recorded, and the error says how
// to give the copies the project's environment (trial problem #141).  One
// that failed without its finding's expect text stopped before the
// assertion, and is dropped saying so (bts #34).
func executeInterrogateVerifyWith(root, recipeID, setupFlag string, timeoutSec int, sink io.Writer) (*state.InterrogateRun, error) {
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("no interrogate run; start with `bts interrogate prepare %s`", recipeID)
	}
	if run.VerifiedAt != "" {
		return nil, fmt.Errorf("already verified at %s; after fixes run `bts interrogate verify %s --recheck`", run.VerifiedAt, recipeID)
	}
	recipeDir := state.RecipeDir(root, recipeID)
	// The code under test: the recipe's code files without its tests, which
	// tasks.json lists too. A repro may add a case to a test file.
	code := map[string]bool{}
	rule := engine.LoadPathRule(root)
	for _, f := range engine.CodeFiles(root, recipeID) {
		if !rule.IsTest(f) {
			code[f] = true
		}
	}
	// Only the current round's seats report now; a rescoped round's
	// findings are numbered after the earlier rounds'.
	var seats []*state.Adversary
	var reports []*adversaryReport
	for _, a := range run.Adversaries {
		if !a.InRound(run.CurrentRound()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(recipeDir, filepath.FromSlash(a.Report)))
		if err != nil {
			return nil, fmt.Errorf("adversary %s wrote no report at %s: %w", a.Name, a.Report, err)
		}
		var rep adversaryReport
		if err := json.Unmarshal(data, &rep); err != nil {
			return nil, fmt.Errorf("adversary %s report is not valid JSON: %w", a.Name, err)
		}
		rep.Adversary = a.Name
		seats = append(seats, a)
		reports = append(reports, &rep)
	}
	before := len(run.Findings)
	n := before
	setup := interrogateSetup(root, recipeID, setupFlag, run)
	if setup != "" {
		fmt.Fprintf(sink, "[bts] each rerun's copy runs setup first: %s\n", setup)
	}
	var found []*state.InterrogateFinding
	var suspects []suspectRun
	verifyTimedOut := 0
	var seen *seenCode                      // read on the first finding that passes now
	snaps := map[string]map[string]string{} // the files behind each rerun's fingerprint
	for i, rep := range reports {
		adv := seats[i]
		for _, r := range rep.Findings {
			n++
			f := &state.InterrogateFinding{
				ID: fmt.Sprintf("F-%03d", n), Adversary: adv.Name, Title: r.Title,
				Command: strings.TrimSpace(r.Command), Expected: r.Expected, Observed: r.Observed,
				Expect: strings.TrimSpace(r.Expect),
			}
			found = append(found, f)
			if f.Command == "" {
				f.Status, f.DropReason = state.InterrogateDropped, "no command to rerun"
				continue
			}
			if reason := storeReproFiles(root, recipeID, f, adv.Copy, r.ReproFiles, code); reason != "" {
				f.Status, f.DropReason = state.InterrogateDropped, reason
				continue
			}
			fmt.Fprintf(sink, "\n[bts] %s (%s): %s\n", f.ID, adv.Name, f.Command)
			cr, out, files, err := rerunFinding(root, recipeID, f, setup, timeoutSec, sink)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.ID, err)
			}
			snaps[cr.CodeHash] = files
			f.Verify = cr
			switch {
			case cr.TimedOut:
				// No verdict, and a hang may be the defect itself: the
				// finding stays open until a recheck given longer settles
				// it, so a timeout never meets interrogate_clean (bts #229).
				f.Status = state.InterrogateReproduced
				fmt.Fprintf(sink, "[bts]   %s %s after %ds: kept open, no verdict; run `bts interrogate verify %s --recheck --timeout <larger>`\n",
					f.ID, state.TimedOutText, runTimeout(timeoutSec), recipeID)
				verifyTimedOut++
			case cr.ExitCode == 0:
				f.Status, f.DropReason = state.InterrogateDropped, "passed on a fresh copy of the current code"
				if seen == nil {
					seen = readSeenCode(root, recipeID, run)
				}
				if err := rerunOnSeen(root, recipeID, f, cr, seen, setup, timeoutSec, sink); err != nil {
					return nil, fmt.Errorf("%s: %w", f.ID, err)
				}
			default:
				f.Status = state.InterrogateReproduced
				if why := engine.MissingDependency(out, cr.ExitCode); why != "" {
					suspects = append(suspects, suspectRun{id: f.ID, why: why})
				} else if why := engine.CouldNotRun(out, cr.ExitCode, cr.TimedOut, f.Expect); why != "" {
					// It failed before its assertion, so it proves nothing (bts #34).
					f.Status, f.DropReason = state.InterrogateDropped, stoppedReason("on a fresh copy", why, out)
					if jsNoTestFiles.Match(out) && len(f.ReproFiles) > 0 {
						f.DropReason += notCollectedHint(f.ReproFiles)
					}
					fmt.Fprintf(sink, "[bts]   %s: %s\n", f.ID, f.DropReason)
				}
			}
		}
	}
	if len(suspects) > 0 {
		if control := controlCopyRun(root, recipeID, setup, timeoutSec); !control.passed {
			return nil, couldNotRunError(recipeID, setup, control, suspects, false)
		}
		fmt.Fprintf(sink, "\n[bts] the recipe's own tests pass in a fresh copy, so what %s found missing is the finding's own\n", suspectIDs(suspects))
	}
	// The reruns can take minutes, so interrogate.json is read again and a
	// waiver or pin recorded meanwhile is kept (trial problem #117).
	round := run.CurrentRound()
	err = state.UpdateInterrogateRun(root, recipeID, func(cur *state.InterrogateRun) error {
		if cur.VerifiedAt != "" || cur.CurrentRound() != round || len(cur.Findings) != before {
			return fmt.Errorf("round %d was verified or rescoped while this verify ran; nothing was recorded", round)
		}
		cur.Findings = append(cur.Findings, found...)
		cur.VerifiedAt = time.Now().UTC().Format(time.RFC3339)
		for h, files := range snaps {
			cur.KeepCodeFiles(h, files)
		}
		run = cur
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, a := range seats {
		_ = os.RemoveAll(a.Copy)
	}
	reproduced, dropped := countFindings(run)
	summary := fmt.Sprintf("verified: %d reproduced, %d dropped", reproduced, dropped)
	if n := fixedBeforeVerify(found); n > 0 {
		summary = fmt.Sprintf("verified: %d reproduced, %d fixed before verify, %d dropped", reproduced, n, dropped)
	}
	if verifyTimedOut > 0 {
		summary += fmt.Sprintf(" (%d timed out, kept open)", verifyTimedOut)
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "interrogate", summary, hash)
	return run, nil
}

func fixedBeforeVerify(fs []*state.InterrogateFinding) int {
	n := 0
	for _, f := range fs {
		if f.FixedBeforeVerify {
			n++
		}
	}
	return n
}

// seenCode is the code the current round's adversaries took their copies
// of, as far as it differs from the code now: each changed file's content
// then, or nil for one that did not exist.  changed is false when nothing
// changed since; kept is false when something did and the run's record
// cannot give it back (outside git, or a run written before the record
// kept content).
type seenCode struct {
	files   map[string][]byte
	changed bool
	kept    bool
}

// readSeenCode reads back, from the run's CodeSeen, every code file that
// changed since the adversaries took their copies.
func readSeenCode(root, recipeID string, run *state.InterrogateRun) *seenCode {
	unknown := &seenCode{changed: true}
	if run.Seen == nil {
		return unknown
	}
	c, err := run.Seen.Since(root, engine.CodeFiles(root, recipeID))
	if err != nil {
		return unknown
	}
	paths := append(append([]string{}, c.Added...), c.Changed...)
	if len(paths) == 0 {
		return &seenCode{kept: true}
	}
	rd, err := run.Seen.OpenContent(root)
	if err != nil || rd == nil {
		return unknown
	}
	defer rd.Close()
	sc := &seenCode{files: map[string][]byte{}, changed: true, kept: true}
	for _, p := range paths {
		clean := filepath.ToSlash(filepath.Clean(p))
		if filepath.IsAbs(p) || clean == ".." || strings.HasPrefix(clean, "../") {
			return unknown
		}
		data, present, ok, err := rd.Seen(p)
		if err != nil || !ok {
			return unknown
		}
		if present && data == nil {
			data = []byte{}
		}
		sc.files[clean] = data
	}
	return sc
}

// restore puts the seen code back in dir, a copy of the current project.
func (sc *seenCode) restore(dir string) error {
	for p, data := range sc.files {
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if data == nil {
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// rerunOnSeen looks again at a finding whose command passed on the current
// code (bts #80): fixes made before verify would otherwise drop the real
// defects they fixed.  When the code changed since the adversaries took
// their copies, the command reruns on the code they saw; a failure there,
// not a timeout, makes the finding fixed before verify, with Verify the run
// on the code they saw and Recheck cr, the run that passed now.  A finding
// it cannot rerun stays dropped, and the reason says why.
func rerunOnSeen(root, recipeID string, f *state.InterrogateFinding, cr *state.CommandRun, seen *seenCode, setup string, timeoutSec int, sink io.Writer) error {
	if !seen.changed {
		return nil
	}
	if !seen.kept {
		f.DropReason += "; the code the adversaries saw was not kept, so it was not rerun there"
		return nil
	}
	fmt.Fprintf(sink, "[bts] %s passed on the current code; rerun on the code the adversaries saw\n", f.ID)
	sr, logPath, err := rerunInCopy(root, recipeID, f, setup, timeoutSec, seen.restore, "interrogate-"+f.ID+"-seen.log")
	if err != nil {
		return err
	}
	printRunLine(sink, root, f.ID, sr.ExitCode, sr.TimedOut, logPath)
	if sr.TimedOut {
		f.DropReason += fmt.Sprintf("; its rerun on the code the adversaries saw %s after %ds, so it shows nothing there", state.TimedOutText, runTimeout(timeoutSec))
		return nil
	}
	if sr.ExitCode == 0 {
		return nil
	}
	if why := engine.CouldNotRun(sr.Output, sr.ExitCode, sr.TimedOut, f.Expect); why != "" {
		// A crash before its assertion shows no defect there (bts #34).
		f.DropReason += "; " + stoppedReason("on the code the adversaries saw", why, sr.Output)
		return nil
	}
	f.Status, f.DropReason, f.FixedBeforeVerify = state.InterrogateFixed, "", true
	f.Verify = &state.CommandRun{
		Command: f.Command, ExitCode: sr.ExitCode, TimedOut: sr.TimedOut,
		Setup: setup, RunAt: time.Now().UTC().Format(time.RFC3339),
	}
	f.Recheck = cr
	return nil
}

func executeInterrogateRecheck(root, recipeID string, timeoutSec int, sink io.Writer) (*state.InterrogateRun, error) {
	return executeInterrogateRecheckWith(root, recipeID, "", timeoutSec, sink)
}

// executeInterrogateRecheckWith reruns the open and fixed findings on the
// current code.  A repro rerun that stopped on a missing dependency, in a
// copy where the recipe's own tests fail too, is not recorded: the finding
// keeps its status, and the error names it (trial problem #141).  So is a
// rerun that failed without its expect text, the finding's or its pin's,
// before the assertion (bts #34).
func executeInterrogateRecheckWith(root, recipeID, setupFlag string, timeoutSec int, sink io.Writer) (*state.InterrogateRun, error) {
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.VerifiedAt == "" {
		return nil, fmt.Errorf("no verified interrogate run to recheck; run `bts interrogate verify %s` first", recipeID)
	}
	setup := interrogateSetup(root, recipeID, setupFlag, run)
	if setup != "" {
		fmt.Fprintf(sink, "[bts] each rerun's copy runs setup first: %s\n", setup)
	}
	var suspects []suspectRun
	var stopped []stoppedRun
	var timedOut []string
	reruns := map[string]*state.CommandRun{}
	ranPin := map[string]string{} // the pinned test a rerun ran; none for a repro
	// Timed out at verify and stopped before the assertion now: dropped.
	stoppedDrops := map[string]string{}
	var timedOutStopped []string            // timed out at verify, stopped now on changed code
	snaps := map[string]map[string]string{} // the files behind each rerun's fingerprint
	for _, f := range run.Findings {
		if f.Status != state.InterrogateReproduced && f.Status != state.InterrogateFixed {
			continue
		}
		var cr *state.CommandRun
		var out []byte
		expect, suspect := f.Expect, false
		if f.Pin != nil {
			// A pinned finding's own command asserts a refusal the fix
			// replaced; its regression test is what tells (trial problem #83).
			fmt.Fprintf(sink, "\n[bts] recheck %s (pinned): %s\n", f.ID, f.Pin.Command)
			cr, out, err = runRecordedOutput(root, recipeID, f.Pin.Command, timeoutSec, "interrogate-pin-"+f.ID+".log", io.Discard)
			if err == nil {
				printRunLine(sink, root, f.ID, cr.ExitCode, cr.TimedOut,
					filepath.Join(state.LocalPath(root), "recipes", recipeID, "interrogate-pin-"+f.ID+".log"))
				snaps[cr.CodeHash] = snapshotOf(root, recipeID, cr)
			}
			expect = f.Pin.Expect
		} else {
			fmt.Fprintf(sink, "\n[bts] recheck %s: %s\n", f.ID, f.Command)
			var files map[string]string
			cr, out, files, err = rerunFinding(root, recipeID, f, setup, timeoutSec, sink)
			if err == nil {
				snaps[cr.CodeHash] = files
			}
			if err == nil && !cr.Passed() && !cr.TimedOut {
				if why := engine.MissingDependency(out, cr.ExitCode); why != "" {
					suspects = append(suspects, suspectRun{id: f.ID, why: why})
					suspect = true
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.ID, err)
		}
		// A rerun the timeout stopped never reached its assertion either:
		// no verdict, so a fixed finding does not read as reproduced
		// (bts #224).
		if cr.TimedOut {
			fmt.Fprintf(sink, "[bts]   %s %s after %ds: not recorded\n", f.ID, state.TimedOutText, runTimeout(timeoutSec))
			timedOut = append(timedOut, f.ID)
			continue
		}
		// A rerun that failed before its assertion is no verdict: the
		// finding keeps its status and its last recheck (bts #34).  A
		// missing dependency in a copy is told apart by the control run.
		if why := engine.CouldNotRun(out, cr.ExitCode, cr.TimedOut, expect); why != "" && !suspect {
			if neverRan(f) && onCodeOf(root, run, f.Verify, cr) {
				// Its verify rerun timed out, so this is its first run to
				// an end, on the code verify ran: verify's rule applies,
				// and a run that stops before its assertion drops it (bts
				// #229).  On changed code the stop may come from a fix
				// attempt, so it is not recorded and the finding stays
				// open.
				reason := stoppedReason("on a recheck given longer, after timing out at verify", why, out)
				fmt.Fprintf(sink, "[bts]   %s: %s\n", f.ID, reason)
				stoppedDrops[f.ID] = reason
				continue
			}
			fmt.Fprintf(sink, "[bts]   %s stopped before its assertion: %s\n", f.ID, why)
			stopped = append(stopped, stoppedRun{id: f.ID, why: why, tail: lastLines(out, 3)})
			if neverRan(f) {
				timedOutStopped = append(timedOutStopped, f.ID)
			}
			continue
		}
		reruns[f.ID] = cr
		if f.Pin != nil {
			ranPin[f.ID] = f.Pin.Command
		}
	}
	var notRun error
	if len(suspects) > 0 {
		if control := controlCopyRun(root, recipeID, setup, timeoutSec); !control.passed {
			for _, s := range suspects {
				delete(reruns, s.id)
			}
			notRun = couldNotRunError(recipeID, setup, control, suspects, true)
		}
	}
	// The reruns can take minutes, so interrogate.json is read again (trial
	// problem #117): a finding waived or pinned meanwhile keeps what it has.
	fixed, open, dropped := 0, 0, 0
	var changed []string
	err = state.UpdateInterrogateRun(root, recipeID, func(cur *state.InterrogateRun) error {
		for _, f := range cur.Findings {
			if reason, ok := stoppedDrops[f.ID]; ok {
				if !neverRan(f) {
					changed = append(changed, f.ID)
					continue
				}
				f.Status, f.DropReason = state.InterrogateDropped, reason
				dropped++
				continue
			}
			cr, ok := reruns[f.ID]
			if !ok {
				continue
			}
			pin := ""
			if f.Pin != nil {
				pin = f.Pin.Command
			}
			if (f.Status != state.InterrogateReproduced && f.Status != state.InterrogateFixed) || pin != ranPin[f.ID] {
				changed = append(changed, f.ID)
				continue
			}
			// A finding that timed out at verify and passes now is fixed,
			// never dropped, whatever code it ran on: the pass may be the
			// fix of a hang, or of a defect fixed before verify, and a
			// fixed finding stays guarded by later rechecks (bts #229).
			f.Recheck = cr
			switch {
			case cr.Passed():
				f.Status = state.InterrogateFixed
				fixed++
			default:
				f.Status = state.InterrogateReproduced
				open++
			}
		}
		for h, files := range snaps {
			cur.KeepCodeFiles(h, files)
		}
		run = cur
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(changed) > 0 {
		fmt.Fprintf(sink, "\n[bts] %s waived or pinned while the recheck ran; the reruns here were not recorded\n", strings.Join(changed, ", "))
	}
	hash, _ := engine.CodeHash(root, recipeID)
	summary := fmt.Sprintf("recheck: %d fixed, %d open", fixed, open)
	if dropped > 0 {
		summary += fmt.Sprintf(", %d dropped (timed out at verify, then stopped before its assertion on the same code)", dropped)
	}
	if notRun != nil {
		summary += fmt.Sprintf("; %s could not run in a fresh copy", suspectIDs(suspects))
	}
	if len(stopped) > 0 {
		summary += fmt.Sprintf("; %s stopped before the assertion, not recorded", stoppedIDs(stopped))
		se := &stoppedRunsError{
			runs: stopped, kept: "its status and its last recheck", again: "bts interrogate verify " + recipeID + " --recheck",
		}
		if len(timedOutStopped) > 0 {
			// It timed out at verify, so it has no verdict yet, and the code
			// changed since: no rerun here settles it (bts #229).
			se.hint = fmt.Sprintf("%s timed out at verify and has never run to its assertion; the code changed since verify, so a stop now is not taken as verify's no-verdict. "+
				"Make its command reach the assertion on the current code (it may need setup the fix changed), or, if the finding no longer applies, leave it with the user's agreement through `bts interrogate waive %s --finding <id> --reason \"...\"`",
				strings.Join(timedOutStopped, ", "), recipeID)
		}
		notRun = errors.Join(notRun, se)
	}
	if len(timedOut) > 0 {
		ids := strings.Join(timedOut, ", ")
		summary += fmt.Sprintf("; %s timed out, not recorded", ids)
		notRun = errors.Join(notRun, fmt.Errorf("%s %s after %ds, so not recorded: each keeps its status and its last recheck. "+
			"Run `bts interrogate verify %s --recheck --timeout <larger>` to give them longer; if one times out again, run its command by hand, since a hang may be the defect itself",
			ids, state.TimedOutText, runTimeout(timeoutSec), recipeID))
	}
	appendEvidenceChangelog(root, recipeID, "interrogate", summary, hash)
	return run, notRun
}

// stoppedReason is a drop reason for a rerun that failed before its
// assertion (engine.CouldNotRun), with the end of its output.
func stoppedReason(where, why string, out []byte) string {
	return fmt.Sprintf("stopped before its assertion %s (%s); output ends: %s", where, why, lastLines(out, 3))
}

// jsNoTestFiles is what jest and vitest print when no test file matches
// the run's config and pattern (checked on jest 27.5 and vitest 4.1): the
// one no-test case that says the files were never collected, unlike a
// suite that failed to load or tests all skipped.
var jsNoTestFiles = regexp.MustCompile(`No tests? (?:files )?found, exiting with code \d+`)

// notCollectedHint is added to the drop reason of a finding whose command
// found no test file though it brought repro files: the project's runner
// config (jest roots or testMatch, vitest include) left them out (bts #161).
func notCollectedHint(files []string) string {
	return fmt.Sprintf("; the test runner collected none of %s: an adversary puts a test where the project's runner config collects it, "+
		"or names it on the command with that config overridden", strings.Join(files, ", "))
}

func suspectIDs(s []suspectRun) string {
	ids := make([]string, len(s))
	for i := range s {
		ids[i] = s[i].id
	}
	return strings.Join(ids, ", ")
}

func executeInterrogateWaive(root, recipeID, findingID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("--reason is required: why the user agreed to leave it unfixed")
	}
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil {
		return err
	}
	if run == nil {
		return fmt.Errorf("no interrogate run for %s", recipeID)
	}
	for _, f := range run.Findings {
		if f.ID != findingID {
			continue
		}
		// A waived finding's reason can be restated: a later change can make
		// it stale, as the PR review's changes did for true-shark's F-003
		// and F-005 (trial problem #91).  The changelog keeps the old one.
		restated := f.Status == state.InterrogateWaived
		if f.Status != state.InterrogateReproduced && !restated {
			return fmt.Errorf("%s is %s; only a reproduced finding can be waived, or a waived one restated", findingID, f.Status)
		}
		old := f.WaiveReason
		f.Status, f.WaiveReason = state.InterrogateWaived, strings.TrimSpace(reason)
		if err := state.SaveInterrogateRun(root, recipeID, run); err != nil {
			return err
		}
		hash, _ := engine.CodeHash(root, recipeID)
		entry := fmt.Sprintf("waived %s: %s", findingID, f.WaiveReason)
		if restated {
			entry = fmt.Sprintf("waiver of %s restated: %s (was: %s)", findingID, f.WaiveReason, old)
		}
		appendEvidenceChangelog(root, recipeID, "interrogate", entry, hash)
		return nil
	}
	return fmt.Errorf("no finding %s in %s's interrogate run", findingID, recipeID)
}

// storeReproFiles keeps the files a finding's command needs under
// interrogate/repro/<id>/, and returns a drop reason when one is unsafe or
// missing. A repro file may add a test or a script; it may not replace the
// recipe's code, or the "bug" would be one the adversary wrote.
func storeReproFiles(root, recipeID string, f *state.InterrogateFinding, advCopy string, files []string, code map[string]bool) string {
	for _, rel := range files {
		clean := filepath.ToSlash(filepath.Clean(rel))
		if filepath.IsAbs(rel) || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
			return fmt.Sprintf("repro file %q is outside the project", rel)
		}
		if code[clean] {
			return fmt.Sprintf("repro file %s is one of the recipe's code files; a repro may add files, not change the code under test", clean)
		}
		dst := filepath.Join(state.RecipeDir(root, recipeID), "interrogate", "repro", f.ID, filepath.FromSlash(clean))
		if err := copyOne(filepath.Join(advCopy, filepath.FromSlash(clean)), dst); err != nil {
			return fmt.Sprintf("repro file %s could not be kept: %v", clean, err)
		}
		if _, err := os.Stat(dst); err != nil {
			return fmt.Sprintf("repro file %s is missing from the adversary's copy", clean)
		}
		f.ReproFiles = append(f.ReproFiles, clean)
	}
	return ""
}

// rerunFinding runs a finding's command in a fresh copy of the current
// project with its stored repro files, after the setup, and records the run
// with the code fingerprint of the project the copy was taken from.  It
// returns the run's output too, for MissingDependency, and the files behind
// the fingerprint (engine.CodeSnapshot) for the run's record.  The
// fingerprint is read before the copy: read after the run, it named code
// the command never ran on when the project changed meanwhile, and a fix
// taken back during a recheck read as fixed (bts #162's review).
func rerunFinding(root, recipeID string, f *state.InterrogateFinding, setup string, timeoutSec int, sink io.Writer) (*state.CommandRun, []byte, map[string]string, error) {
	hash, files, _ := engine.CodeSnapshot(root, recipeID)
	sr, logPath, err := rerunInCopy(root, recipeID, f, setup, timeoutSec, nil, "interrogate-"+f.ID+".log")
	if err != nil {
		return nil, nil, nil, err
	}
	printRunLine(sink, root, f.ID, sr.ExitCode, sr.TimedOut, logPath)
	return &state.CommandRun{
		Command: f.Command, ExitCode: sr.ExitCode, TimedOut: sr.TimedOut,
		CodeHash: hash, Setup: setup, RunAt: time.Now().UTC().Format(time.RFC3339),
	}, sr.Output, files, nil
}

// snapshotOf is the files behind cr's fingerprint, read now, for a run made
// in the project itself: nil when the code changed while it ran or since,
// so the fingerprint rule judges it.
func snapshotOf(root, recipeID string, cr *state.CommandRun) map[string]string {
	if cr == nil || cr.CodeHashAtStart != "" {
		return nil
	}
	h, files, err := engine.CodeSnapshot(root, recipeID)
	if err != nil || h != cr.CodeHash {
		return nil
	}
	return files
}

// onCodeOf says whether rc ran on the code base ran on: the same
// fingerprint, or the files base recorded unchanged since, which a task
// list that names one more file leaves alone (bts #162).
func onCodeOf(root string, run *state.InterrogateRun, base, rc *state.CommandRun) bool {
	if rc == nil || base == nil || rc.CodeHash == "" || base.CodeHash == "" {
		return false
	}
	stale, _ := engine.RecheckStale(root, run, base, rc.CodeHash)
	return !stale
}

// rerunInCopy runs a finding's command in a fresh copy of the current
// project, changed by prep when one is given, with its stored repro files,
// after the setup.  The output goes to logName under the recipe's local
// directory, whose path it returns.
func rerunInCopy(root, recipeID string, f *state.InterrogateFinding, setup string, timeoutSec int, prep func(dir string) error, logName string) (*shellRun, string, error) {
	dir, err := os.MkdirTemp("", "bts-interrogate-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	if _, err := copyProjectTo(root, dir); err != nil {
		return nil, "", fmt.Errorf("copy project: %w", err)
	}
	if prep != nil {
		if err := prep(dir); err != nil {
			return nil, "", fmt.Errorf("prepare the copy: %w", err)
		}
	}
	store := filepath.Join(state.RecipeDir(root, recipeID), "interrogate", "repro", f.ID)
	for _, rel := range f.ReproFiles {
		if err := copyOne(filepath.Join(store, filepath.FromSlash(rel)), filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			return nil, "", fmt.Errorf("restore repro file %s: %w", rel, err)
		}
	}
	if err := runCopySetup(dir, setup, timeoutSec, io.Discard); err != nil {
		return nil, "", err
	}
	// The run's output goes to its log only: on true-shark every repro's
	// full build output came before the findings summary (trial problem
	// #87).  The terminal gets one line per finding.
	sr, err := runShellCommand(dir, f.Command, timeoutSec, io.Discard)
	if err != nil {
		return nil, "", fmt.Errorf("run %q: %w", f.Command, err)
	}
	logDir := filepath.Join(state.LocalPath(root), "recipes", recipeID)
	logPath := filepath.Join(logDir, logName)
	if err := os.MkdirAll(logDir, 0755); err == nil {
		_ = os.WriteFile(logPath, sr.Output, 0644)
	}
	return sr, logPath, nil
}

// printRunLine is the one line a rerun prints: its exit and where its
// output went.
func printRunLine(sink io.Writer, root, id string, exit int, timedOut bool, logPath string) {
	rel, err := filepath.Rel(root, logPath)
	if err != nil {
		rel = logPath
	}
	if timedOut {
		fmt.Fprintf(sink, "[bts]   %s: timed out, output in %s\n", id, rel)
		return
	}
	fmt.Fprintf(sink, "[bts]   %s: exit=%d, output in %s\n", id, exit, rel)
}

func countFindings(run *state.InterrogateRun) (reproduced, dropped int) {
	for _, f := range run.Findings {
		switch f.Status {
		case state.InterrogateReproduced:
			reproduced++
		case state.InterrogateDropped:
			dropped++
		}
	}
	return
}

func printInterrogateFindings(run *state.InterrogateRun) {
	fmt.Println("\n[bts] interrogate findings:")
	if len(run.Findings) == 0 {
		fmt.Println("  none reported")
		return
	}
	for _, f := range run.Findings {
		line := fmt.Sprintf("  %s %-10s %s — %s", f.ID, f.Status, f.Adversary, f.Title)
		if f.DropReason != "" {
			line += " (" + f.DropReason + ")"
		}
		if f.FixedBeforeVerify && f.Status == state.InterrogateFixed {
			line += " (fixed before verify: failed on the code the adversaries saw)"
		}
		if f.Status == state.InterrogateReproduced && f.Recheck == nil && f.Verify != nil && f.Verify.TimedOut {
			line += " (" + state.TimedOutText + " at verify: no verdict yet; recheck with a larger --timeout)"
		}
		fmt.Println(line)
	}
}

// neverRan reports whether a finding's only run is a verify rerun the
// timeout stopped: it is open with no verdict, and no recheck has run it
// to an end (bts #229).
func neverRan(f *state.InterrogateFinding) bool {
	return f.Status == state.InterrogateReproduced && f.Pin == nil && f.Recheck == nil && f.Verify != nil && f.Verify.TimedOut
}

// checkInterrogateRecords is `bts doctor`'s view of a recipe's interrogate
// run: the fixed findings closed by a pin that placed its revert with less
// context before bts #268 (bts #299).  Gate interrogate_clean names them
// too, but a completed recipe's gates no longer run.
func checkInterrogateRecords(root, recipeID string) []doctorIssue {
	run, err := state.LoadInterrogateRun(root, recipeID)
	if err != nil || run == nil {
		return nil
	}
	var placed []string
	for _, f := range run.Findings {
		if f.Status == state.InterrogateFixed && f.Pin != nil && f.Pin.Revert.Placed() {
			placed = append(placed, f.ID)
		}
	}
	if len(placed) == 0 {
		return nil
	}
	return []doctorIssue{{
		level:   "warning",
		section: "verification",
		message: fmt.Sprintf("the pin that closed %s placed its revert with less context (git apply -C1 or -C0, before bts #268), "+
			"so it may have reverted other lines than the fix, and its failing test shows nothing about the fix", strings.Join(placed, ", ")),
		fix: fmt.Sprintf("pin each again with a revert that applies as written: `bts interrogate pin %s --finding <id> --cmd \"<its test>\" --revert <file> --expect \"<its test id>\"`, "+
			"starting from the revert stored for it, interrogate/pins/<id>.patch in the recipe's directory", recipeID),
	}}
}

// checkCannotRecheck refuses to pin a fixed finding whose recheck still
// works: its command (or its pinned test) runs to an end, so a pin would
// only hide what a recheck says.  Passing, it needs no pin; failing at its
// assertion, the fix regressed and a recheck must reopen it.  Only a run
// that stops before its assertion (a refactor removed what it drove) can
// be replaced by a regression test (bts #109).
func checkCannotRecheck(root, recipeID string, f *state.InterrogateFinding, o pinOptions, sink io.Writer) error {
	var cr *state.CommandRun
	var out []byte
	var err error
	expect := f.Expect
	// A pin whose revert was placed with less context before bts #268
	// shows nothing about the fix, so a test that still passes may pin it
	// again; one that now fails at its assertion is still a regression
	// (bts #299).
	placed := f.Pin != nil && f.Pin.Revert.Placed()
	switch {
	case f.Pin != nil:
		if placed {
			fmt.Fprintf(sink, "[bts] %s's pin placed its revert with less context: a new revert replaces it unless its pinned test now fails at its assertion: %s\n", f.ID, f.Pin.Command)
		} else {
			fmt.Fprintf(sink, "[bts] %s is fixed: its pinned test must no longer run to be pinned again: %s\n", f.ID, f.Pin.Command)
		}
		cr, out, err = runRecordedOutput(root, recipeID, f.Pin.Command, o.TimeoutSec, "interrogate-pin-"+f.ID+".log", io.Discard)
		expect = f.Pin.Expect
	default:
		fmt.Fprintf(sink, "[bts] %s is fixed: its command must no longer run to be pinned: %s\n", f.ID, f.Command)
		cr, out, _, err = rerunFinding(root, recipeID, f, copySetup(root, recipeID, o.Setup), o.TimeoutSec, sink)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", f.ID, err)
	}
	// The order is the recheck's: a run that ran no test, whatever its
	// exit, is a stop, and only then does a pass count.
	stopped := engine.CouldNotRun(out, cr.ExitCode, cr.TimedOut, expect) != ""
	switch {
	case cr.TimedOut:
		return fmt.Errorf("%s: its recheck %s after %ds, so it shows nothing; pin it again with a larger --timeout", f.ID, state.TimedOutText, runTimeout(o.TimeoutSec))
	case stopped && f.Pin == nil && engine.MissingDependency(out, cr.ExitCode) != "":
		// What it misses may be the copy's (no setup) rather than the
		// target the code removed; the recheck's control run tells them
		// apart, and so does this.
		setup := copySetup(root, recipeID, o.Setup)
		// With no recorded test command there is nothing to compare
		// with, and the pin's own revert proof still has to hold.
		if control := controlCopyRun(root, recipeID, setup, o.TimeoutSec); control.ok && !control.passed {
			return fmt.Errorf("%s: its command misses a dependency in a fresh copy (%s). %s So the copy may lack setup rather than the code its target: "+
				"give the copies a setup (`--setup`, or implement.setup_cmd) and pin again", f.ID, engine.MissingDependency(out, cr.ExitCode), control.detail)
		}
		return nil
	case stopped:
		return nil
	case cr.Passed() && placed:
		return nil
	case cr.Passed():
		return fmt.Errorf("%s is fixed and its recheck still passes, so it needs no pin; run `bts interrogate verify %s --recheck` to refresh it", f.ID, recipeID)
	case strings.TrimSpace(expect) == "":
		// With no expect text bts cannot tell a regression from a command
		// whose target is gone.
		return fmt.Errorf("%s: its recheck fails (exit %d) and the finding names no expect text, so bts cannot tell a regression from a target that is gone. "+
			"Run `bts interrogate verify %s --recheck`: it reopens the finding, which you then fix, or pin with this regression test if the fix stands",
			f.ID, cr.ExitCode, recipeID)
	}
	return fmt.Errorf("%s: its recheck fails at its assertion (exit %d), so the fix regressed; run `bts interrogate verify %s --recheck` to reopen it, and fix it", f.ID, cr.ExitCode, recipeID)
}
