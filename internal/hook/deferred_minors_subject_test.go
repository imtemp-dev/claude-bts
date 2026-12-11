package hook

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// deferredMinorsFixture reaches step 2c: two clean full rounds on draft.md
// with a deferred minor, copied to final.md, which declares no Known
// Uncertainties entry.
func deferredMinorsFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = setupStopRoot(t)
	h := writeVerifiedSpec(t, root, id, "# Draft\n\n## Overview\n\nText.\n")
	all := []string{"audit", "simulate", "verify"}
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", FullPass: true, Dimensions: all, MinorDeferred: 1, DocHash: h, VerificationHash: "sha256:v1", Status: "converged"},
		{Iteration: 2, Doc: "draft.md", FullPass: true, Dimensions: all, MinorDeferred: 1, DocHash: h, VerificationHash: "sha256:v2", Status: "converged"},
	})
	return root, id
}

// Issue #195: deferred_minors_declared reads final.md's Known
// Uncertainties, and pinned a grant to the round's document instead, so a
// grant on draft.md excused final.md whatever it said, and one on the file
// the gate reads did not apply.  Its subject is the spec as it is, as
// falsifier_assigned's is.
func TestSpecDone_DeferredMinorsGrantIsPinnedToTheFileTheGateReads(t *testing.T) {
	if got := engine.SubjectOf(t.TempDir(), "r-none", "deferred_minors_declared"); got.Doc != "draft.md" {
		// With no final.md, the spec file is draft.md.
		t.Fatalf("the gate's subject is the spec file, got %+v", got)
	}

	root, _ := deferredMinorsFixture(t)
	out := stopWith(t, root, "<bts>DONE</bts>")
	if out.Decision != "block" || !strings.Contains(out.Reason, "minor [deferred]") || !strings.Contains(out.Reason, "--doc final.md") {
		t.Fatalf("the block names a grant on the file the gate reads, got %q: %s", out.Decision, out.Reason)
	}

	grant := func(t *testing.T, doc string) *HookOutput {
		t.Helper()
		root, id := deferredMinorsFixture(t)
		h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), doc))
		if err != nil || !ok {
			t.Fatalf("hash %s: %v %v", doc, ok, err)
		}
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: "deferred_minors_declared", Doc: doc, DocHash: h, Findings: []string{"F-00000001"},
			Reason: "the minor is the user's to settle in implementation",
		}); err != nil {
			t.Fatal(err)
		}
		return stopWith(t, root, "<bts>DONE</bts>")
	}
	if out := grant(t, "final.md"); strings.Contains(out.Reason, "minor [deferred]") {
		t.Errorf("a grant on final.md as it is applies, blocked with: %s", out.Reason)
	}
	if out := grant(t, "draft.md"); !strings.Contains(out.Reason, "minor [deferred]") {
		t.Errorf("a grant on draft.md is about another file and must not excuse final.md, got %q: %s", out.Decision, out.Reason)
	}
}
