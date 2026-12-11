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
// every journey again, the ones already proved included.  A journey whose
// last drive passed, with the same drive command, on the code as it is now,
// is not driven again unless --again asks for it, so a rerun batch resumes
// where it died.
func TestProveRun_AProvedJourneyIsNotDrivenAgain(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	ev := []string{".verify/zero.txt"}
	if j, err := executeProveRun(root, id, "zero-is-refused", driveCmd, ev, driveVerdict, 30, io.Discard); err != nil || !j.Passed() {
		t.Fatalf("the first drive passes: %+v %v", j, err)
	}
	// A rerun would leave this mark; a skipped one does not.
	marked := driveCmd + ` && touch .verify/drove-again`
	again := func() bool {
		_, err := os.Stat(filepath.Join(root, ".verify", "drove-again"))
		_ = os.Remove(filepath.Join(root, ".verify", "drove-again"))
		return err == nil
	}

	if line := proveAlready(root, id, "zero-is-refused", driveCmd); !strings.Contains(line, "zero-is-refused already proved on code") {
		t.Fatalf("the same drive on the same code is already proved: %q", line)
	}
	if line := proveAlready(root, id, "zero-is-refused", marked); line != "" || again() {
		t.Fatalf("a different drive command runs: %q", line)
	}
	if _, err := executeProveRun(root, id, "zero-is-refused", marked, ev, driveVerdict, 30, io.Discard); err != nil || !again() {
		t.Fatalf("the changed drive ran: %v", err)
	}

	// The code changes: the proof is stale, and the drive runs.
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode+"# later\n"), 0644)
	if line := proveAlready(root, id, "zero-is-refused", marked); line != "" {
		t.Fatalf("a drive on older code is not a proof of this code: %q", line)
	}

	// A failed drive is never skipped.
	if _, err := executeProveRun(root, id, "zero-is-refused", "exit 3", ev, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if line := proveAlready(root, id, "zero-is-refused", "exit 3"); line != "" {
		t.Fatalf("a failed drive runs again: %q", line)
	}
}

// Through the command: the skip prints its line and exits 0, and --again
// drives anyway.
func TestProveRunCommand_SkipsAProvedJourneyUnlessAgain(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := executeProveRun(root, id, "zero-is-refused", driveCmd, nil, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	marked := driveCmd + ` && touch .verify/drove-again`
	// The skip compares the drive command too, so record the marked one.
	if _, err := executeProveRun(root, id, "zero-is-refused", marked, nil, driveVerdict, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(root, ".verify", "drove-again"))
	t.Chdir(root)
	t.Cleanup(func() { resetFlags(proveRunCmd); rootCmd.SetArgs(nil) })

	out := captureStdout(t, func() {
		rootCmd.SetArgs([]string{"prove", "run", id, "--journey", "zero-is-refused", "--cmd", marked, "--verdict", driveVerdict})
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(filepath.Join(root, ".verify", "drove-again")); err == nil || !strings.Contains(out, "already proved") {
		t.Fatalf("a proved journey is skipped and says so:\n%s", out)
	}

	resetFlags(proveRunCmd)
	out = captureStdout(t, func() {
		rootCmd.SetArgs([]string{"prove", "run", id, "--journey", "zero-is-refused", "--cmd", marked, "--verdict", driveVerdict, "--again"})
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(filepath.Join(root, ".verify", "drove-again")); err != nil || !strings.Contains(out, "zero-is-refused driven") {
		t.Fatalf("--again drives it:\n%s", out)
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
