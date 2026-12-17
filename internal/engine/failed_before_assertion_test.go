package engine

import "testing"

// bts #167: a failed run is red for the invariant's reason only when a
// test failed; a runner that counted errors and no failure, or a build that
// failed, stopped before any assertion.
func TestFailedBeforeAssertion(t *testing.T) {
	for _, c := range []struct {
		name, out string
		exit      int
		stopped   bool
	}{
		{"pytest collection error", "ERROR tests/test_relay.py\n====== 1 error in 0.12s ======\n", 2, true},
		{"pytest fixture error", "ERROR at setup of test_one\n====== 1 passed, 1 error in 0.3s ======\n", 1, true},
		{"pytest failed", "FAILED tests/test_relay.py::test_one\n====== 1 failed in 0.05s ======\n", 1, false},
		{"pytest failed and errored", "====== 1 failed, 1 error in 0.05s ======\n", 1, false},
		{"missing module", "ModuleNotFoundError: No module named 'relay'\n", 1, true},
		{"go build failed", "./relay.go:3:2: undefined: allow\nFAIL\texample.com/relay [build failed]\nFAIL\n", 1, true},
		{"go test failed", "--- FAIL: TestAllow (0.00s)\nFAIL\nFAIL\texample.com/relay\t0.1s\n", 1, false},
		{"jest failed", "Tests:       1 failed, 1 total\n", 1, false},
		{"jest passed but exit 1", "Tests:       1 passed, 1 total\n", 1, true},
		{"unknown runner", "boom\n", 1, false},
		{"passed", "====== 1 passed in 0.05s ======\n", 0, false},
	} {
		got := FailedBeforeAssertion([]byte(c.out), c.exit)
		if (got != "") != c.stopped {
			t.Errorf("%s: FailedBeforeAssertion = %q, want stopped=%v", c.name, got, c.stopped)
		}
	}
}
