package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// stopWith ends a turn on root with msg as the last message.
func stopWith(t *testing.T, root, msg string) *HookOutput {
	t.Helper()
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: msg})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func phaseOf(t *testing.T, root, id string) string {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Phase
}

// Issue #199: DONE passed with the document the verify rounds read
// deleted, because rule 3 skipped a missing file.  Delete, DONE, restore
// certified nothing a round read.  DONE now blocks, names the document
// missing and says how to put it back; with it back, DONE passes.
func TestSpecDone_BlocksWhileTheVerifiedDocumentIsDeleted(t *testing.T) {
	root, id := verifiedSpecFixture(t, "# Draft\n")
	draft := filepath.Join(state.RecipeDir(root, id), "draft.md")
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}

	out := stopWith(t, root, "<bts>DONE</bts>")
	if out.Decision != "block" {
		t.Fatalf("DONE passed with draft.md deleted: %+v", out)
	}
	for _, want := range []string{
		"draft.md is missing: it was deleted after its last verification",
		"Put draft.md back as its rounds verified it",
		"`git checkout HEAD -- .bts/specs/recipes/" + id + "/draft.md`",
		"Then re-emit DONE.",
	} {
		if !strings.Contains(out.Reason, want) {
			t.Errorf("the block must say %q, got: %s", want, out.Reason)
		}
	}
	if strings.Contains(out.Reason, "changed after") || strings.Contains(out.Reason, "Re-verify the modified") {
		t.Errorf("a deleted document is missing, not modified: %s", out.Reason)
	}
	if p := phaseOf(t, root, id); p != "verify" {
		t.Fatalf("a blocked DONE leaves the recipe in verify, got %s", p)
	}

	if err := os.WriteFile(draft, []byte("# Draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "<bts>DONE</bts>"); out.Decision == "block" {
		t.Fatalf("with the verified text back, DONE passes, blocked with: %s", out.Reason)
	}
}

// With grants too: an override pinned to the round's revision applied to
// a document that was gone, as the round as recorded was the only thing
// judged.  The grant no longer carries DONE past a deleted document, and
// the block names the snapshot that puts the verified text back.
func TestSpecDone_AGrantOnTheRoundDoesNotCoverADeletedDocument(t *testing.T) {
	root, id := setupStopRoot(t)
	h := writeVerifiedSpec(t, root, id, "# Draft\n")
	draft := filepath.Join(state.RecipeDir(root, id), "draft.md")
	if err := state.SaveVerifySnapshot(root, id, draft); err != nil {
		t.Fatal(err)
	}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: []string{"audit", "simulate", "verify"},
			DocHash: h, VerificationHash: "sha256:v1", Status: "converged"},
	})
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "replicated_clean_pass", Doc: "draft.md", DocHash: h, Reason: "frozen for release",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}

	out := stopWith(t, root, "<bts>DONE</bts>")
	if out.Decision != "block" || !strings.Contains(out.Reason, "draft.md is missing") {
		t.Fatalf("a grant on the round must not carry DONE past a deleted draft.md, got %q: %s", out.Decision, out.Reason)
	}
	snap, _ := filepath.Rel(root, state.VerifySnapshotPath(root, id, "draft.md"))
	cmd := "`cp " + filepath.ToSlash(snap) + " .bts/specs/recipes/" + id + "/draft.md`"
	if !strings.Contains(out.Reason, "Put back the text the round read with "+cmd) ||
		!strings.Contains(out.Reason, "or write draft.md again, run a full verify round on it") {
		t.Errorf("the block must name the restore %s, or a new draft.md and a round, got: %s", cmd, out.Reason)
	}
	if strings.Contains(out.Reason, "discards the edits") || strings.Contains(out.Reason, "current text") {
		t.Errorf("draft.md was deleted, not edited: %s", out.Reason)
	}

	data, err := os.ReadFile(state.VerifySnapshotPath(root, id, "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(draft, data, 0644); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "<bts>DONE</bts>"); out.Decision == "block" {
		t.Fatalf("restored as the block says, DONE passes under the grant, blocked with: %s", out.Reason)
	}
}

// A turn that ends with no marker and the verified document deleted is
// told it is missing and how to put it back, not to re-verify an edit.
func TestBlindStop_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	root, id := setupStopRoot(t)
	h := writeVerifiedSpec(t, root, id, "# Draft\n")
	// The round recorded the verification.md on disk, so the blind stop
	// does not stop first on an unrecorded verification.
	v, _, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "verification.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: []string{"audit", "simulate", "verify"},
			DocHash: h, VerificationHash: v, Status: "converged"},
	})
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
		t.Fatal(err)
	}
	out := stopWith(t, root, "Done for now.")
	if out.Decision != "block" || !strings.Contains(out.Reason, "draft.md is missing") ||
		!strings.Contains(out.Reason, "Put draft.md back") {
		t.Fatalf("the blind stop must name draft.md missing and the way back, got %q: %s", out.Decision, out.Reason)
	}
}

// The session-start warning names the deleted document missing and the
// way back, as the stop hook does.
func TestDirtyDocWarning_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	root, id := verifiedSpecFixture(t, "# Draft\n")
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
		t.Fatal(err)
	}
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	got := dirtyDocWarning(root, r)
	if !strings.Contains(got, "draft.md is missing") || !strings.Contains(got, "Put draft.md back") {
		t.Fatalf("the warning must name draft.md missing and the way back, got %q", got)
	}
}

// Issue #194: DONE certifies final.md, the document /bts-implement builds
// from, and no gate compared it with the text the round read: DONE passed
// with no final.md, or with one written from other text.  It may differ
// from that text only under '## Known Uncertainties'.
func TestSpecDone_FinalMdIsTheTextTheRoundRead(t *testing.T) {
	const draft = "# Draft\n\n## Overview\n\nOne writer at a time.\n"
	for _, c := range []struct {
		name, final, want string // want "" = DONE passes
	}{
		{"missing", "", "final.md is missing"},
		{"other text", "# Draft\n\n## Overview\n\nTwo writers at a time.\n", "final.md differs from draft.md outside its '## Known Uncertainties'"},
		{"a section added", draft + "\n## Rollout\n\nAll at once.\n", "final.md differs from draft.md"},
		{"a copy", draft, ""},
		{"a copy with Known Uncertainties", draft + "\n## Known Uncertainties\n\n### U-001: log wording\nWhy-deferred: cosmetic.\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := verifiedSpecFixture(t, draft)
			final := filepath.Join(state.RecipeDir(root, id), "final.md")
			if c.final == "" {
				if err := os.Remove(final); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(final, []byte(c.final), 0644); err != nil {
				t.Fatal(err)
			}

			out := stopWith(t, root, "<bts>DONE</bts>")
			if c.want == "" {
				if out.Decision == "block" {
					t.Fatalf("final.md is the round's text, DONE passes, blocked with: %s", out.Reason)
				}
				return
			}
			if out.Decision != "block" || !strings.Contains(out.Reason, c.want) {
				t.Fatalf("want a block saying %q, got %q: %s", c.want, out.Decision, out.Reason)
			}
			if !strings.Contains(out.Reason, "verify round 2") || !strings.Contains(out.Reason, ".bts/specs/recipes/"+id+"/draft.md") {
				t.Errorf("the block must name the round and the document to copy, got: %s", out.Reason)
			}
			if strings.Contains(out.Reason, "override grant") {
				t.Errorf("no override lets DONE certify text no round read, got: %s", out.Reason)
			}
			if p := phaseOf(t, root, id); p != "verify" {
				t.Errorf("a blocked DONE leaves the recipe in verify, got %s", p)
			}
		})
	}
}

// A round that recorded no revision (a legacy log) is not held to the
// copy, as rule 3 does not hold it either.
func TestSpecDone_ALegacyRoundIsNotHeldToTheCopy(t *testing.T) {
	root, id := setupStopRoot(t)
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 0, Major: 0, Status: "converged"},
	})
	if out := stopWith(t, root, "<bts>DONE</bts>"); out.Decision == "block" {
		t.Fatalf("a legacy round passes with no final.md, blocked with: %s", out.Reason)
	}
}
