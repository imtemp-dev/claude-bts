package hook

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #49: a fix recipe's Step 4 turns the Reproduction section into a test
// that fails on the current code, while the recipe is still in its draft
// phase.  The hook does not tell it to put code in the spec instead; the
// product code it changes still waits for Step 7, and is warned.
func TestPreToolUse_FixRecipeReproductionTestIsNotWarned(t *testing.T) {
	root, id := setupStopRoot(t)
	r, _ := state.LoadRecipeState(root, id)
	r.Type, r.Phase = "fix", "draft"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	edit := func(rel string) string {
		t.Helper()
		out, err := NewPreToolUseHandler().Handle(&HookInput{CWD: root, ToolName: "Edit",
			ToolInput: map[string]interface{}{"file_path": filepath.Join(root, filepath.FromSlash(rel))}})
		if err != nil {
			t.Fatal(err)
		}
		if out.HookSpecificOutput == nil {
			return ""
		}
		return out.HookSpecificOutput.AdditionalContext
	}
	for _, test := range []string{
		"api/tests/tests.component/Features/Work/SetWorkItemStatusByAgentTests.cs",
		"tests/test_relay.py",
		"internal/relay/relay_test.go",
		"web/src/relay.test.ts",
	} {
		if got := edit(test); got != "" {
			t.Errorf("%s is Step 4's reproduction test: want no warning, got %q", test, got)
		}
	}
	got := edit("src/relay.py")
	if !strings.Contains(got, "spec phase") {
		t.Fatalf("product code in a fix recipe's draft phase is still warned, got %q", got)
	}
	if !strings.Contains(got, "probes/") {
		t.Errorf("the advice says where Step 4's probe scripts go: %q", got)
	}

	// Another recipe type writing a test in a spec phase is warned as before.
	r.Type = "blueprint"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if got := edit("tests/test_relay.py"); !strings.Contains(got, "spec phase") {
		t.Errorf("a blueprint writing a test in draft is still warned, got %q", got)
	}
}
