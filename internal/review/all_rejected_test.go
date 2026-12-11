package review

import (
	"path/filepath"
	"strings"
	"testing"
)

// bts #292: when the user rejects every proposal, the page sends no apply
// round (it applies nothing), so the record never learned of the
// rejections and OpenWork refused the confirmation, while the page said
// "The rejections are recorded".  An import reads the page's decisions:
// when every proposal still open in the record reads rejected there, the
// rejections are recorded.

// localWithProposals is a local page with round 1 imported and two
// proposals made from its note.
func localWithProposals(t *testing.T) (Subject, []string) {
	t.Helper()
	_, sub := localPage(t)
	at := "2026-12-11T08:00:00.000Z"
	_ = PutDoc(sub, "notes", "n-1", map[string]interface{}{"label": "Purpose", "anchor": "Purpose", "text": "narrow it", "kind": "note", "status": "submitted", "round": 1, "created": at, "updated": at, "submitted": at})
	_ = PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "count": 1, "ids": []string{"n-1"}, "submitted": at, "status": "submitted", "kind": "review"})
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range []string{"drop A", "drop B"} {
		p, _, err := Propose(sub, 1, Proposal{Note: "n-1", Target: sub.Docs[0], Summary: s})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	if _, err := Done(sub, 1); err != nil {
		t.Fatal(err)
	}
	return sub, ids
}

func decideOnPage(t *testing.T, sub Subject, id, status string) {
	t.Helper()
	if err := MergeDoc(sub, "proposals", id, map[string]interface{}{"status": status, "decided": "2026-12-11T09:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
}

func openProposals(t *testing.T, sub Subject) []string {
	t.Helper()
	open, err := OpenWork(sub, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range open {
		if strings.Contains(o, "proposal") {
			out = append(out, o)
		}
	}
	return out
}

func TestImport_RecordsRejectingEveryProposal(t *testing.T) {
	sub, ids := localWithProposals(t)
	for _, id := range ids {
		decideOnPage(t, sub, id, PStatusRejected)
	}
	if open := openProposals(t, sub); len(open) != 2 {
		t.Fatalf("before an import the record has both open: %v", open)
	}
	// The user confirms next: the confirm round's import reads the page.
	at := "2026-12-11T10:00:00.000Z"
	_ = PutDoc(sub, "notes", "n-c", map[string]interface{}{"label": "Confirm", "anchor": "Confirm", "text": "", "kind": "confirm", "value": "x", "doc": "intent", "status": "submitted", "round": 2, "created": at, "updated": at, "submitted": at})
	_ = PutDoc(sub, "rounds", "r-2", map[string]interface{}{"round": 2, "count": 1, "ids": []string{"n-c"}, "submitted": at, "status": "submitted", "kind": "confirm"})
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 0 {
		t.Fatalf("every proposal rejected on the page is recorded rejected: %v", open)
	}
	r1, _ := LoadRound(sub, 1)
	for _, p := range r1.Proposals {
		if p.Status != PStatusRejected {
			t.Errorf("%s is recorded rejected, not %s", p.ID, p.Status)
		}
	}
}

// The other order of a mix, and an open proposal the page has no document
// for: nothing is taken from the page.
func TestImport_TakesNothingUnlessEveryOpenProposalReadsRejected(t *testing.T) {
	sub, ids := localWithProposals(t)
	decideOnPage(t, sub, ids[0], PStatusRejected)
	decideOnPage(t, sub, ids[1], PStatusAccepted)
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 2 {
		t.Fatalf("rejected then accepted: nothing recorded: %v", open)
	}
	decideOnPage(t, sub, ids[1], PStatusRejected)
	if err := DeleteDoc(sub, "proposals", ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 2 {
		t.Fatalf("an open proposal with no page document: nothing recorded: %v", open)
	}
}

// A claude.ai page whose export lacks proposals: the confirmation's
// refusal says to export them.
func TestConfirmCheck_SaysToExportProposals(t *testing.T) {
	sub := claudeReview(t, false, false, false)
	if _, _, err := Propose(sub, 1, Proposal{Note: "n-a", Target: sub.Docs[0], Summary: "s"}); err != nil {
		t.Fatal(err)
	}
	s, _ := Load(sub)
	err := ConfirmCheck(sub, sub.Docs[0], s.Docs[sub.Docs[0]].Hash)
	if err == nil || !strings.Contains(err.Error(), "export its proposals collection") {
		t.Fatalf("the refusal names the export: %v", err)
	}
}

// With one proposal accepted, the page sends an apply round that records
// both; an import before it records nothing from the page.
func TestImport_LeavesAMixOfDecisionsToTheApplyRound(t *testing.T) {
	sub, ids := localWithProposals(t)
	decideOnPage(t, sub, ids[0], PStatusAccepted)
	decideOnPage(t, sub, ids[1], PStatusRejected)
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 2 {
		t.Fatalf("a mix waits for its apply round: %v", open)
	}
	// One still open on the page: nothing recorded either.
	decideOnPage(t, sub, ids[0], PStatusProposed)
	if _, err := Import(sub, "", 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 2 {
		t.Fatalf("an undecided proposal keeps both open: %v", open)
	}
}

// A claude.ai page's export carries the page's proposals too.
func TestImport_RecordsRejectionsFromAnExport(t *testing.T) {
	sub := claudeReview(t, false, false, false)
	p, _, err := Propose(sub, 1, Proposal{Note: "n-a", Target: sub.Docs[0], Summary: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Done(sub, 1); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	export(t, dir, map[string]map[string]interface{}{
		"r-2": {"round": 2, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "confirm", "submitted": "2026-12-11T10:00:00.000Z"},
	}, map[string]map[string]interface{}{"n-c": {"label": "Confirm", "text": "", "kind": "confirm", "value": "x", "doc": "intent", "status": "submitted", "round": 2}})
	write(t, filepath.Join(dir, "proposals", p.ID+".json"), `{"status": "rejected", "round": 1}`)
	if _, err := Import(sub, dir, 0); err != nil {
		t.Fatal(err)
	}
	if open := openProposals(t, sub); len(open) != 0 {
		t.Fatalf("the export's rejection is recorded: %v", open)
	}
}
