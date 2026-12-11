package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #83: worktrees that share a database serialize what touches it with
// a project lock, but bts ran the project's test, drive and generator
// commands outside that lock, so a generator read another branch's schema.
// run.wrap runs them inside the project's wrapper.

// useRunWrap gives the project a wrapper that logs each command it gets,
// as one argument, and runs it, and sets run.wrap to it.
func useRunWrap(t *testing.T, root, wrap string) string {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s|%s\\n' \"$1\" \"${BTS_STARTED_FILE:+signal}\" >> wrapped.log\nexec sh -c \"$1\"\n"
	if err := os.WriteFile(filepath.Join(root, "with-lock.sh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, ".bts", "config", "settings.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("run:\n  wrap: '"+wrap+"'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "wrapped.log")
}

func TestRunWrap_Wrapped(t *testing.T) {
	r := engine.RunSettings{Wrap: "flock /tmp/db.lock sh -c {cmd}"}
	if got, err := r.Wrapped(`echo 'a b' && true`); err != nil || got != `flock /tmp/db.lock sh -c 'echo '\''a b'\'' && true'` {
		t.Errorf("the command is one sh word in the wrapper: %q %v", got, err)
	}
	if got, _ := (engine.RunSettings{}).Wrapped("make test"); got != "make test" {
		t.Errorf("no wrap runs the command as given: %q", got)
	}
	if _, err := (engine.RunSettings{Wrap: "scripts/with-lock.sh"}).Wrapped("make test"); err == nil || !strings.Contains(err.Error(), "{cmd}") {
		t.Errorf("a wrap with no {cmd} is refused: %v", err)
	}
	// Inside quotes the quoting cancels out: sh -c ''make test'' runs make.
	for _, w := range []string{"lock sh -c '{cmd}'", `lock sh -c "{cmd}"`, "lock {cmd}x", "lock x{cmd}"} {
		if _, err := (engine.RunSettings{Wrap: w}).Wrapped("make test"); err == nil || !strings.Contains(err.Error(), "its own word") {
			t.Errorf("%s: a {cmd} inside quotes or joined to text is refused: %v", w, err)
		}
	}
	if got, _ := (engine.RunSettings{Wrap: "log {cmd} && lock sh -c {cmd}"}).Wrapped("make test"); got != "log 'make test' && lock sh -c 'make test'" {
		t.Errorf("every {cmd} takes the command: %q", got)
	}
}

// A settings.yaml bts cannot parse stops the command rather than run it
// outside the lock, before the formatter or the command runs.
func TestRunWrap_BrokenSettingsStopTheRun(t *testing.T) {
	root, id := newTestRunFixture(t)
	p := filepath.Join(root, ".bts", "config", "settings.yaml")
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	if err := os.WriteFile(p, []byte("run:\n\twrap: './with-lock.sh sh -c {cmd}'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := executeTestRun(root, id, "touch ran.txt", "", 30, testCounts{}, io.Discard); err == nil || !strings.Contains(err.Error(), "run.wrap") {
		t.Errorf("a settings file that does not parse is an error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "ran.txt")); err == nil {
		t.Error("the command did not run")
	}
	useRunWrap(t, root, `./with-lock.sh sh -c "{cmd}"`)
	if _, err := executeTestRun(root, id, "touch ran.txt", "", 30, testCounts{}, io.Discard); err == nil || !strings.Contains(err.Error(), "its own word") {
		t.Errorf("a quoted {cmd} is refused before anything runs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "ran.txt")); err == nil {
		t.Error("the command did not run")
	}
}

// A test run runs inside the wrapper, which sees the start signal; the
// record keeps the command as given.
func TestRunWrap_TestRun(t *testing.T) {
	root, id := newTestRunFixture(t)
	log := useRunWrap(t, root, "./with-lock.sh {cmd}")
	tr, err := executeTestRun(root, id, "echo 'it ran' > ran.txt", "", 30, testCounts{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	if tr.Status != "pass" || string(data) != "echo 'it ran' > ran.txt|signal\n" {
		t.Errorf("the test command ran inside the wrapper, start signal included: %+v %q", tr, data)
	}
	if _, err := os.Stat(filepath.Join(root, "ran.txt")); err != nil {
		t.Errorf("the wrapper ran the command: %v", err)
	}
	if saved, _ := state.LoadTestResults(root, id); saved.Command != "echo 'it ran' > ran.txt" {
		t.Errorf("test-results.json keeps the command as given: %q", saved.Command)
	}
	useRunWrap(t, root, "./with-lock.sh")
	if _, err := executeTestRun(root, id, "true", "", 30, testCounts{}, io.Discard); err == nil || !strings.Contains(err.Error(), "run.wrap") {
		t.Errorf("a wrap without {cmd} is refused before anything runs: %v", err)
	}
}

// A drive and a generator run inside it too.
func TestRunWrap_DriveAndGenerator(t *testing.T) {
	root, id := newBuildFixture(t)
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	log := useRunWrap(t, root, "./with-lock.sh {cmd}")
	if _, err := executeProvePlan(root, id, []string{"zero-is-refused"}, "features/allow.md", ""); err != nil {
		t.Fatal(err)
	}
	j, err := executeProveRun(root, id, "zero-is-refused", driveCmd, []string{".verify/zero.txt"}, driveVerdict, 30, io.Discard)
	if err != nil || !j.Passed() || j.Run.Command != driveCmd {
		t.Fatalf("the drive passes inside the wrapper and is recorded as given: %+v %v", j, err)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), driveCmd+"|signal") {
		t.Errorf("the drive ran inside the wrapper: %q", data)
	}

	groot, gid := newGeneratedFixture(t, "mkdir -p gen && echo '{}' > gen/api.json")
	glog := useRunWrap(t, groot, "./with-lock.sh {cmd}")
	if _, err := executeGeneratedCheck(groot, gid, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(glog); strings.Count(string(data), "\n") != 2 || !strings.HasPrefix(string(data), "mkdir -p gen && echo '{}' > gen/api.json|signal\n") {
		t.Errorf("each generator ran inside the wrapper, which gets the start file as under test run: %q", data)
	}
}

// What run.wrap does not cover runs as before: the formatter, and lane 1's
// falsifier and interrogate commands, through runRecorded.
func TestRunWrap_OtherCommandsRunAsGiven(t *testing.T) {
	root, id := newBuildFixture(t)
	log := useRunWrap(t, root, "./with-lock.sh {cmd}")
	if _, err := runRecorded(root, id, "true", 30, "x.log", io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("runRecorded does not take run.wrap")
	}
}
