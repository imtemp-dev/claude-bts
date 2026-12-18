package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

// bts prove: P2 of the prove stage, after pstack's create-verification-skill.
// The project's verify-<app> skill drives the real app the way a user does;
// bts records each journey's drive with the code hash and the evidence it
// left, so the gate app_proven judges runs, not an agent's account of them.
//
//   bts prove plan <id> --journey <name> [--feature <file>]   journeys this change touches
//   bts prove plan <id> --no-surface "<reason>"                nothing a user drives
//   bts prove run <id> --journey <name> --cmd "<drive>" [--evidence <path>]...
//   bts prove defer <id> --journey <name> --reason "..." --owner "..."
//   bts prove status <id>

func init() {
	rootCmd.AddCommand(proveCmd)
	proveCmd.AddCommand(provePlanCmd, proveRunCmd, proveDeferCmd, proveStatusCmd, proveKeepCmd)
	proveKeepCmd.Flags().String("journey", "", "The journey whose drive the user says need not run again (required)")
	proveKeepCmd.Flags().String("answer", "", "The user's own words (required)")
	proveKeepCmd.Flags().String("state", "", "The state id the gate printed beside the files the user was asked about (required): keep refuses when they moved since")
	// A journey's name is a sentence and may hold commas, so --journey and
	// --drop take each value whole (bts #51).
	provePlanCmd.Flags().StringArray("journey", nil, "A user journey this change touches, its name taken whole (repeat the flag for each journey)")
	provePlanCmd.Flags().StringArray("drop", nil, "A planned journey to remove because it was planned by mistake (repeatable); a journey with a recorded drive keeps it")
	provePlanCmd.Flags().String("feature", "", "The feature-map file the journeys come from")
	provePlanCmd.Flags().String("no-surface", "", "Record that the change has no user-facing surface, with the reason")
	provePlanCmd.Flags().StringSlice("inv", nil, "Invariants the named journeys' runs observe (repeatable or comma-separated); an invariant guarded by prompt text must be named on a journey")
	provePlanCmd.Flags().StringSlice("files", nil, "The recipe's code files the named journeys depend on (repeatable or comma-separated): an edit to another file does not make their drive stale, though the gate asks for the user's word on it.  A list put on a journey driven without one counts from its next drive.  A list only widens")
	proveRunCmd.Flags().String("journey", "", "Planned journey (required)")
	proveRunCmd.Flags().String("cmd", "", "Drive command: launches the app, drives the journey, checks the end state, cleans up; exits non-zero on failure (required)")
	proveRunCmd.Flags().StringSlice("evidence", nil, "File the drive must leave behind, relative to the project root (repeatable)")
	proveRunCmd.Flags().String("verdict", "", `File the drive writes its checks to, relative to the project root: {"checks": [{"check": "...", "pass": true|false}]} (required)`)
	_ = proveRunCmd.MarkFlagRequired("verdict")
	proveRunCmd.Flags().Int("timeout", 900, "Seconds before the drive is stopped, waiting for a device or lane included unless --wait-timeout is given: SIGTERM to its process group, so its TERM trap can clean up, then SIGKILL if any of it still runs 30s later")
	proveRunCmd.Flags().Int("wait-timeout", 0, "Seconds the drive may wait for a device or lane before it touches $BTS_STARTED_FILE; --timeout then counts from the touch.  A drive still waiting when this runs out is stopped and records nothing.  0: --timeout counts from launch")
	proveRunCmd.Flags().Bool("resume", false, "Skip the drive when the journey's last drive, with the same --cmd, --evidence and --verdict, passed on the code as it is now (for rerunning a batch that died part-way; a drive script edited since is not noticed)")
	_ = proveRunCmd.MarkFlagRequired("journey")
	_ = proveRunCmd.MarkFlagRequired("cmd")
	proveDeferCmd.Flags().String("journey", "", "Planned journey (required)")
	proveDeferCmd.Flags().String("reason", "", "Why it cannot run here (required)")
	proveDeferCmd.Flags().String("owner", "", "Who runs it on the real target (required)")
	for _, f := range []string{"journey", "reason", "owner"} {
		_ = proveDeferCmd.MarkFlagRequired(f)
	}
}

var proveCmd = &cobra.Command{
	Use:     "prove",
	Short:   "Record user journeys driven through the real app (prove stage)",
	GroupID: "tools",
}

var provePlanCmd = &cobra.Command{
	Use:          "plan <recipe-id>",
	Short:        "Name the user journeys this change touches, or record that it has no user-facing surface",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		journeys, _ := cmd.Flags().GetStringArray("journey")
		drops, _ := cmd.Flags().GetStringArray("drop")
		feature, _ := cmd.Flags().GetString("feature")
		noSurface, _ := cmd.Flags().GetString("no-surface")
		invs, _ := cmd.Flags().GetStringSlice("inv")
		files, _ := cmd.Flags().GetStringSlice("files")
		var rec *state.ProveRecord
		if len(drops) == 0 || len(journeys) > 0 || noSurface != "" || len(invs) > 0 || len(files) > 0 {
			if rec, err = executeProvePlanWith(root, args[0], journeys, feature, noSurface, invs, files); err != nil {
				return err
			}
		}
		if len(drops) > 0 {
			if rec, err = executeProveDrop(root, args[0], drops); err != nil {
				return err
			}
		}
		printProveStatus(rec)
		return nil
	},
}

var proveRunCmd = &cobra.Command{
	Use:          "run <recipe-id>",
	Short:        "Drive one journey through the real app and record the run, its code hash and its evidence",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		journey, _ := cmd.Flags().GetString("journey")
		cmdStr, _ := cmd.Flags().GetString("cmd")
		evidence, _ := cmd.Flags().GetStringSlice("evidence")
		verdict, _ := cmd.Flags().GetString("verdict")
		timeout, _ := cmd.Flags().GetInt("timeout")
		wait, _ := cmd.Flags().GetInt("wait-timeout")
		if wait < 0 {
			return errors.New("--wait-timeout must be 0 or more seconds")
		}
		if resume, _ := cmd.Flags().GetBool("resume"); resume {
			if line := proveAlready(root, args[0], journey, cmdStr, evidence, verdict); line != "" {
				fmt.Println(line)
				return nil
			}
		}
		if w := waitBudgetWarning(wait, timeout); w != "" {
			fmt.Fprintln(os.Stderr, w)
		}
		j, run, err := executeProveRunWait(root, args[0], journey, cmdStr, evidence, verdict, timeout, wait, os.Stdout)
		if err != nil {
			return err
		}
		line, passed := proveRunOutcome(journey, j, run, timeout)
		fmt.Println("\n" + line)
		if !passed {
			os.Exit(1)
		}
		return nil
	},
}

var proveKeepCmd = &cobra.Command{
	Use:          "keep <recipe-id>",
	Short:        "Record the user's word that a journey's drive need not run again for the files outside its list that changed",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		journey, _ := cmd.Flags().GetString("journey")
		answer, _ := cmd.Flags().GetString("answer")
		stateID, _ := cmd.Flags().GetString("state")
		files, err := executeProveKeep(root, args[0], journey, stateID, answer)
		if err != nil {
			return err
		}
		fmt.Printf("[bts] %s's drive is kept for %s as they are now; a later edit to any of them asks again → prove.json\n", journey, strings.Join(files, ", "))
		return nil
	},
}

// executeProveKeep records the user's word that a journey's drive need not
// run again for the changed files its list leaves out, with those files'
// state now (bts #271).  It refuses a journey that nothing keeps: no list,
// or no file outside it changed that an earlier word does not cover.
// stateID is the id the gate printed for the files the user was asked
// about: when they moved since, the answer was for other files (bts #330).
func executeProveKeep(root, recipeID, journey, stateID, answer string) ([]string, error) {
	if strings.TrimSpace(answer) == "" {
		return nil, errors.New("--answer is required: the user's own words that this drive need not run again")
	}
	if strings.TrimSpace(stateID) == "" {
		return nil, errors.New("--state is required: the state id the gate printed beside the files the user was asked about")
	}
	// The user's word, not the coordinator's: a drive kept from running
	// again is the user's call, read with the marks decisions use (bts
	// #282, #330).
	if m := parseMark(answer); m != nil && m.who == "manager" {
		return nil, fmt.Errorf("the answer is marked as the coordinator's (%q), but whether a drive need not run again is the user's word: ask the user.  Nothing was recorded", markText(m))
	}
	if n := nearMiss(answer); n != "" {
		return nil, fmt.Errorf("the answer names confirmation %s, so it is the coordinator's, but whether a drive need not run again is the user's word: ask the user.  Nothing was recorded", n)
	}
	if _, err := checkMark(answer, "user", "decided", -1); err != nil {
		return nil, err
	}
	hash, err := engine.CodeHash(root, recipeID)
	if err != nil {
		return nil, err
	}
	var kept []string
	err = state.UpdateProveRecord(root, recipeID, func(rec *state.ProveRecord) error {
		j := rec.Journeys[journey]
		if j == nil {
			return fmt.Errorf("%s is not a planned journey", journey)
		}
		if j.Deferred != nil || !j.Passed() {
			return fmt.Errorf("%s has no passing drive to keep: drive it (or it stays deferred)", journey)
		}
		// Judged with the earlier word: it answers the files it covers as
		// they are, so this word is only for the rest (bts #330).
		fr := engine.JourneyStale(root, recipeID, j, hash)
		switch {
		case fr.Stale && j.FilesPending:
			return fmt.Errorf("%s's file list counts from its next drive, so the change (%s) makes it stale: drive it again", journey, strings.Join(fr.Changed, ", "))
		case fr.Stale:
			return fmt.Errorf("%s's drive is stale (%s): a file it depends on changed, or one it did not see was added, so it is driven again", journey, strings.Join(fr.Changed, ", "))
		case len(fr.Kept) == 0:
			return fmt.Errorf("%s needs no word: nothing outside its file list changed since it was driven, or the user's earlier word covers it", journey)
		}
		if now := engine.KeepStateID(root, fr.Kept); now != strings.TrimSpace(stateID) {
			return fmt.Errorf("the files outside %s's list are now %s in state %s, not %s: they moved after the user was asked, so the answer was for other files.  Nothing was recorded; ask the user again about these files as they are now",
				journey, strings.Join(fr.Kept, ", "), now, strings.TrimSpace(stateID))
		}
		states := map[string]string{}
		var earlier []state.KeptDrive
		if old := j.Kept; old != nil {
			// The earlier word's files it still covers stay covered.
			for f, h := range old.Files {
				if cur, herr := state.FileHashAt(root, f); herr == nil && cur == h {
					states[f] = h
				}
			}
			earlier = append(append(earlier, old.Earlier...), state.KeptDrive{Answer: old.Answer, At: old.At, Files: old.Files})
		}
		for _, f := range fr.Kept {
			h, herr := state.FileHashAt(root, f)
			if herr != nil {
				return herr
			}
			states[f] = h
		}
		j.Kept = &state.KeptDrive{Answer: strings.TrimSpace(answer), At: time.Now().UTC().Format(time.RFC3339), Files: states, Earlier: earlier}
		kept = fr.Kept
		return nil
	})
	if err != nil {
		return nil, err
	}
	appendEvidenceChangelog(root, recipeID, "prove", fmt.Sprintf("kept %s for %s: %s", journey, strings.Join(kept, ", "), state.TruncateRunes(answer, 160)), hash)
	return kept, nil
}

var proveDeferCmd = &cobra.Command{
	Use:          "defer <recipe-id>",
	Short:        "Record that a journey cannot run here, why, and who runs it on the real target",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		journey, _ := cmd.Flags().GetString("journey")
		reason, _ := cmd.Flags().GetString("reason")
		owner, _ := cmd.Flags().GetString("owner")
		if err := executeProveDefer(root, args[0], journey, reason, owner); err != nil {
			return err
		}
		fmt.Printf("[bts] %s deferred to %s → prove.json\n", journey, owner)
		return nil
	},
}

var proveStatusCmd = &cobra.Command{
	Use:          "status <recipe-id>",
	Short:        "Show the planned journeys and whether each is driven, deferred or open",
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		rec, err := state.LoadProveRecord(root, args[0])
		if err != nil {
			return err
		}
		if rec == nil {
			fmt.Println("[bts] no drive record yet")
			return nil
		}
		printProveStatus(rec)
		hash, _ := engine.CodeHash(root, args[0])
		if reason := engine.CheckAppProvenAt(root, rec, hash, args[0]); reason != "" {
			fmt.Printf("[bts] %s\n", reason)
		}
		return nil
	},
}

func loadOrNewProve(root, recipeID string) (*state.ProveRecord, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	rec, err := state.LoadProveRecord(root, recipeID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		rec = &state.ProveRecord{Journeys: map[string]*state.Journey{}}
	}
	return rec, nil
}

func executeProvePlan(root, recipeID string, journeys []string, feature, noSurface string, invs ...string) (*state.ProveRecord, error) {
	return executeProvePlanWith(root, recipeID, journeys, feature, noSurface, invs, nil)
}

// planFiles checks a journey's --files against the code the recipe's hash
// covers (bts #271): each must be one of those files, so a mistyped path,
// which never changes, cannot keep a drive fresh.  A recipe whose hash is
// the whole tree (a fix recipe) has no files to list.
func planFiles(root, recipeID string, files []string) ([]string, error) {
	covered := engine.CodeFiles(root, recipeID)
	if len(covered) == 0 {
		return nil, fmt.Errorf("--files: %s's code fingerprint is the whole project (no tasks.json or wireframe files), so a journey cannot depend on some files only", recipeID)
	}
	in := map[string]bool{}
	for _, f := range covered {
		in[f] = true
	}
	var out []string
	for _, f := range files {
		f = filepath.ToSlash(filepath.Clean(strings.TrimSpace(f)))
		if f == "" || f == "." {
			continue
		}
		if !in[f] {
			return nil, fmt.Errorf("--files %s: not among the code files %s's fingerprint covers (%s)", f, recipeID, strings.Join(covered, ", "))
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, errors.New("--files names no file")
	}
	return out, nil
}

// executeProvePlanWith is executeProvePlan with the journeys' --files.
func executeProvePlanWith(root, recipeID string, journeys []string, feature, noSurface string, invs, files []string) (*state.ProveRecord, error) {
	rec, err := loadOrNewProve(root, recipeID)
	if err != nil {
		return nil, err
	}
	noSurface = strings.TrimSpace(noSurface)
	if len(files) > 0 {
		if len(journeys) == 0 {
			return nil, errors.New("--files names what a --journey depends on; name the journey too")
		}
		if files, err = planFiles(root, recipeID, files); err != nil {
			return nil, err
		}
	}
	switch {
	case noSurface != "" && len(journeys) > 0:
		return nil, errors.New("--no-surface and --journey exclude each other")
	case len(invs) > 0 && len(journeys) == 0:
		return nil, errors.New("--inv names what a --journey observes; name the journey too")
	case noSurface != "":
		rec.NoSurface = noSurface
	case len(journeys) == 0:
		return nil, errors.New("name at least one --journey, or record --no-surface \"<reason>\"")
	default:
		rec.NoSurface = ""
		for _, name := range journeys {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if rec.Journeys[name] == nil {
				rec.Journeys[name] = &state.Journey{}
			}
			if feature != "" {
				rec.Journeys[name].Feature = feature
			}
			rec.Journeys[name].Invariants = mergeInvariants(rec.Journeys[name].Invariants, invs)
			// A list put on a drive already made without one would narrow
			// it after the fact: it counts from the next drive (bts #331).
			if j := rec.Journeys[name]; len(files) > 0 && j.Run != nil && len(j.Files) == 0 {
				j.FilesPending = true
			}
			// A list only widens: narrowing it would hide a change the
			// drive was planned to cover.
			rec.Journeys[name].Files = unionSorted(rec.Journeys[name].Files, files)
		}
	}
	if err := state.SaveProveRecord(root, recipeID, rec); err != nil {
		return nil, err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	result := fmt.Sprintf("plan: %s", strings.Join(sortedJourneys(rec), ", "))
	if rec.NoSurface != "" {
		result = "plan: no user-facing surface: " + rec.NoSurface
	}
	appendEvidenceChangelog(root, recipeID, "prove", result, hash)
	return rec, nil
}

// executeProveDrop removes journeys planned by mistake: a name split at its
// commas left fragments in prove.json that could only be deferred (bts
// #51).  A journey with a recorded drive is not dropped, since its run is
// evidence whether it passed or failed.  Nothing is removed unless every
// name can be.
func executeProveDrop(root, recipeID string, names []string) (*state.ProveRecord, error) {
	if _, err := state.LoadRecipeState(root, recipeID); err != nil {
		return nil, fmt.Errorf("load recipe %s: %w", recipeID, err)
	}
	var rec *state.ProveRecord
	var dropped []string
	err := state.UpdateProveRecord(root, recipeID, func(r *state.ProveRecord) error {
		seen := map[string]bool{}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			j := r.Journeys[name]
			switch {
			case j == nil:
				planned := "none"
				if len(r.Journeys) > 0 {
					planned = strings.Join(sortedJourneys(r), "; ")
				}
				return fmt.Errorf("%q is not a planned journey (planned: %s)", name, planned)
			case j.Run != nil:
				return fmt.Errorf("%q has a recorded drive, which stays as evidence; only a journey that was never driven can be dropped", name)
			}
			dropped = append(dropped, name)
		}
		for _, name := range dropped {
			delete(r.Journeys, name)
		}
		rec = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "prove", "plan: dropped "+strings.Join(dropped, "; "), hash)
	return rec, nil
}

// mergeInvariants adds the comma- or flag-separated invariant ids in add
// to have, trimmed, de-duplicated and sorted.
// unionSorted is have and add together, each once, sorted.
func unionSorted(have, add []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range append(append([]string{}, have...), add...) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func mergeInvariants(have []string, add []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{have, add} {
		for _, raw := range list {
			for _, id := range strings.Split(raw, ",") {
				id = strings.TrimSpace(id)
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

// proveAlready is the line `bts prove run --resume` prints instead of
// driving a journey whose last drive, with the same command, evidence and
// verdict file, passed on the code as it is now, or "" when the journey
// must be driven.  A batch of drives that died part-way (the agent harness
// stops background tasks after two hours, lane waits included) then
// resumes where it stopped when run again with --resume (bts #163).  The
// drive's own script is not in the code fingerprint, so an edited one is
// not noticed: that is why skipping is asked for, never the default.
func proveAlready(root, recipeID, journey, cmdStr string, evidence []string, verdict string) string {
	rec, err := state.LoadProveRecord(root, recipeID)
	if err != nil || rec == nil {
		return ""
	}
	j := rec.Journeys[journey]
	if j == nil || j.Deferred != nil || !j.Passed() || j.Run.Command != cmdStr ||
		j.Verdict != verdict || strings.Join(j.Evidence, "\x00") != strings.Join(evidence, "\x00") {
		return ""
	}
	hash, err := engine.CodeHash(root, recipeID)
	if err != nil || hash == "" {
		return ""
	}
	// The gate's own judgement: a drive its file list keeps fresh is not
	// driven again (bts #271).
	if fr := engine.JourneyStale(root, recipeID, j, hash); fr.Stale || len(fr.Kept) > 0 {
		return ""
	}
	return fmt.Sprintf("[bts] %s already proved on code %s by this drive (%s); not driven again (--resume; drop it to drive anyway)",
		journey, shortHash(j.Run.CodeHash), j.Run.RunAt)
}

// proveFailedLine is the line `bts prove run` prints for a drive that did
// not pass.
func proveFailedLine(journey string, j *state.Journey, timeoutSec int) string {
	return proveFailedLineFor(journey, j, timeoutSec, nil)
}

// proveFailedLineFor is proveFailedLine that, for a drive given the start
// signal, says whether it had signalled its start when it was stopped.
// proveRunOutcome is the line `bts prove run` prints for a drive and
// whether it passed: stopped while waiting and not driven (no journey
// recorded) come before failed and passed.
func proveRunOutcome(journey string, j *state.Journey, run *shellRun, timeoutSec int) (string, bool) {
	switch {
	case run != nil && run.StoppedWaiting:
		return stoppedWaitingLine(journey+" drive", run, "prove.json"), false
	case notDriven(run):
		return notDrivenLine(journey, run), false
	case j == nil:
		return fmt.Sprintf("[bts] %s: no drive recorded", journey), false
	case !j.Passed():
		return proveFailedLineFor(journey, j, timeoutSec, run), false
	}
	return provePassedLine(journey, j), true
}

func proveFailedLineFor(journey string, j *state.Journey, timeoutSec int, run *shellRun) string {
	exit := fmt.Sprintf("exit=%d", j.Run.ExitCode)
	if j.Run.TimedOut {
		// The drive never finished, a wait for a device or lane included
		// (bts #154, #224).
		why := "pass a larger --timeout if the drive waits for a device or lane"
		if note := startNote(run); note != "" {
			why = note
		}
		exit += fmt.Sprintf(" TIMED OUT after %ds (killed while still running; %s)", runTimeout(timeoutSec), why)
	}
	l := fmt.Sprintf("[bts] %s FAILED: %s, checks %d, failed %v, evidence missing %v", journey, exit, j.Checks, j.ChecksFailed, j.EvidenceMissing)
	if j.Run.CodeHashAtStart != "" {
		l += ", " + codeMovedText(j.Run)
	}
	if run != nil && run.NotReady != "" {
		// It reported the target not ready, then the timeout stopped it.
		l += ", it had reported the target not ready: " + run.NotReady
	}
	// A verdict file the drive never finished writing says nothing.
	switch {
	case j.Run.TimedOut:
	case j.VerdictError != "":
		l += ", verdict: " + j.VerdictError
	case j.Checks == 0:
		l += ", verdict: no checks recorded"
	}
	return l + " → prove.json"
}

// codeMovedText says why a drive the code changed under does not count,
// naming both fingerprints (bts #166).
func codeMovedText(run *state.CommandRun) string {
	return fmt.Sprintf("the code changed during the drive (code %s at launch, %s at the end), so it proves neither: "+
		"drive it again without editing the recipe's code files while it runs; if the drive itself writes one of them, make it write elsewhere (under .verify/)",
		shortHash(run.CodeHashAtStart), shortHash(run.CodeHash))
}

// provePassedLine is the line `bts prove run` prints for a drive that
// passed, naming the code it proved.
func provePassedLine(journey string, j *state.Journey) string {
	return fmt.Sprintf("[bts] %s driven: exit=0, %d checks passed, evidence %v, code %s → prove.json",
		journey, j.Checks, j.Evidence, shortHash(j.Run.CodeHash))
}

func executeProveRun(root, recipeID, journey, cmdStr string, evidence []string, verdict string, timeoutSec int, sink io.Writer) (*state.Journey, error) {
	j, _, err := executeProveRunWait(root, recipeID, journey, cmdStr, evidence, verdict, timeoutSec, 0, sink)
	return j, err
}

// notDriven reports a drive that, with its lane held, found the target not
// fit to drive and wrote why to BTS_NOT_READY_FILE (bts #87): no verdict
// either way, so nothing is recorded.  A drive the timeout or an interrupt
// stopped is recorded as such, whatever its trap wrote.
func notDriven(run *shellRun) bool {
	return run != nil && run.NotReady != "" && !run.TimedOut && !run.Interrupted
}

// notDrivenLine is the line for a drive that reported the target not
// ready: nothing was recorded, so the journey's last drive stands.
func notDrivenLine(journey string, run *shellRun) string {
	return fmt.Sprintf("[bts] %s not driven: %s; nothing recorded in prove.json (an earlier drive, if any, stands): "+
		"make the target ready and drive it again", journey, run.NotReady)
}

// executeProveRunWait is executeProveRun with the start signal and a wait
// budget (bts #163).  A drive stopped while waiting for its lane or device
// records nothing in prove.json and returns a nil journey: it never drove.
func executeProveRunWait(root, recipeID, journey, cmdStr string, evidence []string, verdict string, timeoutSec, waitSec int, sink io.Writer) (*state.Journey, *shellRun, error) {
	rec, err := loadOrNewProve(root, recipeID)
	if err != nil {
		return nil, nil, err
	}
	if rec.Journeys[journey] == nil {
		return nil, nil, fmt.Errorf("%s is not a planned journey; plan it first with `bts prove plan %s --journey %s`", journey, recipeID, journey)
	}
	if strings.TrimSpace(verdict) == "" {
		return nil, nil, errors.New("--verdict is required: the file where the drive writes each check and whether it passed")
	}
	for _, e := range append(append([]string{}, evidence...), verdict) {
		if filepath.IsAbs(e) || strings.HasPrefix(filepath.ToSlash(filepath.Clean(e)), "../") {
			return nil, nil, fmt.Errorf("evidence %q must be a path inside the project", e)
		}
	}
	wrap, err := projectRunWrap(root)
	if err != nil {
		return nil, nil, err
	}
	started := time.Now()
	run, sr, err := runRecordedOpts(root, recipeID, cmdStr, timeoutSec, shellOpts{StartSignal: true, WaitSec: waitSec, Wrap: wrap, NotReadySignal: true, SelfWrapFix: proveRunSelfWrapFix}, "prove-"+journey+".log", sink)
	if err != nil {
		return nil, nil, err
	}
	if sr.StoppedWaiting {
		appendEvidenceChangelog(root, recipeID, "prove",
			fmt.Sprintf("run %s stopped while waiting: no start signal within %ds; not recorded", journey, waitSec), "")
		return nil, sr, nil
	}
	if notDriven(sr) {
		appendEvidenceChangelog(root, recipeID, "prove",
			fmt.Sprintf("run %s not driven: %s; not recorded", journey, sr.NotReady), "")
		return nil, sr, nil
	}
	checks, failed, verdictErr := readVerdict(filepath.Join(root, verdict), started)
	var missing []string
	for _, e := range evidence {
		info, serr := os.Stat(filepath.Join(root, e))
		if serr != nil || info.Size() == 0 {
			missing = append(missing, e)
		}
	}
	// prove.json is read again, not written back from the copy read before
	// the drive: neat-wolf deferred another journey four seconds into a
	// drive that ran for minutes (trial problem #117).
	var j *state.Journey
	err = state.UpdateProveRecord(root, recipeID, func(rec *state.ProveRecord) error {
		if j = rec.Journeys[journey]; j == nil {
			return fmt.Errorf("%s left prove.json while it was driven; the drive was not recorded", journey)
		}
		j.Verdict = verdict
		j.Checks, j.ChecksFailed, j.VerdictError = checks, failed, verdictErr
		j.Run, j.Evidence, j.EvidenceMissing, j.Deferred = run, evidence, missing, nil
		// The files behind this drive's code hash; a new drive answers any
		// earlier word that a drive need not run again (bts #271).
		j.RunFiles, j.Kept, j.FilesPending = sr.CodeFiles, nil, false
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	result := "passed"
	if !j.Passed() {
		result = "failed"
		if run.CodeHashAtStart != "" {
			result = "failed (the code changed during the drive)"
		}
		if sr.NotReady != "" {
			result = "failed (after reporting the target not ready: " + sr.NotReady + ")"
		}
	}
	appendEvidenceChangelog(root, recipeID, "prove",
		fmt.Sprintf("run %s %s: %s, checks %d (%d failed), evidence %d/%d", journey, result, state.ExitText(run.ExitCode, run.TimedOut),
			j.Checks, len(j.ChecksFailed), len(evidence)-len(missing), len(evidence)), run.CodeHash)
	return j, sr, nil
}

// readVerdict reads the checks a drive wrote: {"checks": [{"check": "<what
// it checked>", "pass": true|false, ...}]}, with "name" and "passed" taken
// as the same fields.  It returns how many checks there were, the names of
// the failed ones, and why the file could not be used: missing, left from
// an earlier run (written before this one started), not JSON, or a check
// with no pass value.  A top-level "pass": false counts as a failed check.
func readVerdict(path string, started time.Time) (int, []string, string) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, nil, "the drive wrote no verdict file"
	}
	if info.ModTime().Before(started.Add(-2 * time.Second)) {
		return 0, nil, "the verdict file was not written by this run (it is older than the drive)"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err.Error()
	}
	var v struct {
		Pass   *bool            `json:"pass"`
		Passed *bool            `json:"passed"`
		Checks []map[string]any `json:"checks"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return 0, nil, "the verdict file is not JSON: " + err.Error()
	}
	var failed []string
	for i, c := range v.Checks {
		name, _ := c["check"].(string)
		if name == "" {
			name, _ = c["name"].(string)
		}
		if name == "" {
			name = fmt.Sprintf("check %d", i+1)
		}
		ok, has := c["pass"].(bool)
		if !has {
			ok, has = c["passed"].(bool)
		}
		if !has {
			return len(v.Checks), nil, fmt.Sprintf("%s has no pass value", name)
		}
		if !ok {
			failed = append(failed, name)
		}
	}
	for _, top := range []*bool{v.Pass, v.Passed} {
		if top != nil && !*top {
			failed = append(failed, "verdict: pass=false")
			break
		}
	}
	return len(v.Checks), failed, ""
}

func executeProveDefer(root, recipeID, journey, reason, owner string) error {
	if strings.TrimSpace(reason) == "" || strings.TrimSpace(owner) == "" {
		return errors.New("--reason and --owner are both required: a deferral says why and who runs it")
	}
	rec, err := loadOrNewProve(root, recipeID)
	if err != nil {
		return err
	}
	j := rec.Journeys[journey]
	if j == nil {
		return fmt.Errorf("%s is not a planned journey; plan it first with `bts prove plan %s --journey %s`", journey, recipeID, journey)
	}
	j.Deferred = &state.Deferral{Reason: strings.TrimSpace(reason), Owner: strings.TrimSpace(owner), At: time.Now().UTC().Format(time.RFC3339)}
	if err := state.SaveProveRecord(root, recipeID, rec); err != nil {
		return err
	}
	hash, _ := engine.CodeHash(root, recipeID)
	appendEvidenceChangelog(root, recipeID, "prove", fmt.Sprintf("deferred %s to %s: %s", journey, j.Deferred.Owner, j.Deferred.Reason), hash)
	return nil
}

func sortedJourneys(rec *state.ProveRecord) []string {
	names := make([]string, 0, len(rec.Journeys))
	for n := range rec.Journeys {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func printProveStatus(rec *state.ProveRecord) {
	if rec.NoSurface != "" {
		fmt.Printf("[bts] no user-facing surface: %s\n", rec.NoSurface)
		return
	}
	fmt.Println("[bts] journeys:")
	for _, n := range sortedJourneys(rec) {
		j := rec.Journeys[n]
		status := "open"
		switch {
		case j.Deferred != nil:
			status = fmt.Sprintf("deferred to %s (%s)", j.Deferred.Owner, j.Deferred.Reason)
		case j.Run != nil && j.Passed():
			status = "driven"
			if j.Verdict != "" {
				status = fmt.Sprintf("driven, %d checks passed", j.Checks)
			}
		case j.Run != nil:
			status = "failed"
			switch {
			case j.Run.TimedOut:
				status += ": the drive " + state.TimedOutText
			case j.VerdictError != "":
				status += ": " + j.VerdictError
			case len(j.ChecksFailed) > 0:
				status += ": " + strings.Join(j.ChecksFailed, "; ")
			case j.Run.CodeHashAtStart != "":
				status += ": " + codeMovedText(j.Run)
			case j.Verdict != "" && j.Checks == 0 && j.Run.Passed() && len(j.EvidenceMissing) == 0:
				status += ": no checks recorded"
			}
		}
		if len(j.Invariants) > 0 {
			status += " [observes " + strings.Join(j.Invariants, ", ") + "]"
		}
		if len(j.Files) > 0 {
			status += " [depends on " + strings.Join(j.Files, ", ")
			if j.FilesPending {
				status += ", from its next drive"
			}
			status += "]"
		}
		if j.Kept != nil {
			var kept []string
			for f := range j.Kept.Files {
				kept = append(kept, f)
			}
			sort.Strings(kept)
			status += fmt.Sprintf(" [kept for %s by the user's word: %q]", strings.Join(kept, ", "), j.Kept.Answer)
		}
		fmt.Printf("  %-24s %s\n", n, status)
	}
}
