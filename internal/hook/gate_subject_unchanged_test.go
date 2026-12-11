package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// The stop hook takes the round it judges from engine.SpecRound and the
// subject of each gate from engine.SubjectOf, so the reports can ask the
// same question (issue #182).  The move must not change what the hook
// decides.  oldRoundArgs, oldFalsifierArgs and oldCodeArgs are the hook's
// call-site arguments before the move, copied from it, and
// oldCodeGateSites and oldSpecFileGateSites the gates each kind of site
// judged; each scenario requires SubjectOf to equal them for every gate,
// but for the changes made since: no grant applies to a round whose
// document is no longer the text the round read (issue #193), and
// deferred_minors_declared judges the spec file it reads, as
// falsifier_assigned does (specFileGatesSince, issue #195).  A gate that
// took no override at the move has no "before" to equal
// (gatesOverridableSince).

// specFileGatesSince are the gates moved to the spec file as their
// subject after the move.
var specFileGatesSince = map[string]bool{"deferred_minors_declared": true}

// gatesOverridableSince are the gates that took an override only after
// the move, each with its own subject, tested where it was added:
// build_review_clean judges final.md's last review round (issue #209).
var gatesOverridableSince = map[string]bool{"build_review_clean": true}

// oldCodeGateSites are the gates the hook judged by the code's fingerprint
// before the move: the ones it passed to implementGate.
var oldCodeGateSites = map[string]bool{
	"falsifiers_green": true, "falsifiers_able_to_fail": true, "interrogate_clean": true,
	"app_proven": true, "review_before_done": true, "sync_after_test": true,
}

// oldSpecFileGateSites are the gates the hook judged by the spec file as
// it is: the one site that passed engine.SpecFileSubject.
var oldSpecFileGateSites = map[string]bool{"falsifier_assigned": true}

// oldRoundArgs is what handleSpecDone and overrideAllows passed for a
// gate about the verify round: the last line of the log, replaced by
// draft.md's last round when it has one, its document, and its doc_hash or
// else the document's hash now.
func oldRoundArgs(t *testing.T, root, id string) (entry *state.VerifyLogEntry, doc, hash string) {
	t.Helper()
	last, err := readLastVerifyEntry(filepath.Join(state.RecipeDir(root, id), "verify-log.jsonl"))
	if err != nil {
		return nil, "", ""
	}
	if e, derr := state.LastVerifyEntryForDoc(root, id, "draft.md"); derr == nil && e != nil {
		last = e
	}
	doc, hash = last.Doc, last.DocHash
	if hash == "" && doc != "" {
		if h, ok, herr := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), doc)); herr == nil && ok {
			hash = h
		}
	}
	return last, doc, hash
}

// oldFalsifierArgs is what the falsifier_assigned site passed: final.md
// when it exists, else draft.md, hashed as it is.
func oldFalsifierArgs(root, id string) (doc, hash string) {
	dir := state.RecipeDir(root, id)
	path := filepath.Join(dir, "final.md")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(dir, "draft.md")
	}
	doc = filepath.Base(path)
	if h, ok, err := state.FileContentHash(filepath.Join(dir, doc)); err == nil && ok {
		hash = h
	}
	return doc, hash
}

// oldCodeArgs is what implementGate passed: the code's fingerprint, or no
// lookup at all without one.
func oldCodeArgs(root, id string) (hash string, read bool) {
	h, err := state.RecipeImplHash(root, id)
	if err != nil || h == "" {
		return "", false
	}
	return h, true
}

func TestGateSubject_TheHookDecidesAsBefore(t *testing.T) {
	type round = state.VerifyLogEntry
	draftHash := "sha256:" + "d1"
	draftNow := writeAndHash(t, filepath.Join(t.TempDir(), "draft.md"), "# draft\n")
	cases := []struct {
		name  string
		log   []round // nil: no verify log
		final bool    // write final.md
	}{
		{name: "no verify log"},
		{name: "draft.md rounds, the last pinned", log: []round{
			{Iteration: 1, Doc: "draft.md", DocHash: "sha256:a"},
			{Iteration: 2, Doc: "draft.md", DocHash: draftHash, Major: 1},
		}},
		{name: "draft.md rounds, the last pinned to the text as it is", log: []round{
			{Iteration: 1, Doc: "draft.md", DocHash: "sha256:a"},
			{Iteration: 2, Doc: "draft.md", DocHash: draftNow, Major: 1},
		}},
		{name: "draft.md's last round recorded no revision", log: []round{
			{Iteration: 1, Doc: "draft.md", DocHash: "sha256:a"},
			{Iteration: 2, Doc: "draft.md"},
		}},
		{name: "draft.md's last round recorded a path that did not resolve, and no revision", log: []round{
			{Iteration: 1, Doc: "draft.md", DocPath: "specs/draft.md"},
		}},
		{name: "another document's round after draft.md's", log: []round{
			{Iteration: 1, Doc: "draft.md", DocHash: draftHash},
			{Iteration: 2, Doc: "wireframe.md", DocHash: "sha256:w"},
		}},
		{name: "only another document's rounds", log: []round{
			{Iteration: 1, Doc: "wireframe.md", DocHash: "sha256:w"},
			{Iteration: 2, Doc: "wireframe.md"},
		}},
		{name: "a legacy log that names no document", log: []round{
			{Iteration: 1, Critical: 1},
			{Iteration: 2, DocHash: "sha256:l"},
		}},
		{name: "a legacy log, last round unpinned", log: []round{
			{Iteration: 1, DocHash: "sha256:l"},
			{Iteration: 2},
		}},
		{name: "draft.md round with final.md written", final: true, log: []round{
			{Iteration: 1, Doc: "draft.md", DocHash: draftHash},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, id := setupStopRoot(t)
			dir := state.RecipeDir(root, id)
			for name, body := range map[string]string{"draft.md": "# draft\n", "wireframe.md": "# wire\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if c.final {
				if err := os.WriteFile(filepath.Join(dir, "final.md"), []byte("# final\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if c.log != nil {
				writeVerifyLog(t, root, id, c.log)
			}

			oldEntry, oldDoc, oldHash := oldRoundArgs(t, root, id)
			newEntry, _ := engine.SpecRound(root, id)
			if !reflect.DeepEqual(oldEntry, newEntry) {
				t.Errorf("the round the DONE gates judge changed: was %+v, now %+v", oldEntry, newEntry)
			}
			// The change since the move: the round's document is no
			// longer the text it recorded reading, so no grant applies.
			changed := false
			if oldEntry != nil && oldEntry.DocHash != "" && oldDoc != "" {
				if h, ok, err := state.FileContentHash(filepath.Join(dir, oldDoc)); err == nil && ok && h != oldEntry.DocHash {
					changed = true
				}
			}
			fDoc, fHash := oldFalsifierArgs(root, id)
			cHash, cRead := oldCodeArgs(root, id)
			// The hook picks a handler by the marker's text, not by the
			// recipe's type (issue #180), so no subject depends on it.
			// SubjectOf reads no type today; this guards it against
			// growing a type filter.
			for _, typ := range []string{"blueprint", "debug", "design", "analyze", "build", "fix", ""} {
				if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: "verify"}); err != nil {
					t.Fatal(err)
				}
				for _, g := range engine.OverridableGates() {
					if gatesOverridableSince[g.ID] {
						continue
					}
					got := engine.SubjectOf(root, id, g.ID)
					var want engine.GateSubject
					switch {
					case oldCodeGateSites[g.ID]:
						want = engine.GateSubject{Doc: state.CodeDoc, Rev: cHash, None: !cRead}
					case oldSpecFileGateSites[g.ID] || specFileGatesSince[g.ID]:
						want = engine.GateSubject{Doc: fDoc, Rev: fHash}
					default:
						want = engine.GateSubject{Doc: oldDoc, Rev: oldHash, None: oldEntry == nil || changed, Changed: changed}
					}
					// Why and Path say what to do about a subject (Path is
					// where restoring the round's text writes, bts #29);
					// no override match reads them.
					got.Why, got.Path = "", ""
					if got != want {
						t.Errorf("%q recipe, %s: the hook matched an override with %+v, now %+v", typ, g.ID, want, got)
					}
				}
			}
		})
	}
}

// The code gates' subject in a git repository, where the code has a
// fingerprint, is that fingerprint.
func TestGateSubject_CodeGatesUseTheFingerprint(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root, id := setupStopRoot(t)
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", root, "add", "main.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	h, read := oldCodeArgs(root, id)
	if !read {
		t.Skip("no fingerprint in this environment")
	}
	if got := engine.SubjectOf(root, id, "app_proven"); got.None || got.Rev != h || got.Doc != state.CodeDoc {
		t.Errorf("a code gate is matched with the code's fingerprint %s, got %+v", h, got)
	}
}
