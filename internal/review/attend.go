package review

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Whether a live session will take a round the user sends from a local
// page now is one question, answered here for every reader: the page, `bts
// review status`, the status line, doctor and the hooks (bts #208).  Before,
// each read its own signal: the page took any round marked picked as a
// session at work, so one left by a session that died silenced its warning
// for every later round.

// takenFile is the lease `bts review import` leaves when it takes a round:
// the Claude Code session that took it and when.  A dotfile, which the
// page cannot write.
const takenFile = ".taken"

// takenFallback is how long a taken round counts as being answered when
// nothing names the session that took it (an agent with no session id, or
// no hooks): its age is all there is to go by.
const takenFallback = 30 * time.Minute

// Attendance is what happens to the review's rounds: Waiting, a `bts
// review wait` watches the page; Pending, rounds sent that no session took;
// Working, rounds taken and not yet answered by a session that is in a turn
// now; Stalled, rounds taken and not answered that no session in a turn
// holds.  Next says what happens to a round sent now.
type Attendance struct {
	Waiting bool
	Pending []PendingRound
	Working []int
	Stalled []int
}

// The values of Attendance.Next.
const (
	NextWaiting = "waiting" // a wait takes it at once
	NextWorking = "working" // the session at work takes it when it finishes
	NextNone    = "none"    // nothing takes it until a session checks
)

// Next is what happens to a round the user sends now.
func (a Attendance) Next() string {
	switch {
	case a.Waiting:
		return NextWaiting
	case len(a.Working) > 0:
		return NextWorking
	}
	return NextNone
}

// Unattended says whether a round sits on the page with nothing to take
// it: one sent and not taken, or taken by a session that stopped.
func (a Attendance) Unattended() int {
	n := len(a.Stalled)
	if a.Next() == NextNone {
		n += len(a.Pending)
	}
	return n
}

// Attend reads a local review's attendance.  A subject with no local page
// data reads as nothing sent.
func Attend(sub Subject) (Attendance, error) {
	a := Attendance{Waiting: SessionWaiting(sub)}
	pending, err := PendingRounds(sub)
	if err != nil {
		return a, err
	}
	a.Pending = pending
	rounds, err := ReadCollection(sub, "rounds")
	if err != nil {
		return a, err
	}
	var taken []int
	for _, d := range rounds {
		if n := num(d, "round"); n > 0 && str(d, "status") == "picked" {
			taken = append(taken, n)
		}
	}
	sort.Ints(taken)
	if len(taken) == 0 {
		return a, nil
	}
	if takerInTurn(sub) {
		a.Working = taken
	} else {
		a.Stalled = taken
	}
	return a, nil
}

// MarkTaken leaves the lease for rounds this process takes: the session
// Claude Code runs it in (CLAUDE_CODE_SESSION_ID), and when.
func MarkTaken(sub Subject) {
	dir := DataPath(sub)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return
	}
	body := os.Getenv("CLAUDE_CODE_SESSION_ID") + "\n" + time.Now().UTC().Format(time.RFC3339) + "\n"
	_ = os.WriteFile(filepath.Join(dir, takenFile), []byte(body), 0644)
}

// takerInTurn says whether the session that last took a round is in a turn
// now, by its hook marker; with no session named or no marker ever written,
// whether it took the round within takenFallback.
func takerInTurn(sub Subject) bool {
	p := filepath.Join(DataPath(sub), takenFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	sid, _, _ := strings.Cut(string(data), "\n")
	if known, inTurn := state.SessionTurn(sub.Root, strings.TrimSpace(sid)); known {
		return inTurn
	}
	fi, err := os.Stat(p)
	return err == nil && time.Since(fi.ModTime()) < takenFallback
}
