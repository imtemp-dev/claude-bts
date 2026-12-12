package cli

import (
	"fmt"
	"strings"
)

// stoppedRun is a run that stopped before its test (engine.CouldNotRun),
// or whose copy's setup failed: the environment failed, not the code, so
// the run is no verdict either way and is not recorded (bts #34, #90, #94).
type stoppedRun struct {
	id   string
	why  string
	tail string // the end of its output, on one line; "" when why holds it
	// lock: run.wrap's wrapper never let it reach its command (notStarted),
	// and why says what to do; the environment advice does not apply.
	lock bool
}

// stoppedRunsError names the runs that stopped before their tests, each
// with why and the end of its output, and the command to run again once
// the environment settles.  The runs that reached their tests are
// recorded beside it.
type stoppedRunsError struct {
	runs  []stoppedRun
	kept  string // what each keeps, e.g. "its previous run"
	again string // the command to run again
	hint  string // more to say, or ""
}

func (e *stoppedRunsError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d run(s) stopped before their test, so they say nothing about the code and were not recorded; each keeps %s:", len(e.runs), e.kept)
	for _, r := range e.runs {
		fmt.Fprintf(&b, "\n  %s: %s", r.id, r.why)
		if r.tail != "" {
			fmt.Fprintf(&b, "\n    output ends: %s", r.tail)
		}
	}
	if allLock(e.runs) {
		fmt.Fprintf(&b, "\nrun.wrap's wrapper never let them reach their test.  Run `%s` again once its lock is free.", e.again)
		return b.String()
	}
	fmt.Fprintf(&b, "\nSomething before the test failed (a setup step, a shared database or service, a page load, machine load).  "+
		"Run `%s` again once that settles; if a run stops the same way again, run its command by hand to see where.", e.again)
	if e.hint != "" {
		b.WriteString("  " + e.hint)
	}
	return b.String()
}

// allLock: every run stopped inside run.wrap's wrapper, before its command.
func allLock(runs []stoppedRun) bool {
	for _, r := range runs {
		if !r.lock {
			return false
		}
	}
	return len(runs) > 0
}

func stoppedIDs(runs []stoppedRun) string {
	ids := make([]string, len(runs))
	for i := range runs {
		ids[i] = runs[i].id
	}
	return strings.Join(ids, ", ")
}
