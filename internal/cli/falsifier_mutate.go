package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts falsifier mutate: pstack's "able to fail". A falsifier that has only
// been seen failing on the skeleton (at "not implemented") and passing on
// the code proves nothing about its invariant. This breaks the invariant's
// guard in a copy of the project and requires the falsifier to fail there,
// in its own test.
//
//   bts falsifier mutate <id> --inv INV-NNN --patch <file> --expect "<test id>" [--setup "<cmd>"] [--teardown "<cmd>"]
//   bts falsifier mutate <id> --inv INV-NNN --not-mutable "<reason>"
//   bts falsifier mutate <id> --rerun        reapply every stored patch to the current code
//
// The copy isolates files, not what the falsifier's command reaches outside
// it: a local database every worktree shares, rebuilt from the copy's
// mutated migrations, stays so after the copy is gone (bts #78).  A
// teardown runs in the copy after each run, with the mutation undone, and
// the commands there see BTS_MUTATION and BTS_RUN_ID, so a project can
// point the run at a database of its own.  An interrupt stops the run in
// flight, still runs the teardown, and exits 130.

func init() {
	falsifierCmd.AddCommand(falsifierMutateCmd)
	f := falsifierMutateCmd.Flags()
	f.String("inv", "", "Invariant id from domain.md § 2, e.g. INV-003")
	f.String("patch", "", "Path to a file holding a git-style unified diff (a/ and b/ paths) that breaks the invariant's guard in the recipe's code; not the diff text itself")
	f.String("expect", "", "Text the failing run must print: the invariant's own test id")
	f.String("setup", "", "Command run in the copy before the falsifier, e.g. a dependency install (default: implement.setup_cmd, else the feature's setup; with --rerun it replaces each run's stored setup)")
	f.String("teardown", "", "Command run in the copy after each run, with the mutation undone, to undo what the run changed outside the copy, e.g. a reset of a database other worktrees share (default: implement.teardown_cmd, else the feature's teardown; with --rerun it replaces each run's stored teardown)")
	f.String("not-mutable", "", "Record that the invariant has no code guard to break, with the reason")
	f.Bool("rerun", false, "Reapply every stored mutation to the current code and rerun its falsifier")
	f.Int("timeout", 600, "Seconds before each run is killed")
}

var falsifierMutateCmd = &cobra.Command{
	Use:   "mutate <recipe-id>",
	Short: "Break an invariant's guard in a copy of the project; its falsifier must fail there (able to fail)",
	Args:  cobra.ExactArgs(1),
	// A refused or survived mutation is a finding, not a usage mistake.
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		id := args[0]
		inv, _ := cmd.Flags().GetString("inv")
		patch, _ := cmd.Flags().GetString("patch")
		expect, _ := cmd.Flags().GetString("expect")
		setup, _ := cmd.Flags().GetString("setup")
		teardown, _ := cmd.Flags().GetString("teardown")
		notMutable, _ := cmd.Flags().GetString("not-mutable")
		rerun, _ := cmd.Flags().GetBool("rerun")
		timeout, _ := cmd.Flags().GetInt("timeout")

		switch {
		case rerun:
			results, err := executeMutateRerunWith(root, id, setup, teardown, timeout, os.Stdout)
			var notRerun *notRerunError
			var stopped *stoppedRunsError
			var torn *teardownError
			if err != nil && !errors.As(err, &notRerun) && !errors.As(err, &stopped) && !errors.As(err, &torn) && !errors.Is(err, errMutationInterrupted) {
				return err
			}
			bad, timedOut := 0, 0
			if len(results) > 0 || stopped != nil {
				fmt.Println("\n[bts] mutations, rerun on the current code:")
			}
			for _, inv := range sortedMutationKeys(results) {
				r := results[inv]
				mark := "killed"
				switch {
				case r.TimedOut:
					// Neither killed nor survived (bts #224).
					mark = "TIMED OUT"
					timedOut++
				case !r.Killed():
					mark = "NOT KILLED"
					bad++
				}
				fmt.Printf("  %-10s exit=%-3d %s\n", inv, r.ExitCode, mark)
				if err := mutationError(inv, r); err != nil {
					fmt.Printf("             %v\n", err)
				}
			}
			if stopped != nil {
				for _, s := range stopped.runs {
					fmt.Printf("  %-10s stopped before its test, not recorded\n", s.id)
				}
			}
			if bad > 0 {
				fmt.Printf("[bts] %d of %d falsifiers did not fail with their guard broken\n", bad, len(results))
			}
			if timedOut > 0 {
				fmt.Printf("[bts] %d of %d mutation runs %s, so they show nothing yet\n", timedOut, len(results), state.TimedOutText)
			}
			exitIfInterrupted(err)
			if err != nil {
				return err
			}
			if bad > 0 || timedOut > 0 {
				os.Exit(1)
			}
			return nil
		case notMutable != "":
			if err := executeMutateNotMutable(root, id, inv, notMutable); err != nil {
				return err
			}
			fmt.Printf("[bts] %s recorded as not mutable → build-evidence.json\n", inv)
			return nil
		default:
			m, err := executeFalsifierMutate(root, id, mutateOptions{
				Inv: inv, PatchFile: patch, Expect: expect, Setup: copySetup(root, id, setup),
				Teardown: teardown, TimeoutSec: timeout,
			}, os.Stdout)
			// A killed run is recorded even when its teardown failed after it
			// (bts #78): the verdict stands, the error says what to undo.
			if m != nil && m.Killed() {
				fmt.Printf("\n[bts] %s: the falsifier failed in %q with its guard broken (exit=%d) → build-evidence.json\n", inv, m.Expect, m.ExitCode)
			}
			exitIfInterrupted(err)
			return err
		}
	},
}

// exitIfInterrupted ends an interrupted mutation command with exit 130,
// the shell's code for an interrupt, once its teardown has run (bts #78).
func exitIfInterrupted(err error) {
	if errors.Is(err, errMutationInterrupted) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(130)
	}
}

// mutationSignals is the context a mutation command runs under: it ends
// on an interrupt or a termination (Ctrl-C, an agent's tool timeout), so
// the run in flight is stopped and its copy torn down before bts exits,
// rather than bts exiting and leaving the run going on the shared
// database (bts #78).  A test replaces it.
var mutationSignals = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

type mutateOptions struct {
	Inv, PatchFile, Expect, Setup string
	// Teardown is the --teardown flag: executeFalsifierMutate falls back to
	// implement.teardown_cmd, then the feature's (copyTeardown).
	Teardown   string
	TimeoutSec int
}

var (
	errMutationSurvived = errors.New("the falsifier passed with the guard broken, so it does not test the invariant yet; " +
		"make the test assert the invariant's outcome, rerun `bts falsifier check`, then mutate again")
	errMutationUnmatched = errors.New("the run failed, but the --expect text was not in its output; it may have failed at import or in another test. " +
		"Break only the guard, or name the test that should fail with --expect")
	errMutationTimedOut = errors.New("the run " + state.TimedOutText + ", so it shows nothing yet. A broken guard must make the falsifier fail, not hang; " +
		"if the run was still on its way to the assertion, rerun it with a larger --timeout")
	// errMutationInterrupted: an interrupt stopped the run in the copy;
	// its teardown ran and nothing was recorded for it (bts #78).
	errMutationInterrupted = errors.New("interrupted: the run in the copy was stopped, its teardown ran, and nothing was recorded for it")
	// errMutationNoEnvironment: the run stopped for want of a dependency
	// and never reached the guard (bts #81).
	errMutationNoEnvironment = errors.New("the copy holds only what git lists, so what an ignored directory holds " +
		"(node_modules, a virtualenv) is not in it; " + mutationSetupRemedy)
)

// mutationSetupRemedy is how a copy gets its environment.
const mutationSetupRemedy = "give the copy its environment with --setup \"<install command>\" (on --rerun too), " +
	"or set implement.setup_cmd so every copy runs it"

func executeFalsifierMutate(root, recipeID string, o mutateOptions, sink io.Writer) (*state.MutationRun, error) {
	f, _, err := loadFalsifierFor(root, recipeID, o.Inv)
	if err != nil {
		return nil, err
	}
	if f.IsRetired() {
		return nil, retiredTakesNoRun(recipeID, o.Inv, f.Retired.Reason)
	}
	if o.PatchFile == "" {
		return nil, errors.New("--patch is required (or --not-mutable, or --rerun)")
	}
	if strings.TrimSpace(o.Expect) == "" {
		return nil, errors.New("--expect is required: the invariant's own test id, which the failing run must print")
	}
	patch, err := os.ReadFile(o.PatchFile)
	if err != nil {
		// Diff text in place of the path would otherwise fail as a file
		// name that does not exist, with no word on why (bts #139).
		if looksLikeDiffText(o.PatchFile) {
			return nil, fmt.Errorf("--patch takes the path of a file holding the diff, not the diff text: write the diff to a file, e.g. $TMPDIR/%s.patch, and pass its path", o.Inv)
		}
		return nil, fmt.Errorf("read the --patch file: %w", err)
	}
	files, err := checkMutationPatch(root, recipeID, patch)
	if err != nil {
		return nil, err
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	// The patch is stored with the run that records it: a run refused or
	// left unrecorded keeps the earlier run's patch, which a rerun reapplies.
	rel := filepath.ToSlash(filepath.Join("mutations", o.Inv+".patch"))
	ctx, stop := mutationSignals()
	defer stop()
	res, err := runMutation(ctx, root, recipeID, mutationSpec{
		Inv: o.Inv, Command: f.Command, Patch: patch, PatchRel: rel, Files: files,
		Expect: o.Expect, Setup: o.Setup, Teardown: copyTeardown(root, recipeID, o.Teardown), TimeoutSec: o.TimeoutSec, WarnSchema: true,
		Wrap: wrap,
	}, sink)
	if err != nil {
		return nil, errors.Join(err, res.teardownErr())
	}
	m, out := res.Run, res.Output
	if res.NoResult != "" {
		return nil, errors.Join(fmt.Errorf("%s: nothing was recorded, since the falsifier never reached its test in the mutated copy: %s", o.Inv, res.NoResult), res.Teardown)
	}
	// A run that selected no test never reached the broken guard: it is
	// not a falsifier that survived it (bts #28).
	if why := engine.RanNoTest(out, m.ExitCode); why != "" && !m.TimedOut {
		return nil, errors.Join(fmt.Errorf("%s: the falsifier ran no test in the mutated copy (%s), exit %d; nothing was recorded. "+
			"Its command no longer selects the invariant's test: point it there with `bts falsifier repoint %s --inv %s --cmd \"<test command>\"`",
			o.Inv, why, m.ExitCode, recipeID, o.Inv), res.Teardown)
	}
	// Read again after the run, so what another command recorded meanwhile
	// is kept (trial problem #117).
	err = state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		g := ev.Falsifiers[o.Inv]
		if g.IsRetired() {
			return refusal{fmt.Errorf("%s was retired while the mutation ran (%s); nothing was recorded, its patch was not stored, and it keeps its mutation run as it was.  "+
				"To count it again, put it back with `bts falsifier retire %s --inv %s --undo --reason \"<why>\"`, then run the mutation again",
				o.Inv, g.Retired.Reason, recipeID, o.Inv)}
		}
		if g == nil || g.Command != f.Command {
			return refusal{fmt.Errorf("%s's falsifier was recorded again while the mutation ran; run the mutation again", o.Inv)}
		}
		if err := os.MkdirAll(filepath.Join(state.RecipeDir(root, recipeID), "mutations"), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, recipeID), rel), patch, 0644); err != nil {
			return fmt.Errorf("store patch: %w", err)
		}
		g.Mutation, g.NotMutable = m, ""
		return nil
	})
	if err != nil {
		return nil, errors.Join(evidenceErr(err), res.Teardown)
	}
	appendEvidenceChangelog(root, recipeID, "mutate", mutationSummary(o.Inv, m), m.BaseHash)
	return m, errors.Join(mutationError(o.Inv, m), res.Teardown)
}

// refusal is an evidence update refusing what it found changed: no failure
// to save, so it is not reported as one (evidenceErr).
type refusal struct{ error }

func (r refusal) Unwrap() error { return r.error }

// evidenceErr reports an evidence update's error: a refusal as it is, any
// other error as a failure to save.
func evidenceErr(err error) error {
	var r refusal
	if errors.As(err, &r) {
		return r.error
	}
	return fmt.Errorf("save build evidence: %w", err)
}

// retiredTakesNoRun refuses a mutation or a not-mutable reason on a
// retired falsifier, whose runs stay as they were (bts #28, #304).
func retiredTakesNoRun(recipeID, inv, reason string) error {
	return fmt.Errorf("%s's falsifier is retired (%s): the gates skip it and its runs stay as they were, so nothing was recorded.  "+
		"If its test holds the invariant again, put it back with `bts falsifier retire %s --inv %s --undo --reason \"<why>\"`, "+
		"or, where the test moved, with `bts falsifier repoint %s --inv %s --cmd \"<test command>\"`; then run this again",
		inv, reason, recipeID, inv, recipeID, inv)
}

func executeMutateNotMutable(root, recipeID, inv, reason string) error {
	if _, _, err := loadFalsifierFor(root, recipeID, inv); err != nil {
		return err
	}
	why := strings.TrimSpace(reason)
	if why == "" {
		// A blank reason would drop the mutation run and record none.
		return errors.New("--not-mutable needs a reason: why the invariant has no code guard to break")
	}
	// Under the update, so what another command recorded is kept, and a
	// retired falsifier is refused (bts #304).
	err := state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		g := ev.Falsifiers[inv]
		if g.IsRetired() {
			return refusal{retiredTakesNoRun(recipeID, inv, g.Retired.Reason)}
		}
		if g == nil || g.Command == "" {
			return refusal{fmt.Errorf("%s has no falsifier recorded; record it with `bts falsifier run %s --inv %s --cmd \"<test>\"`", inv, recipeID, inv)}
		}
		g.NotMutable, g.Mutation = why, nil
		return nil
	})
	if err != nil {
		return evidenceErr(err)
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "mutate", fmt.Sprintf("%s not mutable: %s", inv, why), hash)
	return nil
}

// executeMutateRerun reapplies every stored mutation.  A non-empty setup
// (--setup) replaces each run's stored setup, as it does on a first run;
// otherwise a run repeats its own, else the project's (copySetup).
func executeMutateRerun(root, recipeID, setupFlag string, timeoutSec int, sink io.Writer) (map[string]*state.MutationRun, error) {
	return executeMutateRerunWith(root, recipeID, setupFlag, "", timeoutSec, sink)
}

// executeMutateRerunWith is executeMutateRerun with --teardown, which
// replaces each run's stored teardown the way --setup replaces its setup
// (bts #78).  A teardown that failed leaves the rerun going: every run is
// recorded, and the error names each teardown to run by hand.
func executeMutateRerunWith(root, recipeID, setupFlag, teardownFlag string, timeoutSec int, sink io.Writer) (map[string]*state.MutationRun, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	results := map[string]*state.MutationRun{}
	var order []string
	// rerunOf is the record each rerun started from.
	rerunOf := map[string]*state.MutationRun{}
	// A stored patch stops applying when the code it broke changes, which
	// is what the rerun is for, and one that changed outside its run is
	// not run (bts #286).  One that cannot run is set aside, and the rest
	// still run and are recorded: on cool-crow the first stale patch ended
	// the rerun and seven finished reruns were lost (trial problem #127).
	notRerun := map[string]string{}
	var stopped []stoppedRun
	var retired []string
	// meanwhile: recorded anew, retired or marked not mutable after the
	// rerun loaded the evidence and before its turn came.
	var meanwhile []string
	var torn []error // teardowns that failed
	// An interrupt stops the run in flight and the rerun with it; the runs
	// that finished are still recorded (bts #78).
	ctx, stop := mutationSignals()
	defer stop()
	var interrupted error
	for _, inv := range engine.FalsifierIDs(ev) {
		if ctx.Err() != nil {
			interrupted = errMutationInterrupted
			break
		}
		f := ev.Falsifiers[inv]
		if f == nil || f.Mutation == nil || f.NotMutable != "" {
			continue
		}
		// A retired falsifier's test is gone, by the user's decision
		// (bts #28); its mutation run stays as it was.
		if f.IsRetired() {
			fmt.Fprintf(sink, "\n[bts] %s retired (%s), not rerun\n", inv, f.Retired.Reason)
			retired = append(retired, inv)
			continue
		}
		prev := f.Mutation
		stored := filepath.Join(state.RecipeDir(root, recipeID), filepath.FromSlash(prev.Patch))
		patch, err := os.ReadFile(stored)
		if err != nil {
			notRerun[inv] = "read stored patch: " + err.Error()
			continue
		}
		fmt.Fprintf(sink, "\n[bts] %s: %s (patch %s)\n", inv, f.Command, prev.Patch)
		setup := strings.TrimSpace(setupFlag)
		if setup == "" {
			setup = prev.Setup
		}
		if setup == "" {
			setup = copySetup(root, recipeID, "")
		}
		teardown := strings.TrimSpace(teardownFlag)
		if teardown == "" {
			teardown = prev.Teardown
		}
		if teardown == "" {
			teardown = copyTeardown(root, recipeID, "")
		}
		// A rerun runs the patch its run recorded, which `mutate --patch`
		// checked when it recorded it.  One that changed since is recorded
		// anew that way, with the files it changes; it is never rerun
		// unchecked under the old record's files (bts #286).  But a
		// mutation recorded anew while an earlier one of this rerun ran has
		// its new patch stored at the same path (bts #269): that is no
		// changed patch, and it keeps what it has now.
		if state.ContentHash(patch) != prev.PatchHash {
			if how := changedMeanwhile(root, recipeID, inv, f.Command, prev); how != "" {
				fmt.Fprintf(sink, "[bts] %s %s while the mutations ran; not rerun, it keeps what it has now\n", inv, how)
				meanwhile = append(meanwhile, inv)
				continue
			}
			why := storedPatchChanged(root, recipeID, inv, stored, prev.Expect, setup, teardown)
			fmt.Fprintf(sink, "[bts] %s not rerun: %s\n", inv, why)
			notRerun[inv] = why
			continue
		}
		// The patch its run recorded is checked again as a first run checks
		// it: one whose file left the recipe's code files, or now reads as a
		// test, would record a kill that `mutate --patch` refuses (bts #304).
		// The files recorded are the ones it changes now.
		files, err := checkMutationPatch(root, recipeID, patch)
		if err != nil {
			// One retired or recorded anew since the rerun loaded it is
			// told so, not sent to a `mutate --patch` that would refuse it.
			if how := changedMeanwhile(root, recipeID, inv, f.Command, prev); how != "" {
				fmt.Fprintf(sink, "[bts] %s %s while the mutations ran; not rerun, it keeps what it has now\n", inv, how)
				meanwhile = append(meanwhile, inv)
				continue
			}
			why := patchNoLongerTaken(root, recipeID, inv, stored, err, prev.Expect, setup, teardown)
			fmt.Fprintf(sink, "[bts] %s not rerun: %s\n", inv, why)
			notRerun[inv] = why
			continue
		}
		res, err := runMutation(ctx, root, recipeID, mutationSpec{
			Inv: inv, Command: f.Command, Patch: patch, PatchRel: prev.Patch, Files: files,
			Expect: prev.Expect, Setup: setup, Teardown: teardown, TimeoutSec: timeoutSec, WarnSchema: true,
			Wrap: wrap,
		}, sink)
		if td := res.teardownErr(); td != nil {
			torn = append(torn, td)
		}
		if errors.Is(err, errMutationInterrupted) {
			interrupted = err
			break
		}
		var setupErr *copySetupError
		if errors.As(err, &setupErr) {
			// The copy's environment failed, not the patch (bts #94).
			fmt.Fprintf(sink, "[bts] %s not rerun: %v\n", inv, err)
			stopped = append(stopped, stoppedRun{id: inv, why: err.Error()})
			continue
		}
		if err != nil {
			fmt.Fprintf(sink, "[bts] %s not rerun: %v\n", inv, err)
			notRerun[inv] = err.Error()
			continue
		}
		m, out := res.Run, res.Output
		if res.NoResult != "" {
			fmt.Fprintf(sink, "[bts] %s stopped before its test: %s\n", inv, res.NoResult)
			stopped = append(stopped, stoppedRun{id: inv, why: res.NoResult, lock: true})
			continue
		}
		// A run that failed without printing the test id it was killed in
		// stopped before its test: the environment failed, and the
		// mutation did not survive (bts #94).  It keeps its previous run.
		if why := engine.CouldNotRun(out, m.ExitCode, m.TimedOut, m.Expect); why != "" {
			fmt.Fprintf(sink, "[bts] %s stopped before its test: %s\n", inv, why)
			stopped = append(stopped, stoppedRun{id: inv, why: why, tail: lastLines(out, 3)})
			continue
		}
		results[inv], rerunOf[inv] = m, prev
		order = append(order, inv)
	}
	if interrupted != nil {
		interrupted = fmt.Errorf("the rerun stopped there; the runs that finished before it are recorded, the rest were not run: %w", interrupted)
	}
	if len(results) == 0 && len(notRerun) == 0 && len(stopped) == 0 && len(retired) == 0 && len(meanwhile) == 0 && interrupted == nil {
		return nil, fmt.Errorf("no mutations recorded; record each with `bts falsifier mutate %s --inv <id> --patch <file> --expect \"<test id>\"`", recipeID)
	}
	if len(results) == 0 {
		return nil, errors.Join(interrupted, rerunErrors(recipeID, notRerun, stopped), errors.Join(torn...))
	}
	// Read again after the runs (trial problem #117): a falsifier recorded
	// anew, given another patch or marked not mutable meanwhile keeps what
	// it has now, and one retired meanwhile keeps its mutation run as it
	// was, as one retired before the rerun does (bts #286).
	var changed, retiredMeanwhile []string
	err = state.UpdateBuildEvidence(root, recipeID, func(ev *state.BuildEvidence) error {
		for _, inv := range order {
			m, f := results[inv], ev.Falsifiers[inv]
			if f.IsRetired() {
				retiredMeanwhile = append(retiredMeanwhile, inv)
				delete(results, inv)
				continue
			}
			if f == nil || f.Command != m.Command || f.NotMutable != "" || !sameMutationRecord(f.Mutation, rerunOf[inv]) {
				changed = append(changed, inv)
				delete(results, inv)
				continue
			}
			f.Mutation = m
		}
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("save build evidence: %w", err), interrupted, errors.Join(torn...))
	}
	if len(changed) > 0 {
		fmt.Fprintf(sink, "\n[bts] %s recorded again while the mutations ran; the runs here were not recorded\n", strings.Join(changed, ", "))
	}
	if len(retiredMeanwhile) > 0 {
		fmt.Fprintf(sink, "\n[bts] %s retired while the mutations ran; the runs here were not recorded, and each keeps its mutation run as it was\n", strings.Join(retiredMeanwhile, ", "))
	}
	killed, timedOut := 0, 0
	for _, m := range results {
		switch {
		case m.TimedOut:
			timedOut++
		case m.Killed():
			killed++
		}
	}
	hash, _ := engine.CodeHash(root, recipeID)
	summary := fmt.Sprintf("rerun: %d of %d killed", killed, len(results))
	if timedOut > 0 {
		summary += fmt.Sprintf(", %d timed out", timedOut)
	}
	if len(notRerun) > 0 {
		summary += fmt.Sprintf("; not rerun: %s", strings.Join(sortedReasonKeys(notRerun), ", "))
	}
	if len(stopped) > 0 {
		summary += fmt.Sprintf("; stopped before the test, not recorded: %s", stoppedIDs(stopped))
	}
	if len(retired) > 0 {
		summary += fmt.Sprintf("; retired, not rerun: %s", strings.Join(retired, ", "))
	}
	if len(retiredMeanwhile) > 0 {
		summary += fmt.Sprintf("; retired while it ran, not recorded: %s", strings.Join(retiredMeanwhile, ", "))
	}
	if len(meanwhile) > 0 {
		summary += fmt.Sprintf("; changed before its turn, not rerun: %s", strings.Join(meanwhile, ", "))
	}
	if len(torn) > 0 {
		var ids []string
		for _, e := range torn {
			var td *teardownError
			if errors.As(e, &td) {
				ids = append(ids, td.inv)
			}
		}
		summary += fmt.Sprintf("; teardown failed: %s", strings.Join(ids, ", "))
	}
	if interrupted != nil {
		summary += "; interrupted, the rest not run"
	}
	appendEvidenceChangelog(root, recipeID, "mutate", summary, hash)
	return results, errors.Join(interrupted, rerunErrors(recipeID, notRerun, stopped), errors.Join(torn...))
}

// sameMutationRecord reports whether cur is still, field for field, the
// record a rerun started from (was).  The stored patch is always at
// mutations/<INV>.patch, so its path did not tell a mutation recorded anew
// with another patch from the old one (bts #269); every command that
// records a mutation anew stamps another run time, and a repoint changes
// its expect.  It is the record the rerun started from that is compared:
// the patch the rerun read was checked against that record's hash before
// the run (bts #286).
func sameMutationRecord(cur, was *state.MutationRun) bool {
	return cur != nil && was != nil && reflect.DeepEqual(*cur, *was)
}

// changedMeanwhile reads the evidence again and says how inv's falsifier
// changed since the rerun loaded it with command and record was:
// "retired", "recorded again", or "" when it did not.
func changedMeanwhile(root, recipeID, inv, command string, was *state.MutationRun) string {
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return ""
	}
	f := ev.Falsifiers[inv]
	switch {
	case f.IsRetired():
		return "retired"
	case f == nil || f.Command != command || f.NotMutable != "" || !sameMutationRecord(f.Mutation, was):
		return "recorded again"
	}
	return ""
}

// storedPatchChanged is why a rerun does not run a stored patch that is
// not the one its run recorded (bts #286), and the command that records
// it, with the setup and teardown the rerun would have used where a first
// run would not use them by default.  It says what bts knows, a hash that
// differs, not why: an edit, a checkout or merge that took the record or
// the patch from elsewhere, or a `mutate --patch` before bts #268, which
// stored a patch it then refused.
func storedPatchChanged(root, recipeID, inv, stored, expect, setup, teardown string) string {
	path := storedPatchPath(root, stored)
	cmd := mutateCommand(root, recipeID, inv, shellWord(path), expect, setup, teardown)
	return fmt.Sprintf("the stored patch %s is not the patch its run recorded (its hash is not the record's patch_hash), "+
		"so the file or the record changed outside that run, and a rerun runs only the patch its run recorded.  "+
		"If it is the mutation you mean, record it from the project root with `%s`, which checks it as a first run does; "+
		"else put back the patch its run recorded and rerun, or break the guard again in a new patch",
		path, cmd)
}

// patchNoLongerTaken is why a rerun does not run the patch its run
// recorded when a first run would now refuse it (bts #304): the recipe's
// code files, or what bts reads as a test, changed since that run.
func patchNoLongerTaken(root, recipeID, inv, stored string, refused error, expect, setup, teardown string) string {
	cmd := mutateCommand(root, recipeID, inv, "<file>", expect, setup, teardown)
	return fmt.Sprintf("the stored patch %s is the one its run recorded, but a first run would no longer take it: %v.  "+
		"The recipe's code files, or what bts reads as a test, changed since that run.  "+
		"Break the guard again in a new patch against a code file the recipe lists (its tasks, else its wireframe's File Structure rows) or changed since its start, from the project root: `%s`; "+
		"if the guard now lives in a file the recipe neither lists nor changed, add that file to its tasks first; "+
		"or record `--not-mutable \"<reason>\"` if no code guard is left",
		storedPatchPath(root, stored), refused, cmd)
}

// storedPatchPath is a stored patch's path from the project root, where it
// lies under it.
func storedPatchPath(root, stored string) string {
	path := stored
	if rel, err := filepath.Rel(root, stored); err == nil && filepath.IsLocal(rel) {
		path = rel
	}
	return filepath.ToSlash(path)
}

// mutateCommand is the `bts falsifier mutate --patch` command that records
// inv's mutation from patchArg, a shell word, with the setup and teardown a
// rerun used where a first run would not use them by default.
func mutateCommand(root, recipeID, inv, patchArg, expect, setup, teardown string) string {
	cmd := fmt.Sprintf("bts falsifier mutate %s --inv %s --patch %s --expect %s", recipeID, inv, patchArg, shellWord(expect))
	if setup != "" && setup != copySetup(root, recipeID, "") {
		cmd += " --setup " + shellWord(setup)
	}
	if teardown != "" && teardown != copyTeardown(root, recipeID, "") {
		cmd += " --teardown " + shellWord(teardown)
	}
	return cmd
}

// rerunErrors is what a rerun could not record, or nil: patches it did not
// run (they no longer apply, or changed outside their run), and runs that
// stopped before their test.
func rerunErrors(recipeID string, notRerun map[string]string, stopped []stoppedRun) error {
	var errs []error
	if len(notRerun) > 0 {
		errs = append(errs, &notRerunError{recipeID: recipeID, reasons: notRerun})
	}
	if len(stopped) > 0 {
		errs = append(errs, &stoppedRunsError{
			runs: stopped, kept: "its previous mutation run", again: "bts falsifier mutate " + recipeID + " --rerun",
			hint: "A copy holds only what git lists; if it lacks the project's environment, " + mutationSetupRemedy + ".",
		})
	}
	return errors.Join(errs...)
}

// notRerunError names the mutations a rerun could not run, each with why.
// The reruns that did run are recorded and returned beside it.
type notRerunError struct {
	recipeID string
	reasons  map[string]string
}

func (e *notRerunError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d stored mutation(s) could not be rerun, and each keeps its earlier run:", len(e.reasons))
	for _, inv := range sortedReasonKeys(e.reasons) {
		fmt.Fprintf(&b, "\n  %s: %s", inv, e.reasons[inv])
	}
	fmt.Fprintf(&b, "\nWhere a patch no longer applies, break its guard again in a new patch against the current code: "+
		"`bts falsifier mutate %s --inv <id> --patch <file> --expect \"<its test id>\"`, "+
		"or record `--not-mutable \"<reason>\"` if the guard is gone.  "+
		"A patch applies only as written, and only where it stands once (bts #268, #284): where a reason names places that hold a patch's lines, "+
		"check that the one you aim at is still the invariant's guard before breaking it there, since a patch aimed at other code records a kill of a guard it never broke.", e.recipeID)
	return b.String()
}

func sortedReasonKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// loadFalsifierFor returns the recorded falsifier of an invariant declared
// in domain.md, with the evidence it belongs to.
func loadFalsifierFor(root, recipeID, inv string) (*state.Falsifier, *state.BuildEvidence, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	if inv == "" {
		return nil, nil, errors.New("--inv is required")
	}
	ids, err := engine.DomainInvariantIDs(filepath.Join(state.RecipeDir(root, recipeID), "domain.md"))
	if err != nil {
		return nil, nil, fmt.Errorf("read domain.md invariants: %w", err)
	}
	if !containsString(ids, inv) {
		return nil, nil, fmt.Errorf("%s is not an invariant in domain.md § 2 (declared: %v)", inv, ids)
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, nil, fmt.Errorf("load build evidence: %w", err)
	}
	f := ev.Falsifiers[inv]
	if f == nil || f.Command == "" {
		return nil, nil, fmt.Errorf("%s has no falsifier recorded; record it with `bts falsifier run %s --inv %s --cmd \"<test>\"`", inv, recipeID, inv)
	}
	return f, ev, nil
}

// checkMutationPatch returns the files a patch changes, and refuses a patch
// that changes none of the recipe's code files, or that changes a test: a
// mutation must break the guard, not the test that watches it.
func checkMutationPatch(root, recipeID string, patch []byte) ([]string, error) {
	files, err := patchFiles(patch)
	if err != nil {
		return nil, err
	}
	code := map[string]bool{}
	for _, c := range engine.CodeFiles(root, recipeID) {
		code[c] = true
	}
	rule := engine.LoadPathRule(root)
	touchesCode := false
	for _, p := range files {
		if rule.IsTest(p) {
			return nil, fmt.Errorf("the patch changes %s, a test: a mutation breaks the code's guard, never the test that watches it "+
				"(code kept under a test directory such as tests/ is named in implement.code_paths)", p)
		}
		if code[p] {
			touchesCode = true
		}
	}
	if touchesCode {
		return files, nil
	}
	// A file the recipe changed since its start counts too: a review or
	// interrogate fix adds files its tasks never named, and a fix recipe
	// names none (bts #150).  A test was refused above.
	changed, why := recipeChangedFiles(root, recipeID)
	for _, p := range files {
		if changed[p] {
			return files, nil
		}
	}
	return nil, fmt.Errorf("the patch changes none of the recipe's code files or the files it changed since its start%s (%s); break the guard where the code enforces the invariant", why, strings.Join(files, ", "))
}

// recipeChangedFiles is the set of files the recipe changed since its
// start: recorded at its completion when complete, else the live diff in
// this checkout.  A completed recipe with no record has none: a live diff
// would name later work.  why says, for a refusal, when no diff could be
// trusted.
func recipeChangedFiles(root, recipeID string) (map[string]bool, string) {
	set := map[string]bool{}
	r, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		return set, ""
	}
	var changes []state.FileChange
	switch {
	case r.Phase == "complete" && r.ChangesRecordedAt != "":
		changes = r.ChangedFiles
	case r.Phase == "complete":
		return set, ""
	default:
		_, changes, err = state.ChangedSinceStart(root, recipeID)
		if err != nil {
			return set, fmt.Sprintf(" (what it changed is unknown here: %v)", err)
		}
	}
	for _, c := range changes {
		set[filepath.ToSlash(filepath.Clean(c.Path))] = true
	}
	return set, ""
}

// looksLikeDiffText reports whether a --patch (falsifier mutate) or
// --revert (interrogate pin) value is a diff itself rather
// than a file's path: it spans lines, or opens as a diff does.  A path
// with a stray newline at an end is still a path.
func looksLikeDiffText(s string) bool {
	if strings.Contains(strings.TrimSpace(s), "\n") {
		return true
	}
	for _, p := range []string{"diff --git ", "--- ", "+++ ", "@@ "} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// patchFiles lists the paths a git-style unified diff changes.
func patchFiles(patch []byte) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(patch))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "--- ") && !strings.HasPrefix(line, "+++ ") {
			continue
		}
		p := line[4:]
		if i := strings.IndexByte(p, '\t'); i >= 0 {
			p = p[:i]
		}
		p = strings.TrimSpace(p)
		if p == "/dev/null" {
			continue
		}
		// git labels the old side a/ and the new side b/, and `git diff -R`
		// swaps the labels (bts #95); git apply strips either one.
		prefix := "a/"
		if !strings.HasPrefix(p, prefix) {
			prefix = "b/"
		}
		if !strings.HasPrefix(p, prefix) {
			return nil, fmt.Errorf("patch path %q has no a/ or b/ prefix; write a git-style diff (git diff, or diff -u --label a/<path> --label b/<path>)", p)
		}
		p = filepath.ToSlash(filepath.Clean(strings.TrimPrefix(p, prefix)))
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read patch: %w", err)
	}
	if len(files) == 0 {
		return nil, errors.New("the patch names no files; write a unified diff")
	}
	return files, nil
}

// mutationSpec is one mutation run: the patch that breaks INV's guard, the
// falsifier's command and the text its failing run must print, and the
// commands run in the copy before and after it.
type mutationSpec struct {
	Inv, Command    string
	Patch           []byte
	PatchRel        string   // the stored patch, relative to the recipe directory
	Files           []string // the files the patch changes
	Expect          string
	Setup, Teardown string
	TimeoutSec      int
	// WarnSchema: with no teardown, warn when the patch changes a
	// migration (warnSchemaMutation).  Falsifier mutations only, the runs
	// a teardown is offered for.
	WarnSchema bool
	// Wrap is the project's run.wrap, read from the project root before
	// the copy is made: the falsifier and the teardown each run inside it
	// in the copy (bts #83), the lock released between them.  Falsifier
	// mutations only; an interrogate pin's revert runs as given.
	Wrap string
}

// runOpts runs the mutation's falsifier in its copy with env, inside the
// wrap when there is one, with the start file its wrapper touches, which
// it requires.  The teardown takes wrappedTeardownOpts.
func (s mutationSpec) runOpts(env []string) shellOpts {
	return wrappedFalsifierOpts(s.Wrap, env)
}

// mutationResult is what runMutation ran.  Run and Output are set when the
// falsifier ran.  Teardown is the teardown's failure, set whenever a
// teardown ran and failed, beside an error too: the run stands, but what it
// changed outside the copy may still be in place.
type mutationResult struct {
	Run      *state.MutationRun
	Output   []byte
	Teardown error
	// NoResult: run.wrap's wrapper never let the falsifier reach its test
	// (notStarted), so the run says nothing and is not recorded.
	NoResult string
}

// teardownErr is r's teardown failure; a nil r ran no teardown.
func (r *mutationResult) teardownErr() error {
	if r == nil {
		return nil
	}
	return r.Teardown
}

// runMutation copies the project with the recipe's probes/, applies the
// patch to the copy, runs the setup and then the falsifier there, and
// records the run. The project on disk is never touched.  It returns the
// falsifier's output too, for engine.CouldNotRun; a setup that failed in
// the copy is a *copySetupError.
//
// The copy isolates files only: the commands reach what the project's
// tests reach, such as a local database every worktree shares (bts #78).
// So once anything ran in the copy, the copy's files are put back as they
// were before the patch and the teardown runs there, rebuilding from the
// project's own code; its failure is a *teardownError in the result.  The
// commands see BTS_MUTATION and BTS_RUN_ID (unique to this copy), so a
// project can give the run a database of its own instead.
//
// When ctx ends (an interrupt, mutationSignals), the command in flight is
// killed with its process group, the teardown still runs, and the error
// is errMutationInterrupted: nothing is recorded for the run.
func runMutation(ctx context.Context, root, recipeID string, s mutationSpec, sink io.Writer) (*mutationResult, error) {
	baseHash, herr := engine.CodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v (this run records none)\n", herr)
	}
	dir, err := os.MkdirTemp("", "bts-mutate-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	isolation, err := copyProjectTo(root, dir)
	if err != nil {
		return nil, fmt.Errorf("copy project: %w", err)
	}
	if err := copyRecipeProbes(root, dir, recipeID); err != nil {
		return nil, fmt.Errorf("copy the recipe's probes: %w", err)
	}
	unmutated, err := saveCopyFiles(dir, s.Files)
	if err != nil {
		return nil, fmt.Errorf("read the files the patch changes: %w", err)
	}
	if err := applyMutation(dir, s.Patch); err != nil {
		return nil, err
	}
	if s.Teardown == "" {
		if s.WarnSchema {
			warnSchemaMutation(s.Inv, s.Files, sink)
		}
	} else {
		fmt.Fprintf(sink, "[bts] after the run, with the mutation undone, teardown: %s\n", s.Teardown)
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s: %w", s.Inv, errMutationInterrupted) // nothing ran yet
	}
	env := []string{"BTS_MUTATION=" + s.Inv, "BTS_RUN_ID=" + filepath.Base(dir)}
	res := &mutationResult{}
	tearDown := func() {
		res.Teardown = runMutationTeardown(dir, s, unmutated, env, sink)
	}
	// interrupted tears down after an interrupt.  It gives the signals back
	// to their default first, so a second interrupt ends bts at once.
	interrupted := func() error {
		signal.Reset(os.Interrupt, syscall.SIGTERM)
		wait := ""
		if s.Wrap != "" && s.Teardown != "" {
			wait = "; the teardown may first wait for run.wrap's lock"
		}
		fmt.Fprintf(sink, "\n[bts] %s interrupted: the run was stopped; undoing what it changed (interrupt again to stop at once%s)\n", s.Inv, wait)
		tearDown()
		return fmt.Errorf("%s: %w", s.Inv, errMutationInterrupted)
	}
	var output bytes.Buffer
	if s.Setup != "" {
		fmt.Fprintf(sink, "[bts] setup in the copy: %s\n", s.Setup)
		if err := runCopySetupIn(ctx, dir, s.Setup, env, s.TimeoutSec, sink); err != nil {
			if ctx.Err() != nil {
				return res, interrupted()
			}
			tearDown()
			return res, fmt.Errorf("%w; the falsifier was not run", err)
		}
	}
	run, err := runShellCommandOpts(ctx, dir, s.Command, s.runOpts(env), s.TimeoutSec, sink)
	if ctx.Err() != nil || (run != nil && run.Interrupted) {
		return res, interrupted()
	}
	if err != nil {
		tearDown()
		return res, fmt.Errorf("run %q: %w", s.Command, err)
	}
	tearDown()
	output.Write(run.Output)
	res.NoResult = notStarted(run, s.TimeoutSec, s.Command, s.Expect)
	// A run that is no result keeps its log apart, so the log of the run
	// that stands stays readable.
	logName := "mutation-" + s.Inv + ".log"
	if res.NoResult != "" {
		logName = "mutation-" + s.Inv + ".not-recorded.log"
	}
	logDir := filepath.Join(state.LocalPath(root), "recipes", recipeID)
	if err := os.MkdirAll(logDir, 0755); err == nil {
		_ = os.WriteFile(filepath.Join(logDir, logName), output.Bytes(), 0644)
	}
	matched := bytes.Contains(output.Bytes(), []byte(s.Expect))
	missing := ""
	if !matched && !run.TimedOut {
		// A run that stopped for want of the environment never reached
		// the guard (bts #81): the error names --setup, not the patch.
		missing = engine.MissingDependency(output.Bytes(), run.ExitCode)
	}
	res.Run = &state.MutationRun{
		Patch:             s.PatchRel,
		PatchHash:         state.ContentHash(s.Patch),
		Files:             s.Files,
		Setup:             s.Setup,
		Teardown:          s.Teardown,
		Command:           s.Command,
		ExitCode:          run.ExitCode,
		TimedOut:          run.TimedOut,
		Expect:            s.Expect,
		Matched:           matched,
		MissingDependency: missing,
		BaseHash:          baseHash,
		Isolation:         isolation,
		RunAt:             time.Now().UTC().Format(time.RFC3339),
	}
	res.Output = output.Bytes()
	return res, nil
}

// runMutationTeardown puts the copy's files back as they were before the
// patch and runs the teardown there (bts #78).  With no teardown it does
// nothing.  If the files cannot be put back, the teardown does not run,
// since it would rebuild from the mutation.
func runMutationTeardown(dir string, s mutationSpec, unmutated map[string][]byte, env []string, sink io.Writer) error {
	if s.Teardown == "" {
		return nil
	}
	fail := func(why string) error { return &teardownError{inv: s.Inv, cmd: s.Teardown, why: why} }
	if err := restoreCopyFiles(dir, unmutated); err != nil {
		return fail("the mutation could not be undone in the copy, so it did not run: " + err.Error())
	}
	fmt.Fprintf(sink, "[bts] teardown in the copy, the mutation undone: %s\n", s.Teardown)
	// The start file only picks the failure's words here, so the teardown
	// runs without one bts cannot make (bts #336).
	run, err := runShellCommandOpts(context.Background(), dir, s.Teardown, wrappedTeardownOpts(s.Wrap, env), s.TimeoutSec, sink)
	wrapper := ""
	if run != nil {
		wrapper = run.Wrapper
	}
	switch {
	case err != nil:
		return fail("it could not start: " + err.Error())
	case run.TimedOut && run.Signal && !run.Started:
		return fail(fmt.Sprintf("it timed out after %ds inside run.wrap before the wrapper touched $%s: it never started, still waiting for the lock",
			runTimeout(s.TimeoutSec), startedFileEnv))
	case run.TimedOut && wrapper != "":
		return fail(fmt.Sprintf("it timed out after %ds, and it runs %s, the wrapper bts ran it in, so it waited for the lock the wrapper held", runTimeout(s.TimeoutSec), wrapper))
	case run.TimedOut:
		return fail(fmt.Sprintf("it timed out after %ds", runTimeout(s.TimeoutSec)))
	case run.ExitCode != 0 && wrapper != "":
		return fail(fmt.Sprintf("exit=%d, and it runs %s, the wrapper bts ran it in, which may have given up on the lock the wrapper held: %s",
			run.ExitCode, wrapper, lastLines(run.Output, 3)))
	case run.ExitCode != 0:
		return fail(fmt.Sprintf("exit=%d: %s", run.ExitCode, lastLines(run.Output, 3)))
	}
	return nil
}

// teardownError is a mutation run's teardown that failed: the run's verdict
// stands, but what it changed outside the copy may still be in place.
type teardownError struct {
	inv, cmd, why string
}

func (e *teardownError) Error() string {
	return fmt.Sprintf("%s's teardown %q failed (%s); what the run changed outside the copy, such as a shared database, "+
		"may still hold the mutation: run the teardown from the project", e.inv, e.cmd, e.why)
}

// saveCopyFiles reads the files a patch changes in the copy before it is
// applied; a file the patch creates is saved as nil.
func saveCopyFiles(dir string, files []string) (map[string][]byte, error) {
	saved := make(map[string][]byte, len(files))
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		switch {
		case err == nil:
			saved[f] = data
		case errors.Is(err, fs.ErrNotExist):
			saved[f] = nil
		default:
			return nil, err
		}
	}
	return saved, nil
}

// restoreCopyFiles puts the files saveCopyFiles read back as they were:
// one the patch changed or removed is written again, one it created is
// removed.  A rename is both.
func restoreCopyFiles(dir string, saved map[string][]byte) error {
	for f, data := range saved {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if data == nil {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return err
		}
		perm := os.FileMode(0644)
		if info, err := os.Stat(p); err == nil {
			perm = info.Mode().Perm()
		}
		if err := os.WriteFile(p, data, perm); err != nil {
			return err
		}
	}
	return nil
}

// warnSchemaMutation warns, when no teardown runs, that a mutation changes
// a migration or a schema file: a falsifier that applies migrations to a
// database other worktrees share leaves it built from the mutation (bts
// #78).  A warning, not a refusal: the run may have a database of its own.
func warnSchemaMutation(inv string, files []string, sink io.Writer) {
	var schema []string
	for _, f := range files {
		if engine.IsSchemaPath(f) {
			schema = append(schema, f)
		}
	}
	if len(schema) == 0 {
		return
	}
	fmt.Fprintf(sink, "[bts] warning: %s's mutation changes a migration (%s), and no teardown runs after it.  "+
		"If the falsifier's command applies migrations to a database other worktrees share, the run leaves that database built from the mutation: "+
		"give a teardown that rebuilds it (--teardown \"<reset>\", implement.teardown_cmd, or the feature's with bts feature setup <feature> --teardown \"<reset>\"), "+
		"or point the run at a database of its own named after $BTS_RUN_ID.\n", inv, strings.Join(schema, ", "))
}

// applyMutation applies a mutation patch in dir, a copy of the project, as
// written; nothing in dir changes when it fails.  A stored patch carries
// three lines of context, so an edit near the lines it changes stops it
// applying though those lines are the same (bts #22).  Until bts #268 such
// a patch was placed with less context (git apply -C1, then -C0), wherever
// git first found a match: with the guard rewritten and the same line in
// another function, the rerun broke that function and recorded a kill of a
// guard it never broke.  No rule on the patch alone told such places apart
// from the right one, so a patch is applied only as written, and a refusal
// says why (whyStale).  The user's apply.ignoreWhitespace and attributes
// file are turned off, so git matches lines as written.  git exits 1 when
// a patch does not apply and 128 when it cannot read one.
//
// Even as written, git puts a hunk at the place nearest its header where
// its old side stands, so a hunk whose old side stands twice could land on
// the other block once its own changed (bts #284).  A patch is applied
// only where each hunk's old side stands once among the places git may put
// it; one that stands twice is refused, when it is recorded and after.
func applyMutation(dir string, patch []byte) error {
	if why := standsTwice(dir, patch); why != "" {
		return fmt.Errorf("the patch could change other code than it was written for: %s", why)
	}
	cmd := exec.Command("git", "-c", "apply.ignoreWhitespace=no", "-c", "core.attributesFile="+os.DevNull,
		"apply", "--whitespace=nowarn", "-")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(patch)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	said := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	switch {
	case !errors.As(err, &exit):
		return fmt.Errorf("git apply did not run: %v", err)
	case exit.ExitCode() != 1:
		return fmt.Errorf("git apply could not read the patch or write its files (exit %d: %s); a patch it cannot read is written again as `git diff` writes one", exit.ExitCode(), said)
	}
	return fmt.Errorf("the patch does not apply to the current code: %s (git apply: %s)", whyStale(dir, patch), said)
}

// copyProjectTo copies the project's files into dir. In a git repository
// it copies what `git ls-files -co --exclude-standard` lists: tracked and
// untracked files, without ignored or excluded ones, so uncommitted code is
// included and virtualenvs and build output are not. Elsewhere it walks
// the tree. .git and .bts are never copied.
func copyProjectTo(root, dir string) (string, error) {
	if list, err := exec.Command("git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z").Output(); err == nil {
		for _, rel := range strings.Split(string(list), "\x00") {
			if rel == "" || skipInCopy(rel) {
				continue
			}
			if err := copyOne(filepath.Join(root, rel), filepath.Join(dir, rel)); err != nil {
				return "", err
			}
		}
		return "git-ls-files", nil
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}
		if skipInCopy(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		return copyOne(path, filepath.Join(dir, rel))
	})
	if err != nil {
		return "", err
	}
	return "walk", nil
}

func skipInCopy(rel string) bool {
	first := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
	return first == ".git" || first == ".bts"
}

// copyRecipeProbes brings the recipe's probes/ directory into a copy, at
// the same path, and nothing else from .bts.  Verify and the domain-model
// guidance steer probes there so a later session can rerun them, and a
// falsifier run through a runner there failed every mutation for want of
// it (bts #32).  A recipe with no probes/ copies nothing.
func copyRecipeProbes(root, dir, recipeID string) error {
	src := filepath.Join(state.RecipeDir(root, recipeID), "probes")
	rel, err := filepath.Rel(root, src)
	if err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == src && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		r, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		return copyOne(p, filepath.Join(dir, rel, r))
	})
}

func copyOne(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // listed but deleted in the working tree
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode().Perm())
}

func mutationSummary(inv string, m *state.MutationRun) string {
	verdict := "killed"
	switch {
	case m.TimedOut:
		// Neither killed nor survived: the run never finished (bts #224).
		verdict = "timed out"
	case !m.Killed():
		verdict = "not killed"
	}
	return fmt.Sprintf("%s %s: %s expect-matched=%v (%s)", inv, verdict, state.ExitText(m.ExitCode, m.TimedOut), m.Matched, m.Patch)
}

func mutationError(inv string, m *state.MutationRun) error {
	switch {
	case m.TimedOut:
		return fmt.Errorf("%s: %w", inv, errMutationTimedOut)
	case m.ExitCode == 0:
		return fmt.Errorf("%s: %w", inv, errMutationSurvived)
	case !m.Matched && m.MissingDependency != "":
		ran := ""
		if m.Setup != "" {
			ran = " although its setup ran (" + m.Setup + ")"
		}
		return fmt.Errorf("%s: the run stopped for want of a dependency (%s)%s, so it never reached the guard: %w",
			inv, m.MissingDependency, ran, errMutationNoEnvironment)
	case !m.Matched && m.Setup == "":
		// A missing dependency need not print a sign bts reads (a test
		// runner's own "preset not found"), so a run with no setup says
		// that none ran (bts #81).
		return fmt.Errorf("%s: %w. No setup ran in the copy (no --setup, implement.setup_cmd or feature setup), "+
			"so it held only what git lists; if the run failed for a dependency it lacks, %s",
			inv, errMutationUnmatched, mutationSetupRemedy)
	case !m.Matched:
		return fmt.Errorf("%s: %w", inv, errMutationUnmatched)
	}
	return nil
}

func sortedMutationKeys(m map[string]*state.MutationRun) []string {
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{}}
	for k := range m {
		ev.Falsifiers[k] = nil
	}
	return engine.FalsifierIDs(ev)
}
