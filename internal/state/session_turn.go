package state

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A session's turn marker says whether a Claude Code session is in a turn
// now: the hooks write it on every event (bts #208).  A review round a
// session took is answered only while that session is in a turn; an idle
// session, its process alive or not, answers nothing until something wakes
// it.

// SessionTurnStale is how long a marker that says "turn" holds without a
// hook event: a session killed mid-turn writes no "idle", and one silent
// tool call rarely runs longer.
const SessionTurnStale = 15 * time.Minute

var unsafeSessionChars = strings.NewReplacer("/", "_", "\\", "_", "..", "_")

// SessionTurnPath is the marker's path for session sid.
func SessionTurnPath(root, sid string) string {
	return filepath.Join(LocalPath(root), "sessions", unsafeSessionChars.Replace(sid))
}

// MarkSessionTurn records that session sid is in a turn (inTurn) or idle.
func MarkSessionTurn(root, sid string, inTurn bool) {
	if sid == "" {
		return
	}
	p := SessionTurnPath(root, sid)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return
	}
	body := "idle\n"
	if inTurn {
		body = "turn\n"
	}
	_ = os.WriteFile(p, []byte(body), 0644)
}

// sessionMarkerKeep is how long an ended session's marker stays: a round
// it took reads as stalled, not as the lease's age, while its marker is
// there.
const sessionMarkerKeep = 7 * 24 * time.Hour

// ClearSessionTurn records that session sid ended: its marker says "ended",
// which is known and not in a turn, so a round it took reads as stalled.
// Markers of sessions that ended more than sessionMarkerKeep ago go.
func ClearSessionTurn(root, sid string) {
	if sid == "" {
		return
	}
	p := SessionTurnPath(root, sid)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err == nil {
		_ = os.WriteFile(p, []byte("ended\n"), 0644)
	}
	entries, err := os.ReadDir(filepath.Dir(p))
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > sessionMarkerKeep {
			_ = os.Remove(filepath.Join(filepath.Dir(p), e.Name()))
		}
	}
}

// SessionTurn says what session sid's marker shows: known, whether a hook
// ever wrote one; inTurn, whether it says the session is in a turn and was
// written within SessionTurnStale.
func SessionTurn(root, sid string) (known, inTurn bool) {
	if sid == "" {
		return false, false
	}
	p := SessionTurnPath(root, sid)
	fi, err := os.Stat(p)
	if err != nil {
		return false, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return true, false
	}
	return true, strings.TrimSpace(string(data)) == "turn" && time.Since(fi.ModTime()) < SessionTurnStale
}
