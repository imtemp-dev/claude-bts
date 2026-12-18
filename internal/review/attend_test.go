package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #208: whether a live session will take a round sent from a local
// page now is read in one place, for the page and every status surface.

func attendSubject(t *testing.T) Subject {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".bts", "local"), 0755); err != nil {
		t.Fatal(err)
	}
	return RecipeSubject(root, "r-001-x")
}

func writePageRound(t *testing.T, sub Subject, n int, status string) {
	t.Helper()
	dir := filepath.Join(DataPath(sub), "rounds")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"round": n, "kind": "confirm", "status": status, "submitted": "2026-12-10T23:15:37Z", "count": 1})
	if err := os.WriteFile(filepath.Join(dir, "r-"+string(rune('0'+n))+".json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// A round taken by a session that stopped is not being answered: before,
// any picked round read as a session at work, so one left by a session
// that died silenced the page's warning for every later round.
func TestAttend_ARoundTakenBySessionThatStoppedIsStalled(t *testing.T) {
	sub := attendSubject(t)
	writePageRound(t, sub, 1, "picked")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	MarkTaken(sub)

	state.MarkSessionTurn(sub.Root, "s-1", true)
	a, err := Attend(sub)
	if err != nil || a.Next() != NextWorking || len(a.Working) != 1 || a.Unattended() != 0 {
		t.Fatalf("the taking session is in a turn: working, %+v %v", a, err)
	}
	state.MarkSessionTurn(sub.Root, "s-1", false)
	a, _ = Attend(sub)
	if a.Next() != NextNone || len(a.Stalled) != 1 || a.Unattended() != 1 {
		t.Fatalf("the taking session stopped: stalled, nothing takes a new round, %+v", a)
	}
	// A round sent now counts as unattended too.
	writePageRound(t, sub, 2, "submitted")
	if a, _ = Attend(sub); a.Unattended() != 2 {
		t.Errorf("a sent round and a stalled one: %+v", a)
	}
	// A session that ended leaves its marker saying so; the round stays
	// stalled rather than falling back to the fresh lease's age.
	state.ClearSessionTurn(sub.Root, "s-1")
	if a, _ = Attend(sub); len(a.Stalled) != 1 {
		t.Errorf("a round taken by a session that ended is stalled: %+v", a)
	}
}

// With no session named (an agent without hooks), the lease's age decides.
func TestAttend_ALeaseWithNoSessionFallsBackToItsAge(t *testing.T) {
	sub := attendSubject(t)
	writePageRound(t, sub, 1, "picked")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	MarkTaken(sub)
	if a, _ := Attend(sub); a.Next() != NextWorking {
		t.Fatalf("a fresh lease: working, %+v", a)
	}
	old := time.Now().Add(-2 * takenFallback)
	_ = os.Chtimes(filepath.Join(DataPath(sub), takenFile), old, old)
	if a, _ := Attend(sub); len(a.Stalled) != 1 {
		t.Fatalf("an old lease: stalled, %+v", a)
	}
}

// A wait killed outright stops touching .waiting; it reads as gone within
// seconds, not a minute.
func TestAttend_AKilledWaitReadsGoneWithinSeconds(t *testing.T) {
	sub := attendSubject(t)
	if err := TouchWaiting(sub); err != nil {
		t.Fatal(err)
	}
	if a, _ := Attend(sub); a.Next() != NextWaiting {
		t.Fatalf("a wait that just touched the page waits: %+v", a)
	}
	old := time.Now().Add(-20 * time.Second)
	_ = os.Chtimes(filepath.Join(DataPath(sub), waitingFile), old, old)
	if a, _ := Attend(sub); a.Waiting {
		t.Fatalf("a wait silent for 20s is gone: %+v", a)
	}
}

// The page gets the verdict, and the rounds whose session stopped.
func TestPageState_CarriesTheVerdict(t *testing.T) {
	sub := attendSubject(t)
	writePageRound(t, sub, 1, "picked")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-1")
	MarkTaken(sub)
	state.MarkSessionTurn(sub.Root, "s-1", false)
	st, err := pageState(sub)
	if err != nil {
		t.Fatal(err)
	}
	if st["attention"] != NextNone || st["waiting"] != false {
		t.Errorf("nothing takes a round sent now: %v %v", st["attention"], st["waiting"])
	}
	if s, ok := st["stalled"].([]int); !ok || len(s) != 1 || s[0] != 1 {
		t.Errorf("round 1 is stalled: %#v", st["stalled"])
	}
}
