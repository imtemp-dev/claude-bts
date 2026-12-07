package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #96: a recipe whose tasks include the agent's own files (a verify
// skill's flows under .claude/) recorded a generated check, then edited
// only those files.  No generator reads them, so the check stays current;
// an edit to the recipe's code still makes it stale, and the refusal names
// the file.
func TestGeneratedCheck_AToolingEditDoesNotMakeItStale(t *testing.T) {
	root, id := newGeneratedFixture(t, "mkdir -p gen && cp src/relay.py gen/api.json")
	flow := ".claude/skills/verify-app/flows/login.yaml"
	wf := "## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n" +
		"| `src/relay.py` | create | - | the relay |\n" +
		"| `" + flow + "` | create | - | the login journey |\n" +
		"| `gen/api.json` | generate | src/relay.py | the contract (generator: `mkdir -p gen && cp src/relay.py gen/api.json`) |\n"
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(".bts", "specs", "recipes", id, "wireframe.md"), wf)
	write(flow, "steps: [open]\n")
	_ = os.MkdirAll(filepath.Join(root, ".bts", "config"), 0755)
	write(filepath.Join(".bts", "config", ".template-version"), "test")
	t.Setenv("HOME", t.TempDir())

	rs, _ := state.LoadRecipeState(root, id)
	rs.Phase = "implement"
	if err := state.SaveRecipeState(root, rs); err != nil {
		t.Fatal(err)
	}
	tasks := &state.TaskState{RecipeID: id, Tasks: []state.Task{
		{ID: "t-001", File: "src/relay.py", Action: "create", Status: "done", Description: "relay"},
		{ID: "t-002", File: flow, Action: "create", Status: "done", Description: "journey"},
	}}
	data, _ := json.MarshalIndent(tasks, "", "  ")
	write(filepath.Join(".bts", "specs", "recipes", id, "tasks.json"), string(data))
	// A pass recorded without a code fingerprint, so tests_cover_current_code
	// stands aside and the generated gate is the one judged.
	tr := &state.TestResults{RecipeID: id, Status: "pass", Total: 1, Passed: 1}
	data, _ = json.MarshalIndent(tr, "", "  ")
	write(filepath.Join(".bts", "specs", "recipes", id, "test-results.json"), string(data))

	if g, err := executeGeneratedCheck(root, id, 30, io.Discard); err != nil || !g.Passed() {
		t.Fatalf("generated check: %+v, %v", g, err)
	}
	stop := func() string {
		t.Helper()
		out, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
		if err != nil {
			t.Fatal(err)
		}
		return out.Reason
	}

	write(flow, "steps: [open, sign in]\n")
	if reason := stop(); strings.Contains(reason, "generators last ran") {
		t.Fatalf("an edit under .claude/ does not make the generated files stale: %s", reason)
	}

	write("src/relay.py", "def handle(e): return e\n")
	reason := stop()
	if !strings.Contains(reason, "generators last ran") || !strings.Contains(reason, "src/relay.py") {
		t.Fatalf("an edit to the recipe's code makes the check stale, and the refusal names the file: %s", reason)
	}
	if strings.Contains(reason, flow) {
		t.Errorf("the tooling file is not named as a cause: %s", reason)
	}
}
