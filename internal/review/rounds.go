package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// exportDoc is one document of an ArtifactData out_dir export:
// <dir>/<collection>/<doc_id>.json.  The file holds either the document
// as the tool lists it ({"id", "data", "version"}) or its fields alone.
type exportDoc struct {
	ID   string
	Data map[string]interface{}
}

func readExport(dir, collection string) (map[string]exportDoc, error) {
	cdir := filepath.Join(dir, collection)
	entries, err := os.ReadDir(cdir)
	if os.IsNotExist(err) {
		return map[string]exportDoc{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]exportDoc{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(cdir, e.Name()))
		if err != nil {
			return nil, err
		}
		var m map[string]interface{}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%s/%s: %w", collection, e.Name(), err)
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if v, ok := m["id"].(string); ok && v != "" {
			id = v
		}
		data := m
		if d, ok := m["data"].(map[string]interface{}); ok {
			data = d
		}
		out[id] = exportDoc{ID: id, Data: data}
	}
	return out, nil
}

func str(m map[string]interface{}, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func num(m map[string]interface{}, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func strs(m map[string]interface{}, k string) []string {
	arr, _ := m[k].([]interface{})
	var out []string
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Import reads an ArtifactData export of the page's `rounds` and `notes`
// collections and records every round still waiting for the session
// (status submitted or picked), or only round `only` when it is set.  A
// round imported again keeps the dispositions and proposals already
// recorded for its notes.
func Import(sub Subject, dir string, only int) ([]*Round, error) {
	s, err := Load(sub)
	if err != nil {
		return nil, err
	}
	// A local page's data is already on disk: no export, and the rounds
	// taken are marked picked on the page as ArtifactData's update did.
	local := s.Surface == SurfaceLocal
	fromPage := local && strings.TrimSpace(dir) == ""
	if fromPage {
		dir = DataPath(sub)
		// A round sent under a number bts recorded for another send (the
		// review moved to this page) moves to a free number first, and a
		// recorded round with no document here gets one (bts #222).
		if _, err := SyncPage(sub); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("--dir is required: the ArtifactData out_dir the page's rounds, notes and proposals were exported to")
	}
	rounds, err := readExport(dir, "rounds")
	if err != nil {
		return nil, err
	}
	notes, err := readExport(dir, "notes")
	if err != nil {
		return nil, err
	}
	// Rejecting every proposal sends no apply round: the page's own
	// decisions say so (bts #292).
	pageProposals, err := readExport(dir, "proposals")
	if err != nil {
		return nil, err
	}
	if len(rounds) == 0 {
		// Read from a local page itself, no rounds means the user has
		// sent none yet; there is nothing to export (bts #61).
		if fromPage {
			return nil, nil
		}
		return nil, fmt.Errorf("no rounds in %s: export the page's rounds, notes and proposals with ArtifactData out_dir first", dir)
	}
	before, err := currentHashes(sub)
	if err != nil {
		return nil, err
	}
	takes := func(d exportDoc) (int, bool) {
		n := num(d.Data, "round")
		if n <= 0 {
			return n, false
		}
		if only > 0 {
			return n, n == only
		}
		status := str(d.Data, "status")
		return n, status == "submitted" || status == "picked"
	}
	// In round order, so two documents under one number resolve the same
	// way every time.
	order := make([]string, 0, len(rounds))
	for id := range rounds {
		order = append(order, id)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := num(rounds[order[i]].Data, "round"), num(rounds[order[j]].Data, "round")
		if a != b {
			return a < b
		}
		return order[i] < order[j]
	})
	// Another send under a recorded number would overwrite that record,
	// so it is refused before any round is written (bts #222).
	for _, id := range order {
		d := rounds[id]
		n, ok := takes(d)
		if !ok {
			continue
		}
		if prev, _ := LoadRound(sub, n); prev != nil && !sameSend(str(d.Data, "submitted"), prev.Submitted) {
			return nil, collision(sub, n, str(d.Data, "submitted"), prev.Submitted, d.ID, local, fromPage)
		}
	}
	// After the refusals above, so a refused import changes nothing.
	if err := recordPageRejections(sub, pageProposals); err != nil {
		return nil, err
	}
	var out []*Round
	for _, id := range order {
		d := rounds[id]
		n, ok := takes(d)
		if !ok {
			continue
		}
		status := str(d.Data, "status")
		prev, _ := LoadRound(sub, n)
		if prev != nil && prev.Processed != "" && only == 0 {
			continue
		}
		kind := str(d.Data, "kind")
		if kind == "" {
			kind = KindReview
		}
		r := &Round{Recipe: sub.ID, Round: n, Kind: kind, Page: str(d.Data, "page"),
			Submitted: str(d.Data, "submitted"), Imported: now(), FilesBefore: before}
		if prev != nil {
			r.FilesBefore = prev.FilesBefore
			r.Proposals = prev.Proposals
			r.Revisions = prev.Revisions
			r.Processed = prev.Processed
		}
		ids := strs(d.Data, "ids")
		switch kind {
		case KindApply:
			r.Accepted = ids
			r.Rejected = strs(d.Data, "rejected")
		default:
			var missing []string
			for _, id := range ids {
				nd, ok := notes[id]
				// A round seeded from bts's record (SyncPage) lacks the
				// notes of the page it was sent on, or holds only the
				// reply a session wrote onto one: the record keeps them.
				if !ok || num(nd.Data, "round") != n {
					if prev != nil {
						if p := findItem(prev, id); p != nil {
							r.Items = append(r.Items, *p)
							continue
						}
					}
					if !ok {
						missing = append(missing, id)
						continue
					}
				}
				it := Item{Note: id, Anchor: str(nd.Data, "anchor"), Excerpt: str(nd.Data, "excerpt"),
					Text: str(nd.Data, "text"), Kind: str(nd.Data, "kind"), Value: str(nd.Data, "value"),
					Decision: str(nd.Data, "decision"), Doc: str(nd.Data, "doc")}
				if it.Anchor == "" {
					it.Anchor = str(nd.Data, "label")
				}
				if prev != nil {
					for _, p := range prev.Items {
						if p.Note == id {
							it.Disposition, it.Proposals, it.Why = p.Disposition, p.Proposals, p.Why
						}
					}
				}
				r.Items = append(r.Items, it)
			}
			if len(missing) > 0 {
				return nil, fmt.Errorf("round %d names notes the export lacks: %s (export the notes collection too)", n, strings.Join(missing, ", "))
			}
		}
		if err := SaveRound(sub, r); err != nil {
			return nil, err
		}
		// Only the page's own document is marked; an export's id names no
		// document here (SyncPage below writes the round whole).
		if fromPage && status == "submitted" {
			if err := MergeDoc(sub, "rounds", d.ID, map[string]interface{}{"status": "picked", "picked": now()}); err != nil {
				return nil, err
			}
			// Whose turn answers it, for Attend (bts #208).
			MarkTaken(sub)
		}
		if n > s.LastRound {
			s.LastRound = n
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Round < out[j].Round })
	if len(out) > 0 {
		if err := Save(sub, s); err != nil {
			return nil, err
		}
		// Rounds taken from an export after the review moved to a local
		// page get their documents there, so the page numbers after them.
		if local && !fromPage {
			if _, err := SyncPage(sub); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// recordPageRejections records the user's rejections from the page's own
// proposal documents when every proposal still open in the record reads
// rejected there (bts #292).  The page sends an apply round only when it
// has something to apply, so rejecting every proposal sends nothing, and
// the record kept them undecided, which refused the confirmation.  With
// any proposal accepted or still open on the page, the apply round that
// follows records the decisions, and nothing is taken from the page.
func recordPageRejections(sub Subject, page map[string]exportDoc) error {
	if len(page) == 0 {
		return nil
	}
	rounds, err := Rounds(sub)
	if err != nil {
		return err
	}
	decided := map[string]bool{}
	for _, r := range rounds {
		for _, id := range append(append([]string{}, r.Accepted...), r.Rejected...) {
			decided[id] = true
		}
		for _, rev := range r.Revisions {
			for _, id := range rev.Proposals {
				decided[id] = true
			}
		}
	}
	type ref struct {
		r *Round
		i int
	}
	var open []ref
	for _, r := range rounds {
		for i, p := range r.Proposals {
			if p.Status == PStatusProposed && !decided[p.ID] {
				open = append(open, ref{r, i})
			}
		}
	}
	if len(open) == 0 {
		return nil
	}
	for _, o := range open {
		d, ok := page[o.r.Proposals[o.i].ID]
		if !ok || str(d.Data, "status") != PStatusRejected {
			return nil
		}
	}
	changed := map[*Round]bool{}
	for _, o := range open {
		o.r.Proposals[o.i].Status = PStatusRejected
		changed[o.r] = true
	}
	for r := range changed {
		if err := SaveRound(sub, r); err != nil {
			return err
		}
	}
	return nil
}

// collision is Import's refusal of round n of the page data or export,
// sent at sent, where bts recorded another send of round n at recorded.
func collision(sub Subject, n int, sent, recorded, id string, local, fromPage bool) error {
	what := fmt.Sprintf("round %d here was sent %s, but bts recorded another round %d (sent %s); importing it would overwrite that record", n, sent, n, recorded)
	switch {
	case fromPage:
		// SyncPage moves a round the user sent here; this one it left.
		return fmt.Errorf("%s.  The page's document %s is not a round the user sent from this page (its status is not submitted), so it was written by hand or by another page: remove %s and import again",
			what, id, filepath.Join(DataPath(sub), "rounds", id+".json"))
	case local:
		return fmt.Errorf("%s.  The export comes from another page, which numbered its rounds from 1 again; bts cannot take it under a recorded number.  Bring its notes to this page instead (into %s, as drafts) and let the user send them from here",
			what, filepath.Join(DataPath(sub), "notes"))
	default:
		return fmt.Errorf("%s.  The page numbers its rounds from 1 again (a new artifact); bts cannot take it under a recorded number.  Move the review to a local page (`bts review open %s`), which numbers its rounds after the recorded ones",
			what, sub.Arg())
	}
}

func findItem(r *Round, note string) *Item {
	for i := range r.Items {
		if r.Items[i].Note == note {
			return &r.Items[i]
		}
	}
	return nil
}

// Dispose records what was done with a note: answered, page or declined.
// A change request gets its disposition from Propose.
func Dispose(sub Subject, n int, note, disposition, why string) error {
	switch disposition {
	case Answered, PageOnly, Declined:
	case Proposed:
		return errors.New("a change request is disposed by `bts review propose`, which records the proposal")
	default:
		return fmt.Errorf("disposition takes answered, page or declined, got %q", disposition)
	}
	if disposition == Declined && strings.TrimSpace(why) == "" {
		return errors.New("--why is required for declined: the reason the user reads")
	}
	r, err := LoadRound(sub, n)
	if err != nil {
		return fmt.Errorf("round %d is not imported: %w", n, err)
	}
	it := findItem(r, note)
	if it == nil {
		return fmt.Errorf("round %d has no note %s", n, note)
	}
	it.Disposition, it.Why = disposition, strings.TrimSpace(why)
	return SaveRound(sub, r)
}

// writeUpload writes a page document a session's command produces.  On a
// local page it goes straight into the page data, whole when replace is
// set and merged into what is there otherwise; on a claude.ai page it is a
// file the session uploads with ArtifactData (set when replace, update
// otherwise).  It returns where the document went.
func writeUpload(sub Subject, collection, id string, doc map[string]interface{}, replace bool) (string, error) {
	if IsLocal(sub) {
		path, err := docPath(sub, collection, id)
		if err != nil {
			return "", err
		}
		if replace {
			return path, PutDoc(sub, collection, id, doc)
		}
		return path, MergeDoc(sub, collection, id, doc)
	}
	dir := filepath.Join(UploadDir(sub), collection)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".json")
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, data, 0644)
}

// Propose records a proposal made from a note and writes the page
// document for it.  It returns the proposal and the file to upload to the
// page's `proposals` collection (ArtifactData set, file_path).
func Propose(sub Subject, n int, p Proposal) (*Proposal, string, error) {
	if !contains(sub.Docs, p.Target) {
		return nil, "", fmt.Errorf("--target takes %s, got %q", strings.Join(sub.Docs, " or "), p.Target)
	}
	if strings.TrimSpace(p.Summary) == "" {
		return nil, "", errors.New("--summary is required: what changes, in a sentence the user reads")
	}
	r, err := LoadRound(sub, n)
	if err != nil {
		return nil, "", fmt.Errorf("round %d is not imported: %w", n, err)
	}
	it := findItem(r, p.Note)
	if it == nil {
		return nil, "", fmt.Errorf("round %d has no note %s", n, p.Note)
	}
	if p.Kind == "" {
		p.Kind = "edit"
	}
	if p.Anchor == "" {
		p.Anchor = it.Anchor
	}
	p.ID = fmt.Sprintf("p-%d-%d", n, len(r.Proposals)+1)
	p.Round, p.Status, p.Created = n, PStatusProposed, now()
	r.Proposals = append(r.Proposals, p)
	it.Disposition = Proposed
	it.Proposals = append(it.Proposals, p.ID)
	if err := SaveRound(sub, r); err != nil {
		return nil, "", err
	}
	path, err := writeUpload(sub, "proposals", p.ID, proposalDoc(p), true)
	return &p, path, err
}

// proposalDoc is the page's document for a proposal.
func proposalDoc(p Proposal) map[string]interface{} {
	doc := map[string]interface{}{
		"round": p.Round, "note": p.Note, "anchor": p.Anchor, "kind": p.Kind, "target": p.Target,
		"status": p.Status, "created": p.Created, "summary": p.Summary,
	}
	for k, v := range map[string]string{"before": p.Before, "after": p.After, "why": p.Why, "to_lane": p.ToLane, "to_label": p.ToLabel, "applied": p.Applied} {
		if v != "" {
			doc[k] = v
		}
	}
	return doc
}

// findProposal finds a proposal by id across the rounds.
func findProposal(rounds []*Round, id string) (*Round, int) {
	for _, r := range rounds {
		for i := range r.Proposals {
			if r.Proposals[i].ID == id {
				return r, i
			}
		}
	}
	return nil, -1
}

// Apply records an apply round once the session has edited the plan files
// for its accepted proposals: each target document gets a new version
// whose hash must differ from the last recorded one, accepted proposals
// become applied and rejected ones rejected.  It returns the revisions and
// the page documents to upload (proposals collection, ArtifactData update).
func Apply(sub Subject, n int) ([]Revision, []string, error) {
	s, err := Load(sub)
	if err != nil {
		return nil, nil, err
	}
	r, err := LoadRound(sub, n)
	if err != nil {
		return nil, nil, fmt.Errorf("round %d is not imported: %w", n, err)
	}
	if r.Kind != KindApply {
		return nil, nil, fmt.Errorf("round %d is a %s round, not an apply round", n, r.Kind)
	}
	rounds, err := Rounds(sub)
	if err != nil {
		return nil, nil, err
	}
	byTarget := map[string][]string{}
	for _, id := range r.Accepted {
		origin, i := findProposal(rounds, id)
		if origin == nil {
			return nil, nil, fmt.Errorf("accepted proposal %s is in no recorded round", id)
		}
		byTarget[origin.Proposals[i].Target] = append(byTarget[origin.Proposals[i].Target], id)
	}
	var revs []Revision
	targets := make([]string, 0, len(byTarget))
	for t := range byTarget {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	for _, t := range targets {
		h, err := sub.HashDoc(t)
		if err != nil {
			return nil, nil, err
		}
		d := s.Docs[t]
		if d == nil {
			return nil, nil, fmt.Errorf("%s has no recorded version: run `bts review page` first", t)
		}
		if h == d.Hash {
			return nil, nil, fmt.Errorf("%s is unchanged since version %d (%s): edit it for %s first",
				t, d.Version, d.Hash, strings.Join(byTarget[t], ", "))
		}
		rev := Revision{File: t, Version: d.Version + 1, From: d.Hash, To: h, Round: n, Proposals: byTarget[t], At: now()}
		d.Version, d.Hash = rev.Version, h
		d.History = append(d.History, rev)
		revs = append(revs, rev)
	}
	// The bundle the page confirms moves with its documents: one new
	// version for the round, naming every proposal it applied.
	if sub.Bundle != "" && len(revs) > 0 {
		h, err := bundleHash(sub)
		if err != nil {
			return nil, nil, err
		}
		if rev := bump(s, sub.Bundle, h, Revision{Round: n, Proposals: r.Accepted}); rev != nil {
			revs = append(revs, *rev)
		}
	}
	var uploads []string
	mark := func(id, status string) error {
		origin, i := findProposal(rounds, id)
		if origin == nil {
			return nil
		}
		origin.Proposals[i].Status = status
		upd := map[string]interface{}{"status": status}
		if status == PStatusApplied {
			origin.Proposals[i].Applied = now()
			upd["applied"] = origin.Proposals[i].Applied
			for _, rev := range revs {
				if rev.File == origin.Proposals[i].Target && rev.File != sub.Bundle {
					upd["applied_in"] = fmt.Sprintf("%s v%d (%s)", rev.File, rev.Version, rev.To)
				}
			}
		}
		if err := SaveRound(sub, origin); err != nil {
			return err
		}
		path, err := writeUpload(sub, "proposals", id, upd, false)
		if err == nil {
			uploads = append(uploads, path)
		}
		return err
	}
	for _, id := range r.Accepted {
		if err := mark(id, PStatusApplied); err != nil {
			return nil, nil, err
		}
	}
	for _, id := range r.Rejected {
		if err := mark(id, PStatusRejected); err != nil {
			return nil, nil, err
		}
	}
	// The apply round itself may have been rewritten by mark (it holds no
	// proposals, so it was not); reload before recording the revisions.
	r, err = LoadRound(sub, n)
	if err != nil {
		return nil, nil, err
	}
	r.Revisions = revs
	if r.FilesAfter, err = currentHashes(sub); err != nil {
		return nil, nil, err
	}
	if err := SaveRound(sub, r); err != nil {
		return nil, nil, err
	}
	if err := Save(sub, s); err != nil {
		return nil, nil, err
	}
	if sub.Log != nil {
		for _, rev := range revs {
			sub.Log(rev)
		}
	}
	return revs, uploads, nil
}

// Done marks a round processed: every note of a review round has a
// disposition, and an apply round with accepted proposals has its
// revisions.  It returns the page document to upload (rounds collection,
// ArtifactData update), or on a local page where it was written.
func Done(sub Subject, n int) (string, error) {
	return DoneWith(sub, n, "")
}

// DoneWith is Done with the one-line summary the page shows under the
// round.
func DoneWith(sub Subject, n int, summary string) (string, error) {
	r, err := LoadRound(sub, n)
	if err != nil {
		return "", fmt.Errorf("round %d is not imported: %w", n, err)
	}
	var open []string
	for _, it := range r.Items {
		if it.Kind != KindConfirm && it.Disposition == "" {
			open = append(open, it.Note+" ("+it.Anchor+")")
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("round %d has notes with no disposition: %s", n, strings.Join(open, ", "))
	}
	if r.Kind == KindApply && len(r.Accepted) > 0 && len(r.Revisions) == 0 {
		return "", fmt.Errorf("round %d accepted %s but recorded no revision: run `bts review apply` first", n, strings.Join(r.Accepted, ", "))
	}
	r.Processed = now()
	if r.FilesAfter == nil {
		if r.FilesAfter, err = currentHashes(sub); err != nil {
			return "", err
		}
	}
	if err := SaveRound(sub, r); err != nil {
		return "", err
	}
	upd := map[string]interface{}{"status": "processed", "processed": r.Processed}
	if s := strings.TrimSpace(summary); s != "" {
		upd["summary"] = s
	}
	return writeUpload(sub, "rounds", fmt.Sprintf("r-%d", n), upd, false)
}

// Note statuses the page shows on a pin once the session has answered it.
var noteStatuses = []string{Answered, Proposed, PageOnly, Declined, "applied"}

// ReplyNote writes the session's answer onto a note: its status (answered,
// proposed, page or declined for a review note; applied or declined for a
// confirmation) and a reply of a sentence or two in the user's language.
// On a local page it lands in the page data; on a claude.ai page it is a
// file to upload (notes collection, ArtifactData update).
func ReplyNote(sub Subject, note, status, reply string) (string, error) {
	if !contains(noteStatuses, status) {
		return "", fmt.Errorf("a note's status is %s, got %q", strings.Join(noteStatuses, ", "), status)
	}
	if !ValidDocID(note) {
		return "", fmt.Errorf("bad note id %q", note)
	}
	upd := map[string]interface{}{"status": status, "processed": now()}
	if r := strings.TrimSpace(reply); r != "" {
		upd["reply"] = r
	}
	return writeUpload(sub, "notes", note, upd, false)
}
