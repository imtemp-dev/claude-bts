package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #84: the deviation.md gate names every row problem in one refusal,
// not the first critical one, so a writer fixes the file in one pass.
func TestStopImplementDone_DeviationGateListsEveryProblem(t *testing.T) {
	root, recipeID := setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	recordImplHash(t, root, recipeID)
	dev := `## Not Implemented
| ID | Item | File | Driver | Severity | Reason |
|----|------|------|--------|----------|--------|
| D-001 | a | src/a.go |  | major | later |

## Deviations
| ID | Item | Spec Says | Code Has | Driver | Severity | Resolution |
|----|------|-----------|----------|--------|----------|------------|
| D-002 | b | x | y |  | minor | spec updated |
| D-003 | c | x | y | scope | minor | spec updated |
`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, recipeID), "deviation.md"), []byte(dev), 0644)

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if out.Decision != "block" {
		t.Fatalf("two rows have no driver: want block, got %q", out.Decision)
	}
	for _, want := range []string{"D-001", "D-002", "D-003", "'scope'", "code-diff"} {
		if !strings.Contains(out.Reason, want) {
			t.Errorf("refusal lacks %s: %q", want, out.Reason)
		}
	}
}

// A driver outside the vocabulary alone is reported by bts validate and
// does not block completion, as before.
func TestStopImplementDone_DeviationInvalidDriverAloneDoesNotBlock(t *testing.T) {
	root, recipeID := setupImplementRoot(t)
	writeTaskFile(t, root, "package a\n")
	recordImplHash(t, root, recipeID)
	dev := `## Deviations
| ID | Item | Spec Says | Code Has | Driver | Severity | Resolution |
|----|------|-----------|----------|--------|----------|------------|
| D-001 | c | x | y | scope | minor | spec updated |
`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, recipeID), "deviation.md"), []byte(dev), 0644)

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if out.Decision == "block" {
		t.Fatalf("a major driver_invalid must not block: %s", out.Reason)
	}
}
