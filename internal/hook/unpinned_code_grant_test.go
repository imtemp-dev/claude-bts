package hook

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// The hook's note tells an unpinned record from one pinned to code that
// changed since: each gets its own.
func TestImplementDone_TheNoteTellsUnpinnedFromChangedCode(t *testing.T) {
	for _, c := range []struct{ name, hash, want, never string }{
		{"unpinned", "", "latest interrogate_clean override record is not pinned to the code", "was granted on revision"},
		{"pinned to other code", "sha256:" + strings.Repeat("0", 64), "was granted on revision", "not pinned to the code"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := setupImplementRoot(t)
			writeTaskFile(t, root, "package a\n")
			recordImplHash(t, root, id)
			if err := os.Remove(state.InterrogatePath(root, id)); err != nil {
				t.Fatal(err)
			}
			if err := state.AppendOverride(root, id, &state.OverrideRecord{
				Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: c.hash, Reason: "a grant",
			}); err != nil {
				t.Fatal(err)
			}
			stderr := pipeStderr(t, func() {
				if out := stopWith(t, root, "<bts>IMPLEMENT DONE</bts>"); out.Decision != "block" {
					t.Errorf("no grant applies, so IMPLEMENT DONE blocks: %+v", out)
				}
			})
			if !strings.Contains(stderr, c.want) || strings.Contains(stderr, c.never) {
				t.Errorf("want %q and not %q in stderr:\n%s", c.want, c.never, stderr)
			}
		})
	}
}

// pipeStderr runs fn with os.Stderr read into a string.
func pipeStderr(t *testing.T, fn func()) string {
	t.Helper()
	saved := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	os.Stderr = saved
	return <-done
}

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
			if len(v.Stale) != 1 || !strings.Contains(v.Stale[0].Why, "carries no code fingerprint") {
				t.Errorf("the reports must say it carries no code fingerprint, got %+v", v.Stale)
			}
		})
	}
}
