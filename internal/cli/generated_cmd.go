package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts check generated: rerun the generators the wireframe's `generate` rows
// name and record what they wrote, so IMPLEMENT DONE can require generated
// files that match the code (gate generated_current, trial problem #66).
//
// The commands come from the wireframe, not from a --cmd flag: a flag would
// let any command that leaves the files alone (`true`) pass the check, and
// the wireframe is the reviewed record of which generator writes what.

func init() {
	checkCmd.AddCommand(checkGeneratedCmd)
	checkGeneratedCmd.Flags().Int("timeout", 600, "Seconds before each generator run is killed")
}

var checkGeneratedCmd = &cobra.Command{
	Use:   "generated <recipe-id>",
	Short: "Rerun the generators the wireframe's generate rows name and record what they wrote",
	Long: `Runs each distinct generator named by a ` + "`generate`" + ` row of wireframe.md's
File Structure table (` + "`generator: `" + ` and the command in a code span, in the
row's Responsibility cell), in row order at the project root, and records the
runs, the code hash and a fingerprint of the generated files in
build-evidence.json.

IMPLEMENT DONE requires a passing run on the current code whose generated
files are unchanged since. Run it after the last code change; it lists the
files the generators rewrote, so their diff can be reviewed.`,
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		timeout, _ := cmd.Flags().GetInt("timeout")
		g, err := executeGeneratedCheck(root, args[0], timeout, os.Stdout)
		if err != nil {
			return err
		}
		fmt.Println("\n[bts] generators:")
		for _, l := range generatedRunLines(g, timeout) {
			fmt.Println(l)
		}
		if len(g.Changed) > 0 {
			fmt.Printf("[bts] rewrote: %s (review the diff: the code they come from changed)\n", strings.Join(g.Changed, ", "))
		}
		if len(g.Missing) > 0 {
			fmt.Printf("[bts] not written: %s\n", strings.Join(g.Missing, ", "))
		}
		if !g.Passed() {
			failed := "failed"
			for _, r := range g.Runs {
				if r.TimedOut {
					failed = "did not finish: a generator " + state.TimedOutText
					break
				}
			}
			fmt.Printf("[bts] generated check %s → build-evidence.json\n", failed)
			os.Exit(1)
		}
		fmt.Printf("[bts] generated check recorded: %d file(s) current → build-evidence.json\n", len(g.Files))
		return nil
	},
}

// generatedRunLines are the lines `bts check generated` prints, one per
// generator it ran.
func generatedRunLines(g *state.GeneratedRun, timeoutSec int) []string {
	var out []string
	for _, r := range g.Runs {
		if r.TimedOut {
			out = append(out, fmt.Sprintf("  exit=%-3d %s: %s", r.ExitCode, timedOutNote(timeoutSec), r.Command))
			continue
		}
		out = append(out, fmt.Sprintf("  exit=%-3d %s", r.ExitCode, r.Command))
	}
	return out
}

func executeGeneratedCheck(root, recipeID string, timeoutSec int, sink io.Writer) (*state.GeneratedRun, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	rows := engine.WireframeGenerateRows(root, recipeID)
	if len(rows) == 0 {
		return nil, errors.New("wireframe.md's File Structure has no `generate` rows, so there is nothing to regenerate")
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, err
	}
	if bare := engine.GenerateRowsWithoutGenerator(rows); len(bare) > 0 {
		return nil, fmt.Errorf("generate row(s) %s name no generator: write `generator:` and the command, in backticks, in the row's Responsibility cell (bts-wireframe Step 4)",
			strings.Join(bare, ", "))
	}
	paths := engine.GenerateRowPaths(rows)
	before, _, err := engine.GeneratedFiles(root, paths)
	if err != nil {
		return nil, err
	}

	g := &state.GeneratedRun{Files: paths}
	for i, c := range engine.GenerateRowCommands(rows) {
		fmt.Fprintf(sink, "\n[bts] generator: %s\n", c)
		run, sr, err := runRecordedOpts(root, recipeID, c, timeoutSec, shellOpts{Wrap: wrap, StartSignal: wrap != "", SelfWrapFix: generatedSelfWrapFix}, fmt.Sprintf("generated-%d.log", i+1), sink)
		if err != nil {
			return nil, err
		}
		if !run.Passed() && sr != nil && sr.Wrapper != "" {
			// Its own wrapper, not the generator, is the likely failure
			// (bts #335).
			fmt.Fprintf(sink, "[bts] generator failed: %s\n", selfWrapNote(sr))
		}
		g.Runs = append(g.Runs, run)
		// A later generator usually reads an earlier one's output (types
		// from the OpenAPI document), so a failure stops the chain.
		if !run.Passed() {
			break
		}
	}
	// The code the generators read: the recipe's code files less the
	// agent's tooling, each named so a stale check can say which changed
	// (bts #96).
	code, herr := engine.GeneratorCodeHash(root, recipeID)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: code fingerprint: %v (this check records none)\n", herr)
	}
	g.CodeHash = code
	if files, ferr := engine.GeneratorCodeFiles(root, recipeID); ferr == nil {
		g.CodeFiles = files
	}

	after, filesHash, err := engine.GeneratedFiles(root, paths)
	if err != nil {
		return nil, err
	}
	g.FilesHash = filesHash
	for _, p := range paths {
		switch {
		case after[p] == "absent":
			g.Missing = append(g.Missing, p)
		case after[p] != before[p]:
			g.Changed = append(g.Changed, p)
		}
	}
	g.RunAt = time.Now().UTC().Format(time.RFC3339)

	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil {
		return nil, fmt.Errorf("load build evidence: %w", err)
	}
	ev.Generated = g
	if err := state.SaveBuildEvidence(root, recipeID, ev); err != nil {
		return nil, fmt.Errorf("save build evidence: %w", err)
	}
	result := fmt.Sprintf("%d generator(s), passed=%t, rewrote %d of %d", len(g.Runs), g.Passed(), len(g.Changed), len(paths))
	for _, r := range g.Runs {
		if r.TimedOut {
			result += fmt.Sprintf("; %q timed out", r.Command)
		}
	}
	appendEvidenceChangelog(root, recipeID, "generated", result, g.CodeHash)
	return g, nil
}
