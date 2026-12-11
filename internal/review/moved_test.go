package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #222: a review moved from claude.ai to a local page.  The new page
// numbered its rounds from 1 again, so its round 1 met bts's record of the
// claude.ai round 1: Import skipped it while `bts review wait` kept
// returning on it, and a note exported from claude.ai as sent read as
// stranded on the new page and went out again.

const (
	sentOnClaude = "2026-12-10T10:00:00.000Z"
	sentLocally  = "2026-12-11T08:00:00.000Z"
)

// claudeReview is a recipe review with round 1 sent on a claude.ai page and
// recorded by bts (processed when done), its note exported into the local
// page data as the skill says, and a local page attached.  attach false
// leaves the page unattached, as a page moved before this fix was.
func claudeReview(t *testing.T, done, exportNote, attach bool) Subject {
	t.Helper()
	root := fixture(t)
	sub := RecipeSubject(root, rid)
	if _, err := PageBrief(sub, "intent"); err != nil {
		t.Fatal(err)
	}
	if _, err := Attach(sub, "https://claude.ai/artifact/aaaa", "intent"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	note := map[string]interface{}{"label": "Purpose", "anchor": "Purpose", "text": "Say who reads it", "kind": "comment", "status": "submitted", "round": 1}
	export(t, dir, map[string]map[string]interface{}{
		"claude-r1": {"round": 1, "ids": []string{"n-a"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentOnClaude},
	}, map[string]map[string]interface{}{"n-a": note})
	if got, err := Import(sub, dir, 0); err != nil || len(got) != 1 {
		t.Fatalf("import of the claude.ai round: %v %v", got, err)
	}
	if done {
		r, _ := LoadRound(sub, 1)
		r.Processed = "2026-12-10T11:00:00Z"
		if err := SaveRound(sub, r); err != nil {
			t.Fatal(err)
		}
	}
	if exportNote {
		b, _ := json.Marshal(note)
		write(t, filepath.Join(DataPath(sub), "notes", "n-a.json"), string(b))
	}
	write(t, filepath.Join(sub.Work, "page.html"),
		`<html><head><script type="application/json" id="bts-review-config">{"recipe":"`+rid+`","kit":"3"}</script></head><body data-note="x">page</body></html>`)
	if attach {
		if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
			t.Fatal(err)
		}
	}
	return sub
}

// sendLocally writes a round the user sent from the local page, as the kit
// writes it: the note, then the round document r-<n>.
func sendLocally(t *testing.T, sub Subject, n int, note string) {
	t.Helper()
	if err := PutDoc(sub, "notes", note, map[string]interface{}{"label": "Scope", "anchor": "Scope", "text": "Narrow it", "kind": "comment", "status": "submitted", "round": n}); err != nil {
		t.Fatal(err)
	}
	if err := PutDoc(sub, "rounds", "r-"+itoa(n), map[string]interface{}{"round": n, "ids": []string{note}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally}); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestMovedReview_OpenSeedsTheRecordedRounds(t *testing.T) {
	sub := claudeReview(t, true, true, true)
	d, err := ReadDoc(sub, "rounds", "r-1")
	if err != nil || d == nil {
		t.Fatalf("bts review open seeds the recorded round 1 on the local page: %v %v", d, err)
	}
	if n, ok := d["round"].(float64); !ok || n != 1 || d["status"] != "processed" || d["submitted"] != sentOnClaude || strings.Join(strs(d, "ids"), ",") != "n-a" {
		t.Fatalf("the seeded round 1 is the recorded one, processed: %v", d)
	}
	// The kit numbers the next send after it, and the exported note finds
	// its round, so it is not stranded.
	sendLocally(t, sub, 2, "n-b")
	got, err := Import(sub, "", 0)
	if err != nil || len(got) != 1 || got[0].Round != 2 || got[0].Items[0].Note != "n-b" {
		t.Fatalf("the local round 2 imports once: %+v %v", got, err)
	}
	// Again, only round 2 comes back, still open as Import has always
	// returned a round taken and not done; round 1 stays done.
	if again, err := Import(sub, "", 0); err != nil || len(again) != 1 || again[0].Round != 2 {
		t.Fatalf("a second import takes no new round: %+v %v", again, err)
	}
	if left, _ := SubmittedRounds(sub); len(left) != 0 {
		t.Fatalf("bts review wait has nothing left to return on: %v", left)
	}
	if r1, _ := LoadRound(sub, 1); r1 == nil || len(r1.Items) != 1 || r1.Items[0].Note != "n-a" || r1.Submitted != sentOnClaude {
		t.Fatalf("the claude.ai round's record is intact: %+v", r1)
	}
}

func TestMovedReview_AlreadyMovedPageIsRenumbered(t *testing.T) {
	sub := claudeReview(t, true, false, false)
	// A page moved before this fix: attached with nothing seeded, and its
	// first round numbered 1.
	if _, err := Attach(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	s, _ := Load(sub)
	s.Surface = SurfaceLocal
	if err := Save(sub, s); err != nil {
		t.Fatal(err)
	}
	sendLocally(t, sub, 1, "n-b")
	if p, _ := PendingRounds(sub); len(p) != 1 || p[0].Round != 1 {
		t.Fatalf("status lists the unrecorded round: %+v", p)
	}
	got, err := Import(sub, "", 0)
	if err != nil || len(got) != 1 || got[0].Round != 2 || got[0].Items[0].Note != "n-b" {
		t.Fatalf("the page's round 1 imports as round 2: %+v %v", got, err)
	}
	if n, _ := ReadDoc(sub, "notes", "n-b"); n == nil || n["round"] != float64(2) {
		t.Fatalf("its note moves to round 2: %v", n)
	}
	if d, _ := ReadDoc(sub, "rounds", "r-2"); d == nil || d["round"] != float64(2) || d["submitted"] != sentLocally || d["status"] != "picked" {
		t.Fatalf("the page's round document moves to r-2 and is taken: %v", d)
	}
	if d, _ := ReadDoc(sub, "rounds", "r-1"); d == nil || d["submitted"] != sentOnClaude || d["status"] != "processed" {
		t.Fatalf("r-1 is the recorded claude.ai round again: %v", d)
	}
	r1, _ := LoadRound(sub, 1)
	if r1 == nil || len(r1.Items) != 1 || r1.Items[0].Note != "n-a" || r1.Submitted != sentOnClaude {
		t.Fatalf("the claude.ai round's record is intact: %+v", r1)
	}
	if p, _ := PendingRounds(sub); len(p) != 0 {
		t.Fatalf("nothing is pending after the import: %+v", p)
	}
}

func TestImport_RefusesAnotherSendUnderARecordedNumber(t *testing.T) {
	for _, done := range []bool{true, false} {
		sub := claudeReview(t, done, false, false)
		dir := t.TempDir()
		export(t, dir, map[string]map[string]interface{}{
			"claude-r1b": {"round": 1, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally},
		}, map[string]map[string]interface{}{"n-c": {"label": "Other", "text": "x", "kind": "comment", "status": "submitted", "round": 1}})
		for _, only := range []int{0, 1} {
			if _, err := Import(sub, dir, only); err == nil || !strings.Contains(err.Error(), "would overwrite that record") {
				t.Errorf("done=%v only=%d: a different send under round 1 must be refused: %v", done, only, err)
			}
		}
		if r1, _ := LoadRound(sub, 1); r1 == nil || len(r1.Items) != 1 || r1.Items[0].Note != "n-a" || r1.Submitted != sentOnClaude {
			t.Errorf("done=%v: the record is unchanged: %+v", done, r1)
		}
	}
}

// An open record (imported, not done) whose notes were not exported to the
// local page is seeded as picked; a later import still works and keeps it.
func TestMovedReview_OpenRecordWithoutItsNotes(t *testing.T) {
	sub := claudeReview(t, false, false, true)
	if d, _ := ReadDoc(sub, "rounds", "r-1"); d == nil || d["status"] != "picked" {
		t.Fatalf("an open record is seeded as picked: %v", d)
	}
	// The session answers the note: on a local page the reply lands on a
	// note document the page did not have, which holds only the reply.
	if _, err := ReplyNote(sub, "n-a", Answered, "Done: it names the reader."); err != nil {
		t.Fatal(err)
	}
	sendLocally(t, sub, 2, "n-b")
	got, err := Import(sub, "", 0)
	if err != nil {
		t.Fatalf("a round seeded without its notes does not block the import: %v", err)
	}
	if len(got) == 0 || got[len(got)-1].Round != 2 {
		t.Fatalf("round 2 imports: %+v", got)
	}
	r1, _ := LoadRound(sub, 1)
	if r1 == nil || len(r1.Items) != 1 {
		t.Fatalf("the open record keeps its items: %+v", r1)
	}
	if it := r1.Items[0]; it.Note != "n-a" || it.Text != "Say who reads it" || it.Anchor != "Purpose" || it.Kind != "comment" {
		t.Fatalf("the item keeps what the user wrote, not the reply-only document: %+v", it)
	}
}

// A refused import writes no record, whichever round the export lists
// first.
func TestImport_RefusalWritesNothing(t *testing.T) {
	sub := claudeReview(t, true, false, false)
	dir := t.TempDir()
	export(t, dir, map[string]map[string]interface{}{
		"a-r3": {"round": 3, "ids": []string{"n-e"}, "count": 1, "status": "submitted", "kind": "review", "submitted": "2026-12-10T12:00:00.000Z"},
		"z-r1": {"round": 1, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally},
	}, map[string]map[string]interface{}{
		"n-c": {"label": "Other", "text": "x", "kind": "comment", "status": "submitted", "round": 1},
		"n-e": {"label": "Third", "text": "y", "kind": "comment", "status": "submitted", "round": 3},
	})
	if _, err := Import(sub, dir, 0); err == nil {
		t.Fatal("the collision on round 1 must be refused")
	}
	if r3, _ := LoadRound(sub, 3); r3 != nil {
		t.Fatalf("no round is recorded before the refusal: %+v", r3)
	}
}

// The refusal names a way on that fits where the round came from.
func TestImport_RefusalSaysWhatToDo(t *testing.T) {
	t.Run("claude.ai page", func(t *testing.T) {
		sub := claudeReview(t, true, false, false)
		dir := t.TempDir()
		export(t, dir, map[string]map[string]interface{}{
			"x": {"round": 1, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally},
		}, map[string]map[string]interface{}{"n-c": {"label": "Other", "text": "x", "kind": "comment", "status": "submitted", "round": 1}})
		if _, err := Import(sub, dir, 0); err == nil || !strings.Contains(err.Error(), "bts review open") {
			t.Errorf("a claude.ai page that numbers afresh moves to a local page: %v", err)
		}
	})
	t.Run("export into a local page", func(t *testing.T) {
		sub := claudeReview(t, true, false, true)
		dir := t.TempDir()
		export(t, dir, map[string]map[string]interface{}{
			"x": {"round": 1, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally},
		}, map[string]map[string]interface{}{"n-c": {"label": "Other", "text": "x", "kind": "comment", "status": "submitted", "round": 1}})
		if _, err := Import(sub, dir, 0); err == nil || !strings.Contains(err.Error(), "notes") || strings.Contains(err.Error(), "with no --dir") {
			t.Errorf("an export from another page is brought in as notes: %v", err)
		}
	})
	t.Run("page document not sent from the page", func(t *testing.T) {
		sub := claudeReview(t, true, false, true)
		if err := PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "ids": []string{"n-c"}, "status": "picked", "kind": "review", "submitted": sentLocally}); err != nil {
			t.Fatal(err)
		}
		if _, err := Import(sub, "", 0); err == nil || !strings.Contains(err.Error(), "r-1.json") {
			t.Errorf("a document the user did not send is named for removal: %v", err)
		}
	})
}

// A round moves above every number the page knows, its notes' too, and a
// second sync changes nothing.
func TestSyncPage_MovesAboveNoteRoundsAndIsIdempotent(t *testing.T) {
	sub := claudeReview(t, true, false, false)
	if _, err := Attach(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	// A note exported from a claude.ai round 5 that bts never recorded.
	if err := PutDoc(sub, "notes", "n-x", map[string]interface{}{"label": "Old", "text": "z", "kind": "comment", "status": "submitted", "round": 5}); err != nil {
		t.Fatal(err)
	}
	sendLocally(t, sub, 1, "n-b")
	moved, err := SyncPage(sub)
	if err != nil || moved[1] != 6 {
		t.Fatalf("round 1 moves above the note's round 5: %v %v", moved, err)
	}
	stamp := DataStamp(sub)
	again, err := SyncPage(sub)
	if err != nil || len(again) != 0 || DataStamp(sub) != stamp {
		t.Fatalf("a second sync changes nothing: %v %v", again, err)
	}
}

// A move a crash left half done (the copy written, the note and the old
// document not yet) is finished, not made a second time.
func TestSyncPage_FinishesAHalfDoneMove(t *testing.T) {
	sub := claudeReview(t, true, false, true)
	sendLocally(t, sub, 1, "n-b")
	if err := PutDoc(sub, "rounds", "r-2", map[string]interface{}{"round": 2, "ids": []string{"n-b"}, "count": 1, "status": "submitted", "kind": "review", "submitted": sentLocally}); err != nil {
		t.Fatal(err)
	}
	moved, err := SyncPage(sub)
	if err != nil || moved[1] != 2 {
		t.Fatalf("round 1 is finished moving to its copy at 2: %v %v", moved, err)
	}
	if d, _ := ReadDoc(sub, "rounds", "r-3"); d != nil {
		t.Fatalf("no second copy: %v", d)
	}
	if n, _ := ReadDoc(sub, "notes", "n-b"); n == nil || n["round"] != float64(2) {
		t.Fatalf("the note follows to round 2: %v", n)
	}
	if d, _ := ReadDoc(sub, "rounds", "r-1"); d == nil || d["submitted"] != sentOnClaude {
		t.Fatalf("r-1 is the recorded round again: %v", d)
	}
}

// A record bts cannot read stops the move to a local page before the
// review's state names the page.
func TestAttachLocal_LeavesTheStateWhenTheRoundsCannotBeRead(t *testing.T) {
	sub := claudeReview(t, true, false, false)
	write(t, RoundPath(sub, 1), "not json")
	_, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent")
	if err == nil || !strings.Contains(err.Error(), "recorded rounds") {
		t.Fatalf("the error says what it was doing: %v", err)
	}
	if s, _ := Load(sub); s == nil || s.Surface == SurfaceLocal || !strings.HasPrefix(s.URL, "https://claude.ai/") {
		t.Fatalf("the review stays on its claude.ai page: %+v", s)
	}
}

// A record with no submitted time cannot tell sends apart, and counts as
// the round on the page.
func TestPendingRounds_UnknownRecordedTimeCountsAsTheSameSend(t *testing.T) {
	sub := claudeReview(t, true, false, true)
	r1, _ := LoadRound(sub, 1)
	r1.Submitted = ""
	if err := SaveRound(sub, r1); err != nil {
		t.Fatal(err)
	}
	if err := PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "ids": []string{"n-a"}, "status": "submitted", "submitted": sentOnClaude}); err != nil {
		t.Fatal(err)
	}
	if p, _ := PendingRounds(sub); len(p) != 0 {
		t.Fatalf("a round recorded without a time is taken: %+v", p)
	}
}

// An import from an export (--dir) after the move records the round and
// leaves a whole round document on the local page, not a partial one under
// the export's id.
func TestMovedReview_DirImportLeavesAWholeRoundDocument(t *testing.T) {
	sub := claudeReview(t, true, true, true)
	dir := t.TempDir()
	export(t, dir, map[string]map[string]interface{}{
		"claude-r3": {"round": 3, "ids": []string{"n-d"}, "count": 1, "status": "submitted", "kind": "review", "submitted": "2026-12-10T12:00:00.000Z"},
	}, map[string]map[string]interface{}{"n-d": {"label": "Late", "text": "sent on claude.ai", "kind": "comment", "status": "submitted", "round": 3}})
	if got, err := Import(sub, dir, 0); err != nil || len(got) != 1 || got[0].Round != 3 {
		t.Fatalf("the claude.ai round 3 imports: %+v %v", got, err)
	}
	if d, _ := ReadDoc(sub, "rounds", "claude-r3"); d != nil {
		t.Errorf("no partial document under the export's id: %v", d)
	}
	if d, _ := ReadDoc(sub, "rounds", "r-3"); d == nil || d["round"] != float64(3) || d["status"] != "picked" {
		t.Errorf("the local page holds round 3 whole: %v", d)
	}
	if _, err := os.Stat(filepath.Join(DataPath(sub), "rounds", "r-3.json")); err != nil {
		t.Errorf("r-3 is written: %v", err)
	}
}
