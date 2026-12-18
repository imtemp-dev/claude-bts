package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #333: before the touch, a wrapper's give-up line that only reads
// like a test count is no evidence a test ran, and the logged command is
// taken out of the output however the wrapper quoted it.
func TestRunWrap_AGiveUpLineThatReadsLikeACountIsNoTestRun(t *testing.T) {
	for _, line := range []string{
		"FAIL lock held by pid 4242",
		"lock wait: 1 error, gave up in 30s",
		"1 failed attempt to lock in 5.0s",
	} {
		root, id := newBuildFixture(t)
		writeWrapper(t, root, "echo '"+line+"'; exit 1\n")
		writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
		_, err := executeFalsifierRed(root, id, "INV-001", "exit 1 # "+inv001TestID, 30, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "its output shows no test ran") {
			t.Errorf("%q: a wrapper that gave up before its command is no red run: %v", line, err)
		}
		if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"] != nil {
			t.Errorf("%q: recorded red: %+v", line, ev.Falsifiers["INV-001"])
		}
	}
	// A runner's summary in its exact shape still counts.
	root, id := newBuildFixture(t)
	writeWrapper(t, root, "echo '1 failed in 0.01s'; exit 1\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Errorf("a run whose output shows pytest's summary is recorded: %v", err)
	}
}

func TestRunWrap_TheCommandIsTakenOutHoweverItWasQuoted(t *testing.T) {
	cmd := "pytest -k 'x' t.py::x"
	for _, out := range []string{
		// Python's shlex.join(["sh", "-c", cmd]).
		"+ sh -c 'pytest -k '\"'\"'x'\"'\"' t.py::x'\n",
		// An argv list.
		"running ['pytest', '-k', \"'x'\", 't.py::x']\n",
		// bash's printf %q.
		"exec pytest\\ -k\\ \\'x\\'\\ t.py::x\n",
		// A JSON string with an escaped quote.
		`{"cmd": "pytest -k \u0027x\u0027 t.py::x"}` + "\n",
	} {
		if got := withoutCommand([]byte(out), cmd); bytes.Contains(got, []byte("t.py::x")) {
			t.Errorf("withoutCommand(%q) kept the command: %q", out, got)
		}
	}
	if got := withoutCommand([]byte("FAILED t.py::x - assert False\n"), cmd); !bytes.Contains(got, []byte("FAILED t.py::x")) {
		t.Errorf("the test's own line stays: %q", got)
	}
	// End to end: a wrapper that logs the command shlex-quoted.
	root, id := newBuildFixture(t)
	writeWrapper(t, root, "echo \"lock held: sh -c '$(printf %s \"$1\" | sed \"s/'/'\\\"'\\\"'/g\")'\"; exit 1\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	_, err := executeFalsifierRecord(root, id, "INV-002", "pytest -k 'x' t.py::x", "t.py::x", 30, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "its output shows no test ran") {
		t.Fatalf("a wrapper that printed the command shlex-quoted gave no evidence the test ran: %v", err)
	}
}

// bts #334: the matcher reads keywords, flag values, quotes and paths.
func TestRunWrap_TheSelfWrapMatcher(t *testing.T) {
	for _, c := range []struct{ wrap, cmd, want string }{
		// Now seen.
		{"./with-lock.sh {cmd}", "for f in a b; do ./with-lock.sh pytest; done", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "if true; then ./with-lock.sh pytest; fi", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "! ./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "{ ./with-lock.sh pytest; }", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "eval './with-lock.sh pytest'", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "sudo -u app ./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "uv run --project api ./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "docker compose exec -T web ./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "sudo -u a -g b ./with-lock.sh pytest", "./with-lock.sh"},
		{"wl {cmd}", "docker compose exec -T web wl pytest", "wl"},
		{"sudo -u app ./with-lock.sh {cmd}", "./with-lock.sh pytest", "./with-lock.sh"},
		{"sudo -E ./with-lock.sh {cmd}", "./with-lock.sh pytest", "./with-lock.sh"},
		{"./with-lock.sh {cmd}", "cd sub && ../with-lock.sh pytest", "./with-lock.sh"},
		// Not the wrapper.
		{"./scripts/run.sh {cmd}", "./tests/run.sh inv1", ""},
		{"flock /tmp/db.lock {cmd}", "pytest -k 'flock or other'", ""},
		{"flock /tmp/db.lock {cmd}", `grep -c "flock" log.txt`, ""},
		{"flock /tmp/db.lock {cmd}", "python -m pytest -k flock", ""},
		{"flock /tmp/db.lock {cmd}", "uv run -q pytest -k flock", ""},
		{"sudo -u app ./with-lock.sh {cmd}", "sudo -u app pytest", ""},
		{"uv run --project tools python lock.py {cmd}", "uv run --project tools pytest", ""},
		{"./with-lock.sh {cmd}", "echo './with-lock.sh pytest'", ""},
	} {
		if got := wrapperInCommand(c.wrap, c.cmd); got != c.want {
			t.Errorf("wrapperInCommand(%q, %q) = %q, want %q", c.wrap, c.cmd, got, c.want)
		}
	}
}

// bts #335: test run, prove run and check generated warn about a command
// that runs the wrapper, each naming its own remedy, and a run that timed
// out on it says so instead of pointing at the tests.
func TestRunWrap_EveryWrappedCommandIsWarnedAboutItsOwnWrapper(t *testing.T) {
	root, id := newBuildFixture(t)
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	lockingWrapper(t, root)
	var out bytes.Buffer
	tr, run, err := executeTestRunWait(root, id, "./with-lock.sh 'echo 1 passed'", "", 1, 0, testCounts{}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[bts] warning: the command runs ./with-lock.sh, the wrapper run.wrap already runs it in") ||
		!strings.Contains(out.String(), "Drop the wrapper from --cmd, or from the script it calls") {
		t.Errorf("test run warns with its own remedy: %q", out.String())
	}
	if l := testRunLineFor(tr, 1, run); !strings.Contains(l, "it likely waited on the lock the wrapper held") || strings.Contains(l, "signalled its start") {
		t.Errorf("the timed-out run names its own wrapper: %q", l)
	}

	out.Reset()
	if _, err := executeProvePlan(root, id, []string{"j"}, "", ""); err != nil {
		t.Fatal(err)
	}
	_, prun, _ := executeProveRunWait(root, id, "j", "./with-lock.sh 'true'", nil, ".verify/verdict.json", 1, 0, &out)
	if !strings.Contains(out.String(), "the wrapper run.wrap already runs it in") || !strings.Contains(out.String(), "drive script") {
		t.Errorf("prove run warns with its own remedy: %q", out.String())
	}
	if prun == nil || prun.Wrapper != "./with-lock.sh" {
		t.Errorf("the run names the wrapper: %+v", prun)
	}

	groot, gid := newGeneratedFixture(t, "./with-lock.sh 'mkdir -p gen && cp src/relay.py gen/api.json'")
	writeSettings(t, groot, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	lockingWrapper(t, groot)
	out.Reset()
	if _, err := executeGeneratedCheck(groot, gid, 1, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "the wrapper run.wrap already runs it in") || !strings.Contains(out.String(), "`generator:` command in wireframe.md") ||
		!strings.Contains(out.String(), "[bts] generator failed: the command runs ./with-lock.sh") {
		t.Errorf("check generated warns with its own remedy and names it after the failure: %q", out.String())
	}
}

// bts #336: a mutation's teardown runs when bts cannot make its start
// file, under a wrapper that touches the file unguarded with set -e too.
func TestRunWrap_ATeardownRunsWithoutItsStartFile(t *testing.T) {
	root, id := newMutateFixture(t)
	marker := filepath.Join(t.TempDir(), "torn")
	writeWrapper(t, root, "set -e\ntouch \"$BTS_STARTED_FILE\"\n")
	writeSettings(t, root, "run:\n  wrap: './with-lock.sh {cmd}'\n")
	tmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(tmp, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	t.Cleanup(func() { _ = os.Chmod(tmp, 0755) })
	// The falsifier leaves the temp directory unwritable, as a broken one
	// after it ran would be.
	setFalsifier(t, root, id, `chmod 0500 "$TMPDIR"; `+fixtureFalsifier)
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
		Teardown: "touch '" + marker + "'", TimeoutSec: 30,
	}, io.Discard)
	if m == nil || !m.Killed() {
		t.Fatalf("the mutation is killed: %+v, %v", m, err)
	}
	if err != nil && strings.Contains(err.Error(), "could not start") {
		t.Errorf("the teardown ran without the start file: %v", err)
	}
	if _, serr := os.Stat(marker); serr != nil {
		t.Errorf("the teardown did not run: %v (%v)", serr, err)
	}
}
