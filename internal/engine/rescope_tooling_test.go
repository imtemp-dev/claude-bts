package engine

import (
	"reflect"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #167: a recipe that edits its drive's flows under .claude/skills
// lists them in its rows, but no adversary attacks a flow.  Edited flows do
// not count toward a rescope; the code file beside them does.  Before, two
// edited flows and one code file made three changed files, past the
// default rescope_files of 2, and asked for a scoped round.
func TestInterrogateDrift_ToolingDoesNotCount(t *testing.T) {
	root := driftRepo(t)
	files := []string{
		".claude/skills/verify-app/flows/login.yaml",
		".claude/skills/verify-app/flows/coach-card.yaml",
		"app/coach_card.ts",
	}
	rows := "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n"
	for i, f := range files {
		rows += "| " + string(rune('1'+i)) + " | `" + f + "` | create | — | x |\n"
		driftWrite(t, root, f, "a: 1\n")
	}
	driftWrite(t, root, ".bts/specs/recipes/r-flows/wireframe.md", rows)
	driftCommit(t, root, "base")
	seen, err := SeeCode(root, "r-flows")
	if err != nil || seen == nil {
		t.Fatalf("see: %+v %v", seen, err)
	}
	for _, f := range files {
		driftWrite(t, root, f, "a: 2\n")
	}
	run := &state.InterrogateRun{Round: 1, Seen: seen}
	c, ok, err := InterrogateDrift(root, "r-flows", run)
	if err != nil || !ok {
		t.Fatalf("drift: ok=%v err=%v", ok, err)
	}
	if want := []string{"app/coach_card.ts"}; !reflect.DeepEqual(c.Changed, want) {
		t.Errorf("changed = %v, want %v", c.Changed, want)
	}
	if v, _, _ := InterrogateRescope(root, "r-flows", run); v != (RescopeVerdict{}) {
		t.Errorf("one changed code file needs no scoped round, got %+v", v)
	}
}
