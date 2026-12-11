package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #170: bts graph --import exited 1 for a worker with no reason it
// could see: the one-line error came last, under cobra's usage, and a
// recipe with no tasks.json (a fix recipe, a build recipe before
// implement) failed with a file error.  Each case now says what it is,
// and a recipe with a wireframe but no tasks.json graphs the wireframe's
// files.

func graphImport(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Cleanup(func() { resetFlags(graphCmd); rootCmd.SetArgs(nil) })
	resetFlags(graphCmd)
	rootCmd.SetArgs(append([]string{"graph", "--import"}, args...))
	stderr = captureStderr(t, func() {
		stdout = captureStdout(t, func() { err = rootCmd.Execute() })
	})
	return stdout, stderr, err
}

func writeGraphFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestGraphImport_SaysWhyThereIsNoGraph(t *testing.T) {
	root := newModeProject(t)
	fix, err := executeRecipeCreate(root, "fix", "a bug", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, err := graphImport(t, "--recipe", fix)
	if err == nil || !strings.Contains(err.Error(), "(fix) names no files in a tasks.json or a wireframe.md") || !strings.Contains(err.Error(), "skip the import graph") {
		t.Fatalf("a fix recipe says it has nothing to graph: %v", err)
	}
	if strings.Contains(stderr, "Usage:") {
		t.Errorf("no usage block buries the error:\n%s", stderr)
	}
	if _, _, err := graphImport(t, "--recipe", "r-999-nope"); err == nil || !strings.Contains(err.Error(), "no recipe r-999-nope") {
		t.Errorf("an unknown recipe is named: %v", err)
	}
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "tasks.json"), []byte("[1, 2]"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := graphImport(t, "--recipe", fix); err == nil || !strings.Contains(err.Error(), "read tasks.json") {
		t.Errorf("a tasks.json that does not parse is its own error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, fix), "recipe.json"), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := graphImport(t, "--recipe", fix); err == nil || !strings.Contains(err.Error(), "read recipe "+fix) || strings.Contains(err.Error(), "no recipe") {
		t.Errorf("a recipe.json that does not parse is not an unknown recipe: %v", err)
	}
}

func TestGraphImport_FromTasksJSON(t *testing.T) {
	root := newModeProject(t)
	id, err := executeRecipeCreate(root, "build", "cards", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	// A wireframe is there too: tasks.json wins.
	wf := "# Wireframe\n\n## File Structure\n\n| Path | Action | Purpose |\n|---|---|---|\n| src/wf.ts | create | w |\n"
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "src/wf.ts", "export {}\n")
	writeGraphFile(t, root, "src/a.ts", "import { b } from './b'\n")
	writeGraphFile(t, root, "src/b.ts", "export const b = 1\n")
	tasks := `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "./src/a.ts"}, {"id": "t2", "file": "` + filepath.ToSlash(filepath.Join(root, "src", "b.ts")) + `"}, {"id": "t3", "file": "src/a.ts"}, {"id": "t4", "file": "../elsewhere/x.ts"}]}`
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := graphImport(t, "--recipe", id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "src/wf.ts") || strings.Count(out, `["src/a.ts"]`) != 1 || !strings.Contains(out, `["src/b.ts"]`) || !strings.Contains(out, "f_src_a_ts --> f_src_b_ts") {
		t.Errorf("tasks.json's files are graphed, each spelling of one file one node:\n%s", out)
	}
	if !strings.Contains(stderr, "left out ../elsewhere/x.ts: outside the project") {
		t.Errorf("a file outside the project is named:\n%s", stderr)
	}

	// Every file left out: not "not on disk yet".
	tasks = `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "../elsewhere/x.ts"}]}`
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := graphImport(t, "--recipe", id); err == nil || !strings.Contains(err.Error(), "1 left out") || strings.Contains(err.Error(), "implement them first") {
		t.Errorf("a recipe whose files were all left out says so: %v", err)
	}
}

func TestGraphImport_FromTheWireframeAndAroundBadFiles(t *testing.T) {
	root := newModeProject(t)
	id, err := executeRecipeCreate(root, "build", "cards", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	wf := "# Wireframe\n\n## File Structure\n\n| Path | Action | Purpose |\n|---|---|---|\n| src/a.ts | create | a |\n| src/b.ts | create | b |\n| src/c.ts | modify | c |\n"
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}
	// Nothing implemented yet: said so.
	if _, _, err := graphImport(t, "--recipe", id); err == nil || !strings.Contains(err.Error(), "none of the 3 files wireframe.md") {
		t.Fatalf("no file on disk yet is said so: %v", err)
	}
	writeGraphFile(t, root, "src/a.ts", "import { b } from './b'\nimport x from 'lodash'\n")
	writeGraphFile(t, root, "src/b.ts", "export const b = 1\n")
	if err := os.MkdirAll(filepath.Join(root, "src", "c.ts"), 0755); err != nil { // unreadable as a file
		t.Fatal(err)
	}
	out, stderr, err := graphImport(t, "--recipe", id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `["src/a.ts"]`) || !strings.Contains(out, `(["lodash"])`) || !strings.Contains(out, "f_src_a_ts --> f_src_b_ts") {
		t.Errorf("the wireframe's files are graphed:\n%s", out)
	}
	if !strings.Contains(stderr, "left out src/c.ts") {
		t.Errorf("an unreadable file is named and left out:\n%s", stderr)
	}
}
