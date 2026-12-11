package review

import (
	"testing"
)

// bts #275: a review moved to a local page got its recorded rounds (#274)
// but not their proposals or note documents, so an open proposal could
// not be decided there, an exported note kept "Sent", and a reply to a
// note the page lacked showed as a note with no label.

// An open proposal recorded on the claude.ai page is on the local page
// after the move, so the user can decide it there.
func TestMovedReview_SeedsRecordedProposals(t *testing.T) {
	sub := claudeReview(t, false, false, false)
	p, _, err := Propose(sub, 1, Proposal{Note: "n-a", Target: sub.Docs[0], Kind: "edit", Summary: "Name the reader", Before: "x", After: "y"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	d, err := ReadDoc(sub, "proposals", p.ID)
	if err != nil || d == nil {
		t.Fatalf("the recorded proposal %s is on the local page: %v %v", p.ID, d, err)
	}
	if d["status"] != PStatusProposed || d["summary"] != "Name the reader" || d["target"] != sub.Docs[0] || d["note"] != "n-a" || d["round"] != float64(1) {
		t.Errorf("the proposal document is the recorded one: %v", d)
	}
}

// A note exported from a processed claude.ai round shows its outcome, not
// "Sent".
func TestMovedReview_ExportedNoteShowsItsOutcome(t *testing.T) {
	sub := claudeReview(t, false, true, false)
	if err := Dispose(sub, 1, "n-a", Answered, "named the reader"); err != nil {
		t.Fatal(err)
	}
	r, _ := LoadRound(sub, 1)
	r.Processed = "2026-12-10T11:00:00Z"
	if err := SaveRound(sub, r); err != nil {
		t.Fatal(err)
	}
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	if n, _ := ReadDoc(sub, "notes", "n-a"); n == nil || n["status"] != Answered || n["text"] != "Say who reads it" {
		t.Fatalf("the exported note shows its outcome and keeps its words: %v", n)
	}
}

// A note the page lacked, with a session reply written onto it, becomes
// the recorded note with the reply, not a note with no label.
func TestMovedReview_ReplyOnlyNoteIsTheRecordedNote(t *testing.T) {
	sub := claudeReview(t, false, false, true)
	if _, err := ReplyNote(sub, "n-a", Answered, "Done: it names the reader."); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncPage(sub); err != nil {
		t.Fatal(err)
	}
	n, _ := ReadDoc(sub, "notes", "n-a")
	if n == nil || n["label"] != "Purpose" || n["text"] != "Say who reads it" || n["round"] != float64(1) {
		t.Fatalf("the note is the recorded one: %v", n)
	}
	if n["reply"] != "Done: it names the reader." || n["status"] != Answered {
		t.Errorf("the session's reply stays: %v", n)
	}
}

// A note the page lacked entirely is written from the record, as sent.
func TestMovedReview_MissingNoteIsSeeded(t *testing.T) {
	sub := claudeReview(t, false, false, true)
	n, _ := ReadDoc(sub, "notes", "n-a")
	if n == nil || n["label"] != "Purpose" || n["status"] != "submitted" || n["round"] != float64(1) {
		t.Fatalf("the recorded note is on the page, sent in round 1: %v", n)
	}
}
