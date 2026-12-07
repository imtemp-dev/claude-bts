package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #22: a stored mutation stopped applying after an edit near it, a
// comment included, though the guard line was the same, and every round
// the session rebuilt the patch by hand.  A rerun now places the stored
// patch with less context (git apply -C1, then -C0 when every hunk
// removes a line to find it by) and records that it did; it refuses only
// when the mutated lines themselves changed, and says so.
func TestMutateRerun_ANearbyEditDoesNotStopAStoredMutation(t *testing.T) {
	root, id := newMutateFixture(t)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(root, "src", "relay.py")
	rerun := func(code string) (string, error) {
		t.Helper()
		if err := os.WriteFile(relay, []byte(code), 0644); err != nil {
			t.Fatal(err)
		}
		results, err := executeMutateRerun(root, id, "", 30, io.Discard)
		if err != nil {
			return "", err
		}
		m := results["INV-001"]
		if m == nil || !m.Killed() {
			t.Fatalf("the rerun must kill the mutant: %+v", m)
		}
		return m.AppliedWith, nil
	}

	if got, err := rerun(guardedCode); err != nil || got != "" {
		t.Fatalf("on the code it was written for the patch applies as is: %q %v", got, err)
	}

	// A comment three lines below the guard: outside one line of context.
	below := strings.Replace(guardedCode, "def helper():", "# helpers below\ndef helper():", 1)
	if got, err := rerun(below); err != nil || got != "-C1" {
		t.Fatalf("an edit near the mutation is placed with -C1 and recorded, got %q %v", got, err)
	}

	// The comment right above the guard reworded: only the guard is left.
	above := strings.Replace(guardedCode, "# the guard", "# the guard: only positive x", 1)
	if got, err := rerun(above); err != nil || got != "-C0" {
		t.Fatalf("an edit next to the mutated line is placed by that line alone, got %q %v", got, err)
	}

	// The guard itself changed: the stored mutation no longer says what to
	// break, and the rerun says so.
	_, err := rerun(strings.Replace(guardedCode, "return x > 0", "return x > 0 and x < 10", 1))
	var nr *notRerunError
	if !errors.As(err, &nr) || !strings.Contains(nr.reasons["INV-001"], "mutated lines changed") {
		t.Fatalf("a changed guard line must be refused, naming the mutated lines: %v", err)
	}
}
