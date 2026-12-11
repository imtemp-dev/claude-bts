package engine

import (
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #299: a fixed finding whose pin placed its revert before bts #268 is
// named beside what else the gate finds, each with its own step: a stale
// recheck is rechecked, an open finding fixed, and the placed pin pinned
// again.
func TestCheckInterrogateClean_NamesAPlacedPinBesideTheRest(t *testing.T) {
	stale := &state.CommandRun{Command: "sh repro/a.sh", CodeHash: "older code"}
	placedPin := &state.InterrogatePin{Command: "pytest -k b", Expect: "b", Revert: &state.MutationRun{ExitCode: 1, Matched: true, AppliedWith: "-C1"}}
	run := &state.InterrogateRun{PreparedAt: "p", VerifiedAt: "v", Findings: []*state.InterrogateFinding{
		{ID: "F-001", Status: state.InterrogateFixed, Recheck: stale},
		{ID: "F-002", Status: state.InterrogateFixed, Recheck: stale, Pin: placedPin},
	}}
	placed := "The pin that closed F-002 placed its revert with less context (git apply -C1 or -C0, before bts #268), " +
		"so it may have reverted other lines than the fix and shows nothing about it; a recheck cannot clear that. " +
		"Pin each again with a revert that applies as written, through " +
		"`bts interrogate pin r-1 --finding <id> --cmd \"<its test>\" --revert <file> --expect \"<its test id>\"`, " +
		"starting from the revert stored for it, interrogate/pins/<id>.patch in the recipe's directory."

	want := "The code changed after F-001 was rechecked, so the recheck no longer describes it; nothing is open to fix. " +
		"Run `bts interrogate verify r-1 --recheck`. " + placed
	if got := CheckInterrogateClean("", run, "current code", "r-1"); got != want {
		t.Errorf("a stale recheck and a placed pin:\n got: %s\nwant: %s", got, want)
	}

	run.Findings = append(run.Findings, &state.InterrogateFinding{ID: "F-003", Status: state.InterrogateReproduced})
	want = "Interrogate findings are open: F-003 reproduced and not fixed; the code changed after F-001 was rechecked. " +
		"Fix each and run `bts interrogate verify r-1 --recheck`; " +
		"a fix that refuses the input another way than the finding's command asserts is closed by its regression test, through " +
		"`bts interrogate pin r-1 --finding <id> --cmd \"<test>\" --revert <file> --expect \"<test id>\"`; " +
		"leave one unfixed only with the user's agreement, through `bts interrogate waive r-1 --finding <id> --reason \"...\"`. " + placed
	if got := CheckInterrogateClean("", run, "current code", "r-1"); got != want {
		t.Errorf("an open finding, a stale recheck and a placed pin:\n got: %s\nwant: %s", got, want)
	}
}
