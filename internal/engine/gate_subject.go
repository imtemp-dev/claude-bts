package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// GateSubject is what a completion gate judges if its marker is decided
// now: the document an override of it must name, and the revision the
// override must be pinned to.
//
// The stop hook takes the subject of every gate it checks from here
// (SubjectOf, so the gate registry is the one place that says which
// subject a gate judges), and every report of an override
// (RecipeOverrides, so status, doctor, stats, the feature store,
// `override list`, the next-step hint and `override revoke`) asks
// OverrideJudge.Verdict, which reads the same subject.  Before, each
// compared a grant with its own reference: the hook with the revision the
// verify round recorded, the reports with the named document as it is,
// revoke with nothing.  A grant on text the round read was applied by the
// hook and reported stale, a grant on the edited text the other way round
// (issue #182); a falsifier_assigned grant on draft.md was reported in
// force while the gate read final.md (#179); and revoke said a gate was
// enforced again when no gate would have applied the grant (#181).
//
// The subject does not depend on the recipe's type: the stop hook picks a
// handler by the marker's text (issue #180).  Nor does it say whether the
// gate is reached: an earlier gate may block first.
type GateSubject struct {
	// Doc is the document's basename, state.CodeDoc for a gate about the
	// code, or "" for a verify round a legacy log recorded with no
	// document, which a grant naming any document matches.
	Doc string
	// Rev is the revision a pinned grant must carry to apply.  "" when it
	// cannot be known, so that no pinned grant applies.
	Rev string
	// None is set when no grant can apply: the gate has nothing to judge
	// yet (no verify round is recorded, or the code has no fingerprint),
	// or Changed.
	None bool
	// Changed is set, with None, when the round's document is no longer
	// the text the round read: DONE would certify text no grant was
	// weighed on (issue #193).
	Changed bool
	// Missing is set, with Changed, when the round's document is gone: it
	// is put back or written again, not edited (issue #199).
	Missing bool
	// Path is where a verify round read its document, from the project
	// root (the round's recorded path, else the recipe's directory); ""
	// for other subjects.  Restoring the round's text writes here.
	Path string
	// Why says why, when None.
	Why string
}

// SpecFile is the spec document a completion gate reads for what the spec
// declares: final.md once it exists, else draft.md.
func SpecFile(root, recipeID string) string {
	dir := state.RecipeDir(root, recipeID)
	path := filepath.Join(dir, "final.md")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(dir, "draft.md")
	}
	return path
}

// SpecRound is the verify round the spec completion gates judge: the last
// round of draft.md, else the last round recorded for any document (a log
// that names no document is draft.md's).  nil when none is recorded.  A
// log that cannot be read to its end is judged on the rounds read; the
// error is returned only when there are none.
func SpecRound(root, recipeID string) (*state.VerifyLogEntry, error) {
	entries, err := state.ReadVerifyLog(root, recipeID)
	if len(entries) == 0 {
		return nil, err
	}
	if scoped := state.VerifyEntriesForDoc(entries, "draft.md"); len(scoped) > 0 {
		e := scoped[len(scoped)-1]
		return &e, nil
	}
	e := entries[len(entries)-1]
	return &e, nil
}

// RoundSubject is the subject of a gate that judges verify round e: its
// document, at the revision it recorded, or, when it recorded none, at the
// document's revision now.  Without that fallback,
// revision_recorded_before_final, the gate that fires precisely when a
// round recorded no revision, could never be overridden: grant refuses an
// unpinned override, and a pinned one cannot match an empty revision.
//
// The fallback reads the document in the recipe's directory, where grant
// pins it, even when the round recorded a path: `bts recipe log` records
// the path its --doc resolved to and no revision when nothing was there.
//
// A grant applies only while the document is still the text the round
// read, since that is the text DONE certifies (decision D1 (C) of the
// override liveness plan).  Matching the round's revision alone let a
// grant on a delta round's text pass DONE on text reverted to an earlier
// full pass, or edited after a round when no full pass was recorded, which
// rule 3 does not see: it compares the file with the last full pass (issue
// #193).  The document is read where the round read it.  One that is gone
// is not the text the round read either, as rule 3 now counts it (issue
// #199); a file that exists and cannot be read is judged on the round as
// recorded, as rule 3 does.
func RoundSubject(root, recipeID string, e *state.VerifyLogEntry) GateSubject {
	if e == nil {
		return GateSubject{None: true, Why: "no verify round is recorded, so the gate has nothing to judge yet"}
	}
	s := GateSubject{Doc: e.Doc, Rev: e.DocHash}
	if s.Doc == "" {
		return s
	}
	if s.Rev == "" {
		if h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, recipeID), s.Doc)); err == nil && ok {
			s.Rev = h
		}
		return s
	}
	path := filepath.Join(state.RecipeDir(root, recipeID), s.Doc)
	if e.DocPath != "" {
		path = filepath.Join(root, e.DocPath)
	}
	if rel, err := filepath.Rel(root, path); err == nil {
		s.Path = filepath.ToSlash(rel)
	}
	h, ok, err := state.VerifiedDocHash(path)
	switch {
	case err == nil && !ok:
		s.None, s.Changed, s.Missing = true, true, true
		s.Why = s.Doc + " is missing from " + s.Path + ", where the verify round the gate judges read it, and an override applies only to the text that round read"
	case err == nil && h != s.Rev:
		s.None, s.Changed = true, true
		s.Why = s.Doc + " changed since the verify round the gate judges read it, and an override applies only to the text that round read"
	}
	return s
}

// verifiedDocSubject is doc as rule 3 counts it verified: the revision its
// last full pass recorded, or what a clean delta chain absorbed since
// (state.VerifiedRevision), and where that pass read it.  It is what
// RestoreCommand puts back when the document is gone (issue #199).
func verifiedDocSubject(root, recipeID, doc string) GateSubject {
	entries, _ := state.ReadVerifyLog(root, recipeID)
	return GateSubject{Doc: doc, Rev: state.VerifiedRevision(root, recipeID, entries, doc), Path: state.VerifiedDocPath(root, recipeID, doc)}
}

// RestoreMissingDocs says how to put back each verified document of docs
// that is gone (issue #199): the text its rounds verified, from the local
// verify snapshot when that holds it (RestoreCommand), else from git if
// it is tracked, or a new document and a full round on it.  Each sentence
// starts with a space; "" when none of docs is missing.
func RestoreMissingDocs(root, recipeID string, docs []string) string {
	var b strings.Builder
	for _, d := range state.MissingVerifiedDocs(root, recipeID, docs) {
		s := verifiedDocSubject(root, recipeID, d)
		if cmd := RestoreCommand(root, recipeID, s); cmd != "" {
			fmt.Fprintf(&b, " Put %s back as its rounds verified it, from the project root: `%s`.", d, cmd)
			continue
		}
		fmt.Fprintf(&b, " Put %s back as its rounds verified it (from git if it is tracked, from the project root: `git checkout HEAD -- %s && %s`, "+
			"which records the restore once rule 3 finds the verified text back), or write it again and run a full verify round on it.",
			d, shellWord(s.Path), RestoreRecord(recipeID, d))
	}
	return b.String()
}

// CodeSubject is the subject of a gate about the code: its fingerprint.
func CodeSubject(root, recipeID string) GateSubject {
	h, err := state.RecipeImplHash(root, recipeID)
	if err != nil || h == "" {
		return GateSubject{Doc: state.CodeDoc, None: true,
			Why: "the recipe's code has no fingerprint (its tasks name no file, or it is outside a git repository), so the gate reads no override"}
	}
	return GateSubject{Doc: state.CodeDoc, Rev: h}
}

// SpecFileSubject is the subject of a gate about what the spec declares
// (falsifier_assigned, deferred_minors_declared: GateReadsSpecFile): the
// spec file as it is now.
func SpecFileSubject(root, recipeID string) GateSubject {
	path := SpecFile(root, recipeID)
	s := GateSubject{Doc: filepath.Base(path)}
	if h, ok, err := state.FileContentHash(path); err == nil && ok {
		s.Rev = h
	}
	return s
}

// SubjectOf is the subject of gate for the recipe now.
func SubjectOf(root, recipeID, gate string) GateSubject {
	return NewOverrideJudge(root, recipeID).Subject(gate)
}

// OverrideJudge answers, for one recipe, what each gate judges and whether
// it applies a grant, taking each subject once: the code's fingerprint can
// be a walk of the whole tree.  It holds what it read, so it is for one
// report, not for keeping.
type OverrideJudge struct {
	root, recipeID string
	round          *GateSubject
	code           *GateSubject
	spec           *GateSubject
	review         *GateSubject
}

// FinalReviewSubject is the subject of a gate about a build recipe's
// review of final.md (GateReadsFinalReview): the text final.md's last
// review round read, judged as RoundSubject judges a round (issue #209).
func FinalReviewSubject(root, recipeID string) GateSubject {
	e, err := FinalReviewRound(root, recipeID)
	s := RoundSubject(root, recipeID, e)
	if e == nil {
		s.Why = "no review of final.md is recorded, so the gate has nothing to judge yet"
		if err != nil {
			s.Why = "the verify log cannot be read (" + err.Error() + ")"
		}
	}
	return s
}

// FinalReviewRound is final.md's last review round, nil when none is
// recorded.  A log whose rounds name no document returns its last round
// from state.LastVerifyEntryForDoc, which is not a review of final.md.
func FinalReviewRound(root, recipeID string) (*state.VerifyLogEntry, error) {
	e, err := state.LastVerifyEntryForDoc(root, recipeID, "final.md")
	if e != nil && !strings.EqualFold(e.Doc, "final.md") {
		e = nil
	}
	return e, err
}

// NewOverrideJudge returns an OverrideJudge for the recipe.
func NewOverrideJudge(root, recipeID string) *OverrideJudge {
	return &OverrideJudge{root: root, recipeID: recipeID}
}

// Subject is the subject of gate for the recipe now (SubjectOf).
func (c *OverrideJudge) Subject(gate string) GateSubject {
	switch {
	case GatePinsCode(gate):
		if c.code == nil {
			s := CodeSubject(c.root, c.recipeID)
			c.code = &s
		}
		return *c.code
	case GateReadsSpecFile(gate):
		if c.spec == nil {
			s := SpecFileSubject(c.root, c.recipeID)
			c.spec = &s
		}
		return *c.spec
	case GateReadsFinalReview(gate):
		if c.review == nil {
			s := FinalReviewSubject(c.root, c.recipeID)
			c.review = &s
		}
		return *c.review
	}
	if c.round == nil {
		e, err := SpecRound(c.root, c.recipeID)
		s := RoundSubject(c.root, c.recipeID, e)
		if e == nil && err != nil {
			s.Why = "the verify log cannot be read (" + err.Error() + ")"
		}
		c.round = &s
	}
	return *c.round
}

// Verdict says whether a gate judging what it judges now applies the grant
// at records[i], and, when it does not, why.  The answer is the stop
// hook's: state.ActiveOverride's fold over the whole ledger (later records
// win, a revocation clears), at the gate's subject, choosing this record.
//
// revivable is set for a grant that does not apply only because the
// round's document is no longer the text the round read, and that applies
// again once that text is back.  It is data, not a clause of why, so each
// reader says what it means for it: the reports that the grant applies
// again, revoke that the revocation ends that (issue #200's review).
func (c *OverrideJudge) Verdict(records []state.OverrideRecord, i int) (applies bool, why string, revivable bool) {
	rec := records[i]
	s := c.Subject(rec.Gate)
	if s.None && !s.Changed {
		return false, s.Why, false
	}
	// While the round's document is changed, the grant is judged at the
	// text the round read: one pinned elsewhere would not apply with that
	// text back either, so its own mismatch is its reason, and the change
	// is the reason only for the grant the round's text would revive
	// (issue #200).
	st := state.ActiveOverride(records, rec.Gate, s.Doc, s.Rev)
	switch {
	case st.Active && st.Index == i && s.Changed:
		// After a delta round on edited text, that text back leaves rule
		// 3 blocking DONE, so it revives nothing: the way on is a full
		// round, as OverridePinFor says.
		if !RoundTextRestorable(c.root, c.recipeID, s) {
			return false, s.Why + "; putting that text back leaves rule 3 blocking DONE, so the way on is a full verify round on the current text", false
		}
		return false, s.Why, true
	case st.Active && st.Index == i:
		return true, "", false
	case rec.Doc != "" && s.Doc != "" && rec.Doc != s.Doc:
		return false, "granted on " + rec.Doc + ", while the gate reads " + s.Doc, false
	case rec.DocHash == "" && s.Doc == state.CodeDoc:
		return false, "it carries no code fingerprint, and a gate about the code applies only a grant pinned to the code as it is", false
	case rec.DocHash != "" && rec.DocHash != s.Rev:
		if rec.Doc == state.CodeDoc {
			return false, "granted on the code as it was, and the code has changed since", false
		}
		doc := rec.Doc
		if doc == "" {
			doc = "the document"
		}
		return false, "granted on a revision of " + doc + " other than the one the gate judges", false
	}
	return false, "a later record of the gate takes its place", false
}
