package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// interruptWhen replaces the mutation commands' signal context with one the
// test ends once the file at started exists: an interrupt mid-run.
func interruptWhen(t *testing.T, started string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	prev := mutationSignals
	mutationSignals = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	t.Cleanup(func() { mutationSignals = prev; cancel() })
	go func() {
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(started); err == nil {
				cancel()
				return
			}
		}
	}()
}

// gone reports whether pid has exited, waiting up to three seconds for
// the kill to land.
func gone(pid int) bool {
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
	}
	return false
}

// bts #78: an interrupt (Ctrl-C, an agent's tool timeout) stops the run in
// flight with its process group, and the teardown still runs before bts
// exits; nothing is recorded for the run, and its copy is removed.
func TestRunMutation_InterruptKillsTheRunAndStillTearsDown(t *testing.T) {
	root, id := newMutateFixture(t)
	shared, rebuild := sharedState(t)
	scratch := t.TempDir()
	started, pidFile, runIDFile := filepath.Join(scratch, "started"), filepath.Join(scratch, "pid"), filepath.Join(scratch, "run-id")
	// The falsifier rebuilds the shared state from the mutated copy, then
	// hangs in a child process, as a test against a database might.
	setFalsifier(t, root, id, rebuild+`; sleep 60 & echo $! > "`+pidFile+`"; touch "`+started+`"; wait`)
	interruptWhen(t, started)

	var out bytes.Buffer
	begin := time.Now()
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: rebuild + `; echo "$BTS_RUN_ID" > "` + runIDFile + `"`, TimeoutSec: 120,
	}, &out)
	if !errors.Is(err, errMutationInterrupted) || m != nil {
		t.Fatalf("the run is interrupted and not recorded: %+v, %v\n%s", m, err, out.String())
	}
	if took := time.Since(begin); took > 20*time.Second {
		t.Fatalf("the interrupt must stop the run, not wait for it: %s", took)
	}
	assertSharedClean(t, shared, "after an interrupt")
	if !strings.Contains(out.String(), "INV-001 interrupted") {
		t.Errorf("the output says the run was interrupted:\n%s", out.String())
	}

	data, _ := os.ReadFile(pidFile)
	pid, perr := strconv.Atoi(strings.TrimSpace(string(data)))
	if perr != nil {
		t.Fatalf("the falsifier's child wrote no pid: %q", data)
	}
	if !gone(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("the run's process group must be killed: child %d still runs", pid)
	}
	runID, _ := os.ReadFile(runIDFile)
	if strings.TrimSpace(string(runID)) == "" {
		t.Fatal("the teardown ran in the copy")
	}
	if _, err := os.Stat(filepath.Join(os.TempDir(), strings.TrimSpace(string(runID)))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is removed after an interrupt: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation != nil {
		t.Errorf("nothing is recorded for an interrupted run: %+v", ev.Falsifiers["INV-001"].Mutation)
	}
}

// An interrupted rerun stops, keeps each mutation's previous run, and
// still tears down the run it stopped.
func TestMutateRerun_InterruptStopsAndKeepsThePreviousRuns(t *testing.T) {
	root, id := newMutateFixture(t)
	shared, rebuild := sharedState(t)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	before, _ := state.LoadBuildEvidence(root, id)
	started := filepath.Join(t.TempDir(), "started")
	setFalsifierKeepingMutation(t, root, id, rebuild+`; touch "`+started+`"; sleep 60`)
	interruptWhen(t, started)

	var out bytes.Buffer
	_, err := executeMutateRerunWith(root, id, "", rebuild, 120, &out)
	if !errors.Is(err, errMutationInterrupted) {
		t.Fatalf("the rerun is interrupted: %v\n%s", err, out.String())
	}
	assertSharedClean(t, shared, "after an interrupted rerun")
	after, _ := state.LoadBuildEvidence(root, id)
	if after.Falsifiers["INV-001"].Mutation.RunAt != before.Falsifiers["INV-001"].Mutation.RunAt {
		t.Errorf("the previous run is kept: %+v", after.Falsifiers["INV-001"].Mutation)
	}
}

// A real SIGINT, sent to a process running the mutation as the command
// does, ends it with 130 after the teardown ran: the signal path itself,
// not a context the test cancels.
func TestFalsifierMutate_ARealInterruptTearsDown(t *testing.T) {
	if os.Getenv("BTS_INTERRUPT_CHILD") != "" {
		_, err := executeFalsifierMutate(os.Getenv("BTS_INTERRUPT_ROOT"), os.Getenv("BTS_INTERRUPT_ID"), mutateOptions{
			Inv: "INV-001", PatchFile: os.Getenv("BTS_INTERRUPT_PATCH"), Expect: inv001TestID,
			Teardown: os.Getenv("BTS_INTERRUPT_TEARDOWN"), TimeoutSec: 120,
		}, os.Stdout)
		if errors.Is(err, errMutationInterrupted) {
			os.Exit(130)
		}
		os.Exit(1)
	}
	root, id := newMutateFixture(t)
	shared, rebuild := sharedState(t)
	scratch := t.TempDir()
	started, pidFile := filepath.Join(scratch, "started"), filepath.Join(scratch, "pid")
	setFalsifier(t, root, id, rebuild+`; sleep 60 & echo $! > "`+pidFile+`"; touch "`+started+`"; wait`)

	child := exec.Command(os.Args[0], "-test.run=^TestFalsifierMutate_ARealInterruptTearsDown$")
	child.Env = append(os.Environ(), "BTS_INTERRUPT_CHILD=1", "BTS_INTERRUPT_ROOT="+root, "BTS_INTERRUPT_ID="+id,
		"BTS_INTERRUPT_PATCH="+writePatch(t, root, breakGuardPatch), "BTS_INTERRUPT_TEARDOWN="+rebuild)
	var out bytes.Buffer
	child.Stdout, child.Stderr = &out, &out
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = child.Process.Kill()
			t.Fatalf("the run never started:\n%s", out.String())
		}
	}
	if err := child.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := child.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 130 {
		t.Fatalf("an interrupted mutation exits 130: %v\n%s", err, out.String())
	}
	assertSharedClean(t, shared, "after a real SIGINT")
	data, _ := os.ReadFile(pidFile)
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err != nil || !gone(pid) {
		if err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		t.Fatalf("the run's process group must be killed: %q", data)
	}
}

// setFalsifierKeepingMutation changes INV-001's command and its stored
// mutation's command together, as a repoint does, so the rerun runs the
// new command and may record over the old run.
func setFalsifierKeepingMutation(t *testing.T, root, id, cmd string) {
	t.Helper()
	ev, err := state.LoadBuildEvidence(root, id)
	if err != nil {
		t.Fatal(err)
	}
	f := ev.Falsifiers["INV-001"]
	f.Command, f.Mutation.Command = cmd, cmd
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
}
