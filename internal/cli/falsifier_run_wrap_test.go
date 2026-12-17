package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #83: a falsifier's command runs inside the project's run.wrap
// wherever bts runs it, at the project root and in a mutation's copy, with
// the mutation's teardown; an interrogate pin's runs, check build and the
// formatter do not.

// wrapCall is one command the logging wrapper ran: the command it got,
// whether it got the start file, the directory it ran in, and the
// mutation marker it saw.
type wrapCall struct{ cmd, signal, dir, mutation string }

// loggingWrapper writes a wrapper to dir/with-lock.sh that logs each call
// to a file outside the project, which a mutation's copy does not take
// with it, touches the start file as a wrapper holding its lock does, and
// sets run.wrap to wrap.  It returns the log's path.
func loggingWrapper(t *testing.T, root, dir, wrap string) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "wrapped.log")
	writeWrapper(t, dir, "printf '%s\\t%s\\t%s\\t%s\\n' \"$1\" \"${BTS_STARTED_FILE:+signal}\" \"$PWD\" \"$BTS_MUTATION\" >> '"+log+"'\n"+
		"[ -n \"$BTS_STARTED_FILE\" ] && touch \"$BTS_STARTED_FILE\"\n")
	writeSettings(t, root, "run:\n  wrap: '"+wrap+"'\n")
	return log
}

// writeWrapper writes dir/with-lock.sh: body, then the command.  It runs
// under /bin/dash where there is one, macOS included, so a wrapper that
// works only under bash fails here as it would on the Linux runners, whose
// sh is dash.
func writeWrapper(t *testing.T, dir, body string) {
	t.Helper()
	shell := "/bin/sh"
	if _, err := os.Stat("/bin/dash"); err == nil {
		shell = "/bin/dash"
	}
	script := "#!" + shell + "\n" + body + "exec sh -c \"$1\"\n"
	if err := os.WriteFile(filepath.Join(dir, "with-lock.sh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
}

// lockingWrapper writes dir/with-lock.sh as a wrapper that holds a real
// lock (a directory outside the project, which a mutation's copy shares)
// while its command runs, and touches the start file once it holds it.
// It releases the lock when a timeout's SIGTERM stops it too: dash, the
// sh of the Linux runners, runs no EXIT trap on a signal without a trap of
// its own, and a lock left behind would hold up the next wrapped run.
func lockingWrapper(t *testing.T, dir string) {
	t.Helper()
	lock := filepath.Join(t.TempDir(), "db.lock")
	writeWrapper(t, dir, "until mkdir '"+lock+"' 2>/dev/null; do sleep 0.1; done\ntrap 'rmdir \""+lock+"\"' EXIT\ntrap 'exit 143' INT TERM\n"+
		"[ -n \"$BTS_STARTED_FILE\" ] && touch \"$BTS_STARTED_FILE\"\nsh -c \"$1\"\nexit $?\n")
}

func writeSettings(t *testing.T, root, body string) {
	t.Helper()
	p := filepath.Join(root, ".bts", "config", "settings.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func wrapCalls(t *testing.T, log string) []wrapCall {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []wrapCall
	for _, l := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 4 {
			t.Fatalf("unexpected wrapper log line %q", l)
		}
		calls = append(calls, wrapCall{f[0], f[1], f[2], f[3]})
	}
	return calls
}

// falsifier run, check and repoint run each falsifier at the project root
// inside the wrapper, with the start file; the records keep the command as
// given.
func TestRunWrap_FalsifierRunsAtTheRootAreWrapped(t *testing.T) {
	root, id := newBuildFixture(t)
	log := loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	red, green := "test -f implemented", "test -f implemented && true"
	var out bytes.Buffer
	if _, err := executeFalsifierRed(root, id, "INV-001", red, 30, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[bts] run.wrap: ./with-lock.sh 'test -f implemented'") {
		t.Errorf("the run names the wrapped command: %q", out.String())
	}
	if strings.Contains(out.String(), "[bts] warning: the command runs") {
		t.Errorf("a command that does not run the wrapper gets no warning: %q", out.String())
	}
	if _, err := executeFalsifierRed(root, id, "INV-002", red, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "implemented"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if results, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil || !results["INV-001"].Passed() || !results["INV-002"].Passed() {
		t.Fatalf("the check passes inside the wrapper: %+v, %v", results, err)
	}
	if _, err := executeFalsifierRepoint(root, id, "INV-001", green, "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls := wrapCalls(t, log)
	want := []string{red, red, red, red, green}
	if len(calls) != len(want) {
		t.Fatalf("each run, each falsifier's check and the repoint run inside the wrapper once: %+v", calls)
	}
	for i, c := range calls {
		if c.cmd != want[i] || c.signal != "signal" {
			t.Errorf("call %d: the wrapper gets the command as given and the start file: %+v", i, c)
		}
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	f := ev.Falsifiers["INV-001"]
	if f.Command != green || f.Red == nil || f.Red.Command != red || f.Green == nil || f.Green.Command != green {
		t.Fatalf("the records keep the command as given: %+v red %+v green %+v", f, f.Red, f.Green)
	}
}

// A mutation's falsifier and its teardown each run inside the copy's
// wrapper, in the copy, with the start file and the mutation marker; a
// rerun does the same, once.  The copy's setup does not.  The record keeps
// the commands as given.
func TestRunWrap_AMutationRunsInsideTheCopysWrapper(t *testing.T) {
	root, id := newMutateFixture(t)
	log := loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	setup, teardown := "echo setup", "echo torn"
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Setup: setup, Teardown: teardown, TimeoutSec: 30,
	}, io.Discard)
	if err != nil || !m.Killed() {
		t.Fatalf("the mutation is killed inside the wrapper: %+v, %v", m, err)
	}
	if m.Command != fixtureFalsifier || m.Teardown != teardown {
		t.Fatalf("the record keeps the commands as given: %q, %q", m.Command, m.Teardown)
	}
	if _, err := executeMutateRerun(root, id, "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls := wrapCalls(t, log)
	want := []string{fixtureFalsifier, teardown, fixtureFalsifier, teardown}
	if len(calls) != len(want) {
		t.Fatalf("the falsifier and the teardown, not the setup, run inside the wrapper, on the run and the rerun: %+v", calls)
	}
	for i, c := range calls {
		if c.cmd != want[i] || c.signal != "signal" || c.mutation == "" {
			t.Errorf("call %d: the wrapper gets the command as given, once, the start file and BTS_MUTATION: %+v", i, c)
		}
		if !strings.HasPrefix(filepath.Base(c.dir), "bts-mutate-") {
			t.Errorf("call %d ran outside the mutation's copy: %+v", i, c)
		}
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if got := ev.Falsifiers["INV-001"].Mutation; got == nil || got.Command != fixtureFalsifier || got.Teardown != teardown {
		t.Fatalf("the rerun's record keeps the commands as given: %+v", got)
	}
}

// The wrapped command names the test, and a mutation counts as killed by
// the test's id in the output: the run.wrap line goes to the terminal, not
// into the output, or a run that died before its test would read as a kill.
func TestRunWrap_TheWrappedCommandIsNotInTheOutput(t *testing.T) {
	root, id := newMutateFixture(t)
	cmd := "echo boom; exit 2 # " + inv001TestID
	if err := state.SaveBuildEvidence(root, id, &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: cmd},
	}}); err != nil {
		t.Fatal(err)
	}
	loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	var out bytes.Buffer
	m, _ := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, &out)
	if !strings.Contains(out.String(), "[bts] run.wrap: ") {
		t.Fatalf("the run went through the wrapper: %q", out.String())
	}
	if m == nil || m.Matched || m.Killed() {
		t.Fatalf("a run that printed only boom did not reach its test: %+v", m)
	}
}

// The falsifier commands have no wait budget: their --timeout runs from
// the start, the wait for the lock included, and does not start again
// when the wrapper touches the start file.
func TestRunWrap_AFalsifierHasNoWaitBudget(t *testing.T) {
	root, id := newBuildFixture(t)
	writeWrapper(t, root, "sleep 0.5; touch \"$BTS_STARTED_FILE\"\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	// 3.2s in all: past the 3s timeout, but within 3s of the touch.  The
	// touch comes 2.5s before the timeout, which a loaded machine's slow
	// process starts cannot use up; the run ends 0.2s after the timeout,
	// later still when it starts slowly; and a timeout started again at
	// the touch would let it finish, 0.3s early.
	run, err := executeFalsifierRed(root, id, "INV-001", "sleep 2.7; exit 0", 3, io.Discard)
	if errors.Is(err, errFalsifierPassed) {
		t.Fatal("the timeout started again at the touch: the command ran to its end")
	}
	if err != nil || !run.TimedOut {
		t.Fatalf("the timeout stops the run, the lock's wait included, and the run that started is recorded: %+v, %v", run, err)
	}
}

// A run that started inside the wrapper and then ran out of time is
// recorded as before: on the skeleton, red by timing out.  So is one under
// a wrap of spaces alone, which is no wrap and gives no start file.
// The start file is what tells a wrapped run that reached its command from
// one the wrapper held back, so a run inside run.wrap that cannot have one
// does not start; outside run.wrap the run needs none.
func TestRunWrap_AStartFileBtsCannotMakeStopsTheRun(t *testing.T) {
	root, id := newBuildFixture(t)
	log := loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))
	_, err := executeFalsifierRed(root, id, "INV-001", "exit 1 # "+inv001TestID, 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "start signal file") {
		t.Fatalf("a wrapped run with no start file is refused: %v", err)
	}
	if calls := wrapCalls(t, log); len(calls) != 0 {
		t.Errorf("the wrapper ran: %+v", calls)
	}
	writeSettings(t, root, "run:\n  wrap: ''\n")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1 # "+inv001TestID, 30, io.Discard); err != nil {
		t.Errorf("an unwrapped run needs no start file: %v", err)
	}
}

func TestRunWrap_ARunThatStartedAndTimedOutIsRecorded(t *testing.T) {
	for _, wrap := range []string{"./with-lock.sh {cmd}", "   "} {
		root, id := newBuildFixture(t)
		writeWrapper(t, root, "touch \"$BTS_STARTED_FILE\"\n")
		writeSettings(t, root, "run:\n  wrap: '"+wrap+"'\n")
		run, err := executeFalsifierRed(root, id, "INV-001", "sleep 5", 1, io.Discard)
		if err != nil || run == nil || !run.TimedOut {
			t.Errorf("wrap %q: a run that timed out in its test is recorded red: %+v, %v", wrap, run, err)
		}
	}
}

// A run the wrapper never let reach its command says nothing about the
// test: the lock was held elsewhere until the timeout, or the wrapper gave
// up on it and exited.  Nothing is recorded, the previous runs stand, and
// the log of the run that stands is kept.
func TestRunWrap_ARunTheWrapperNeverStartedRecordsNothing(t *testing.T) {
	for _, wrapper := range []string{"sleep 5\n", "echo 'flock: failed to get lock'; exit 1\n"} {
		root, id := newMutateFixture(t)
		if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
			t.Fatal(err)
		}
		if _, err := executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
		}, io.Discard); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(state.BuildEvidencePath(root, id))
		logDir := filepath.Join(state.LocalPath(root), "recipes", id)
		logs := map[string][]byte{}
		for _, l := range []string{"falsifier-INV-001.log", "mutation-INV-001.log"} {
			logs[l], _ = os.ReadFile(filepath.Join(logDir, l))
		}
		writeWrapper(t, root, wrapper)
		writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
		for _, c := range []struct {
			name string
			run  func() error
			want string
		}{
			{"falsifier run", func() error {
				_, err := executeFalsifierRed(root, id, "INV-002", "true", 1, io.Discard)
				return err
			}, "nothing was recorded, since the command never reached its test"},
			{"falsifier repoint", func() error {
				_, err := executeFalsifierRepoint(root, id, "INV-001", "true", inv001TestID, 1, io.Discard)
				return err
			}, "nothing was changed, since the new command never reached its test"},
			{"falsifier check", func() error {
				_, err := executeFalsifierCheck(root, id, false, 1, io.Discard)
				return err
			}, "run.wrap's wrapper never let them reach their test"},
			{"falsifier mutate", func() error {
				_, err := executeFalsifierMutate(root, id, mutateOptions{
					Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
					Teardown: "echo torn", TimeoutSec: 1,
				}, io.Discard)
				return err
			}, "never reached its test in the mutated copy"},
			{"falsifier mutate --rerun", func() error {
				_, err := executeMutateRerun(root, id, "", 1, io.Discard)
				return err
			}, "run.wrap's wrapper never let them reach their test"},
		} {
			err := c.run()
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "before the wrapper touched $BTS_STARTED_FILE") {
				t.Errorf("%q, %s: a run the wrapper never started is refused as one: %v", wrapper, c.name, err)
				continue
			}
			if strings.Contains(err.Error(), "--setup") {
				t.Errorf("%q, %s: a lock is no environment to set up: %v", wrapper, c.name, err)
			}
			if c.name == "falsifier mutate" && !strings.Contains(err.Error(), `teardown "echo torn" failed`) {
				t.Errorf("%q: the teardown's failure is still reported: %v", wrapper, err)
			}
			if c.name == "falsifier mutate" && strings.HasPrefix(wrapper, "sleep") &&
				!strings.Contains(err.Error(), "it timed out after 1s inside run.wrap before the wrapper touched $BTS_STARTED_FILE: it never started, still waiting for the lock") {
				t.Errorf("a teardown that timed out before the touch says it never started: %v", err)
			}
			if after, _ := os.ReadFile(state.BuildEvidencePath(root, id)); !bytes.Equal(after, before) {
				t.Fatalf("%q, %s recorded a run that never reached its test", wrapper, c.name)
			}
		}
		for l, want := range logs {
			if got, _ := os.ReadFile(filepath.Join(logDir, l)); !bytes.Equal(got, want) {
				t.Errorf("%q: %s, the log of the run that stands, was overwritten", wrapper, l)
			}
		}
	}
}

// A wrapper that does not touch the start file still records a test whose
// output shows it ran: a runner bts reads counted it, or its id is there.
func TestRunWrap_ATestThatRanIsRecordedWithoutTheTouch(t *testing.T) {
	root, id := newBuildFixture(t)
	writeWrapper(t, root, "")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	_, err := executeFalsifierRecord(root, id, "INV-002", "echo boom; exit 1", "t::x", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Have the wrapper touch $BTS_STARTED_FILE once it holds the lock") {
		t.Errorf("with neither, the run is no result, and the wrapper is told to touch the file: %v", err)
	}
	if _, err := executeFalsifierRed(root, id, "INV-001", "echo '1 failed in 0.01s'; exit 1", 30, io.Discard); err != nil {
		t.Errorf("a runner's count shows the test ran: %v", err)
	}
	if _, err := executeFalsifierRecord(root, id, "INV-002", "echo 'FAILED t::x'; exit 1", "t::x", 30, io.Discard); err != nil {
		t.Errorf("the test's id in the output shows it ran: %v", err)
	}
	// A run that passed reached its command, whatever it printed.
	if err := state.SaveBuildEvidence(root, id, &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{"INV-001": {Command: "true"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Errorf("a run that passed is recorded: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Green == nil || !ev.Falsifiers["INV-001"].Green.Passed() {
		t.Errorf("a run that passed is recorded green: %+v", ev.Falsifiers["INV-001"])
	}

	// check reads a falsifier recorded without --expect by its mutation's
	// test id.
	root, id = newMutateFixture(t)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	cmd := "echo 'FAILED " + inv001TestID + "'; exit 1"
	setFalsifierKeepingMutation(t, root, id, cmd)
	writeWrapper(t, root, "")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	_, err = executeFalsifierCheck(root, id, false, 30, io.Discard)
	if err != nil && strings.Contains(err.Error(), "never let them reach their test") {
		t.Errorf("the mutation's test id in the output shows the test ran: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Green == nil || ev.Falsifiers["INV-001"].Green.Command != cmd {
		t.Errorf("a run that showed its test is recorded: %+v", ev.Falsifiers["INV-001"].Green)
	}
}

// A command recorded to take the lock itself, as the falsifier commands
// had to before bts wrapped them, waits inside the wrapper for the lock
// the wrapper holds: bts warns before it runs, and such a run that times
// out is not recorded.
func TestRunWrap_ACommandThatRunsTheWrapperIsWarnedAbout(t *testing.T) {
	for _, c := range []struct{ wrap, cmd, want string }{
		// The command runs the wrapper.
		{"./with-lock.sh {cmd}", "./with-lock.sh sh -c 'pytest -q'", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "sh -c './with-lock.sh pytest'", "./with-lock.sh"},
		{"./scripts/with-lock.sh sh -c {cmd}", "scripts/with-lock.sh pytest", "./scripts/with-lock.sh"},
		{"/home/me/proj/scripts/with-lock.sh {cmd}", "scripts/with-lock.sh pytest", "/home/me/proj/scripts/with-lock.sh"},
		{"flock -w 600 /tmp/db.lock sh -c {cmd}", "flock /tmp/db.lock pytest", "flock"},
		{"env DB=1 scripts/lock.sh {cmd}", "scripts/lock.sh pytest", "scripts/lock.sh"},
		{"DB=1 scripts/lock.sh {cmd}", "scripts/lock.sh pytest", "scripts/lock.sh"},
		{"sh scripts/lock.sh {cmd}", "sh scripts/lock.sh pytest", "scripts/lock.sh"},
		{"nice -n 10 scripts/lock.sh {cmd}", "scripts/lock.sh pytest", "scripts/lock.sh"},
		{"timeout 10m scripts/lock.sh {cmd}", "scripts/lock.sh pytest", "scripts/lock.sh"},
		{`sh -c 'scripts/lock.sh "$1"' sh {cmd}`, "scripts/lock.sh pytest", "scripts/lock.sh"},
		{"uv run scripts/with_lock.py {cmd}", "uv run scripts/with_lock.py pytest", "scripts/with_lock.py"},
		{"wl {cmd}", "wl pytest", "wl"},
		{"wl {cmd}", "sh -c 'wl pytest'", "wl"},
		{"wl {cmd}", "(wl pytest)", "wl"},
		{"./with-lock.sh {cmd}", "cd sub && ./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "make db | ./with-lock.sh pytest", "./with-lock.sh"},
		{"scripts/lock2.sh {cmd}", "scripts/lock2.sh pytest", "scripts/lock2.sh"},
		// It does not: an interpreter, runner, number or another file
		// that only shares text with the wrapper.
		{"python3 scripts/with_lock.py {cmd}", "python3 -m pytest -q", ""},
		{"uv run scripts/with_lock.py {cmd}", "go test ./... -run TestRelay", ""},
		{"npx with-lock {cmd}", "npx playwright test", ""},
		{"lockf -k /tmp/db.lock sh -c {cmd}", "yarn install --frozen-lockfile && yarn test", ""},
		{"flock -w 600 /tmp/db.lock sh -c {cmd}", "go test ./internal/flock/...", ""},
		{"flock -w 600 /tmp/db.lock sh -c {cmd}", "pytest -q --timeout 600", ""},
		{"timeout 10m scripts/lock.sh {cmd}", "pytest --timeout 10m", ""},
		{"./lock {cmd}", "pytest tests/test_lock.py", ""},
		{"sh scripts/lock.sh {cmd}", "sh -c 'pytest -q'", ""},
		// It names the wrapper's name only as an argument.
		{"flock /tmp/db.lock {cmd}", "pytest -k flock", ""},
		{"go run ./cmd/lock {cmd}", "go test ./internal/lock", ""},
		{"scripts/lock {cmd}", "pytest tests/lock", ""},
		{"uv run --project tools python lock.py {cmd}", "cd tools && pytest", ""},
		// Nothing after {cmd} is the wrapper.
		{"nice {cmd} scripts/lock.sh", "scripts/lock.sh pytest", ""},
		{"{cmd}", "pytest -q", ""},
	} {
		if got := wrapperInCommand(c.wrap, c.cmd); got != c.want {
			t.Errorf("wrapperInCommand(%q, %q) = %q, want %q", c.wrap, c.cmd, got, c.want)
		}
	}
	for _, wrap := range []string{"nice {cmd} scripts/lock.sh", "{cmd}", "sh -c {cmd}"} {
		if got := wrapperWord(wrap); got != "" {
			t.Errorf("wrapperWord(%q) = %q: the wrapper comes before {cmd}", wrap, got)
		}
	}
	root, id := newBuildFixture(t)
	loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	var out bytes.Buffer
	// The inner wrapper gave up on the lock the outer one holds (flock -n),
	// after the outer one touched the start file: no test ran.
	_, err := executeFalsifierRed(root, id, "INV-001", "./with-lock.sh 'exit 1'", 30, &out)
	if !strings.Contains(out.String(), "[bts] warning: the command runs ./with-lock.sh, the wrapper run.wrap already runs it in") {
		t.Errorf("no warning for a command that runs the wrapper: %q", out.String())
	}
	if err == nil || !strings.Contains(err.Error(), "the run ended with exit 1 inside run.wrap, and the command runs ./with-lock.sh, the wrapper bts ran it in, so it waited for the lock the wrapper held, or gave up on it") {
		t.Fatalf("a run of a command that runs the wrapper, with no test in its output, is refused: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"] != nil {
		t.Fatal("a run whose inner wrapper gave up was recorded red")
	}
	// One whose output shows its test ran is recorded, with the warning.
	if _, err := executeFalsifierRed(root, id, "INV-001", `./with-lock.sh "echo '1 failed in 0.01s'; exit 1"`, 30, io.Discard); err != nil {
		t.Errorf("a run that shows its test ran is recorded: %v", err)
	}
	// One that timed out is refused whatever it printed: the inner wrapper
	// may be what hung, and the command must drop it anyway.
	_, err = executeFalsifierRed(root, id, "INV-002", `./with-lock.sh "echo '1 failed in 0.01s'; sleep 5"`, 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the run timed out after 1s inside run.wrap, and the command runs ./with-lock.sh") {
		t.Errorf("a run of a command that runs the wrapper and timed out is refused: %v", err)
	}
	// With a real lock the inner wrapper waits on the outer one.
	lockingWrapper(t, root)
	_, err = executeFalsifierRed(root, id, "INV-002", "./with-lock.sh 'exit 1'", 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "so it waited for the lock the wrapper held") {
		t.Fatalf("a run that waited on its own wrapper's lock is refused as one: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-002"] != nil {
		t.Fatal("a run that waited on its own wrapper's lock was recorded red")
	}
}

// A wrapper that prints the command it was given, the test's id in it,
// adds no evidence that the test ran: the command is taken out of the
// output first, as given and as run.wrap quotes it.
func TestRunWrap_TheCommandInTheOutputIsNoEvidence(t *testing.T) {
	root, id := newBuildFixture(t)
	writeWrapper(t, root, "echo \"lock held, not running: $1\"; exit 1\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	_, err := executeFalsifierRecord(root, id, "INV-002", "pytest -q t.py::x", "t.py::x", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "before the wrapper touched $BTS_STARTED_FILE, and its output shows no test ran") {
		t.Fatalf("a wrapper that printed the command, the test's id in it, gave no evidence the test ran: %v", err)
	}
	// In a mutation's copy too, where the falsifier's command names its id.
	root, id = newMutateFixture(t)
	writeWrapper(t, root, "echo \"lock held, not running: $1\"; exit 1\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	_, err = executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "never reached its test in the mutated copy") {
		t.Fatalf("a wrapper that printed the command gave no kill: %v", err)
	}
	cmd := "pytest -k 'x' t.py::x"
	quoted := "+ ./with-lock.sh 'pytest -k '\\''x'\\'' t.py::x'\n"
	for _, out := range []string{"lock held: " + cmd + "\n", quoted} {
		if got := withoutCommand([]byte(out), cmd); bytes.Contains(got, []byte("t.py::x")) {
			t.Errorf("withoutCommand(%q) kept the command: %q", out, got)
		}
	}
	if got := withoutCommand([]byte("FAILED t.py::x\n"), ""); string(got) != "FAILED t.py::x\n" {
		t.Errorf("no command takes nothing out: %q", got)
	}
}

// An interrupt still runs the teardown, inside the wrapper, and the line
// that says so warns that it may first wait for the wrapper's lock.
func TestRunWrap_AnInterruptSaysTheTeardownMayWaitForTheLock(t *testing.T) {
	root, id := newMutateFixture(t)
	log := loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	started := filepath.Join(t.TempDir(), "started")
	setFalsifier(t, root, id, `touch "`+started+`"; sleep 60`)
	interruptWhen(t, started)
	var out bytes.Buffer
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: "echo torn", TimeoutSec: 120,
	}, &out)
	if !errors.Is(err, errMutationInterrupted) {
		t.Fatalf("the run is interrupted: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "(interrupt again to stop at once; the teardown may first wait for run.wrap's lock)") {
		t.Errorf("the interrupt line names the wait for the lock:\n%s", out.String())
	}
	if calls := wrapCalls(t, log); len(calls) != 2 || calls[1].cmd != "echo torn" {
		t.Errorf("the teardown ran inside the wrapper after the interrupt: %+v", calls)
	}
}

// In a mutation's copy too, a falsifier or a teardown that runs the wrapper
// again waits on the lock its own wrapper holds: the falsifier's run is
// refused as one, not recorded, and the teardown's failure says why.
func TestRunWrap_AMutationThatRunsTheWrapperWaitsOnItself(t *testing.T) {
	root, id := newMutateFixture(t)
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	lockingWrapper(t, root)
	setFalsifier(t, root, id, "./with-lock.sh 'exit 1'")
	_, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 1,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "never reached its test in the mutated copy") ||
		!strings.Contains(err.Error(), "so it waited for the lock the wrapper held") {
		t.Fatalf("a falsifier that waited on its own wrapper's lock is refused as one: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation != nil {
		t.Fatalf("a run that waited on its own wrapper's lock was recorded: %+v", ev.Falsifiers["INV-001"].Mutation)
	}

	setFalsifier(t, root, id, fixtureFalsifier)
	teardown := "./with-lock.sh 'echo torn'"
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: teardown, TimeoutSec: 1,
	}, io.Discard)
	if m == nil || !m.Killed() {
		t.Fatalf("the mutation's own run is recorded: %+v, %v", m, err)
	}
	if err == nil || !strings.Contains(err.Error(), `teardown "`+teardown+`" failed (it timed out after 1s, and it runs ./with-lock.sh, the wrapper bts ran it in, so it waited for the lock the wrapper held)`) {
		t.Fatalf("the teardown's failure says it waited on its own wrapper's lock: %v", err)
	}

	// One that fails: its own wrapper may have given up on the lock.
	loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	teardown = "./with-lock.sh 'exit 3'"
	_, err = executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: teardown, TimeoutSec: 30,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "exit=3, and it runs ./with-lock.sh, the wrapper bts ran it in, which may have given up on the lock the wrapper held") {
		t.Errorf("the teardown's failure names its own wrapper: %v", err)
	}
	// One whose wrapper never got the lock never started, whatever it runs.
	writeWrapper(t, root, "sleep 5\n")
	_, err = executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: teardown, TimeoutSec: 1,
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "before the wrapper touched $BTS_STARTED_FILE: it never started, still waiting for the lock") {
		t.Errorf("a teardown whose wrapper never touched says it never started: %v", err)
	}
}

// check build and the formatter run as given under run.wrap.
func TestRunWrap_CheckBuildAndTheFormatterRunAsGiven(t *testing.T) {
	root, id := newBuildFixture(t)
	log := loggingWrapper(t, root, root, "./with-lock.sh {cmd}")
	marker := filepath.Join(t.TempDir(), "formatted")
	writeSettings(t, root, "implement:\n  format_cmd: 'touch "+marker+"'\nrun:\n  wrap: './with-lock.sh {cmd}'\n")
	if _, err := executeBuildCheck(root, id, "exit 0", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the formatter ran: %v", err)
	}
	if calls := wrapCalls(t, log); len(calls) != 0 {
		t.Fatalf("check build or the formatter went through the wrapper: %+v", calls)
	}
}

// An interrogate verify and pin run their reruns, the test and the revert
// as given: run.wrap does not cover the interrogate commands.
func TestRunWrap_InterrogateIsNotWrapped(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	dir := t.TempDir()
	log := loggingWrapper(t, root, dir, filepath.Join(dir, "with-lock.sh")+" {cmd}")
	verifiedTwoFindings(t, root, id, run, shapeRepro, "sh repro/zero.sh")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if _, err := executeInterrogatePin(root, id, pinOptions{
		Finding: "F-001", Command: pinTest, RevertFile: writePatch(t, root, revertFixDiff),
		Expect: pinTestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if calls := wrapCalls(t, log); len(calls) != 0 {
		t.Fatalf("interrogate's runs went through the wrapper: %+v", calls)
	}
}

// A settings.yaml bts cannot use stops each falsifier command before
// anything runs or is recorded: one that does not parse, and one whose
// run.wrap has no {cmd}, which is found before the formatter or a copy's
// setup runs.
func TestRunWrap_BrokenSettingsStopTheFalsifierCommands(t *testing.T) {
	root, id := newMutateFixture(t)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierCheck(root, id, false, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(state.BuildEvidencePath(root, id))
	marker := filepath.Join(t.TempDir(), "ran")
	ran := "touch " + marker + "; exit 1"
	for _, settings := range []string{
		"run:\n\twrap: './with-lock.sh sh -c {cmd}'\n",
		"implement:\n  format_cmd: 'touch " + marker + "'\nrun:\n  wrap: './with-lock.sh'\n",
	} {
		writeSettings(t, root, settings)
		for name, run := range map[string]func() error{
			"falsifier run": func() error {
				_, err := executeFalsifierRed(root, id, "INV-002", ran, 30, io.Discard)
				return err
			},
			"falsifier check": func() error {
				_, err := executeFalsifierCheck(root, id, false, 30, io.Discard)
				return err
			},
			"falsifier repoint": func() error {
				_, err := executeFalsifierRepoint(root, id, "INV-001", ran, inv001TestID, 30, io.Discard)
				return err
			},
			"falsifier mutate": func() error {
				_, err := executeFalsifierMutate(root, id, mutateOptions{
					Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
					Setup: ran, TimeoutSec: 30,
				}, io.Discard)
				return err
			},
			"falsifier mutate --rerun": func() error {
				_, err := executeMutateRerun(root, id, ran, 30, io.Discard)
				return err
			},
		} {
			if err := run(); err == nil || !strings.Contains(err.Error(), "run.wrap") {
				t.Errorf("%s: settings it cannot use stop it: %v", name, err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatalf("%s ran a command, the formatter or a setup", name)
			}
			if after, _ := os.ReadFile(state.BuildEvidencePath(root, id)); !bytes.Equal(after, before) {
				t.Fatalf("%s recorded something", name)
			}
		}
	}
}
