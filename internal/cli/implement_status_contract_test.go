package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/imtemp-dev/claude-bts/internal/template"
)

// Issue #185: /bts-implement's resume table and spec gate read the
// overrides from `bts recipe status` (internal/template's
// TestImplementResume_SkipsEachStepAnOverrideCovers and
// TestImplementSpecGate_ReadsWhatDONEPassedUnder).  Each line and mark the
// skill quotes must be one status prints: renamed on either side, the
// skill reads nothing, and a resumed session redoes a step the user
// decided to finish without or stops at "Spec not verified".
func TestRecipeStatus_PrintsWhatTheImplementSkillReads(t *testing.T) {
	fsys, err := template.EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		b, err := fs.ReadFile(fsys, path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
	skill := read(".claude/skills/bts-implement/SKILL.md")
	protocol := read(".claude/rules/bts-implement-protocol.md")
	if !strings.Contains(protocol, "`Overrides:`") {
		t.Error("bts-implement-protocol's resume list does not read `Overrides:` from `bts recipe status`")
	}

	status := func(t *testing.T) string {
		t.Helper()
		out, err := runOutput(t, recipeStatusCmd, "recipe", "status")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// grantDraft records an override of gate on draft.md as it is, at ts.
	grantDraft := func(t *testing.T, root, id, gate, ts string) string {
		t.Helper()
		h, _, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
		if err != nil {
			t.Fatal(err)
		}
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: gate, Doc: "draft.md", DocHash: h, Reason: "the user decided to finish at the round cap", Timestamp: ts,
		}); err != nil {
			t.Fatal(err)
		}
		return h
	}

	for _, c := range []struct {
		name  string
		setup func(t *testing.T) string
		// What the skill quotes, and the status line that carries it.
		quote, prints string
	}{
		{"an override in force", func(t *testing.T) string {
			root, id := overrideRecipe(t, "blueprint", "review")
			grantOnCode(t, root, id, "review_before_done")
			return status(t)
		}, "`Overrides:`", "Overrides:    review_before_done"},
		{"DONE passed under an override", func(t *testing.T) string {
			root, id := overrideRecipe(t, "blueprint", "finalize")
			h := grantDraft(t, root, id, "verification_not_passed", "2026-12-01T00:00:00Z")
			appendChangelogLine(t, root, id, fmt.Sprintf(
				`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"gate","passed":{"marker":"DONE","overrides":[{"gate":"verification_not_passed","doc":"draft.md","doc_hash":%q}]}}`, h))
			return status(t)
		}, "`Passed under:`", "Passed under: verification_not_passed on draft.md at DONE"},
		{"DONE passed before the hook recorded what it applied", func(t *testing.T) string {
			root, id := overrideRecipe(t, "blueprint", "finalize")
			grantDraft(t, root, id, "verification_not_passed", "2026-12-01T00:00:00Z")
			appendChangelogLine(t, root, id,
				`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"gate"}`)
			return status(t)
		}, "(not recorded whether applied)", "verification_not_passed on draft.md at DONE (not recorded whether applied)"},
		{"DONE moved past on the command line", func(t *testing.T) string {
			root, id := overrideRecipe(t, "blueprint", "finalize")
			grantDraft(t, root, id, "verification_not_passed", "2026-12-01T00:00:00Z")
			appendChangelogLine(t, root, id,
				`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"cli"}`)
			return status(t)
		}, "(moved past without its gate)", "verification_not_passed on draft.md at DONE (moved past without its gate)"},
		// Issue #218: with no grant at all, the move shows on its own line,
		// and the spec gate reads it.
		{"DONE moved past with no grant", func(t *testing.T) string {
			root, id := overrideRecipe(t, "blueprint", "finalize")
			appendChangelogLine(t, root, id,
				`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"cli"}`)
			return status(t)
		}, "`DONE: moved past without its gate`", "DONE:         moved past without its gate (verify → finalize, set on the command line)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(skill, c.quote) {
				t.Errorf("bts-implement does not read %s from `bts recipe status`", c.quote)
			}
			if out := c.setup(t); !strings.Contains(out, c.prints) {
				t.Errorf("status does not print %q, which bts-implement reads:\n%s", c.prints, out)
			}
		})
	}

	// The skill runs a step again once its override is stale, because
	// status then no longer lists it.
	t.Run("a stale override", func(t *testing.T) {
		if !strings.Contains(skill, "status no longer lists it") {
			t.Error("bts-implement does not say a stale override drops out of `bts recipe status`")
		}
		root, id := overrideRecipe(t, "blueprint", "review")
		grantOnCode(t, root, id, "review_before_done")
		if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = hmac.compare_digest(given, stored)\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if out := status(t); strings.Contains(out, "Overrides:") {
			t.Errorf("status lists an override the code has moved past, so bts-implement would skip its step:\n%s", out)
		}
	})
}
