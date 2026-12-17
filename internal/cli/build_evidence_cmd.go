package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// The build recipe's evidence commands. Each runs a command itself and
// records the exit code with the code hash it ran on, so the stop hook
// judges runs rather than an agent's reading of them.
//
//   bts check build <id> --cmd "<typecheck>"              skeleton compiles
//   bts falsifier run <id> --inv INV-NNN --cmd "<test>"   fails on the skeleton
//                                                         (passes, for a [carried] invariant)
//   bts falsifier check <id> [--red]                      reruns every falsifier
//   bts falsifier repoint <id> --inv INV-NNN --cmd "<test>" [--expect "<id>"]
//                                                         follows a renamed or moved test
//   bts falsifier retire <id> --inv INV-NNN --reason "<why>" [--answer "..."] [--undo]
//                                                         retires one whose test is gone (falsifier_retire.go)

func init() {
	checkCmd.AddCommand(checkBuildCmd)
	checkBuildCmd.Flags().String("cmd", "", "Typecheck or build command, run via sh -c at the project root (required)")
	_ = checkBuildCmd.MarkFlagRequired("cmd")
	checkBuildCmd.Flags().Int("timeout", 600, "Seconds before the run is killed")

	rootCmd.AddCommand(falsifierCmd)
	falsifierCmd.AddCommand(falsifierRunCmd, falsifierCheckCmd)
	falsifierRunCmd.Flags().String("inv", "", "Invariant id from domain.md § 2, e.g. INV-003, without a [carried] tag (required)")
	_ = falsifierRunCmd.MarkFlagRequired("inv")
	falsifierRunCmd.Flags().String("cmd", "", "Command that runs this invariant's test only (required)")
	_ = falsifierRunCmd.MarkFlagRequired("cmd")
	falsifierRunCmd.Flags().Int("timeout", 600, "Seconds before the run is killed")
	falsifierRunCmd.Flags().String("expect", "", "The test's id, for a runner whose own count bts does not read (jest, vitest, pytest, go test and dotnet test are read): a run whose output never names it ran no test")
	falsifierCheckCmd.Flags().Bool("red", false, "Expect every falsifier to fail (the skeleton), instead of to pass; a [carried] invariant's is still expected to pass")
	falsifierCheckCmd.Flags().Int("timeout", 600, "Seconds before each run is killed")
	falsifierCmd.AddCommand(falsifierRepointCmd)
	falsifierRepointCmd.Flags().String("inv", "", "Invariant id whose falsifier moved, e.g. INV-003 (required)")
	_ = falsifierRepointCmd.MarkFlagRequired("inv")
	falsifierRepointCmd.Flags().String("cmd", "", "Command that runs the renamed or moved test only (required)")
	_ = falsifierRepointCmd.MarkFlagRequired("cmd")
	falsifierRepointCmd.Flags().String("expect", "", "The test's new id, which a mutation rerun must find in the failing output (required when a mutation, or the test's id from falsifier run --expect, is recorded)")
	falsifierRepointCmd.Flags().Int("timeout", 600, "Seconds before the run is killed")
}

var falsifierRepointCmd = &cobra.Command{
	Use:   "repoint <recipe-id>",
	Short: "Point an invariant's recorded falsifier at its renamed or moved test; the new command must give the recorded result, or pass once the recipe is past the skeleton",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		inv, _ := cmd.Flags().GetString("inv")
		cmdStr, _ := cmd.Flags().GetString("cmd")
		expect, _ := cmd.Flags().GetString("expect")
		timeout, _ := cmd.Flags().GetInt("timeout")
		run, err := executeFalsifierRepoint(root, args[0], inv, cmdStr, expect, timeout, os.Stdout)
		if err != nil {
			return err
		}
		fmt.Println("\n" + repointedLine(inv, cmdStr, run, timeout))
		if ev, err := state.LoadBuildEvidence(root, args[0]); err == nil {
			f := ev.Falsifiers[inv]
			switch {
			case f.Mutation != nil:
				fmt.Printf("[bts] its mutation run proved the old command: run `bts falsifier mutate %s --rerun`\n", args[0])
			case run.Passed() && strings.TrimSpace(f.NotMutable) == "" && !carriedInvariants(root, args[0])[inv]:
				fmt.Printf("[bts] show the new command fails with the guard broken: `bts falsifier mutate %s --inv %s --patch <file> --expect \"<its test id>\"`\n", args[0], inv)
			}
		}
		return nil
	},
}

// executeFalsifierRepoint points an invariant's recorded falsifier at a new
// command, for a test renamed or moved after it was recorded (trial problem
// #76).  `falsifier run` cannot do it once the implementation exists, since
// it records only a test that fails on the skeleton.  The new command must
// give the result of the latest recorded run (green on the implementation,
// red on the skeleton) and replaces that run.  A recorded mutation keeps
// its patch and takes the test's new id as its expected text; the gate
// reads it as stale until `falsifier mutate --rerun` runs it under the new
// command, which is what proves the new command selects a test that can
// fail.
//
// Past the skeleton (bts #82) the new command must pass on the current code
// and is kept as the green run, whatever was recorded last: a falsifier
// recorded red on the skeleton and not yet checked green was compared with
// that red run, so a command that passes on the implementation, as it
// should, was refused.  The skeleton's red run stays as it was recorded,
// and the mutation gate asks the new command to fail with the guard broken.
func executeFalsifierRepoint(root, recipeID, inv, cmdStr, expect string, timeoutSec int, sink io.Writer) (*state.CommandRun, error) {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	f := ev.Falsifiers[inv]
	if f == nil || f.Command == "" {
		return nil, fmt.Errorf("no falsifier recorded for %s: record it with `bts falsifier run %s --inv %s --cmd \"<test command>\"`", inv, recipeID, inv)
	}
	oldCmd, prev, wasGreen := f.Command, f.Red, f.Green != nil
	if wasGreen {
		prev = f.Green
	}
	if prev == nil {
		return nil, fmt.Errorf("%s has no recorded run to compare with: run `bts falsifier check %s` first", inv, recipeID)
	}
	wantGreen := wasGreen || pastTheSkeleton(r.Phase)
	expect = strings.TrimSpace(expect)
	if f.Mutation != nil && expect == "" {
		return nil, fmt.Errorf("%s has a mutation run that expects %q in the failing output: pass --expect with the moved test's id", inv, f.Mutation.Expect)
	}
	// A falsifier recorded with its test's id (--expect, for a runner bts
	// does not read) keeps one, so the moved test's id comes with it.
	hasExpect := f.Expect != ""
	if hasExpect && expect == "" {
		return nil, fmt.Errorf("%s was recorded with its test's id %q: pass --expect with the moved test's id", inv, f.Expect)
	}
	runExpect := ""
	if hasExpect {
		runExpect = expect
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	run, out, noResult, err := runFalsifierRecorded(root, recipeID, cmdStr, runExpect, wrap, timeoutSec, "falsifier-"+inv+".log", sink)
	if err != nil {
		return nil, err
	}
	if noResult != "" {
		return nil, fmt.Errorf("%s: nothing was changed, since the new command never reached its test: %s", inv, noResult)
	}
	if why := engine.NoTestFor(out, run.ExitCode, runExpect); why != "" && !run.TimedOut {
		return nil, fmt.Errorf("%s: the new command ran no test (%s), exit %d; nothing was changed: %w", inv, why, run.ExitCode, errRanNoTest)
	}
	if wantGreen && run.TimedOut {
		return nil, fmt.Errorf("%s: the new command timed out after %ds (killed while still running), so it did not pass; nothing was changed. "+
			"Rerun it, with a larger --timeout if it needs one", inv, runTimeout(timeoutSec))
	}
	if !wantGreen && !run.TimedOut {
		if why := engine.FailedBeforeAssertion(out, run.ExitCode); why != "" {
			return nil, fmt.Errorf("%s: the new command (exit %d): %s; nothing was changed: %w", inv, run.ExitCode, why, errRedForTheWrongReason)
		}
	}
	if run.Passed() != wantGreen {
		want := "fail, as the recorded run does"
		switch {
		case wasGreen:
			want = "pass, as the recorded run does"
		case wantGreen:
			want = fmt.Sprintf("pass on the implementation (the recipe is in phase %s, past the skeleton)", r.Phase)
		}
		return nil, fmt.Errorf("%s: the new command must %s (exit %d); nothing was changed", inv, want, run.ExitCode)
	}
	// Read again after the run (trial problem #117): a falsifier recorded
	// anew meanwhile is not the one this run was compared with.
	var unretired *state.Retirement
	err = state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		f := ev.Falsifiers[inv]
		if f == nil || f.Command != oldCmd || (f.Green != nil) != wasGreen {
			return fmt.Errorf("%s's falsifier was recorded again while the new command ran; nothing was changed", inv)
		}
		// A retired falsifier whose new command passes has its test back,
		// under a new name (bts #28).
		if f.IsRetired() && run.Passed() {
			unretired, f.Retired = f.Retired, nil
		}
		f.Command = cmdStr
		if wantGreen {
			f.Green = run
		} else {
			f.Red = run
		}
		if f.Mutation != nil {
			f.Mutation.Expect = expect
		}
		if hasExpect {
			f.Expect = expect
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save build evidence: %w", err)
	}
	result := fmt.Sprintf("%s repointed %s", inv, changelogExit(run))
	if unretired != nil {
		result += "; retirement cleared"
		fmt.Fprintf(sink, "\n[bts] %s counts again: its new command passes (it was retired: %s)\n", inv, unretired.Reason)
	}
	appendEvidenceChangelog(root, recipeID, "falsify", result, run.CodeHash)
	return run, nil
}

var checkBuildCmd = &cobra.Command{
	Use:   "build <recipe-id>",
	Short: "Run the skeleton's typecheck or build and record the result (build recipe)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		cmdStr, _ := cmd.Flags().GetString("cmd")
		timeout, _ := cmd.Flags().GetInt("timeout")
		run, err := executeBuildCheck(root, args[0], cmdStr, timeout, os.Stdout)
		if err != nil {
			return err
		}
		fmt.Println("\n" + skeletonBuildLine(run, timeout))
		if !run.Passed() {
			os.Exit(1)
		}
		return nil
	},
}

var falsifierCmd = &cobra.Command{
	Use:     "falsifier",
	Short:   "Record and rerun the tests that would prove each invariant false (build recipe)",
	GroupID: "tools",
}

var falsifierRunCmd = &cobra.Command{
	Use:   "run <recipe-id>",
	Short: "Run one invariant's test on the skeleton; it must fail (pass, if carried), and the run is recorded",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		inv, _ := cmd.Flags().GetString("inv")
		cmdStr, _ := cmd.Flags().GetString("cmd")
		expect, _ := cmd.Flags().GetString("expect")
		timeout, _ := cmd.Flags().GetInt("timeout")
		run, err := executeFalsifierRecord(root, args[0], inv, cmdStr, expect, timeout, os.Stdout)
		if err != nil {
			return err
		}
		if run.Passed() {
			fmt.Printf("\n[bts] %s (carried) green on the current code → build-evidence.json\n", inv)
			return nil
		}
		fmt.Println("\n" + falsifierRedLine(inv, run, timeout))
		return nil
	},
}

var falsifierCheckCmd = &cobra.Command{
	Use:   "check <recipe-id>",
	Short: "Rerun every recorded falsifier: expect green (or red with --red) and record the runs",
	Args:  cobra.ExactArgs(1),
	// A falsifier that stopped before its test is a finding, not a usage
	// mistake.
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		red, _ := cmd.Flags().GetBool("red")
		timeout, _ := cmd.Flags().GetInt("timeout")
		results, err := executeFalsifierCheck(root, args[0], red, timeout, os.Stdout)
		var stopped *stoppedRunsError
		if err != nil && !errors.As(err, &stopped) {
			return err
		}
		want := "green"
		if red {
			want = "red"
		}
		carried := carriedInvariants(root, args[0])
		fmt.Printf("\n[bts] falsifiers, expecting %s:\n", want)
		bad := writeFalsifierCheck(os.Stdout, results, carried, red, timeout)
		if stopped != nil {
			for _, s := range stopped.runs {
				fmt.Printf("  %-10s stopped before its test, not recorded\n", s.id)
			}
		}
		if ev, lerr := state.LoadBuildEvidence(root, args[0]); lerr == nil {
			for _, id := range engine.RetiredInvariants(ev) {
				fmt.Printf("  %-10s retired (%s), not run\n", id, ev.Falsifiers[id].Retired.Reason)
			}
		}
		if bad > 0 {
			fmt.Printf("[bts] %d of %d not %s\n", bad, len(results), want)
		}
		if stopped != nil {
			return stopped
		}
		if bad > 0 {
			os.Exit(1)
		}
		return nil
	},
}

// runRecorded runs cmdStr at the project root, keeps its output in
// .bts/local/recipes/<id>/<logName>, and returns the run stamped with the
// code hash at the time.
func runRecorded(root, recipeID, cmdStr string, timeoutSec int, logName string, sink io.Writer) (*state.CommandRun, error) {
	run, _, err := runRecordedOutput(root, recipeID, cmdStr, timeoutSec, logName, sink)
	return run, err
}

// runRecordedOutput is runRecorded that returns the run's output too, for
// engine.CouldNotRun.
func runRecordedOutput(root, recipeID, cmdStr string, timeoutSec int, logName string, sink io.Writer) (*state.CommandRun, []byte, error) {
	cr, run, err := runRecordedOpts(root, recipeID, cmdStr, timeoutSec, shellOpts{}, logName, sink)
	if err != nil {
		return nil, nil, err
	}
	return cr, run.Output, nil
}

// runFalsifierRecorded is runRecordedOutput for a falsifier's command at
// the project root, inside the project's run.wrap (bts #83), with the
// start file the wrapper touches once it holds its lock.  The record keeps
// the command as given, which the gates compare with the falsifier's.
// expect is the test's id, when one is known.  noResult is why the run is
// no result (notStarted), which the caller records nothing for.
func runFalsifierRecorded(root, recipeID, cmdStr, expect, wrap string, timeoutSec int, logName string, sink io.Writer) (cr *state.CommandRun, out []byte, noResult string, err error) {
	wrapper := ""
	if wrap != "" {
		wrapper = warnSelfWrap(sink, wrap, cmdStr)
	}
	judge := func(run *shellRun) string { return notStarted(run, timeoutSec, cmdStr, expect, wrapper) }
	cr, run, noResult, err := runRecordedJudged(root, recipeID, cmdStr, timeoutSec, wrappedFalsifierOpts(wrap, nil), logName, sink, judge)
	if err != nil {
		return nil, nil, "", err
	}
	return cr, run.Output, noResult, nil
}

// runRecordedOpts is runRecordedOutput with a start signal and a wait
// budget (shellOpts), returning the shell run, which says whether the
// command signalled its start or was stopped while waiting.
func runRecordedOpts(root, recipeID, cmdStr string, timeoutSec int, o shellOpts, logName string, sink io.Writer) (*state.CommandRun, *shellRun, error) {
	cr, run, _, err := runRecordedJudged(root, recipeID, cmdStr, timeoutSec, o, logName, sink, nil)
	return cr, run, err
}

// runRecordedJudged is runRecordedOpts with judge, which says why a run is
// no result ("" when it is one); a nil judge takes every run.  The reason
// comes back with the run.
func runRecordedJudged(root, recipeID, cmdStr string, timeoutSec int, o shellOpts, logName string, sink io.Writer, judge func(*shellRun) string) (*state.CommandRun, *shellRun, string, error) {
	if cmdStr == "" {
		return nil, nil, "", errors.New("--cmd is required")
	}
	formatBeforeRecord(root, timeoutSec)
	before, _ := engine.CodeHash(root, recipeID)
	run, err := runShellCommandOpts(context.Background(), root, cmdStr, o, timeoutSec, sink)
	if err != nil {
		return nil, nil, "", fmt.Errorf("run %q: %w", cmdStr, err)
	}
	noResult := ""
	if judge != nil {
		noResult = judge(run)
	}
	// A run that records nothing (stopped while waiting, not driven, no
	// result) keeps its log apart, so the log of the run that stands stays
	// readable.
	if run.StoppedWaiting || notDriven(run) || noResult != "" {
		logName = strings.TrimSuffix(logName, ".log") + ".not-recorded.log"
	}
	logDir := filepath.Join(state.LocalPath(root), "recipes", recipeID)
	if err := os.MkdirAll(logDir, 0755); err == nil {
		_ = os.WriteFile(filepath.Join(logDir, logName), run.Output, 0644)
	}
	// The hash and the files behind it, from one read (bts #271).
	hash, files, herr := engine.CodeSnapshot(root, recipeID)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v (this run records none)\n", herr)
	}
	run.CodeFiles = files
	warnIfRunMovedFingerprint(before, hash)
	cr := &state.CommandRun{
		Command:  cmdStr,
		ExitCode: run.ExitCode,
		TimedOut: run.TimedOut,
		CodeHash: hash,
		RunAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if before != "" && hash != "" && before != hash {
		cr.CodeHashAtStart = before
	}
	return cr, run, noResult, nil
}

// formatBeforeRecord runs implement.format_cmd, when the project sets one,
// before a recorded command and before its fingerprint is taken.  A build
// that formats its own sources (CSharpier.MsBuild) rewrote whatever the
// previous command had left unformatted, so each recorded run moved the
// fingerprint and the one before it went stale (trial problem #69).  With
// the formatter run first, every command sees and records formatted code.
// A failing formatter is reported and the command runs anyway.
func formatBeforeRecord(root string, timeoutSec int) {
	cfg, err := engine.LoadSettings(root)
	if err != nil || strings.TrimSpace(cfg.Implement.FormatCmd) == "" {
		return
	}
	run, err := runShellCommand(root, cfg.Implement.FormatCmd, timeoutSec, io.Discard)
	if w := formatWarning(run, err, timeoutSec); w != "" {
		fmt.Fprintln(os.Stderr, w)
	}
}

// formatWarning is the warning formatBeforeRecord prints for a formatter
// that did not pass, or "" for one that did.
func formatWarning(run *shellRun, err error, timeoutSec int) string {
	switch {
	case err != nil:
		return fmt.Sprintf("[bts] warning: implement.format_cmd could not run: %v", err)
	case run.TimedOut:
		return fmt.Sprintf("[bts] warning: implement.format_cmd timed out after %ds; the fingerprint may move on the next build", runTimeout(timeoutSec))
	case run.ExitCode != 0:
		return fmt.Sprintf("[bts] warning: implement.format_cmd exited %d; the fingerprint may move on the next build", run.ExitCode)
	}
	return ""
}

// A run the timeout killed is reported as one, not by its exit 137: it was
// still running, so it neither passed nor failed on its own (bts #107,
// #191).  Each recorded run still counts as the run it is: not a pass, and
// on the skeleton the red gate's red, which the line shows to be a timeout.

// timedOutNote names a run the timeout killed, with the limit it had.
func timedOutNote(timeoutSec int) string {
	return fmt.Sprintf("TIMED OUT after %ds (killed while still running; rerun it, with a larger --timeout if it needs one)", runTimeout(timeoutSec))
}

// redByTimeoutNote names a timed-out run `falsifier check --red` kept as
// red on the skeleton.
func redByTimeoutNote(timeoutSec int) string {
	return fmt.Sprintf("red only by timing out after %ds (the test never finished)", runTimeout(timeoutSec))
}

// changelogExit is the exit part of a changelog result, which says when the
// run timed out.
func changelogExit(run *state.CommandRun) string {
	return state.ExitText(run.ExitCode, run.TimedOut)
}

// skeletonBuildLine is the line `bts check build` prints for the run it
// recorded.
func skeletonBuildLine(run *state.CommandRun, timeoutSec int) string {
	if run.TimedOut {
		return fmt.Sprintf("[bts] skeleton build recorded: exit=%d %s → build-evidence.json", run.ExitCode, timedOutNote(timeoutSec))
	}
	return fmt.Sprintf("[bts] skeleton build recorded: exit=%d → build-evidence.json", run.ExitCode)
}

// repointedLine is the line `bts falsifier repoint` prints for the run it
// kept.  Only a red run can have timed out: a green one passed.
func repointedLine(inv, cmdStr string, run *state.CommandRun, timeoutSec int) string {
	if run.TimedOut {
		return fmt.Sprintf("[bts] %s now runs %q, red only by timing out after %ds (exit=%d; the test never finished) → build-evidence.json",
			inv, cmdStr, runTimeout(timeoutSec), run.ExitCode)
	}
	return fmt.Sprintf("[bts] %s now runs %q (exit=%d) → build-evidence.json", inv, cmdStr, run.ExitCode)
}

// falsifierRedLine is the line `bts falsifier run` prints for a run it
// recorded red.
func falsifierRedLine(inv string, run *state.CommandRun, timeoutSec int) string {
	if run.TimedOut {
		return fmt.Sprintf("[bts] %s red on the skeleton only by timing out after %ds (exit=%d; the test never finished) → build-evidence.json",
			inv, runTimeout(timeoutSec), run.ExitCode)
	}
	return fmt.Sprintf("[bts] %s red on the skeleton (exit=%d) → build-evidence.json", inv, run.ExitCode)
}

// warnIfRunMovedFingerprint warns when a recorded command changed the code
// fingerprint itself. The run is stamped with the code as it left it, but
// a command that writes into the fingerprinted files moves the fingerprint
// on every run, so each recorded run makes the others stale.
func warnIfRunMovedFingerprint(before, after string) {
	if before != "" && after != "" && before != after {
		fmt.Fprintf(os.Stderr, "[bts] warning: this command changed files the code fingerprint covers. "+
			"Keep what it writes under .verify/ or a gitignored path, or every other run compared with it reads as stale.\n")
	}
}

func executeBuildCheck(root, recipeID, cmdStr string, timeoutSec int, sink io.Writer) (*state.CommandRun, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	run, err := runRecorded(root, recipeID, cmdStr, timeoutSec, "skeleton-build.log", sink)
	if err != nil {
		return nil, err
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	ev.Skeleton = run
	if err := state.SaveBuildEvidence(root, recipeID, ev); err != nil {
		return nil, fmt.Errorf("save build evidence: %w", err)
	}
	appendEvidenceChangelog(root, recipeID, "skeleton", "build "+changelogExit(run), run.CodeHash)
	return run, nil
}

// errFalsifierPassed is returned, and nothing recorded, when a falsifier
// passes on the skeleton: a test that cannot fail before the code exists
// does not test the invariant. The message names the way out for an
// invariant the code already keeps, the case that hit this wall in every
// change recipe tried (trial problem #41).
var errFalsifierPassed = errors.New("the test passed on the skeleton, so it does not test the invariant yet; make it assert the invariant's outcome. " +
	"If the invariant is one earlier work established and this change keeps, mark it `[carried]` in its domain.md § 2 ID cell; its test is then recorded passing")

// errCarriedFailed is returned, and nothing recorded, when a carried
// invariant's test fails: a carried invariant is one the code already
// keeps, so its test passes before the change and must keep passing.
var errCarriedFailed = errors.New("the invariant is carried, so its test must pass on the code as it is now; it failed. " +
	"Point --cmd at the existing test that holds it, or restore the behaviour the skeleton broke")

// executeFalsifierRed records an invariant's falsifier. For an invariant
// the recipe introduces the run must fail, and is kept as the red run. For
// one domain.md marks `[carried]` it must pass, and is kept as the green
// run: the code already keeps that invariant, so a red-first rule could
// only refuse its test (trial problem #41).
//
// Past the skeleton, an introduced invariant whose falsifier is recorded is
// not recorded again: its test now passes, which this command refuses, and
// a red record would drop its green and mutation runs.  The refusal names
// `bts falsifier repoint`, which moves the command (bts #69).
func executeFalsifierRed(root, recipeID, inv, cmdStr string, timeoutSec int, sink io.Writer) (*state.CommandRun, error) {
	return executeFalsifierRecord(root, recipeID, inv, cmdStr, "", timeoutSec, sink)
}

// errRedForTheWrongReason is returned, and nothing recorded, when an
// introduced invariant's test failed before any test could fail at its
// assertion: a module that does not import, a build that does not compile,
// a missing dependency (bts #167).  That failure says nothing about the
// invariant, and the gate would read it as red.
var errRedForTheWrongReason = errors.New("the run failed before its test could fail at the invariant's assertion, so it is not red for the " +
	"invariant's reason; make the skeleton import and build, so the test fails at its own assertion, then record it again")

// errRanNoTest is returned, and nothing recorded, when a falsifier's
// command executed no test (bts #28): its exit code says nothing about the
// invariant, whichever way it went.
var errRanNoTest = errors.New("a command that selects no test proves nothing either way; " +
	"point --cmd at the invariant's test alone, by a name or path nothing else matches")

// executeFalsifierRecord is executeFalsifierRed with the test's id
// (--expect), recorded with the falsifier for a runner whose own count bts
// does not read: a run whose output never names it ran no test.
func executeFalsifierRecord(root, recipeID, inv, cmdStr, expect string, timeoutSec int, sink io.Writer) (*state.CommandRun, error) {
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	introduced, carried, err := engine.DomainInvariantKinds(filepath.Join(state.RecipeDir(root, recipeID), "domain.md"))
	if err != nil {
		return nil, fmt.Errorf("read domain.md invariants: %w", err)
	}
	isCarried := containsString(carried, inv)
	if !isCarried && !containsString(introduced, inv) {
		return nil, fmt.Errorf("%s is not an invariant in domain.md § 2 (declared: %v)", inv, append(introduced, carried...))
	}
	if !isCarried && pastTheSkeleton(r.Phase) {
		if ev, lerr := state.LoadBuildEvidence(root, recipeID); lerr == nil && ev.Falsifiers[inv] != nil && ev.Falsifiers[inv].Command != "" {
			return nil, fmt.Errorf("%s's falsifier is recorded (%q), and the recipe is in phase %s, past the skeleton, where its test passes: "+
				"`falsifier run` records a test that fails on the skeleton, and nothing was run. To move it to another command, run "+
				"`bts falsifier repoint %s --inv %s --cmd %q` (add --expect \"<test id>\" when a mutation run is recorded); the new "+
				"command must pass on the implementation, and `bts falsifier mutate` then shows it fails with the guard broken",
				inv, ev.Falsifiers[inv].Command, r.Phase, recipeID, inv, cmdStr)
		}
	}
	expect = strings.TrimSpace(expect)
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	run, out, noResult, err := runFalsifierRecorded(root, recipeID, cmdStr, expect, wrap, timeoutSec, "falsifier-"+inv+".log", sink)
	if err != nil {
		return nil, err
	}
	if noResult != "" {
		return nil, fmt.Errorf("%s: nothing was recorded, since the command never reached its test: %s", inv, noResult)
	}
	if why := engine.NoTestFor(out, run.ExitCode, expect); why != "" && !run.TimedOut {
		return nil, fmt.Errorf("%s: the command ran no test (%s), exit %d; nothing was recorded: %w", inv, why, run.ExitCode, errRanNoTest)
	}
	switch {
	case isCarried && run.TimedOut:
		return nil, fmt.Errorf("%s: the test timed out after %ds (killed while still running), so it did not pass; nothing was recorded. "+
			"Rerun it, with a larger --timeout if it needs one", inv, runTimeout(timeoutSec))
	case isCarried && !run.Passed():
		return nil, fmt.Errorf("%s (exit %d): %w", inv, run.ExitCode, errCarriedFailed)
	case !isCarried && run.Passed():
		return nil, fmt.Errorf("%s: %w", inv, errFalsifierPassed)
	case !isCarried && !run.TimedOut:
		if why := engine.FailedBeforeAssertion(out, run.ExitCode); why != "" {
			return nil, fmt.Errorf("%s (exit %d): %s; nothing was recorded: %w", inv, run.ExitCode, why, errRedForTheWrongReason)
		}
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	result := fmt.Sprintf("%s red %s", inv, changelogExit(run))
	// Recording the falsifier anew replaces a retired one (bts #28).
	prev := ev.Falsifiers[inv]
	if isCarried {
		ev.Falsifiers[inv] = &state.Falsifier{Command: cmdStr, Green: run, Expect: expect}
		result = fmt.Sprintf("%s carried green exit=%d", inv, run.ExitCode)
	} else {
		ev.Falsifiers[inv] = &state.Falsifier{Command: cmdStr, Red: run, Expect: expect}
	}
	if err := state.SaveBuildEvidence(root, recipeID, ev); err != nil {
		return nil, fmt.Errorf("save build evidence: %w", err)
	}
	if prev.IsRetired() {
		result += "; retirement cleared"
		fmt.Fprintf(sink, "\n[bts] %s counts again (it was retired: %s)\n", inv, prev.Retired.Reason)
	}
	appendEvidenceChangelog(root, recipeID, "falsify", result, run.CodeHash)
	return run, nil
}

// pastTheSkeleton reports a phase in which the implementation exists, so an
// introduced invariant's falsifier is expected to pass, not to fail.
func pastTheSkeleton(phase string) bool {
	return state.IsImplementPhase(phase) || phase == "complete"
}

func executeFalsifierCheck(root, recipeID string, red bool, timeoutSec int, sink io.Writer) (map[string]*state.CommandRun, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	if len(ev.Falsifiers) == 0 {
		return nil, fmt.Errorf("no falsifiers recorded; record each with `bts falsifier run %s --inv <id> --cmd \"<test>\"`", recipeID)
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	// A carried invariant's test is expected to pass on the skeleton too,
	// so under --red its rerun is still its green run (trial problem #41).
	carried := carriedInvariants(root, recipeID)
	results := map[string]*state.CommandRun{}
	var stopped []stoppedRun
	var retired []string
	for _, id := range engine.FalsifierIDs(ev) {
		f := ev.Falsifiers[id]
		// A retired falsifier's test is gone, by the user's decision
		// (bts #28); its runs stay as they were.
		if f.IsRetired() {
			fmt.Fprintf(sink, "\n[bts] %s retired (%s), not run\n", id, f.Retired.Reason)
			retired = append(retired, id)
			continue
		}
		fmt.Fprintf(sink, "\n[bts] %s: %s\n", id, f.Command)
		testID := f.Expect
		if testID == "" && f.Mutation != nil {
			testID = f.Mutation.Expect
		}
		run, out, noResult, err := runFalsifierRecorded(root, recipeID, f.Command, testID, wrap, timeoutSec, "falsifier-"+id+".log", sink)
		if err != nil {
			return nil, err
		}
		// A run the wrapper never let reach its test (its lock held
		// elsewhere) is no verdict, and the previous run stands.
		if noResult != "" {
			fmt.Fprintf(sink, "[bts] %s stopped before its test: %s\n", id, noResult)
			stopped = append(stopped, stoppedRun{id: id, why: noResult, lock: true})
			continue
		}
		// A run that selected no test is recorded as such, neither green
		// nor red (bts #28).  Unlike a run that stopped before its test, it
		// is not kept out: its command no longer reaches the test (renamed,
		// moved or removed), and keeping the earlier green would leave the
		// invariant reading green.
		if why := engine.NoTestFor(out, run.ExitCode, f.Expect); why != "" && !run.TimedOut {
			run.NoTests = why
			fmt.Fprintf(sink, "[bts] %s ran no test: %s\n", id, why)
			results[id] = run
			continue
		}
		// A run that stopped before its test is no verdict, and keeps the
		// falsifier's previous run (bts #90).  A mutation's --expect is
		// the test's id, which a run that reached the test prints.
		expect := ""
		if f.Mutation != nil {
			expect = f.Mutation.Expect
		}
		why := engine.CouldNotRun(out, run.ExitCode, run.TimedOut, expect)
		// On the skeleton a red run counts only when a test failed at its
		// assertion: one that stopped at an import or a build is no red
		// run, and the previous one stands (bts #167).
		if why == "" && red && !carried[id] && !run.TimedOut {
			why = engine.FailedBeforeAssertion(out, run.ExitCode)
		}
		if why != "" {
			fmt.Fprintf(sink, "[bts] %s stopped before its test: %s\n", id, why)
			stopped = append(stopped, stoppedRun{id: id, why: why, tail: lastLines(out, 3)})
			continue
		}
		results[id] = run
	}
	// Every falsifier can take minutes, so the evidence is read again and
	// what another command recorded meanwhile is kept (trial problem #117).
	// A falsifier recorded anew with another command keeps its own run, and
	// one retired meanwhile keeps its runs as they were (bts #286).
	var replaced, retiredMeanwhile []string
	err = state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		for _, id := range sortedKeys(results) {
			f := ev.Falsifiers[id]
			if f.IsRetired() {
				retiredMeanwhile = append(retiredMeanwhile, id)
				delete(results, id)
				continue
			}
			if f == nil || f.Command != results[id].Command {
				replaced = append(replaced, id)
				delete(results, id)
				continue
			}
			if red && !carried[id] {
				f.Red = results[id]
			} else {
				f.Green = results[id]
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save build evidence: %w", err)
	}
	if len(replaced) > 0 {
		fmt.Fprintf(sink, "\n[bts] %s recorded again while the check ran; the runs here were not recorded\n", strings.Join(replaced, ", "))
	}
	if len(retiredMeanwhile) > 0 {
		fmt.Fprintf(sink, "\n[bts] %s retired while the check ran; the runs here were not recorded, and each keeps its runs as they were\n", strings.Join(retiredMeanwhile, ", "))
	}
	passed, noTest, timedOut := 0, 0, 0
	for _, run := range results {
		switch {
		case run.NoTests != "":
			noTest++
		case run.Passed():
			passed++
		case run.TimedOut:
			timedOut++
		}
	}
	want := "green"
	if red {
		want = "red"
	}
	result := fmt.Sprintf("expect %s: %d of %d passed", want, passed, len(results))
	if n := countCarried(results, carried); red && n > 0 {
		result += fmt.Sprintf(" (%d carried, expected green)", n)
	}
	if noTest > 0 {
		result += fmt.Sprintf("; %d ran no test", noTest)
	}
	if timedOut > 0 {
		result += fmt.Sprintf("; %d timed out", timedOut)
	}
	if len(retired) > 0 {
		result += fmt.Sprintf("; retired, not run: %s", strings.Join(retired, ", "))
	}
	if len(retiredMeanwhile) > 0 {
		result += fmt.Sprintf("; retired while it ran, not recorded: %s", strings.Join(retiredMeanwhile, ", "))
	}
	if len(stopped) > 0 {
		result += fmt.Sprintf("; %s stopped before the test, not recorded", stoppedIDs(stopped))
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "falsifier-check", result, hash)
	if len(stopped) > 0 {
		again := "bts falsifier check " + recipeID
		if red {
			again += " --red"
		}
		return results, &stoppedRunsError{runs: stopped, kept: "its previous run", again: again}
	}
	return results, nil
}

// carriedInvariants is the set of ids domain.md § 2 marks `[carried]`.
// An unreadable domain.md gives the empty set, so every falsifier is
// judged as an introduced one, as before carried rows existed.
func carriedInvariants(root, recipeID string) map[string]bool {
	set := map[string]bool{}
	_, carried, err := engine.DomainInvariantKinds(filepath.Join(state.RecipeDir(root, recipeID), "domain.md"))
	if err != nil {
		return set
	}
	for _, id := range carried {
		set[id] = true
	}
	return set
}

func countCarried(results map[string]*state.CommandRun, carried map[string]bool) int {
	n := 0
	for id := range results {
		if carried[id] {
			n++
		}
	}
	return n
}

// writeFalsifierCheck prints one line per rerun falsifier, its exit and
// whether it came out as expected, and returns how many did not.  A run
// the timeout killed says so instead of reading as a wrong result by its
// exit 137: it was still running when it was killed (bts #107).  It still
// counts as the run it is: not a pass, and under --red the red gate's
// red, which the line still shows to be a timeout.
func writeFalsifierCheck(w io.Writer, results map[string]*state.CommandRun, carried map[string]bool, red bool, timeoutSec int) int {
	timeoutSec = runTimeout(timeoutSec)
	bad := 0
	for _, id := range sortedKeys(results) {
		r := results[id]
		mark := "ok"
		switch {
		case falsifierRunAsExpected(r, carried[id], red):
			if r.TimedOut {
				mark = redByTimeoutNote(timeoutSec)
			}
		case r.TimedOut:
			mark = timedOutNote(timeoutSec)
			bad++
		case r.NoTests != "":
			mark = "WRONG (ran no test: " + r.NoTests + ")"
			bad++
		default:
			mark = "WRONG"
			bad++
		}
		if carried[id] && red {
			mark += " (carried, expects green)"
		}
		fmt.Fprintf(w, "  %-10s exit=%-3d %s\n", id, r.ExitCode, mark)
	}
	return bad
}

// falsifierRunAsExpected reports whether a rerun came out as its invariant
// expects: an introduced invariant's test fails on the skeleton (--red) and
// passes on the implementation; a carried one's passes on both.  A run
// that ran no test is neither (bts #28).
func falsifierRunAsExpected(run *state.CommandRun, carried, red bool) bool {
	if run.NoTests != "" {
		return false
	}
	if carried {
		return run.Passed()
	}
	return run.Passed() != red
}

func appendEvidenceChangelog(root, recipeID, action, result, hash string) {
	if err := state.AppendChangelog(root, recipeID, &state.ChangelogEntry{
		Action: action, Result: result, ImplHash: hash,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]*state.CommandRun) []string {
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{}}
	for k := range m {
		ev.Falsifiers[k] = nil
	}
	return engine.FalsifierIDs(ev)
}
