package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

func lineFor(t *testing.T, out, id string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), id+" ") {
			return l
		}
	}
	t.Fatalf("no line for %s in:\n%s", id, out)
	return ""
}

// A falsifier killed by --timeout is reported as timed out, not as a wrong
// result by its exit 137 (#107).  It still counts against the check: it
// did not pass.
func TestFalsifierCheck_ATimeoutIsReportedAsOne(t *testing.T) {
	root, id := newBuildFixture(t)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "sleep 5"},
		"INV-002": {Command: "exit 1"},
	}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err := executeFalsifierCheck(root, id, false, 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if r := results["INV-001"]; r == nil || !r.TimedOut {
		t.Fatalf("the sleeping falsifier must time out: %+v", r)
	}
	var out strings.Builder
	if bad := writeFalsifierCheck(&out, results, nil, false, 1); bad != 2 {
		t.Errorf("%d not green, want 2: a timeout does not pass", bad)
	}
	if l := lineFor(t, out.String(), "INV-001"); !strings.Contains(l, "exit=137 TIMED OUT after 1s") || strings.Contains(l, "WRONG") {
		t.Errorf("a timeout must read as one: %q", l)
	}
	if l := lineFor(t, out.String(), "INV-002"); !strings.Contains(l, "exit=1   WRONG") || strings.Contains(l, "TIMED OUT") {
		t.Errorf("a falsifier that failed must still read WRONG: %q", l)
	}
	if !changelogHas(t, root, id, "expect green: 0 of 2 passed; 1 timed out") {
		t.Error("the changelog must count the timeout")
	}
}

// Every other verdict reads as before.  A timeout under --red, which the
// red gate accepts as red, still shows that it timed out.  The limit shown
// is the one the run had: no --timeout above zero is 600 seconds.
func TestFalsifierCheck_VerdictLines(t *testing.T) {
	timedOut := &state.CommandRun{Command: "x", ExitCode: 137, TimedOut: true}
	for _, tc := range []struct {
		name    string
		run     *state.CommandRun
		carried bool
		red     bool
		timeout int
		want    string
		bad     int
	}{
		{"green passed", &state.CommandRun{Command: "x"}, false, false, 9, "ok", 0},
		{"green failed", &state.CommandRun{Command: "x", ExitCode: 1}, false, false, 9, "WRONG", 1},
		{"green ran no test", &state.CommandRun{Command: "x", ExitCode: 5, NoTests: "no tests ran"}, false, false, 9, "WRONG (ran no test: no tests ran)", 1},
		{"green timed out", timedOut, false, false, 9, "TIMED OUT after 9s", 1},
		{"green timed out, no timeout given", timedOut, false, false, 0, "TIMED OUT after 600s", 1},
		{"red failed", &state.CommandRun{Command: "x", ExitCode: 1}, false, true, 9, "ok", 0},
		{"red timed out", timedOut, false, true, 9, "red only by timing out after 9s (the test never finished)", 0},
		{"carried under red, timed out", timedOut, true, true, 9, "TIMED OUT after 9s", 1},
		{"carried under red, passed", &state.CommandRun{Command: "x"}, true, true, 9, "ok (carried, expects green)", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			bad := writeFalsifierCheck(&out, map[string]*state.CommandRun{"INV-001": tc.run}, map[string]bool{"INV-001": tc.carried}, tc.red, tc.timeout)
			l := lineFor(t, out.String(), "INV-001")
			if bad != tc.bad || !strings.Contains(l, " "+tc.want) {
				t.Errorf("got %q (%d bad), want %q (%d bad)", l, bad, tc.want, tc.bad)
			}
			if tc.run.TimedOut && strings.Contains(l, "WRONG") {
				t.Errorf("a timeout read as WRONG: %q", l)
			}
			if tc.carried && tc.red && !strings.HasSuffix(l, " (carried, expects green)") {
				t.Errorf("a carried falsifier under --red must say it expects green: %q", l)
			}
		})
	}
}
