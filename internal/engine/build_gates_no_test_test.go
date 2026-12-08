package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #28: a recorded run that selected no test is neither green nor red.
// jest exits 0 with every test skipped and pytest exits 5 with every test
// deselected, so judging the exit code alone read the first as a passing
// falsifier and the second as one failing on the skeleton.
func TestBuildGates_ARunThatRanNoTestIsNeitherGreenNorRed(t *testing.T) {
	noTest := func(exit int) *state.CommandRun {
		r := run(exit, "h1")
		r.NoTests = "jest: Tests: 14 skipped, 14 total"
		return r
	}
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t1", Red: noTest(5), Green: noTest(0)},
		"INV-002": {Command: "t2", Red: run(1, "h1"), Green: run(0, "h1")},
	}}
	both := []string{"INV-001", "INV-002"}

	red := CheckFalsifiersRed(ev, both, "h1", "r-1")
	if !strings.Contains(red, "INV-001 ran no test") || strings.Contains(red, "INV-002") {
		t.Errorf("falsifiers_red must name INV-001's run as one that ran no test, and only it: %q", red)
	}
	carried := CheckCarriedGreen(ev, both, "h1", "r-1")
	if !strings.Contains(carried, "INV-001 ran no test") || strings.Contains(carried, "INV-002") {
		t.Errorf("the carried check must name INV-001's run as one that ran no test, and only it: %q", carried)
	}
	green := CheckFalsifiersGreen(ev, both, "h1", "r-1")
	if !strings.Contains(green, "INV-001 ran no test") || strings.Contains(green, "INV-002") {
		t.Errorf("falsifiers_green must name INV-001's run as one that ran no test, and only it: %q", green)
	}
	if !strings.Contains(green, "repoint") {
		t.Errorf("falsifiers_green names the way out for a test that moved: %q", green)
	}

	only := []string{"INV-002"}
	if r := CheckFalsifiersRed(ev, only, "h1", "r-1") + CheckCarriedGreen(ev, only, "h1", "r-1") + CheckFalsifiersGreen(ev, only, "h1", "r-1"); r != "" {
		t.Errorf("runs that ran their test are judged as before: %q", r)
	}
}
