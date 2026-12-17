package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #167: a modify task on a test file needs no modify_scope, since its
// tests are in scope without being named; a code file still does.  Static
// validation, which passes no root, reads the project's rule from the
// recipe's own path, so code kept under a test directory and named in
// implement.code_paths still needs one.
func TestCheckModifyScope_ATestFileNeedsNoScope(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".bts", "specs", "recipes", "r-001")
	if err := os.MkdirAll(filepath.Join(root, ".bts", "config"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"),
		[]byte("implement:\n  code_paths: [tests/sim]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	files := []string{"tests/test_relay.py", "web/src/a.test.ts", "pkg/x/x_test.go", "src/relay.py", "tests/sim/conductor.py"}
	var anchors, tasks []string
	for i, f := range files {
		anchors = append(anchors, "<!-- task-anchor: "+f+" modify -->")
		tasks = append(tasks, `{"id":"t-00`+string(rune('1'+i))+`","file":"`+f+`","action":"modify","status":"done","description":"x","anchor":"`+f+` modify"}`)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	finalPath, tasksPath := filepath.Join(dir, "final.md"), filepath.Join(dir, "tasks.json")
	_ = os.WriteFile(finalPath, []byte(strings.Join(anchors, "\n")+"\n"), 0644)
	_ = os.WriteFile(tasksPath, []byte(`{"tasks":[`+strings.Join(tasks, ",")+`]}`), 0644)

	for _, r := range []string{root, ""} {
		var required []string
		for _, is := range CheckModifyScope(finalPath, tasksPath, r) {
			if strings.Contains(is.Claim, "modify_scope_required") {
				required = append(required, is.Claim)
			}
		}
		if got := strings.Join(required, ","); got != "modify_scope_required: t-004,modify_scope_required: t-005" {
			t.Errorf("root %q: required = %s, want the two code files only (src/relay.py, tests/sim/conductor.py)", r, got)
		}
	}
}
