package cli

import (
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// runProvePlan runs `bts prove plan` in root with fresh flags.
func runProvePlan(t *testing.T, root string, args ...string) error {
	t.Helper()
	t.Chdir(root)
	resetFlags(provePlanCmd)
	t.Cleanup(func() { resetFlags(provePlanCmd); rootCmd.SetArgs(nil) })
	rootCmd.SetArgs(append([]string{"prove", "plan"}, args...))
	return rootCmd.Execute()
}

func plannedJourneys(t *testing.T, root, id string) []string {
	t.Helper()
	rec, err := state.LoadProveRecord(root, id)
	if err != nil || rec == nil {
		t.Fatalf("load prove.json: %v", err)
	}
	return sortedJourneys(rec)
}

// bts #51: --journey was a comma-separated list, so a journey whose name
// holds a comma was planned as one journey per fragment.
func TestProvePlan_TakesAJourneyNameWhole(t *testing.T) {
	root := newRecipeFixture(t, "r-p051", "test", 0, 0, nil)
	name := "A verification run on a coverage item ends with every row done, and the item lands in the Done tab, not Stopped"
	if err := runProvePlan(t, root, "r-p051", "--journey", name, "--journey", "second"); err != nil {
		t.Fatal(err)
	}
	if got, want := plannedJourneys(t, root, "r-p051"), []string{name, "second"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("planned %q, want %q", got, want)
	}
}

// bts #51: a journey planned by mistake stayed in prove.json, and each
// fragment had to be deferred with a note saying so.  --drop removes a
// planned journey that was never driven; a driven one keeps its run.
func TestProvePlan_DropsAJourneyPlannedByMistake(t *testing.T) {
	root := newRecipeFixture(t, "r-p051", "test", 0, 0, nil)
	if _, err := executeProvePlan(root, "r-p051", []string{"keep", "fragment a", "fragment b"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := executeProveDefer(root, "r-p051", "fragment b", "a fragment of another name", "the session"); err != nil {
		t.Fatal(err)
	}

	if err := runProvePlan(t, root, "r-p051", "--drop", "fragment a", "--drop", "fragment b"); err != nil {
		t.Fatalf("drop two journeys planned by mistake: %v", err)
	}
	if got := plannedJourneys(t, root, "r-p051"); !reflect.DeepEqual(got, []string{"keep"}) {
		t.Fatalf("planned %q after the drop, want only keep", got)
	}

	err := runProvePlan(t, root, "r-p051", "--drop", "never planned")
	if err == nil || !strings.Contains(err.Error(), "keep") {
		t.Errorf("dropping an unplanned journey is refused, naming the planned ones: %v", err)
	}

	verdict := `printf '{"checks":[{"check":"shown","pass":true}]}' > verdict.json`
	if _, err := executeProveRun(root, "r-p051", "keep", verdict, nil, "verdict.json", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := runProvePlan(t, root, "r-p051", "--drop", "keep"); err == nil {
		t.Error("a driven journey's run is evidence: dropping it is refused")
	}
	if got := plannedJourneys(t, root, "r-p051"); !reflect.DeepEqual(got, []string{"keep"}) {
		t.Errorf("a refused drop changes nothing, planned %q", got)
	}
}
