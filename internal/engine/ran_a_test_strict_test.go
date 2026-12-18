package engine

import "testing"

// bts #333: RanATest decides whether a run inside run.wrap that never
// touched its start file reached its tests, so a wrapper's own line that
// only reads like a count must not pass for one.  It counts a runner's
// summary in its exact line shape.
func TestRanATest_OnlyARunnersExactSummary(t *testing.T) {
	ran := map[string]string{
		"pytest -q":                "1 passed in 0.08s\n",
		"pytest failed":            "F\n1 failed in 0.10s\n",
		"pytest framed":            "======= 1 failed, 2 passed, 1 warning in 0.31s =======\n",
		"pytest long run":          "=== 3 passed in 75.20s (0:01:15) ===\n",
		"pytest collection error":  "=== 1 error in 0.12s ===\n",
		"go package":               "ok  \texample.com/zt\t0.218s\n",
		"go cached with coverage":  "ok  \texample.com/zt\t(cached)\tcoverage: 80.0% of statements\n",
		"go failed":                "--- FAIL: TestKept (0.00s)\nFAIL\nFAIL\texample.com/zt\t0.100s\n",
		"jest":                     "Tests:       1 skipped, 2 passed, 3 total\n",
		"jest coloured":            "\x1b[1mTests:       \x1b[22m\x1b[31m1 failed\x1b[39m, 1 total\n",
		"vitest":                   "      Tests  1 failed | 2 passed (3)\n",
		"dotnet":                   "Passed!  - Failed:     0, Passed:     1, Skipped:     0, Total:     1, Duration: 6 ms - zt.dll (net8.0)\n",
		"pytest, carriage returns": "1 passed in 0.08s\r\n",
	}
	notRan := map[string]string{
		"go-looking give-up":     "FAIL lock held by pid 4242\n",
		"pytest-looking give-up": "lock wait: 1 error, gave up in 30s\n",
		"pytest-looking attempt": "1 failed attempt to lock in 5.0s\n",
		"one decimal":            "1 failed in 5.0s\n",
		"prefixed":               "web-1  | 1 passed in 0.10s\n",
		"go filtered":            "ok  \texample.com/zt\t0.462s [no tests to run]\n",
		"go build failed":        "FAIL\texample.com/zt [build failed]\n",
		"jest none":              "Tests:       1 skipped, 1 total\n",
		"vitest none":            "      Tests  1 skipped (1)\n",
		"dotnet none":            "Passed!  - Failed:     0, Passed:     0, Skipped:     1, Total:     1\n",
		"pytest none":            "1 deselected in 0.01s\n",
		"a lone FAIL":            "FAIL\n",
		"plain":                  "lock held, not running\n",
	}
	for name, out := range ran {
		if !RanATest([]byte(out), 1) {
			t.Errorf("%s: RanATest(%q) = false, want true", name, out)
		}
		// The loose reading the other callers use counts it too, so the
		// two cannot drift apart in that direction.
		if !readTestRun([]byte(out), 1).ran {
			t.Errorf("%s: the loose reading does not count %q", name, out)
		}
	}
	for name, out := range notRan {
		if RanATest([]byte(out), 1) {
			t.Errorf("%s: RanATest(%q) = true, want false", name, out)
		}
	}
}
