package engine

import (
	"strings"
	"testing"
)

// bts #28: a falsifier whose test was removed or renamed kept its command,
// which then selected no test.  jest exited 0 with every test skipped, so
// `bts falsifier check` recorded the invariant green.  The outputs below
// are what each runner printed for a one-test project on 2026-12-08 (jest
// 29.7.0, vitest 4.1.1, pytest 9.0.2, go 1.26, dotnet SDK 10 with VSTest
// and xunit 2.9.3), cut to the lines that matter; Microsoft.Testing.
// Platform's "Zero tests ran" (exit 8) is from its documentation.
func TestRanNoTest_ReadsEachRunner(t *testing.T) {
	cases := []struct {
		name string
		out  string
		exit int
		want string // a substring of the reason; "" when tests ran
	}{
		// jest
		{"jest -t matching nothing", "Test Suites: 1 skipped, 0 of 1 total\nTests:       1 skipped, 1 total\nSnapshots:   0 total\nTime:        1.808 s\n" +
			"Ran all test suites matching /a.test.js/i with tests matching \"^gone$\".\n", 0, "Tests: 1 skipped, 1 total"},
		{"jest with no test file", "No tests found, exiting with code 1\nRun with `--passWithNoTests` to exit with code 0\n", 1, "No tests found"},
		{"jest --passWithNoTests", "No tests found, exiting with code 0\n", 0, "No tests found"},
		{"jest todo only", "Tests:       2 todo, 2 total\n", 0, "2 todo, 2 total"},
		{"jest suite that failed to load", "Test Suites: 1 failed, 1 total\nTests:       0 total\n", 1, "Tests: 0 total (Test Suites: 1 failed, 1 total)"},
		{"jest ran one", "Test Suites: 1 passed, 1 total\nTests:       1 passed, 1 total\n", 0, ""},
		{"jest ran some, skipped others", "Tests:       1 skipped, 2 passed, 3 total\n", 0, ""},
		{"jest failed one", "Tests:       1 failed, 1 total\n", 1, ""},
		{"jest coloured", "\x1b[1mTests:       \x1b[22m\x1b[33m14 skipped\x1b[39m, 14 total\n", 0, "14 skipped, 14 total"},

		// vitest
		{"vitest -t matching nothing", "\n Test Files  1 skipped (1)\n      Tests  1 skipped (1)\n   Start at  18:12:28\n", 0, "Tests 1 skipped (1)"},
		{"vitest with no test file", "No test files found, exiting with code 1\n\ninclude: **/*.{test,spec}.?(c|m)[jt]s?(x)\n", 1, "No test files found"},
		{"vitest ran one", " Test Files  1 passed (1)\n      Tests  1 passed (1)\n", 0, ""},
		{"vitest failed one", " Test Files  1 failed (1)\n      Tests  1 failed | 2 passed (3)\n", 1, ""},

		// pytest
		{"pytest -k matching nothing, quiet", "\n1 deselected in 0.01s\n", 5, "1 deselected"},
		{"pytest -k matching nothing", "collected 1 item / 1 deselected / 0 selected\n\n=== 1 deselected in 0.04s ===\n", 5, "deselected"},
		{"pytest node id gone", "ERROR: not found: /p/test_a.py::test_gone\n(no match in any of [<Module test_a.py>])\n\n\nno tests ran in 0.21s\n", 4, "not found"},
		{"pytest file gone", "ERROR: file or directory not found: test_b.py\n\n\nno tests ran in 0.01s\n", 4, "file or directory not found"},
		{"pytest ran one", ".                                                [100%]\n1 passed in 0.08s\n", 0, ""},
		{"pytest failed one", "F\nFAILED tests/test_relay.py::test_inv_001 - assert False\n1 failed in 0.10s\n", 1, ""},
		{"exit 5 from something else", "error: 5\n", 5, ""},

		// go
		{"go -run matching nothing", "ok  \texample.com/zt\t0.462s [no tests to run]\n", 0, "no tests to run"},
		{"go -run matching nothing, cached", "ok  \texample.com/zt\t(cached) [no tests to run]\n", 0, "no tests to run"},
		{"go -v -run matching nothing", "testing: warning: no tests to run\nPASS\nok  \texample.com/zt\t0.099s [no tests to run]\n", 0, "no tests to run"},
		{"go package without tests", "?   \texample.com/zt/sub\t[no test files]\n", 0, "no test files"},
		{"go ./... where one package ran", "?   \texample.com/zt/sub\t[no test files]\nok  \texample.com/zt\t0.218s\n", 0, ""},
		{"go ./... where one package ran, the other filtered", "ok  \texample.com/a\t0.1s [no tests to run]\nok  \texample.com/b\t0.2s\n", 0, ""},
		{"go ran one", "ok  \texample.com/zt\t0.218s\n", 0, ""},
		{"go ran with coverage", "ok  \texample.com/zt\t0.218s\tcoverage: 80.0% of statements\n", 0, ""},
		{"go failed one", "--- FAIL: TestKept (0.00s)\nFAIL\nFAIL\texample.com/zt\t0.1s\n", 1, ""},
		{"go build failed", "FAIL\texample.com/zt [build failed]\n", 1, ""},

		// dotnet
		{"dotnet --filter matching nothing", "Starting test execution, please wait...\nA total of 1 test files matched the specified pattern.\n" +
			"No test matches the given testcase filter `FullyQualifiedName~Gone` in /p/bin/Debug/net8.0/zt.dll\n", 0, "No test matches the given testcase filter"},
		{"dotnet ran one", "A total of 1 test files matched the specified pattern.\n\nPassed!  - Failed:     0, Passed:     1, Skipped:     0, Total:     1, Duration: 6 ms - zt.dll (net8.0)\n", 0, ""},
		{"dotnet one project ran, the other matched nothing", "No test matches the given testcase filter `X` in /p/a.dll\n" +
			"Passed!  - Failed:     0, Passed:     1, Skipped:     0, Total:     1, Duration: 6 ms - b.dll (net8.0)\n", 0, ""},
		{"dotnet testing platform", "Zero tests ran\n", 8, "Zero tests ran"},

		// nothing bts reads
		{"plain output", "ok\n", 0, ""},
		{"a shell test", "FAILED tests/test_relay.py::test_inv_001\n", 1, ""},
	}
	for _, c := range cases {
		got := RanNoTest([]byte(c.out), c.exit)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: RanNoTest = %q, want %q", c.name, got, c.want)
		}
	}
}

// A runner bts does not read gives no count, so a falsifier recorded with
// the id of its test (`bts falsifier run --expect`) is held to that id
// appearing in the output.
func TestNoTestFor_ExpectsTheTestIdWhenNoRunnerTells(t *testing.T) {
	const id = "relay suite > keeps one issue per PR"
	cases := []struct {
		name, out, expect, want string
		exit                    int
	}{
		{"unknown runner names the test", "✔ " + id + "\n", id, "", 0},
		{"unknown runner never names it", "all done\n", id, `never names "` + id + `"`, 0},
		{"no expect, nothing tells", "all done\n", "", "", 0},
		{"a runner bts reads decides, not the id", "Tests:       1 passed, 1 total\n", id, "", 0},
		{"a runner bts reads says none ran", "Tests:       1 skipped, 1 total\n", id, "1 skipped, 1 total", 0},
	}
	for _, c := range cases {
		got := NoTestFor([]byte(c.out), c.exit, c.expect)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: NoTestFor = %q, want %q", c.name, got, c.want)
		}
	}
}
