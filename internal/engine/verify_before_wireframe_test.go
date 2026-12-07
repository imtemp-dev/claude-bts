package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// bts #19 and #60: a build or blueprint recipe models its domain before
// its wireframe exists, and its domain.md names the files the change will
// create.  With no wireframe to plan them, `bts verify domain.md` called
// each a critical missing file (four on quiet-bison, seven on a greenfield
// feature item).  Until the wireframe exists such a file is info; once it
// does, the wireframe decides, and a fix recipe, which has none, is
// checked as before.
func TestVerifyDocument_AFileNamedBeforeTheWireframeIsNotMissing(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".bts", "specs", "recipes", "r-001-greeter")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "src", "app.py"), "def main(): pass\n")
	write(filepath.Join(dir, "recipe.json"), `{"id":"r-001-greeter","type":"build","phase":"domain"}`)
	domain := filepath.Join(dir, "domain.md")
	write(domain, "# Domain\n\n## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | one greeting per call | `src/greeter.py` |\n| INV-002 | main calls the greeter | `src/app.py` |\n")

	severity := func(claim string) string {
		t.Helper()
		res, err := VerifyDocument(domain, root, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, is := range res.Issues {
			if is.Category == "file_ref" && is.Claim == claim {
				return is.Severity
			}
		}
		return ""
	}
	if got := severity("src/greeter.py"); got != SeverityInfo {
		t.Fatalf("before the wireframe, a file the change will create is info, got %q", got)
	}
	if got := severity("src/app.py"); got != "" {
		t.Fatalf("an existing file is no issue, got %q", got)
	}

	// Once the wireframe exists it decides: a file it does not create is
	// missing.
	wireframe := filepath.Join(dir, "wireframe.md")
	write(wireframe, "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n"+
		"| 1 | `src/app.py` | modify | — | the entry point |\n")
	if got := severity("src/greeter.py"); got != SeverityCritical {
		t.Fatalf("a file the wireframe does not plan is missing, got %q", got)
	}
	write(wireframe, "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n"+
		"| 1 | `src/greeter.py` | create | — | the greeter |\n")
	if got := severity("src/greeter.py"); got != SeverityInfo {
		t.Fatalf("a file the wireframe creates is info, got %q", got)
	}

	// A fix recipe has no wireframe to wait for.
	_ = os.Remove(wireframe)
	write(filepath.Join(dir, "recipe.json"), `{"id":"r-001-greeter","type":"fix","phase":"research"}`)
	if got := severity("src/greeter.py"); got != SeverityCritical {
		t.Fatalf("a fix recipe's missing file is still critical, got %q", got)
	}
}
