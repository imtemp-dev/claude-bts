package engine

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
)

// A command that selects no test is no evidence either way, and the exit
// code does not say so (bts #28).  jest -t, vitest -t, go test -run, dotnet
// test --filter and any --passWithNoTests exit 0 when the filter matches
// nothing, which read as a falsifier passing; pytest exits 5 (every test
// deselected) or 4 (a node id or file not found), and jest and vitest exit
// 1 when no test file matches, which read as one failing on the skeleton.
// So the runner's own summary is read instead, for the runners bts knows.
// Each pattern was checked against the real runner's output (jest 29.7,
// vitest 4.1, pytest 9.0, go 1.26, dotnet SDK 10 with VSTest); Microsoft.
// Testing.Platform's "Zero tests ran" is from its documentation.

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

var (
	// jest prints `Tests:       1 skipped, 1 total` and vitest
	// `      Tests  1 skipped (1)`.  A run that executed a test names a
	// passed or failed count in the same line.
	jestSummary   = regexp.MustCompile(`(?m)^Tests:[ \t]+(.*\btotal)[ \t]*$`)
	jestSuites    = regexp.MustCompile(`(?m)^Test Suites:[ \t]+(.*\bfailed\b.*\btotal)[ \t]*$`)
	vitestSummary = regexp.MustCompile(`(?m)^[ \t]*Tests[ \t]{2,}(.*\(\d+\))[ \t]*$`)
	jsNoFiles     = regexp.MustCompile(`No tests? (?:files )?found, exiting with code \d+`)
	ranACount     = regexp.MustCompile(`\b\d+ (?:passed|failed)\b`)
	failedACount  = regexp.MustCompile(`\b[1-9]\d* failed\b`)

	// pytest ends a run with no test in `no tests ran in 0.21s`, and one
	// whose every test was deselected in `1 deselected in 0.01s` (exit 5).
	pytestNotFound   = regexp.MustCompile(`(?m)^ERROR: (?:not found|file or directory not found): .*$`)
	pytestNoTestsRan = regexp.MustCompile(`(?m)\bno tests ran in [\d.]+s\b`)
	pytestDeselected = regexp.MustCompile(`(?m)^[= ]*(?:collected \d+ items? / )?(\d+ deselected)\b.*$`)
	pytestCounts     = regexp.MustCompile(`(?m)\b\d+ (?:passed|failed|error|errors)\b.* in [\d.]+s\b`)
	pytestErrors     = regexp.MustCompile(`(?m)\b\d+ errors?\b.* in [\d.]+s\b`)

	// go test prints one line per package: `ok  <pkg> 0.4s`, with
	// ` [no tests to run]` when -run matched nothing, `?   <pkg> [no test
	// files]` for a package without tests, `FAIL <pkg> 0.1s` for one that
	// failed.  A bare test binary says `testing: warning: no tests to run`.
	goPackageLine  = regexp.MustCompile(`(?m)^(ok|FAIL|\?)[ \t]+\S+[ \t]*(.*)$`)
	goTestVerdict  = regexp.MustCompile(`(?m)^[ \t]*--- (?:PASS|FAIL|SKIP):`)
	goTestFailed   = regexp.MustCompile(`(?m)^[ \t]*--- FAIL:`)
	goNoTestsToRun = []byte("testing: warning: no tests to run")

	// dotnet test (VSTest) prints one summary per test project; a filter
	// that matches nothing in a project prints its own line instead.
	dotnetNoMatch = regexp.MustCompile("No test matches the given testcase filter `[^`]*`")
	dotnetSummary = regexp.MustCompile(`(?m)(?:Passed|Failed)!\s+-\s+Failed:\s+(\d+),\s+Passed:\s+(\d+)`)
	dotnetZero    = []byte("Zero tests ran")
)

// testRunReading is what the output says about the tests a run executed:
// ran is true when some runner shows a test executed; none holds each
// runner's own words when it shows that none did.  Neither, when no runner
// bts reads printed its summary.
type testRunReading struct {
	ran  bool
	none []string
	// failed is true when some runner shows a test that failed; stopped
	// holds each runner's words when it shows the run stopped before any
	// test could fail (a collection error, a build failure).
	failed  bool
	stopped []string
}

func (r *testRunReading) noTest(format string, a ...any) {
	r.none = append(r.none, fmt.Sprintf(format, a...))
}

func readTestRun(output []byte, exitCode int) testRunReading {
	out := ansiEscape.ReplaceAll(output, nil)
	var r testRunReading
	text := string(out)

	// jest and vitest: the last summary line decides.
	if m := jsNoFiles.FindString(text); m != "" {
		r.noTest("%s", m)
	}
	for _, s := range []struct {
		re      *regexp.Regexp
		runner  string
		heading string // the summary's own heading, as the runner prints it
	}{{jestSummary, "jest", "Tests:"}, {vitestSummary, "vitest", "Tests"}} {
		all := s.re.FindAllStringSubmatch(text, -1)
		if len(all) == 0 {
			continue
		}
		counts := strings.Join(strings.Fields(all[len(all)-1][1]), " ")
		if failedACount.MatchString(counts) {
			r.failed = true
		}
		if ranACount.MatchString(counts) {
			r.ran = true
			continue
		}
		// A suite that failed to load (an import that throws) runs no
		// test either; its line says why there were none.
		why := ""
		if s.runner == "jest" {
			if m := jestSuites.FindStringSubmatch(text); m != nil {
				why = " (Test Suites: " + strings.Join(strings.Fields(m[1]), " ") + ")"
			}
		}
		r.noTest("%s: %s %s%s", s.runner, s.heading, counts, why)
	}

	// pytest
	switch {
	case pytestCounts.MatchString(text):
		r.ran = true
		if failedACount.MatchString(pytestCounts.FindString(text)) {
			r.failed = true
		} else if m := pytestErrors.FindString(text); m != "" {
			r.stopped = append(r.stopped, "pytest: "+strings.TrimSpace(strings.Trim(m, "= ")))
		}
	case pytestNotFound.MatchString(text) && (exitCode == 4 || pytestNoTestsRan.MatchString(text)):
		r.noTest("pytest: %s", strings.TrimSpace(pytestNotFound.FindString(text)))
	case exitCode == 5 && pytestDeselected.MatchString(text):
		r.noTest("pytest: exit 5, %s", pytestDeselected.FindStringSubmatch(text)[1])
	case pytestNoTestsRan.MatchString(text):
		r.noTest("pytest: %s", pytestNoTestsRan.FindString(text))
	}

	// go
	goNone := ""
	for _, m := range goPackageLine.FindAllStringSubmatch(text, -1) {
		rest := strings.TrimSpace(m[2])
		switch {
		case strings.Contains(rest, "[no tests to run]"), strings.Contains(rest, "[no test files]"):
			if goNone == "" {
				goNone = strings.Join(strings.Fields(m[0]), " ")
			}
		case m[1] == "?":
		case m[1] == "FAIL" && rest == "":
			// The lone FAIL line `go test -v` prints before the package's.
		case m[1] == "FAIL" && (strings.Contains(rest, "[build failed]") || strings.Contains(rest, "[setup failed]")):
			r.stopped = append(r.stopped, "go test: "+strings.Join(strings.Fields(m[0]), " "))
		default:
			r.ran = true
		}
	}
	if goTestVerdict.MatchString(text) {
		r.ran = true
	}
	if goTestFailed.MatchString(text) {
		r.failed = true
	}
	if goNone == "" && bytes.Contains(out, goNoTestsToRun) {
		goNone = string(goNoTestsToRun)
	}
	if goNone != "" {
		r.noTest("go test: %s", goNone)
	}

	// dotnet
	for _, m := range dotnetSummary.FindAllStringSubmatch(text, -1) {
		if m[1] != "0" || m[2] != "0" {
			r.ran = true
		}
		if m[1] != "0" {
			r.failed = true
		}
	}
	if m := dotnetNoMatch.FindString(text); m != "" {
		r.noTest("dotnet test: %s", m)
	}
	if bytes.Contains(out, dotnetZero) {
		r.noTest("dotnet test: %s", dotnetZero)
	}
	return r
}

// RanNoTest reports, in the runner's own words, that a run executed no
// test: its filter matched none, or its test file is gone.  It reads the
// summaries of jest, vitest, pytest, go test and dotnet test, whatever the
// exit code, since a run with no test exits 0 under some of them and
// non-zero under others.  "" when a test ran, or when no runner bts reads
// printed its summary.  A run that executed a test under any one runner
// (one package of `go test ./...`, one project of a solution) ran.  The
// reason is the runner's words, such as `jest: Tests: 14 skipped, 14
// total`; the caller says what follows from it.
func RanNoTest(output []byte, exitCode int) string {
	r := readTestRun(output, exitCode)
	if r.ran || len(r.none) == 0 {
		return ""
	}
	return r.none[0]
}

// The exact line shapes RanATest counts, each a whole line after colour
// codes and carriage returns are taken out (bts #333).  pytest always
// prints a duration with two decimals.
var (
	strictPytest   = regexp.MustCompile(`^(?:=+ )?(\d+ [a-z]+(?: [a-z]+)?(?:, \d+ [a-z]+(?: [a-z]+)?)*) in \d+\.\d\ds(?: \(\d+:\d\d:\d\d\))?(?: =+)?$`)
	strictPytestN  = regexp.MustCompile(`(?:^|, )[1-9]\d* (?:passed|failed|errors?)(?:,|$)`)
	strictGoPkg    = regexp.MustCompile(`^(?:ok  |FAIL)\t\S+\t(?:\d+\.\d+s|\(cached\))(?:\t.*)?$`)
	strictGoTest   = regexp.MustCompile(`^\s*--- (?:PASS|FAIL): \S+ \(\d+\.\d\ds\)$`)
	strictJest     = regexp.MustCompile(`^Tests:\s+((?:\d+ (?:failed|skipped|todo|passed), )+)\d+ total$`)
	strictVitest   = regexp.MustCompile(`^\s*Tests\s{2,}(\d+ [a-z]+(?: \| \d+ [a-z]+)*) \(\d+\)$`)
	strictJSRan    = regexp.MustCompile(`\b[1-9]\d* (?:passed|failed)\b`)
	strictDotnet   = regexp.MustCompile(`^\s*(?:Passed|Failed)!\s+-\s+Failed:\s+(\d+),\s+Passed:\s+(\d+),\s+Skipped:\s+\d+,\s+Total:\s+\d+`)
	carriageReturn = regexp.MustCompile(`\r`)
)

// RanATest reports whether a runner bts reads printed a summary counting a
// test it executed, in the runner's exact line shape: evidence that the
// command reached its tests, whatever else ran around it (a wrapper that
// never touched its start file, bts #83).  It is stricter than the reading
// RanNoTest and FailedBeforeAssertion use, which catch a runner's words
// wherever they stand: here a wrapper's own line that only reads like a
// count (`FAIL lock held by pid 4242`, `1 error, gave up in 30s`) must not
// pass for a test run (bts #333).  A line printed in a runner's exact
// shape still counts.  False when no runner printed one.
func RanATest(output []byte, exitCode int) bool {
	text := carriageReturn.ReplaceAllString(string(ansiEscape.ReplaceAll(output, nil)), "")
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strictGoPkg.MatchString(line), strictGoTest.MatchString(line):
			return true
		}
		if m := strictPytest.FindStringSubmatch(line); m != nil && strictPytestN.MatchString(m[1]) {
			return true
		}
		if m := strictJest.FindStringSubmatch(line); m != nil && strictJSRan.MatchString(m[1]) {
			return true
		}
		if m := strictVitest.FindStringSubmatch(line); m != nil && strictJSRan.MatchString(m[1]) {
			return true
		}
		if m := strictDotnet.FindStringSubmatch(line); m != nil && (m[1] != "0" || m[2] != "0") {
			return true
		}
	}
	return false
}

// NoTestFor is RanNoTest for a command whose test id is known (a
// falsifier recorded with --expect).  When no runner bts reads printed its
// summary, a run whose output never names the id is read as one that ran
// no test.  A runner bts reads decides on its own count.
func NoTestFor(output []byte, exitCode int, expect string) string {
	r := readTestRun(output, exitCode)
	switch {
	case r.ran:
		return ""
	case len(r.none) > 0:
		return r.none[0]
	}
	if e := strings.TrimSpace(expect); e != "" && !bytes.Contains(output, []byte(e)) {
		return fmt.Sprintf("its output never names %q, the test it was recorded with", e)
	}
	return ""
}

// FailedBeforeAssertion reports why a failed run stopped before any test
// could fail at its assertion, so it is no red run (bts #167): a missing
// dependency (MissingDependency), or a runner bts reads that counted no
// failing test, such as pytest's `1 error in 0.12s` for a module that does
// not import, or go's `FAIL <pkg> [build failed]`.  "" when a test failed,
// when the run passed, or when no runner bts reads printed its summary.
func FailedBeforeAssertion(output []byte, exitCode int) string {
	if exitCode == 0 {
		return ""
	}
	if why := MissingDependency(output, exitCode); why != "" {
		return why
	}
	r := readTestRun(output, exitCode)
	switch {
	case r.failed:
		return ""
	case len(r.stopped) > 0:
		return r.stopped[0]
	case r.ran:
		return "its runner counted no failing test"
	}
	return ""
}
