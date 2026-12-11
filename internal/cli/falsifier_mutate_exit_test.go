package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// #93: `bts falsifier mutate --rerun` must end non-zero while any stored
// mutation could not be rerun, did not kill its falsifier, or timed out,
// or a script reading the exit code takes the run as passing.
// executeMutateRerun's result is tested elsewhere; these run the command
// through ExitOnError, as the binary does, in a child test process, since
// the command calls os.Exit.

const (
	// childReturned is what the child prints when the command returned
	// without an error, so the parent can tell a zero exit from a child
	// that never ran the command.
	childReturned = "[child] bts falsifier mutate --rerun returned"
	// childSetupFailed is the child's exit code when it could not start
	// the command, which bts itself never uses.
	childSetupFailed = 3
)

// runMutateRerunChild runs `bts falsifier mutate <id> --rerun` in root and
// returns its exit code with what it printed on stdout and stderr.
func runMutateRerunChild(t *testing.T, root, id string, timeoutSec int) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFalsifierMutateRerunChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), "BTS_MUTATE_CHILD_ROOT="+root, "BTS_MUTATE_CHILD_RECIPE="+id,
		fmt.Sprintf("BTS_MUTATE_CHILD_TIMEOUT=%d", timeoutSec))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	if code == childSetupFailed {
		t.Fatalf("the child could not run the command:\n%s%s", out.String(), errOut.String())
	}
	return code, out.String(), errOut.String()
}

// TestFalsifierMutateRerunChildProcess is runMutateRerunChild's child: it
// runs the rerun in the root its parent names, and does nothing on its own.
func TestFalsifierMutateRerunChildProcess(t *testing.T) {
	root, id := os.Getenv("BTS_MUTATE_CHILD_ROOT"), os.Getenv("BTS_MUTATE_CHILD_RECIPE")
	if root == "" {
		t.Skip("runs only as runMutateRerunChild's child process")
	}
	if err := os.Chdir(root); err != nil {
		fmt.Fprintln(os.Stderr, "[child]", err)
		os.Exit(childSetupFailed)
	}
	rootCmd.SetArgs([]string{"falsifier", "mutate", id, "--rerun", "--timeout", os.Getenv("BTS_MUTATE_CHILD_TIMEOUT")})
	ExitOnError()
	fmt.Println(childReturned)
}

// twoStoredMutations is the mutate fixture with INV-001 and INV-002 each
// recorded with a mutation that kills its falsifier.
func twoStoredMutations(t *testing.T) (root, id string) {
	t.Helper()
	root, id = newMutateFixture(t)
	ev, _ := state.LoadBuildEvidence(root, id)
	ev.Falsifiers["INV-002"] = &state.Falsifier{Command: inv002Falsifier}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	for _, o := range []mutateOptions{
		{Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30},
		{Inv: "INV-002", PatchFile: writePatch(t, root, breakHelperDiff), Expect: inv002TestID, TimeoutSec: 30},
	} {
		if _, err := executeFalsifierMutate(root, id, o, io.Discard); err != nil {
			t.Fatalf("%s: %v", o.Inv, err)
		}
	}
	return root, id
}

func writeRelay(t *testing.T, root, code string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(code), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestFalsifierMutateRerun_ExitCode(t *testing.T) {
	const (
		killed1 = "INV-001    exit=1   killed"
		killed2 = "INV-002    exit=1   killed"
	)
	rewritten := strings.Replace(guardedCode, "    # the guard\n    return x > 0\n", "    # the guard, rewritten\n    return 0 < x\n", 1)
	for _, c := range []struct {
		name    string
		after   func(t *testing.T, root, id string)
		timeout int
		code    int
		stdout  []string // each printed on stdout
		stderr  []string // each printed on stderr; none means no Error: line
		never   []string // printed on neither
	}{
		{
			name:   "every rerun killed",
			after:  func(*testing.T, string, string) {},
			code:   0,
			stdout: []string{killed1, killed2, childReturned},
			never:  []string{"NOT KILLED", "TIMED OUT"},
		},
		{
			name:   "a stored patch no longer applies",
			after:  func(t *testing.T, root, _ string) { writeRelay(t, root, rewritten) },
			code:   1,
			stdout: []string{killed2},
			stderr: []string{"Error: 1 stored mutation(s) could not be rerun", "INV-001: the patch does not apply"},
			never:  []string{"NOT KILLED", "TIMED OUT", childReturned},
		},
		{
			name: "a stored patch file is gone",
			after: func(t *testing.T, root, id string) {
				ev, _ := state.LoadBuildEvidence(root, id)
				p := filepath.Join(state.RecipeDir(root, id), filepath.FromSlash(ev.Falsifiers["INV-001"].Mutation.Patch))
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
			},
			code:   1,
			stdout: []string{killed2},
			stderr: []string{"Error: 1 stored mutation(s) could not be rerun", "INV-001: read stored patch"},
			never:  []string{"NOT KILLED", "TIMED OUT", childReturned},
		},
		{
			// The patch still applies, but the falsifier now finds its
			// guard's text in a comment, so it passes with the guard broken.
			// The comment goes above the code: INV-002's patch ends at the
			// end of the file, and applies as written only there (bts #268).
			name:   "a rerun does not kill its falsifier",
			after:  func(t *testing.T, root, _ string) { writeRelay(t, root, "# was: return x > 0\n"+guardedCode) },
			code:   1,
			stdout: []string{"INV-001    exit=0   NOT KILLED", killed2, "1 of 2 falsifiers did not fail with their guard broken"},
			never:  []string{"TIMED OUT", childReturned},
		},
		{
			name: "a rerun times out",
			after: func(t *testing.T, root, id string) {
				ev, _ := state.LoadBuildEvidence(root, id)
				ev.Falsifiers["INV-002"].Command = "sleep 5; " + inv002Falsifier
				if err := state.SaveBuildEvidence(root, id, ev); err != nil {
					t.Fatal(err)
				}
			},
			timeout: 1,
			code:    1,
			stdout:  []string{killed1, "TIMED OUT", "1 of 2 mutation runs timed out"},
			never:   []string{"NOT KILLED", childReturned},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := twoStoredMutations(t)
			c.after(t, root, id)
			timeout := c.timeout
			if timeout == 0 {
				timeout = 30
			}
			code, stdout, stderr := runMutateRerunChild(t, root, id, timeout)
			if code != c.code {
				t.Errorf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, c.code, stdout, stderr)
			}
			for _, s := range c.stdout {
				if !strings.Contains(stdout, s) {
					t.Errorf("stdout lacks %q:\n%s", s, stdout)
				}
			}
			for _, s := range c.stderr {
				if !strings.Contains(stderr, s) {
					t.Errorf("stderr lacks %q:\n%s", s, stderr)
				}
			}
			if len(c.stderr) == 0 && strings.Contains(stderr, "Error:") {
				t.Errorf("an Error: line where the exit must come from the verdicts alone:\n%s", stderr)
			}
			for _, s := range c.never {
				if strings.Contains(stdout+stderr, s) {
					t.Errorf("printed %q:\nstdout:\n%s\nstderr:\n%s", s, stdout, stderr)
				}
			}
		})
	}
}
