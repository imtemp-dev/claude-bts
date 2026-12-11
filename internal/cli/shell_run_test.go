package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shortGrace shortens the time a timed-out or interrupted command gets
// between SIGTERM and SIGKILL, for the test.
func shortGrace(t *testing.T, timeout, interrupt time.Duration) {
	t.Helper()
	pt, pi := killGrace, interruptGrace
	killGrace, interruptGrace = timeout, interrupt
	t.Cleanup(func() { killGrace, interruptGrace = pt, pi })
}

// bts #154: a timed-out drive was killed with SIGKILL, so the wrapper's
// cleanup trap never ran and the Metro server it started outlived it.  The
// command's process group now gets SIGTERM first, and its trap runs.
func TestShellRun_ATimeoutLetsTheTrapRun(t *testing.T) {
	shortGrace(t, 5*time.Second, time.Second)
	dir := t.TempDir()
	run, err := runShellCommand(dir, `trap 'echo cleaned > cleaned; exit 3' TERM; sleep 30 & wait`, 2, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(run.Output), "SIGKILL") {
		t.Errorf("a command its trap stopped needs no SIGKILL:\n%s", run.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "cleaned")); err != nil {
		t.Errorf("the command's TERM trap must run on a timeout: %v", err)
	}
	if !run.TimedOut || run.ExitCode != 137 {
		t.Errorf("a timeout reads as one, exit 137, whatever the trap exits with: %+v", run)
	}
	if !strings.Contains(string(run.Output), "[bts] TIMEOUT") {
		t.Errorf("the output must say it timed out:\n%s", run.Output)
	}
}

// A command that ignores SIGTERM is killed, with its whole group, once the
// grace runs out; the runner does not return while any of it lives.
func TestShellRun_WhatIgnoresTERMIsKilledAfterTheGrace(t *testing.T) {
	shortGrace(t, 2*time.Second, time.Second)
	dir := t.TempDir()
	start := time.Now()
	run, err := runShellCommand(dir, `trap '' TERM; sleep 60 & echo $! > child; wait`, 2, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	if !run.TimedOut || run.ExitCode != 137 {
		t.Errorf("a timeout reads as one: %+v", run)
	}
	if took < 4*time.Second || took > 10*time.Second {
		t.Errorf("returned after %s, want the 2s timeout plus the 2s grace", took)
	}
	if !strings.Contains(string(run.Output), "SIGKILL") {
		t.Errorf("the output must say the group was killed after the grace:\n%s", run.Output)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "child"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("no child pid: %q", data)
	}
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("the child that ignored SIGTERM (pid %d) outlived the run", pid)
	}
}

// An interrupt (bts #78) gives the group the shorter grace: the user
// pressed Ctrl-C and the teardown must start.
func TestShellRun_AnInterruptUsesTheShorterGrace(t *testing.T) {
	shortGrace(t, 30*time.Second, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	start := time.Now()
	run, err := runShellCommandIn(ctx, t.TempDir(), `trap '' TERM; sleep 60 & wait`, nil, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !run.Interrupted || run.TimedOut {
		t.Errorf("an interrupt reads as one: %+v", run)
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Errorf("an interrupt waited %s, want about the 1s interrupt grace", took)
	}
}
