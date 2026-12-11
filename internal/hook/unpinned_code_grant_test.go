package hook

import (
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #196: a grant of a gate about the code is pinned to the code's
// fingerprint, and `override grant` writes no other.  One written by hand
// with no fingerprint applied at every revision of the code, in the hook
// and in the reports: it kept applying after the code changed, which is
// what the pin exists to prevent.  No gate applies it, and the reports
// say why.
func TestImplementDone_AnUnpinnedCodeGrantDoesNotApply(t *testing.T) {
	for _, doc := range []string{state.CodeDoc, ""} {
		t.Run("doc "+doc, func(t *testing.T) {
			root, id := setupImplementRoot(t)
			writeTaskFile(t, root, "package a\n")
			recordImplHash(t, root, id)
			if err := os.Remove(state.InterrogatePath(root, id)); err != nil {
				t.Fatal(err)
			}
			if h, err := state.RecipeImplHash(root, id); err != nil || h == "" {
				t.Fatalf("the fixture needs a code fingerprint: %q %v", h, err)
			}
			if err := state.AppendOverride(root, id, &state.OverrideRecord{
				Gate: "interrogate_clean", Doc: doc, Reason: "written by hand, with no fingerprint",
			}); err != nil {
				t.Fatal(err)
			}

			out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
			if err != nil {
				t.Fatal(err)
			}
			if out.Decision != "block" || !strings.Contains(out.Reason, "interrogate") {
				t.Fatalf("an unpinned code grant must not carry IMPLEMENT DONE past interrogate_clean, got %q: %s", out.Decision, out.Reason)
			}

			r, err := state.LoadRecipeState(root, id)
			if err != nil {
				t.Fatal(err)
			}
			v, err := engine.RecipeOverrides(root, r)
			if err != nil {
				t.Fatal(err)
			}
			if len(v.InForce) != 0 {
				t.Errorf("the reports must not count it in force: %+v", v.InForce)
			}
			if len(v.Stale) != 1 || !strings.Contains(v.Stale[0].Why, "not pinned to the code") {
				t.Errorf("the reports must say it is not pinned to the code, got %+v", v.Stale)
			}
		})
	}
}
