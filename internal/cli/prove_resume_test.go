package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #163: a batched prove script that waited for lanes died at the agent
// harness's 2-hour limit for background tasks, and running it again drove
// every journey again, the ones already proved included.  With --resume a
// journey whose last drive passed, with the same command, evidence and
// verdict file, on the code as it is now, is not driven again, so a rerun
// batch resumes where it died.  Without --resume every drive runs.
func TestProveRun_AProvedJourneyIsSkippedOnResume(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	ev := []string{".verify/zero.txt"}
	if j, err := executeProveRun(root, id, "zero-is-refused", driveCmd, ev, driveVerdict, 30, io.Discard); err != nil || !j.Passed() {
		t.Fatalf("the first drive passes: %+v %v", j, err)
	}
	if line := proveAlready(root, id, "zero-is-refused", driveCmd, ev, driveVerdict); !strings.Contains(line, "zero-is-refused already proved on code") {
		t.Fatalf("the same drive on the same code is already proved: %q", line)
	}
	for name, c := range map[string]struct {
		cmd, verdict string
		ev           []string
	}{
		"another command":      {driveCmd + " && true", driveVerdict, ev},
		"other evidence":       {driveCmd, driveVerdict, nil},
		"another verdict file": {driveCmd, ".verify/other.json", ev},
	} {
		if line := proveAlready(root, id, "zero-is-refused", c.cmd, c.ev, c.verdict); line != "" {
			t.Errorf("%s: the drive runs: %q", name, line)
		}
	}

	// The code changes: the proof is stale, and the drive runs.
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode+"# later\n"), 0644)
	if line := proveAlready(root, id, "zero-is-refused", driveCmd, ev, driveVerdict); line != "" {
		t.Fatalf("a drive on older code is not a proof of this code: %q", line)
	}

	// A drive the code moved under (bts #166) did not pass: it runs again.
	moving := driveCmd + ` && printf '# meanwhile\n' >> src/relay.py`
	if _, err := executeProveRun(root, id, "zero-is-refused", moving, ev, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if line := proveAlready(root, id, "zero-is-refused", moving, ev, driveVerdict); line != "" {
		t.Fatalf("a drive the code moved under is driven again: %q", line)
	}

	// A failed drive is never skipped.
	if _, err := executeProveRun(root, id, "zero-is-refused", "exit 3", ev, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if line := proveAlready(root, id, "zero-is-refused", "exit 3", ev, driveVerdict); line != "" {
		t.Fatalf("a failed drive runs again: %q", line)
	}
}

// Through the command: --resume skips a proved journey, prints its line and
// exits 0; without it the drive runs.
func TestProveRunCommand_ResumeSkipsAProvedJourney(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	marked := driveCmd + ` && touch .verify/drove-again`
	if _, err := executeProveRun(root, id, "zero-is-refused", marked, nil, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(root, ".verify", "drove-again")
	_ = os.Remove(mark)
	t.Chdir(root)
	t.Cleanup(func() { resetFlags(proveRunCmd); rootCmd.SetArgs(nil) })
	args := []string{"prove", "run", id, "--journey", "zero-is-refused", "--cmd", marked, "--verdict", driveVerdict}

	out := captureStdout(t, func() {
		rootCmd.SetArgs(append(append([]string{}, args...), "--resume"))
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(mark); err == nil || !strings.Contains(out, "already proved") {
		t.Fatalf("--resume skips a proved journey and says so:\n%s", out)
	}

	resetFlags(proveRunCmd)
	out = captureStdout(t, func() {
		rootCmd.SetArgs(args)
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(mark); err != nil || !strings.Contains(out, "zero-is-refused driven") {
		t.Fatalf("without --resume the drive runs:\n%s", out)
	}
}

// captureStdout returns what fn printed to stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	saved := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() {
		_ = w.Close()
		os.Stdout = saved
	}()
	fn()
	_ = w.Close()
	os.Stdout = saved
	return <-done
}
