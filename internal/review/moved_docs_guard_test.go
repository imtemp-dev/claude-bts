package review

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #275: seeding a moved review's notes and proposals leaves an
// ordinary local page alone, and fills a moved page the way the record
// says.

// pageSnapshot is every page document's content and modification time.
func pageSnapshot(t *testing.T, sub Subject) string {
	t.Helper()
	var lines []string
	for _, c := range Collections {
		dir := filepath.Join(DataPath(sub), c)
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			raw, _ := os.ReadFile(p)
			fi, _ := os.Stat(p)
			lines = append(lines, fmt.Sprintf("%s/%s %d %s", c, e.Name(), fi.ModTime().UnixNano(), raw))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func syncChangesNothing(t *testing.T, sub Subject, when string) {
	t.Helper()
	before := pageSnapshot(t, sub)
	if _, err := SyncPage(sub); err != nil {
		t.Fatal(err)
	}
	if after := pageSnapshot(t, sub); after != before {
		t.Errorf("%s: SyncPage changed an ordinary page:\n--- before\n%s\n--- after\n%s", when, before, after)
	}
}

// A page never moved, through a review, a proposal accepted on the page,
// its apply round and a confirmation: SyncPage changes nothing at any step.
func TestSyncPage_LeavesAnOrdinaryPageAlone(t *testing.T) {
	root := fixture(t)
	sub := RecipeSubject(root, rid)
	if _, err := PageBrief(sub, "intent"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sub.Work, "page.html"), `<html><body>page</body></html>`)
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	at := "2026-12-11T08:00:00.000Z"
	sent := func(id, label, text string) {
		if err := PutDoc(sub, "notes", id, map[string]interface{}{"label": label, "anchor": label, "excerpt": "ex", "text": text, "kind": "note", "status": "submitted", "round": 1, "page": "P", "created": at, "updated": at, "submitted": at}); err != nil {
			t.Fatal(err)
		}
	}
	sent("n-1", "Purpose", "who reads it?")
	sent("n-2", "Scope", "narrow it")
	_ = PutDoc(sub, "notes", "n-d", map[string]interface{}{"label": "Purpose", "anchor": "Purpose", "text": "a draft", "kind": "note", "status": "draft", "round": nil, "page": "P", "created": at, "updated": at})
	_ = PutDoc(sub, "rounds", "r-1", map[string]interface{}{"round": 1, "count": 2, "ids": []string{"n-1", "n-2"}, "submitted": at, "status": "submitted", "page": "P", "kind": "review", "unattended": false})
	syncChangesNothing(t, sub, "sent, not imported")
	if got, err := Import(sub, "", 0); err != nil || len(got) != 1 {
		t.Fatalf("import: %v %v", got, err)
	}
	syncChangesNothing(t, sub, "picked")
	if err := Dispose(sub, 1, "n-1", Answered, "explained"); err != nil {
		t.Fatal(err)
	}
	syncChangesNothing(t, sub, "disposed in the record, reply not yet written")
	if _, err := ReplyNote(sub, "n-1", Answered, "It names the reader."); err != nil {
		t.Fatal(err)
	}
	p, _, err := Propose(sub, 1, Proposal{Note: "n-2", Target: "scope.md", Summary: "Narrow"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplyNote(sub, "n-2", Proposed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Done(sub, 1); err != nil {
		t.Fatal(err)
	}
	syncChangesNothing(t, sub, "round 1 done")
	if err := MergeDoc(sub, "proposals", p.ID, map[string]interface{}{"status": "accepted", "decided": at}); err != nil {
		t.Fatal(err)
	}
	syncChangesNothing(t, sub, "accepted on the page")
	_ = PutDoc(sub, "rounds", "r-2", map[string]interface{}{"round": 2, "kind": "apply", "ids": []string{p.ID}, "rejected": []string{}, "count": 1, "submitted": at, "status": "submitted", "page": "P"})
	if got, err := Import(sub, "", 0); err != nil || len(got) != 1 {
		t.Fatalf("import apply: %v %v", got, err)
	}
	syncChangesNothing(t, sub, "apply round picked")
	write(t, filepath.Join(state.RecipeDir(root, rid), "scope.md"), "## Scope\n\nNarrow.\n\n### Status: DRAFT\n")
	if _, _, err := Apply(sub, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := Done(sub, 2); err != nil {
		t.Fatal(err)
	}
	syncChangesNothing(t, sub, "applied")
	_ = PutDoc(sub, "notes", "n-c", map[string]interface{}{"label": "Confirm › scope v2", "anchor": "Confirm › scope v2", "text": "", "kind": "confirm", "value": "abc", "doc": "scope", "status": "submitted", "round": 3, "page": "P", "created": at, "updated": at, "submitted": at})
	_ = PutDoc(sub, "rounds", "r-3", map[string]interface{}{"round": 3, "count": 1, "ids": []string{"n-c"}, "submitted": at, "status": "submitted", "page": "P", "kind": "confirm"})
	if got, err := Import(sub, "", 0); err != nil || len(got) != 1 {
		t.Fatalf("import confirm: %v %v", got, err)
	}
	if _, err := Done(sub, 3); err != nil {
		t.Fatal(err)
	}
	syncChangesNothing(t, sub, "confirm round done, no reply yet")
}

// A reply-only note document (a reply the session wrote to a note the page
// lacked, before #275) becomes the recorded note, the reply kept.
func TestSyncPage_ReplyOnlyDocumentGetsItsNote(t *testing.T) {
	sub := claudeReview(t, false, false, true)
	if err := PutDoc(sub, "notes", "n-a", map[string]interface{}{"status": Answered, "processed": "2026-12-11T09:00:00Z", "reply": "Done: it names the reader."}); err != nil {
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
		t.Errorf("the session's reply and status stay: %v", n)
	}
}

// A declined note of a finished round shows the recorded reason, and a
// sent note of another round is not touched.
func TestSyncPage_OutcomeCarriesItsReasonAndKeepsToItsRound(t *testing.T) {
	sub := claudeReview(t, false, true, false)
	if err := Dispose(sub, 1, "n-a", Declined, "out of scope for this item"); err != nil {
		t.Fatal(err)
	}
	r, _ := LoadRound(sub, 1)
	r.Processed = "2026-12-10T11:00:00Z"
	if err := SaveRound(sub, r); err != nil {
		t.Fatal(err)
	}
	// Another note under the same id, sent in a later round, is left alone.
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	n, _ := ReadDoc(sub, "notes", "n-a")
	if n == nil || n["status"] != Declined || n["reply"] != "out of scope for this item" {
		t.Fatalf("the declined note shows its reason: %v", n)
	}
	if err := PutDoc(sub, "notes", "n-a", map[string]interface{}{"label": "Purpose", "text": "again", "kind": "comment", "status": "submitted", "round": 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncPage(sub); err != nil {
		t.Fatal(err)
	}
	if n, _ := ReadDoc(sub, "notes", "n-a"); n["status"] != "submitted" || n["round"] != float64(2) {
		t.Errorf("a note sent in another round keeps its status: %v", n)
	}
}

// A confirmation finished on claude.ai gets no pin on the moved page; its
// document's Status line says it.
func TestSyncPage_FinishedConfirmationGetsNoPin(t *testing.T) {
	root := fixture(t)
	sub := RecipeSubject(root, rid)
	if _, err := PageBrief(sub, "intent"); err != nil {
		t.Fatal(err)
	}
	if _, err := Attach(sub, "https://claude.ai/artifact/aaaa", "intent"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	export(t, dir, map[string]map[string]interface{}{
		"r-1": {"round": 1, "ids": []string{"n-c"}, "count": 1, "status": "submitted", "kind": "confirm", "submitted": sentOnClaude},
	}, map[string]map[string]interface{}{"n-c": {"label": "Confirm › intent v1", "anchor": "Confirm › intent v1", "text": "CONFIRM intent v1 (abc)", "kind": "confirm", "value": "abc", "doc": "intent", "status": "submitted", "round": 1}})
	if _, err := Import(sub, dir, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := Done(sub, 1); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sub.Work, "page.html"), `<html><body>page</body></html>`)
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	if n, _ := ReadDoc(sub, "notes", "n-c"); n != nil {
		t.Errorf("a finished confirmation is not seeded as a sent pin: %v", n)
	}
}

// A proposal the user accepted or rejected in an apply round the session
// has not finished is seeded decided, not open again.
func TestSyncPage_PendingApplyRoundSeedsDecidedProposals(t *testing.T) {
	sub := claudeReview(t, false, false, false)
	p, _, err := Propose(sub, 1, Proposal{Note: "n-a", Target: "scope.md", Summary: "s"})
	if err != nil {
		t.Fatal(err)
	}
	p2, _, err := Propose(sub, 1, Proposal{Note: "n-a", Target: "scope.md", Summary: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Done(sub, 1); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	export(t, dir, map[string]map[string]interface{}{
		"r-2": {"round": 2, "kind": "apply", "status": "submitted", "ids": []string{p.ID}, "rejected": []string{p2.ID}, "submitted": sentOnClaude},
	}, nil)
	if _, err := Import(sub, dir, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := AttachLocal(sub, "http://127.0.0.1:1/r/p-000000/"+rid+"/", "intent"); err != nil {
		t.Fatal(err)
	}
	if d, _ := ReadDoc(sub, "proposals", p.ID); d == nil || d["status"] != PStatusAccepted {
		t.Errorf("the accepted proposal is seeded accepted: %v", d)
	}
	if d, _ := ReadDoc(sub, "proposals", p2.ID); d == nil || d["status"] != PStatusRejected {
		t.Errorf("the rejected proposal is seeded rejected: %v", d)
	}
}
