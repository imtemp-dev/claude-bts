package cli

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #72, #33: `bts interrogate prepare` takes --setup as verify and pin
// do, with or without --rescope, and when no setup applies while the
// project has ignored dependency directories no copy holds, it names them.

// runPrepare runs `bts interrogate prepare <id> args...` in root and
// returns what it wrote to stderr.  The copies it seats are removed after
// the test.
func runPrepare(t *testing.T, root, id string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(root)
	resetFlags(interrogatePrepareCmd)
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	saved := os.Stdout
	os.Stdout = devnull
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{"interrogate", "prepare", id}, args...))
	err = rootCmd.Execute()
	os.Stdout = saved
	_ = devnull.Close()
	rootCmd.SetErr(nil)
	rootCmd.SetArgs(nil)
	resetFlags(interrogatePrepareCmd)
	if run, _ := state.LoadInterrogateRun(root, id); run != nil {
		t.Cleanup(func() {
			for _, a := range run.Adversaries {
				_ = os.RemoveAll(a.Copy)
			}
		})
	}
	return errOut.String(), err
}

func TestInterrogatePrepare_SetupFlagRunsInEachCopy(t *testing.T) {
	root, id := newBuildFixture(t)
	// The flag wins over implement.setup_cmd, as on verify and pin.
	writeSetupSetting(t, root, "exit 3")
	stderr, err := runPrepare(t, root, id, "--setup", envSetup)
	if err != nil {
		t.Fatalf("prepare --setup: %v\n%s", err, stderr)
	}
	run, _ := state.LoadInterrogateRun(root, id)
	if run == nil || len(run.Adversaries) != 2 {
		t.Fatalf("two seats expected: %+v", run)
	}
	for _, a := range run.Adversaries {
		if _, err := os.Stat(filepath.Join(a.Copy, "env", "bin", "depcli")); err != nil {
			t.Errorf("%s's copy must have run the --setup command: %v", a.Name, err)
		}
	}
	if !strings.Contains(stderr, "ran setup: "+envSetup) {
		t.Errorf("prepare must say each copy ran the setup:\n%s", stderr)
	}
}

func TestInterrogateRescope_SetupFlagRunsInTheNewSeatsCopy(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	writeReport(t, root, id, run.Adversaries[0], nil)
	writeReport(t, root, id, run.Adversaries[1], nil)
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A large change: a new code file the adversaries never saw.
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte("## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n"+
		"|---|---|---|---|---|\n| 1 | `src/relay.py` | create | — | the relay |\n| 2 | `src/retry.py` | create | — | retries |\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "src", "retry.py"), []byte("def retry(): pass\n"), 0644)

	stderr, err := runPrepare(t, root, id, "--rescope", "--setup", envSetup)
	if err != nil {
		t.Fatalf("prepare --rescope --setup: %v\n%s", err, stderr)
	}
	rescoped, _ := state.LoadInterrogateRun(root, id)
	seated := 0
	for _, a := range rescoped.Adversaries {
		if !a.InRound(rescoped.CurrentRound()) {
			continue
		}
		seated++
		if _, err := os.Stat(filepath.Join(a.Copy, "env", "bin", "depcli")); err != nil {
			t.Errorf("round %d's %s copy must have run the --setup command: %v", rescoped.CurrentRound(), a.Name, err)
		}
	}
	if rescoped.CurrentRound() != 2 || seated != 1 {
		t.Fatalf("one seat in round 2 expected, got %d in round %d", seated, rescoped.CurrentRound())
	}
}

func TestInterrogatePrepare_NamesTheDependenciesNoSetupGives(t *testing.T) {
	root, id := newBuildFixture(t)
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(root, ".gitignore"), []byte("node_modules/\n.venv/\ndist/\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "dist"), 0755)
	_ = os.WriteFile(filepath.Join(root, "dist", "app.js"), []byte("x"), 0644)
	interrogateJSON := filepath.Join(state.RecipeDir(root, id), "interrogate.json")

	// Only build output is ignored: a copy lacks nothing a setup installs.
	stderr, err := runPrepare(t, root, id)
	if err != nil {
		t.Fatalf("prepare: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "no setup") {
		t.Errorf("no dependency directory is missing, so no warning:\n%s", stderr)
	}

	// The project has installed dependencies git ignores, and no setup
	// applies: prepare names them and how to give the copies a setup.
	for _, d := range []string{"node_modules/left-pad", "ui/node_modules/react", ".venv/bin"} {
		_ = os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0755)
		_ = os.WriteFile(filepath.Join(root, filepath.FromSlash(d), "f"), []byte("x"), 0644)
	}
	_ = os.Remove(interrogateJSON)
	stderr, err = runPrepare(t, root, id)
	if err != nil {
		t.Fatalf("prepare: %v\n%s", err, stderr)
	}
	for _, want := range []string{"no setup", "node_modules/", "ui/node_modules/", ".venv/", "implement.setup_cmd", "--setup"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the warning must name %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "dist/") {
		t.Errorf("build output is not a dependency directory:\n%s", stderr)
	}

	// With a setup there is nothing to warn about.
	_ = os.Remove(interrogateJSON)
	stderr, err = runPrepare(t, root, id, "--setup", "true")
	if err != nil {
		t.Fatalf("prepare --setup: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "no setup") {
		t.Errorf("a setup applies, so no warning:\n%s", stderr)
	}
}
