package review

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// sameSend says whether a page's round document and bts's record of a
// round with the same number are one send: their submitted times agree.
// The page writes the time once and both sides copy it, so a difference
// means another send under the same number, as when a review moves to a
// page started afresh, which numbers its rounds from 1 again (bts #222).
// An unknown time on either side cannot tell, and counts as the same.
func sameSend(page, record string) bool {
	return page == "" || record == "" || page == record
}

// SyncPage brings a local page's rounds in line with bts's records of the
// subject's rounds, under the page data's lock (bts #222):
//
//   - a round the user sent from the page under a number bts recorded for
//     another send moves to the next free number, with its notes, so it
//     imports as a round of its own;
//   - every recorded round with no document on the page gets one, processed
//     or picked as recorded, so the page numbers its next round after it,
//     and a note exported from the page it was sent on finds its round and
//     is not sent again.
//
// It returns the rounds it moved, old number to new.
func SyncPage(sub Subject) (map[int]int, error) {
	recs, err := Rounds(sub)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	byNum := map[int]*Round{}
	top := 0
	for _, r := range recs {
		byNum[r.Round] = r
		top = max(top, r.Round)
	}
	unlock, err := lockData(sub)
	if err != nil {
		return nil, err
	}
	defer unlock()
	rounds, err := ReadCollection(sub, "rounds")
	if err != nil {
		return nil, err
	}
	notes, err := ReadCollection(sub, "notes")
	if err != nil {
		return nil, err
	}
	for _, d := range rounds {
		top = max(top, num(d, "round"))
	}
	for _, n := range notes {
		top = max(top, num(n, "round"))
	}

	moved := map[int]int{}
	ids := make([]string, 0, len(rounds))
	for id := range rounds {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := num(rounds[ids[i]], "round"), num(rounds[ids[j]], "round")
		if a != b {
			return a < b
		}
		return ids[i] < ids[j]
	})
	// sendKey names a send whatever number it is under, so a move a crash
	// left half done is finished, not made twice.
	sendKey := func(d map[string]interface{}) string {
		return str(d, "submitted") + "|" + strings.Join(strs(d, "ids"), ",")
	}
	for _, id := range ids {
		d := rounds[id]
		n := num(d, "round")
		rec := byNum[n]
		if n <= 0 || rec == nil || str(d, "status") != "submitted" || sameSend(str(d, "submitted"), rec.Submitted) {
			continue
		}
		m := 0
		for oid, o := range rounds {
			if oid != id && num(o, "round") != n && len(strs(d, "ids")) > 0 && sendKey(o) == sendKey(d) {
				m = num(o, "round")
			}
		}
		if m == 0 {
			top++
			m = top
			doc := map[string]interface{}{}
			for k, v := range d {
				doc[k] = v
			}
			doc["round"] = m
			// The new document first, then its notes, then the old one
			// is replaced: no note is ever without its round on the way.
			if err := writeDoc(sub, "rounds", fmt.Sprintf("r-%d", m), doc); err != nil {
				return nil, err
			}
			rounds[fmt.Sprintf("r-%d", m)] = doc
		}
		for _, nid := range strs(d, "ids") {
			note := notes[nid]
			if note == nil || num(note, "round") != n {
				continue
			}
			note["round"] = m
			if err := writeDoc(sub, "notes", nid, note); err != nil {
				return nil, err
			}
		}
		// The recorded round takes its number back on the page.
		if id == fmt.Sprintf("r-%d", n) {
			seed := seedDoc(rec)
			if err := writeDoc(sub, "rounds", id, seed); err != nil {
				return nil, err
			}
			rounds[id] = seed
		} else {
			if err := removeDoc(sub, "rounds", id); err != nil {
				return nil, err
			}
			delete(rounds, id)
		}
		moved[n] = m
	}

	onPage := map[int]bool{}
	for _, d := range rounds {
		onPage[num(d, "round")] = true
	}
	for _, r := range recs {
		if onPage[r.Round] {
			continue
		}
		if err := writeDoc(sub, "rounds", fmt.Sprintf("r-%d", r.Round), seedDoc(r)); err != nil {
			return nil, err
		}
	}
	if err := seedNotesAndProposals(sub, recs, notes); err != nil {
		return nil, err
	}
	return moved, nil
}

// seedNotesAndProposals brings the recorded rounds' notes and proposals to
// the page (bts #275): a proposal with no document gets one, so the user
// can decide it here; a note the page lacks, or holds only a session's
// reply for, is written from the record; and a sent note of a round the
// session finished shows its outcome.  notes is the page's notes, read
// under the lock the caller holds.
func seedNotesAndProposals(sub Subject, recs []*Round, notes map[string]map[string]interface{}) error {
	proposals, err := ReadCollection(sub, "proposals")
	if err != nil {
		return err
	}
	// A proposal the user accepted or rejected in an apply round the
	// session has not finished is decided, not open again.
	decided := map[string]string{}
	for _, r := range recs {
		if r.Kind != KindApply || r.Processed != "" {
			continue
		}
		for _, id := range r.Accepted {
			decided[id] = PStatusAccepted
		}
		for _, id := range r.Rejected {
			decided[id] = PStatusRejected
		}
	}
	for _, r := range recs {
		for _, p := range r.Proposals {
			if proposals[p.ID] != nil {
				continue
			}
			if s := decided[p.ID]; s != "" && p.Status == PStatusProposed {
				p.Status = s
			}
			if err := writeDoc(sub, "proposals", p.ID, proposalDoc(p)); err != nil {
				return err
			}
		}
		for _, it := range r.Items {
			if !ValidDocID(it.Note) {
				continue
			}
			status := "submitted"
			if r.Processed != "" && it.Disposition != "" {
				status = it.Disposition // the page's status for a note is its disposition
			}
			nd := notes[it.Note]
			switch {
			case nd == nil:
				// A confirmation the session finished needs no pin: its
				// document's status line says it.
				if it.Kind == "confirm" && r.Processed != "" {
					continue
				}
				if err := writeDoc(sub, "notes", it.Note, recordedNote(r, it, status)); err != nil {
					return err
				}
			case str(nd, "label") == "" && str(nd, "text") == "":
				// Only a session's reply: the recorded note under it.
				doc := recordedNote(r, it, status)
				for k, v := range nd {
					doc[k] = v
				}
				if err := writeDoc(sub, "notes", it.Note, doc); err != nil {
					return err
				}
			case status != "submitted" && str(nd, "status") == "submitted" && num(nd, "round") == r.Round:
				nd["status"] = status
				if str(nd, "reply") == "" && it.Why != "" {
					nd["reply"] = it.Why
				}
				if err := writeDoc(sub, "notes", it.Note, nd); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// recordedNote is the page's document for a note bts recorded in round r.
// An outcome carries the recorded reason as its reply, which the page
// shows on the pin.
func recordedNote(r *Round, it Item, status string) map[string]interface{} {
	doc := map[string]interface{}{
		"label": it.Anchor, "anchor": it.Anchor, "text": it.Text, "kind": it.Kind,
		"status": status, "round": r.Round, "page": r.Page,
		"created": r.Submitted, "updated": r.Submitted, "submitted": r.Submitted,
	}
	if status != "submitted" && it.Why != "" {
		doc["reply"] = it.Why
	}
	for k, v := range map[string]string{"excerpt": it.Excerpt, "value": it.Value, "decision": it.Decision, "doc": it.Doc} {
		if v != "" {
			doc[k] = v
		}
	}
	return doc
}

// seedDoc is the page's round document for a round bts recorded.
func seedDoc(r *Round) map[string]interface{} {
	var ids []string
	if r.Kind == KindApply {
		ids = r.Accepted
	} else {
		for _, it := range r.Items {
			ids = append(ids, it.Note)
		}
	}
	if ids == nil {
		ids = []string{}
	}
	doc := map[string]interface{}{
		"round": r.Round, "kind": r.Kind, "ids": ids, "count": len(ids),
		"submitted": r.Submitted, "page": r.Page,
	}
	if len(r.Rejected) > 0 {
		doc["rejected"] = r.Rejected
	}
	if r.Processed != "" {
		doc["status"], doc["processed"] = "processed", r.Processed
	} else {
		doc["status"], doc["picked"] = "picked", r.Imported
	}
	return doc
}

// writeDoc and removeDoc change one page document for a caller that holds
// the page data's lock.
func writeDoc(sub Subject, collection, id string, doc map[string]interface{}) error {
	path, err := docPath(sub, collection, id)
	if err != nil {
		return err
	}
	return writeAtomic(path, doc)
}

func removeDoc(sub Subject, collection, id string) error {
	path, err := docPath(sub, collection, id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
