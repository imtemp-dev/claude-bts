package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// copySetup is the command that makes a fresh copy of the project runnable:
// the --setup flag when one is given, else implement.setup_cmd, else the
// setup of the feature the recipe is bound to.  A copy holds what git
// lists, so an ignored virtualenv or node_modules is not in it (trial
// problems #141, #156).
func copySetup(root, recipeID, flag string) string {
	if s := strings.TrimSpace(flag); s != "" {
		return s
	}
	if cfg, err := engine.LoadSettings(root); err == nil {
		if s := strings.TrimSpace(cfg.Implement.SetupCmd); s != "" {
			return s
		}
	}
	if r, err := state.LoadRecipeState(root, recipeID); err == nil {
		return feature.SetupFor(r)
	}
	return ""
}

// copyTeardown is the command that undoes what a mutation run changed
// outside its copy, such as a local database every worktree shares (bts
// #78): the --teardown flag when one is given, else implement.teardown_cmd,
// else the teardown of the feature the recipe is bound to.
func copyTeardown(root, recipeID, flag string) string {
	if s := strings.TrimSpace(flag); s != "" {
		return s
	}
	if cfg, err := engine.LoadSettings(root); err == nil {
		if s := strings.TrimSpace(cfg.Implement.TeardownCmd); s != "" {
			return s
		}
	}
	if r, err := state.LoadRecipeState(root, recipeID); err == nil {
		return feature.TeardownFor(r)
	}
	return ""
}

// dependencyDirNames name the directories a package manager fills, which a
// project's .gitignore keeps out of git and so out of every copy bts makes.
var dependencyDirNames = map[string]bool{
	"node_modules": true, "bower_components": true, ".venv": true, "venv": true, "vendor": true,
}

// ignoredDependencyDirs lists the project's dependency directories git
// ignores (node_modules, a virtualenv), each with a trailing slash.  A copy
// holds what git lists, so it has none of them until a setup makes them.
// Outside git a copy holds everything, and the list is empty.
func ignoredDependencyDirs(root string) []string {
	out, err := exec.Command("git", "-C", root, "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z").Output()
	if err != nil {
		return nil
	}
	var dirs []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if strings.HasSuffix(rel, "/") && !skipInCopy(rel) && dependencyDirNames[path.Base(rel)] {
			dirs = append(dirs, rel)
		}
	}
	return dirs
}

// warnNoSetup is said when no setup applies to the copies bts is about to
// make: it names the project's ignored dependency directories they will
// lack, which an adversary's tests may need (bts #33).  With none, it says
// nothing.
func warnNoSetup(root string, sink io.Writer) {
	dirs := ignoredDependencyDirs(root)
	if len(dirs) == 0 {
		return
	}
	shown, more := dirs, ""
	if len(shown) > 4 {
		shown, more = shown[:4], fmt.Sprintf(" and %d more", len(dirs)-4)
	}
	fmt.Fprintf(sink, "[bts] no setup applies (no --setup, implement.setup_cmd or feature setup), and a copy holds only what git lists, "+
		"so the copies lack the project's ignored %s%s.  If the tests need them, run your setup in each seat's copy before spawning "+
		"the adversaries, and give it to the later copies too: implement.setup_cmd in .bts/config/settings.yaml, or --setup on verify.\n",
		strings.Join(shown, ", "), more)
}

// runCopySetup runs setup in a copy.  An error means nothing run in the
// copy would describe the code, so the caller runs nothing there.
func runCopySetup(dir, setup string, timeoutSec int, sink io.Writer) error {
	return runCopySetupIn(context.Background(), dir, setup, nil, timeoutSec, sink)
}

// runCopySetupIn is runCopySetup with runShellCommandIn's context and env.
func runCopySetupIn(ctx context.Context, dir, setup string, env []string, timeoutSec int, sink io.Writer) error {
	if setup == "" {
		return nil
	}
	s, err := runShellCommandIn(ctx, dir, setup, env, timeoutSec, sink)
	if err != nil {
		return fmt.Errorf("setup %q: %w", setup, err)
	}
	if s.ExitCode != 0 || s.TimedOut {
		return &copySetupError{setup: setup, exit: s.ExitCode, timedOut: s.TimedOut, sec: runTimeout(timeoutSec), tail: lastLines(s.Output, 3)}
	}
	return nil
}

// copySetupError is a setup that ran in a copy and failed: the copy's
// environment failed, not the code, so what was to run there did not run
// (bts #94).  A setup the timeout stopped says so (bts #224).
type copySetupError struct {
	setup    string
	exit     int
	timedOut bool
	sec      int
	tail     string
}

func (e *copySetupError) Error() string {
	if e.timedOut {
		return fmt.Sprintf("setup %q timed out in the copy after %ds (killed while still running; a larger --timeout gives it longer): %s", e.setup, e.sec, e.tail)
	}
	return fmt.Sprintf("setup %q failed in the copy (exit=%d): %s", e.setup, e.exit, e.tail)
}

// lastLines is the end of a run's output, on one line.
func lastLines(out []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// suspectRun is a finding whose rerun stopped on a missing dependency.
type suspectRun struct {
	id, why string
}

// controlCopyRun runs the recipe's own tests, as test-results.json recorded
// them, in a fresh copy with the same setup.  It tells a copy that lacks
// the project's environment (the tests fail there too) from a finding whose
// own scenario needs what is missing (the tests pass).
type controlRun struct {
	passed bool
	// ok is false when there is no recorded test command to run.
	ok bool
	// timedOut: the timeout stopped the control's setup or tests, so it
	// tells nothing either way (bts #224).
	timedOut bool
	// detail is a sentence on what the control run showed.
	detail string
}

func controlCopyRun(root, recipeID, setup string, timeoutSec int) controlRun {
	failsToo := func(s string) controlRun {
		return controlRun{ok: true, detail: "The recipe's own tests fail in such a copy too: " + s + "."}
	}
	timedOut := func(what string) controlRun {
		return controlRun{ok: true, timedOut: true, detail: fmt.Sprintf(
			"The control run of the recipe's own tests could not tell whether the copy lacks the environment: %s %s in such a copy after %ds.",
			what, state.TimedOutText, runTimeout(timeoutSec))}
	}
	tr, err := state.LoadTestResults(root, recipeID)
	if err != nil || tr == nil || strings.TrimSpace(tr.Command) == "" {
		return controlRun{}
	}
	dir, err := os.MkdirTemp("", "bts-control-*")
	if err != nil {
		return failsToo(err.Error())
	}
	defer os.RemoveAll(dir)
	if _, err := copyProjectTo(root, dir); err != nil {
		return failsToo("copy project: " + err.Error())
	}
	if err := runCopySetup(dir, setup, timeoutSec, io.Discard); err != nil {
		var se *copySetupError
		if errors.As(err, &se) && se.timedOut {
			return timedOut(fmt.Sprintf("its setup, %q,", setup))
		}
		return failsToo(err.Error())
	}
	run, err := runShellCommand(dir, tr.Command, timeoutSec, io.Discard)
	if err != nil {
		return failsToo(err.Error())
	}
	if run.ExitCode == 0 && !run.TimedOut {
		return controlRun{passed: true, ok: true}
	}
	if run.TimedOut {
		return timedOut(fmt.Sprintf("`%s`", tr.Command))
	}
	detail := fmt.Sprintf("`%s` exits %d there", tr.Command, run.ExitCode)
	if why := engine.MissingDependency(run.Output, run.ExitCode); why != "" {
		detail += " (" + why + ")"
	}
	return failsToo(detail)
}

// couldNotRunError names findings whose reruns could not run in a copy, and
// how to give the copies the project's environment.  A control run the
// timeout stopped blames nothing, so it asks only for a longer timeout.
func couldNotRunError(recipeID, setup string, control controlRun, suspects []suspectRun, recheck bool) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%d finding(s) could not run in a fresh copy of the project:", len(suspects))
	for _, s := range suspects {
		fmt.Fprintf(&b, "\n  %s: %s", s.id, s.why)
	}
	if control.detail != "" {
		b.WriteString("\n" + control.detail)
	}
	switch {
	case control.timedOut:
		b.WriteString("\nGive it longer with a larger --timeout")
	case setup == "":
		b.WriteString("\nThe copies ran no setup, and a copy holds only what git lists (no ignored virtualenv or node_modules).  " +
			"Give them one: implement.setup_cmd in .bts/config/settings.yaml, the feature's (bts feature setup <feature> \"<command>\"), or --setup here")
	default:
		fmt.Fprintf(&b, "\nThe copies ran setup %q, which did not provide it; fix the setup", setup)
	}
	if recheck {
		fmt.Fprintf(&b, ", then run `bts interrogate verify %s --recheck` again.  The other findings' reruns were recorded.", recipeID)
	} else {
		fmt.Fprintf(&b, ", then run `bts interrogate verify %s` again.  Nothing was recorded.", recipeID)
	}
	return fmt.Errorf("%s", b.String())
}
