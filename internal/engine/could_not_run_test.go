package engine

import (
	"strings"
	"testing"
)

// bts #34, #90, #94: a run that failed before its own test or assertion
// (a database reset, a page that did not load) was read as a verdict on
// the code.
func TestCouldNotRun(t *testing.T) {
	const id = "tests/test_relay.py::test_inv_001"
	cases := []struct {
		name     string
		out      string
		exit     int
		timedOut bool
		expect   string
		want     string // a substring of the reason; "" for none
	}{
		{"passed", "ok\n", 0, false, id, ""},
		{"timed out is read as it is", "[bts] TIMEOUT\n", 137, true, id, ""},
		{"failed in its own test", "FAILED " + id + "\n", 1, false, id, ""},
		{"stopped before its test", "db reset: connection refused\n", 2, false, id, `never shows "` + id + `"`},
		{"page load before the assertion", "page.goto: Timeout 30000ms exceeded\n", 1, false, "BUG: focus is lost", `never shows "BUG: focus is lost"`},
		{"missing dependency comes first", "ModuleNotFoundError: No module named 'httpx'\n", 1, false, id, "No module named httpx"},
		{"missing dependency without an expect", "sh: 1: pytest: not found\n", 127, false, "", "command not found: pytest"},
		{"no expect and no sign tells nothing", "db reset: connection refused\n", 2, false, "", ""},
		{"blank expect tells nothing", "db reset: connection refused\n", 2, false, "  ", ""},
		// bts #28: a run that selected no test reached no test either,
		// whatever its exit code.
		{"passed with every test skipped", "Tests:       14 skipped, 14 total\n", 0, false, id, "14 skipped, 14 total"},
		{"pytest collected nothing", "1 deselected in 0.01s\n", 5, false, "", "deselected"},
		{"timed out is read as it is, even with no test", "Tests:       1 skipped, 1 total\n", 137, true, id, ""},
	}
	for _, c := range cases {
		got := CouldNotRun([]byte(c.out), c.exit, c.timedOut, c.expect)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: CouldNotRun = %q, want %q", c.name, got, c.want)
		}
	}
}
