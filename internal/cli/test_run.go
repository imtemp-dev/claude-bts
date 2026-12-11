package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// `bts test run` executes the project's test command itself and derives
// status from the ACTUAL exit code. Before this, test-results.json was
// hand-written by the orchestrator from its reading of framework output
// — the IMPLEMENT/FIX DONE gates trusted an LLM transcription. Status
// recorded here cannot be overridden by flags; only the descriptive
// counts can be supplemented.

func init() {
	rootCmd.AddCommand(testCmd)
	testCmd.AddCommand(testRunCmd)
	testRunCmd.Flags().String("cmd", "", "Test command, executed via sh -c at the project root (required)")
	_ = testRunCmd.MarkFlagRequired("cmd")
	testRunCmd.Flags().String("framework", "", "Framework label recorded in test-results.json")
	testRunCmd.Flags().Int("timeout", 600, "Seconds before the run is stopped, a wait before the tests (a lock, a device) included; a run it stops is recorded timed out, status=fail")
	testRunCmd.Flags().Int("total", 0, "Optional: total test count parsed from output (informational — status always comes from the exit code)")
	testRunCmd.Flags().Int("passed", 0, "Optional: passed count (informational)")
	testRunCmd.Flags().Int("failed", 0, "Optional: failed count (informational)")
	testRunCmd.Flags().Int("skipped", 0, "Optional: skipped count (informational)")
}

var testCmd = &cobra.Command{
	Use:     "test",
	Short:   "Test execution helpers",
	GroupID: "tools",
}

var testRunCmd = &cobra.Command{
	Use:   "run <recipe-id>",
	Short: "Run the test command and record machine-truthful results (exit code → status)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}
		cmdStr, _ := cmd.Flags().GetString("cmd")
		framework, _ := cmd.Flags().GetString("framework")
		timeout, _ := cmd.Flags().GetInt("timeout")
		counts := testCounts{}
		counts.Total, _ = cmd.Flags().GetInt("total")
		counts.Passed, _ = cmd.Flags().GetInt("passed")
		counts.Failed, _ = cmd.Flags().GetInt("failed")
		counts.Skipped, _ = cmd.Flags().GetInt("skipped")

		tr, err := executeTestRun(root, args[0], cmdStr, framework, timeout, counts, os.Stdout)
		if err != nil {
			return err
		}
		fmt.Println("\n" + testRunLine(tr, timeout))
		if tr.Status != "pass" {
			// Propagate failure so callers (and the implement/test loop)
			// see a non-zero exit without parsing output.
			os.Exit(1)
		}
		return nil
	},
}

// testRunLine is the line `bts test run` prints for the run it recorded.
// A run the timeout stopped says so: whatever it waited on before its
// tests, a lock or a device, counted toward the limit (bts #89).
func testRunLine(tr *state.TestResults, timeoutSec int) string {
	if tr.TimedOut {
		return fmt.Sprintf("[bts] test run recorded: status=%s exit=%d TIMED OUT after %ds (killed while still running; "+
			"a wait before the tests, on a lock or a device, counts toward it: pass a larger --timeout if it needs one) iteration=%d → test-results.json",
			tr.Status, tr.ExitCode, runTimeout(timeoutSec), tr.Iterations)
	}
	return fmt.Sprintf("[bts] test run recorded: status=%s exit=%d iteration=%d → test-results.json", tr.Status, tr.ExitCode, tr.Iterations)
}

type testCounts struct {
	Total, Passed, Failed, Skipped int
}

// executeTestRun runs cmdStr via sh -c at root, tees output to sink and
// to .bts/local/recipes/<id>/test-output.log, and writes
// test-results.json with status derived SOLELY from the exit code.
func executeTestRun(root, recipeID, cmdStr, framework string, timeoutSec int, counts testCounts, sink io.Writer) (*state.TestResults, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	if cmdStr == "" {
		return nil, errors.New("--cmd is required")
	}
	if timeoutSec <= 0 {
		timeoutSec = 600
	}

	formatBeforeRecord(root, timeoutSec)
	before, _ := state.RecipeImplHash(root, recipeID)
	run, err := runShellCommand(root, cmdStr, timeoutSec, sink)
	if err != nil {
		return nil, fmt.Errorf("run test command: %w", err)
	}
	buf := bytes.NewBuffer(run.Output)
	exitCode, timedOut := run.ExitCode, run.TimedOut
	// Counts come from the runner's summary unless they were passed as
	// flags; the status never does (it is the exit code's).
	if counts == (testCounts{}) {
		if parsed, ok := parseTestCounts(string(run.Output)); ok {
			counts = parsed
		}
	}

	status := "fail"
	if exitCode == 0 && !timedOut {
		status = "pass"
	}

	// Persist the full output for diagnosis (local/, never committed).
	logDir := filepath.Join(state.LocalPath(root), "recipes", recipeID)
	if err := os.MkdirAll(logDir, 0755); err == nil {
		_ = os.WriteFile(filepath.Join(logDir, "test-output.log"), buf.Bytes(), 0644)
	}

	iterations := 1
	if prev, err := state.LoadTestResults(root, recipeID); err == nil && prev.Iterations > 0 {
		iterations = prev.Iterations + 1
	}

	// Fingerprint the code this run judged. A failure to hash degrades to
	// no fingerprint (the gate then lets the result through) rather than
	// failing a test run that already happened.
	implHash, herr := state.RecipeImplHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v (this run records none)\n", herr)
	}
	warnIfRunMovedFingerprint(before, implHash)

	tr := &state.TestResults{
		RecipeID:   recipeID,
		RunAt:      time.Now().UTC().Format(time.RFC3339),
		Framework:  framework,
		Iterations: iterations,
		Status:     status,
		Total:      counts.Total,
		Passed:     counts.Passed,
		Failed:     counts.Failed,
		Skipped:    counts.Skipped,
		ExitCode:   exitCode,
		TimedOut:   timedOut,
		Command:    cmdStr,
		RecordedBy: "bts",
		ImplHash:   implHash,
	}
	if err := state.SaveTestResults(root, recipeID, tr); err != nil {
		return nil, fmt.Errorf("save test results: %w", err)
	}

	if err := state.AppendChangelog(root, recipeID, &state.ChangelogEntry{
		Action:   "test",
		Result:   fmt.Sprintf("%s status=%s iteration=%d", state.ExitText(exitCode, timedOut), status, iterations),
		ImplHash: implHash,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: append changelog: %v\n", err)
	}
	return tr, nil
}
