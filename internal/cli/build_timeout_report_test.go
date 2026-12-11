package cli

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A skeleton build killed by --timeout says so, on the line `bts check
// build` prints and in the changelog, instead of reading as a build that
// failed with exit 137 (bts #191).  It is still recorded as the run it is:
// not a pass.
func TestCheckBuild_ATimeoutIsReportedAsOne(t *testing.T) {
	root, id := newBuildFixture(t)
	run, err := executeBuildCheck(root, id, "sleep 5", 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !run.TimedOut || run.Passed() {
		t.Fatalf("the sleeping build must time out and not pass: %+v", run)
	}
	if l := skeletonBuildLine(run, 1); !strings.Contains(l, "exit=137 TIMED OUT after 1s (killed while still running") {
		t.Errorf("a timeout must read as one: %q", l)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Skeleton == nil || !ev.Skeleton.TimedOut {
		t.Fatalf("the timed-out build is recorded as before: %+v", ev.Skeleton)
	}
	if !changelogHas(t, root, id, "build exit=137 (timed out)") {
		t.Error("the changelog must say the build timed out")
	}

	passed, err := executeBuildCheck(root, id, "exit 0", 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if l := skeletonBuildLine(passed, 30); !strings.Contains(l, "skeleton build recorded: exit=0 ") {
		t.Errorf("a build that ran to the end reads as before: %q", l)
	}
	if !changelogHas(t, root, id, "build exit=0") || changelogHas(t, root, id, "build exit=0 (timed out)") {
		t.Error("a build that ran to the end is logged as before")
	}
}

// Past the skeleton the new command must pass.  One the timeout killed is
// refused as a timeout, not as a command that must pass (exit 137).
func TestFalsifierRepoint_ATimeoutIsRefusedAsOne(t *testing.T) {
	root, id := newBuildFixture(t) // phase test, past the skeleton
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "exit 0", Green: &state.CommandRun{Command: "exit 0"}},
	}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	_, err := executeFalsifierRepoint(root, id, "INV-001", "sleep 5", "", 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "timed out after 1s") || strings.Contains(err.Error(), "(exit 137)") {
		t.Fatalf("a timed-out command must be refused as a timeout, got %v", err)
	}
	if !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("the refusal must still say nothing changed: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Command != "exit 0" {
		t.Fatal("a refused repoint must change nothing")
	}

	// bts #82: with only the skeleton's red run recorded, past the skeleton
	// the new command must still pass, so a timeout is refused as one too.
	root, id = redOnTheSkeleton(t)
	_, err = executeFalsifierRepoint(root, id, "INV-001", "sleep 5", "", 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "timed out after 1s") || strings.Contains(err.Error(), "(exit 137)") {
		t.Fatalf("past the skeleton a timed-out command must be refused as a timeout, got %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Command != "exit 1" {
		t.Fatal("a refused repoint must change nothing")
	}
}

// On the skeleton a timed-out run is red, as `falsifier check --red` reads
// it (#189), so the repoint is kept; the line and the changelog show it
// was red only by timing out.
func TestFalsifierRepoint_RedByATimeoutSaysSo(t *testing.T) {
	root, id := newBuildFixture(t)
	setPhase(t, root, id, "falsify")
	if _, err := executeFalsifierRed(root, id, "INV-001", "exit 1", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	run, err := executeFalsifierRepoint(root, id, "INV-001", "sleep 5", "", 1, io.Discard)
	if err != nil || !run.TimedOut {
		t.Fatalf("a timed-out run is red on the skeleton: %+v, %v", run, err)
	}
	if l := repointedLine("INV-001", "sleep 5", run, 1); !strings.Contains(l, `now runs "sleep 5", red only by timing out after 1s (exit=137; the test never finished)`) {
		t.Errorf("the line must show the run was red only by timing out: %q", l)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Red == nil || !ev.Falsifiers["INV-001"].Red.TimedOut {
		t.Fatal("the timed-out run is kept as the red run, as before")
	}
	if !changelogHas(t, root, id, "INV-001 repointed exit=137 (timed out)") {
		t.Error("the changelog must say the run timed out")
	}
	if l := repointedLine("INV-001", "exit 2", &state.CommandRun{ExitCode: 2}, 1); !strings.Contains(l, `now runs "exit 2" (exit=2)`) {
		t.Errorf("a run that ended reads as before: %q", l)
	}
}

// `falsifier run` records a timed-out run on the skeleton as red, as the
// red gate reads it, and says it was red only by timing out.  A carried
// invariant's test that timed out is refused as a timeout, not as a test
// that failed, which would send the agent after a skeleton bug.
func TestFalsifierRun_ATimeoutIsReportedAsOne(t *testing.T) {
	root, id := newBuildFixture(t)
	setPhase(t, root, id, "falsify")
	writeCarriedDomain(t, root, id)

	run, err := executeFalsifierRed(root, id, "INV-001", "sleep 5", 1, io.Discard)
	if err != nil || !run.TimedOut {
		t.Fatalf("a timed-out run is recorded red: %+v, %v", run, err)
	}
	if l := falsifierRedLine("INV-001", run, 1); !strings.Contains(l, "INV-001 red on the skeleton only by timing out after 1s (exit=137; the test never finished)") {
		t.Errorf("the line must show the run was red only by timing out: %q", l)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Red == nil || !ev.Falsifiers["INV-001"].Red.TimedOut {
		t.Fatal("the timed-out run is recorded red, as before")
	}
	if !changelogHas(t, root, id, "INV-001 red exit=137 (timed out)") {
		t.Error("the changelog must say the run timed out")
	}
	if l := falsifierRedLine("INV-001", &state.CommandRun{ExitCode: 1}, 1); !strings.Contains(l, "red on the skeleton (exit=1)") {
		t.Errorf("a run that ended reads as before: %q", l)
	}

	_, err = executeFalsifierRed(root, id, "INV-002", "sleep 5", 1, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "timed out after 1s") || errors.Is(err, errCarriedFailed) {
		t.Fatalf("a carried test that timed out must be refused as a timeout, got %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-002"] != nil {
		t.Fatal("a refused carried test must not be recorded")
	}
}

// A falsifier `falsifier check` ran until the timeout killed it is
// recorded as its green run, and gate falsifiers_green names the timeout
// instead of reading it as a test that is not passing (bts #191).
func TestFalsifiersGreen_ATimeoutFromTheCheckIsReportedAsOne(t *testing.T) {
	root, id := newBuildFixture(t)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "sleep 5"},
	}}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := executeFalsifierCheck(root, id, false, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, err := state.LoadBuildEvidence(root, id)
	if err != nil || ev.Falsifiers["INV-001"].Green == nil || !ev.Falsifiers["INV-001"].Green.TimedOut {
		t.Fatalf("the timed-out run is recorded as the green run, as before: %+v, %v", ev, err)
	}
	hash, _ := engine.CodeHash(root, id)
	got := engine.CheckFalsifiersGreen(ev, []string{"INV-001"}, hash, id)
	if !strings.Contains(got, "INV-001 timed out (killed while still running), so it did not pass") || strings.Contains(got, "not passing") {
		t.Errorf("the gate must name the timeout: %q", got)
	}
}

// implement.format_cmd, run before every recorded command, says it timed
// out rather than that it exited 137.
func TestFormatWarning_ATimeoutIsReportedAsOne(t *testing.T) {
	if w := formatWarning(&shellRun{ExitCode: 137, TimedOut: true}, nil, 0); !strings.Contains(w, "timed out after 600s") || strings.Contains(w, "exited 137") {
		t.Errorf("a timeout must read as one: %q", w)
	}
	if w := formatWarning(&shellRun{ExitCode: 2}, nil, 30); !strings.Contains(w, "exited 2") {
		t.Errorf("a formatter that failed reads as before: %q", w)
	}
	if w := formatWarning(&shellRun{}, nil, 30); w != "" {
		t.Errorf("a formatter that passed warns of nothing: %q", w)
	}
}
