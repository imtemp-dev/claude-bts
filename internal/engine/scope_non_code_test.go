package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #88: a wireframe scope written as a dotted config key
// (`storage.buckets.clips`, a section of supabase/config.toml) was read as
// `storage`, so the task that kept the whole key met a scope_mismatch.  A
// scope name keeps its dots, as a Go method's `Recv.Method` needs too;
// a dot that ends a name is not part of it.
func TestParseWireframeScopes_KeepsDottedNames(t *testing.T) {
	wf := "## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n" +
		"| `supabase/config.toml` | modify scope=storage.buckets.clips | — | the clips bucket |\n" +
		"| `server/handler.go` | modify scope=Server.Handle, -Server.legacy | — | the handler |\n" +
		"| `server/notes.go` | modify scope=a,b (the rest is a note) | — | notes |\n" +
		"| `server/stop.go` | modify scope=a, b. Then prose | — | a sentence |\n"
	got := ParseWireframeScopes(wf)
	want := map[TaskAnchorKey][]string{
		{Path: "supabase/config.toml", Action: "modify"}: {"storage.buckets.clips"},
		{Path: "server/handler.go", Action: "modify"}:    {"Server.Handle", "-Server.legacy"},
		{Path: "server/notes.go", Action: "modify"}:      {"a", "b"},
		{Path: "server/stop.go", Action: "modify"}:       {"a", "b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scopes:\n got %q\nwant %q", got, want)
	}
}

func TestCheckModifyScope_DottedConfigKeyMatchesTheTask(t *testing.T) {
	root := t.TempDir()
	final := filepath.Join(root, "final.md")
	_ = os.WriteFile(final, []byte("# Build spec\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "wireframe.md"), []byte("## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n"+
		"| `supabase/config.toml` | modify scope=storage.buckets.clips | — | the clips bucket |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "supabase"), 0755)
	_ = os.WriteFile(filepath.Join(root, "supabase", "config.toml"), []byte("[storage.buckets.clips]\npublic = false\n"), 0644)
	tasks := filepath.Join(root, "tasks.json")
	_ = os.WriteFile(tasks, []byte(`{"tasks":[{"id":"t-001","file":"supabase/config.toml","action":"modify",
		"anchor":"supabase/config.toml modify scope=storage.buckets.clips","modify_scope":["storage.buckets.clips"]}]}`), 0644)

	if issues := CheckModifyScope(final, tasks, root); len(issues) != 0 {
		var claims []string
		for _, is := range issues {
			claims = append(claims, is.Claim)
		}
		t.Fatalf("the task and its row both name storage.buckets.clips, which the file has: got %q", claims)
	}
}

// A Go method named whole in a scope (`Server.Handle`, the name the scope
// report gives it) is present in its file, though no text spells it so.
func TestCheckModifyScope_GoMethodScopeIsPresent(t *testing.T) {
	root := t.TempDir()
	final := filepath.Join(root, "final.md")
	_ = os.WriteFile(final, []byte("# Build spec\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "wireframe.md"), []byte("## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n"+
		"| `server/handler.go` | modify scope=Server.Handle | — | the handler |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "server"), 0755)
	src := "package server\n\ntype Server struct{}\n\nfunc (s *Server) Handle() {}\n"
	_ = os.WriteFile(filepath.Join(root, "server", "handler.go"), []byte(src), 0644)
	tasks := filepath.Join(root, "tasks.json")
	_ = os.WriteFile(tasks, []byte(`{"tasks":[{"id":"t-001","file":"server/handler.go","action":"modify",
		"anchor":"server/handler.go modify scope=Server.Handle","modify_scope":["Server.Handle"]}]}`), 0644)

	if issues := CheckModifyScope(final, tasks, root); len(issues) != 0 {
		var claims []string
		for _, is := range issues {
			claims = append(claims, is.Claim)
		}
		t.Fatalf("Server.Handle is declared in the file: got %q", claims)
	}
	task := &state.Task{ID: "t-001", File: "server/handler.go", Action: "modify", ModifyScope: []string{"Server.Handle"}}
	if f := checkSymbolPresence(task, src); len(f) != 0 {
		t.Fatalf("bts check task must find Server.Handle too: %+v", f)
	}
}

// bts #71: a modify row on a file that declares no symbols (a dotfile such
// as .gitignore, a config or data file, documentation) needs no scope; a
// worker had to write `scope=__doc__` to get past modify_scope_required.
// A code file still needs one.
func TestCheckModifyScope_NonCodeFileNeedsNoScope(t *testing.T) {
	final := "# Spec\n\n" +
		"<!-- task-anchor: .gitignore modify -->\n" +
		"<!-- task-anchor: .env.example modify -->\n" +
		"<!-- task-anchor: deploy/values.yaml modify -->\n" +
		"<!-- task-anchor: docs/setup.md modify -->\n" +
		"<!-- task-anchor: src/app.py modify -->\n" +
		"<!-- task-anchor: src/Program.cs modify -->\n" +
		"<!-- task-anchor: .eslintrc.cjs modify -->\n"
	tasks := `{"tasks":[
		{"id":"t-001","file":".gitignore","action":"modify","anchor":".gitignore modify"},
		{"id":"t-002","file":".env.example","action":"modify","anchor":".env.example modify"},
		{"id":"t-003","file":"deploy/values.yaml","action":"modify","anchor":"deploy/values.yaml modify"},
		{"id":"t-004","file":"docs/setup.md","action":"modify","anchor":"docs/setup.md modify"},
		{"id":"t-005","file":"src/app.py","action":"modify","anchor":"src/app.py modify"},
		{"id":"t-006","file":"src/Program.cs","action":"modify","anchor":"src/Program.cs modify"},
		{"id":"t-007","file":".eslintrc.cjs","action":"modify","anchor":".eslintrc.cjs modify"}
	]}`
	finalPath, tasksPath, _ := setupScope(t, final, tasks, "", "")
	var required []string
	for _, is := range CheckModifyScope(finalPath, tasksPath, "") {
		if strings.HasPrefix(is.Claim, "modify_scope_required: ") {
			required = append(required, strings.TrimPrefix(is.Claim, "modify_scope_required: "))
		}
	}
	if want := []string{"t-005", "t-006", "t-007"}; !reflect.DeepEqual(required, want) {
		t.Fatalf("only the code files need a scope: got %q, want %q", required, want)
	}
}
