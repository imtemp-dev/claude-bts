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
		"draft.md is missing from .bts/specs/recipes/" + id + "/draft.md, where its last verification read it",
		"Put draft.md back as its rounds verified it",
		"from the project root: `git checkout HEAD -- .bts/specs/recipes/" + id + "/draft.md && bts recipe log " + id + " --action restore --output draft.md`",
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
	cmd := "`cp " + filepath.ToSlash(snap) + " .bts/specs/recipes/" + id + "/draft.md && bts recipe log " + id + " --action restore --output draft.md`"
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

// sideDocsFixture is a spec whose draft.md (copied to final.md),
// wireframe.md and domain.md each had a full pass, draft.md's last, which
// recorded the verification.md on disk, so the blind stop does not stop
// first on an unrecorded verification.
func sideDocsFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = setupStopRoot(t)
	dir := state.RecipeDir(root, id)
	h := writeVerifiedSpec(t, root, id, "# Draft\n")
	hw := writeAndHash(t, filepath.Join(dir, "wireframe.md"), "# Wireframe\n")
	hd := writeAndHash(t, filepath.Join(dir, "domain.md"), "# Domain\n")
	v, _, err := state.FileContentHash(filepath.Join(dir, "verification.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "wireframe.md", FullPass: true, DocHash: hw, Status: "converged"},
		{Iteration: 1, Doc: "domain.md", FullPass: true, DocHash: hd, Status: "converged"},
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: []string{"audit", "simulate", "verify"},
			DocHash: h, VerificationHash: v, Status: "converged"},
	})
	return root, id
}

// A turn that ends with no marker and a verified document gone is told it
// is missing and how to put it back, not to re-verify an edit; one left
// unverified on purpose is not named again, and an edit beside it still
// asks for a round.
func TestBlindStop_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	root, id := sideDocsFixture(t)
	dir := state.RecipeDir(root, id)
	for _, d := range []string{"wireframe.md", "domain.md"} {
		if err := os.Remove(filepath.Join(dir, d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := state.RecordLeftUnverified(root, id, "domain.md", "the domain model moves to the next recipe", "s-1"); err != nil {
		t.Fatal(err)
	}
	out := stopWith(t, root, "Done for now.")
	if out.Decision != "block" || !strings.Contains(out.Reason, "wireframe.md is missing from .bts/specs/recipes/"+id+"/wireframe.md") ||
		!strings.Contains(out.Reason, "Put wireframe.md back") || !strings.Contains(out.Reason, "If it must stay missing for now") {
		t.Fatalf("the blind stop must name wireframe.md missing and the way back, got %q: %s", out.Decision, out.Reason)
	}
	if strings.Contains(out.Reason, "domain.md") || strings.Contains(out.Reason, "Either re-verify") {
		t.Errorf("domain.md is left unverified, and a missing document cannot be re-verified: %s", out.Reason)
	}

	if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte("# Draft, edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "Done for now."); !strings.Contains(out.Reason, "Either re-verify") || !strings.Contains(out.Reason, "Put wireframe.md back") {
		t.Errorf("an edited draft.md beside it still asks for a round: %s", out.Reason)
	}
}

// The session-start warning names a deleted document missing and the way
// back, and asks for /bts-verify only when a document also changed.
func TestDirtyDocWarning_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	root, id := sideDocsFixture(t)
	dir := state.RecipeDir(root, id)
	if err := os.Remove(filepath.Join(dir, "wireframe.md")); err != nil {
		t.Fatal(err)
	}
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	got := dirtyDocWarning(root, r)
	if !strings.Contains(got, "wireframe.md is missing") || !strings.Contains(got, "Put wireframe.md back") || strings.Contains(got, "/bts-verify") {
		t.Fatalf("only missing: the warning names the way back and no round, got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "domain.md"), []byte("# Domain, edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := dirtyDocWarning(root, r); !strings.Contains(got, "run /bts-verify") || !strings.Contains(got, "Put wireframe.md back") {
		t.Errorf("with domain.md edited, the warning asks for a round too, got %q", got)
	}
}

// FIX DONE holds a fix recipe's verified documents the same way: one that
// is gone is named missing with the way back, and an edit beside it still
// asks for the round.
func TestFixDone_ADeletedVerifiedDocumentIsNamedMissing(t *testing.T) {
	root, id := setupStopRoot(t)
	r, _ := state.LoadRecipeState(root, id)
	r.Type = "fix"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(root, id)
	hf := writeAndHash(t, filepath.Join(dir, "fix-spec.md"), "# Fix\n")
	hr := writeAndHash(t, filepath.Join(dir, "repro.md"), "# Repro\n")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "repro.md", FullPass: true, DocHash: hr, Status: "converged"},
		{Iteration: 1, Doc: "fix-spec.md", FullPass: true, DocHash: hf, Status: "converged"},
	})
	tr := `{"recipe_id":"` + id + `","status":"pass","total":1,"passed":1,"failed":0,"skipped":0}`
	if err := os.WriteFile(filepath.Join(dir, "test-results.json"), []byte(tr), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "repro.md")); err != nil {
		t.Fatal(err)
	}

	out := stopWith(t, root, "<bts>FIX DONE</bts>")
	if out.Decision != "block" || !strings.Contains(out.Reason, "repro.md is missing") || !strings.Contains(out.Reason, "Put repro.md back") ||
		!strings.HasSuffix(out.Reason, "Then re-emit FIX DONE.") || strings.Contains(out.Reason, "Re-verify the modified") {
		t.Fatalf("FIX DONE must name repro.md missing and the way back, got %q: %s", out.Decision, out.Reason)
	}
	if err := os.WriteFile(filepath.Join(dir, "fix-spec.md"), []byte("# Fix, edited\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "<bts>FIX DONE</bts>"); !strings.Contains(out.Reason, "Put repro.md back") ||
		!strings.Contains(out.Reason, "Re-verify the modified doc(s)") || !strings.HasSuffix(out.Reason, "then re-emit FIX DONE.") {
		t.Errorf("with fix-spec.md edited too, the block asks for its round: %s", out.Reason)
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

// Review B2: a round that names draft.md and recorded no revision is held
// by revision_recorded_before_final, which takes an override; that grant
// must not switch the final.md gate off with it.
func TestSpecDone_AGrantForAnUnrecordedRevisionDoesNotSkipTheCopy(t *testing.T) {
	root, id := setupStopRoot(t)
	h := writeVerifiedSpec(t, root, id, "# Draft\n")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# Other text\n"), 0644); err != nil {
		t.Fatal(err)
	}
	all := []string{"audit", "simulate", "verify"}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: all, VerificationHash: "sha256:v1", Status: "converged"},
		{Iteration: 2, Doc: "draft.md", FullPass: true, Dimensions: all, VerificationHash: "sha256:v2", Status: "converged"},
	})
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "revision_recorded_before_final", Doc: "draft.md", DocHash: h, Reason: "the log predates --doc resolution",
	}); err != nil {
		t.Fatal(err)
	}
	out := stopWith(t, root, "<bts>DONE</bts>")
	if out.Decision != "block" || !strings.Contains(out.Reason, "final.md differs from draft.md") {
		t.Fatalf("the grant must not carry a final.md from other text, got %q: %s", out.Decision, out.Reason)
	}
}

// Review S6: past the spec loop /bts-sync and review proposals rewrite
// final.md by design, and a stray DONE marker there is not told to copy
// draft.md over that work.
func TestSpecDone_PastTheSpecLoopFinalMdIsNotCopiedOver(t *testing.T) {
	root, id := verifiedSpecFixture(t, "# Draft\n")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# Draft\n\nSynced with the code.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	r.Phase = "sync"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "<bts>DONE</bts>"); strings.Contains(out.Reason, "final.md differs") || strings.Contains(out.Reason, "Copy it again") {
		t.Fatalf("in phase sync the final.md gate does not run, got: %s", out.Reason)
	}
}

// The final.md gate runs before the deferred-minor and falsifier steps,
// which read final.md and send an edit to the round's document, not to
// final.md, which the gate would then refuse.
func TestSpecDone_TheStepsAfterTheCopyEditTheRoundsDocument(t *testing.T) {
	root, id := verifiedSpecFixture(t, "## Invariants\n\n| INV-001 | a stored cover is https | `src/cover.ts` |\n")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("## Invariants\n\nnone\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := stopWith(t, root, "<bts>DONE</bts>"); !strings.Contains(out.Reason, "final.md differs from draft.md") {
		t.Fatalf("the copy is checked first, got: %s", out.Reason)
	}
	writeVerifiedSpec(t, root, id, "## Invariants\n\n| INV-001 | a stored cover is https | `src/cover.ts` |\n")
	out := stopWith(t, root, "<bts>DONE</bts>")
	if !strings.Contains(out.Reason, "no falsifier") || !strings.Contains(out.Reason, "Add a row in draft.md") ||
		!strings.Contains(out.Reason, "copy it to final.md again") {
		t.Fatalf("the falsifier block sends the edit to draft.md, got: %s", out.Reason)
	}
}

// With deferred minors on the round, the copy is still checked first.
func TestSpecDone_DeferredMinorsDoNotSkipTheCopy(t *testing.T) {
	root, id := setupStopRoot(t)
	h := writeVerifiedSpec(t, root, id, "# Draft\n")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "final.md"), []byte("# Other\n"), 0644); err != nil {
		t.Fatal(err)
	}
	all := []string{"audit", "simulate", "verify"}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: all, MinorDeferred: 1, DocHash: h, VerificationHash: "sha256:v1", Status: "converged"},
		{Iteration: 2, Doc: "draft.md", FullPass: true, Dimensions: all, MinorDeferred: 1, DocHash: h, VerificationHash: "sha256:v2", Status: "converged"},
	})
	if out := stopWith(t, root, "<bts>DONE</bts>"); !strings.Contains(out.Reason, "final.md differs from draft.md") {
		t.Fatalf("the copy is checked before the deferred minors, got: %s", out.Reason)
	}
}
