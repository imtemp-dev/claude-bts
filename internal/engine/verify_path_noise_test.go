package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #27 (trial problem #169): on r-001-a-file-download-link `bts verify`
// read paths that are not project files as missing ones, a critical file_ref
// or a major evidence_location each, and the session moved its test data
// into a probe file and reworded paths to get past them.

// fileRefs runs checkCodeReferences on content in a project with one Go
// file and returns each file_ref claim with its issue.
func fileRefs(t *testing.T, content string) map[string]Issue {
	t.Helper()
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644)
	result := &VerifyResult{}
	checkCodeReferences(content, root, "", result)
	got := map[string]Issue{}
	for _, is := range result.Issues {
		if is.Category == "file_ref" {
			got[is.Claim] = is
		}
	}
	return got
}

// Case 1: filePathRe could not match `~/` before a dot segment, so the
// match began at `.claude/...`, lost its `~/` and was looked up in the
// project.
func TestCheckCodeReferences_HomeDotDirectoryIsOutsideTheProject(t *testing.T) {
	got := fileRefs(t, "The rules load from `~/.claude/rules/tron.md`, and node from ~/.volta/bin/node.js.\n")
	if len(got) != 0 {
		t.Errorf("a path under a dot directory of home is outside the project, not checked: got %v", got)
	}
}

// Case 2: test data in a fenced block (href cases in a ```ts block) is not
// a reference to a project file.  A mermaid block is a design diagram, whose
// files must exist or be planned, and stays checked.
func TestCheckCodeReferences_FencedTestDataIsNotAMissingFile(t *testing.T) {
	got := fileRefs(t, "Href cases:\n\n```ts\nconst cases = ['notes/b.md', 'docs/a/c.md'];\n```\n\n"+
		"```mermaid\nflowchart LR\n  A[src/gone.go] --> B\n```\n")
	for _, p := range []string{"notes/b.md", "docs/a/c.md"} {
		if is, ok := got[p]; ok && is.Severity != SeverityInfo {
			t.Errorf("%s is named only in a fenced code block: want info at most, got %s (%s)", p, is.Severity, is.Detail)
		}
	}
	if got["src/gone.go"].Severity != SeverityCritical {
		t.Errorf("a file a mermaid diagram names stays checked: want critical, got %q", got["src/gone.go"].Severity)
	}
}

// A path named in prose as well as in a fence is a reference, and the prose
// decides.
func TestCheckCodeReferences_FencedPathNamedInProseStaysCritical(t *testing.T) {
	got := fileRefs(t, "The handler is in `api/handler.go`.\n\n```go\n// api/handler.go\n```\n")
	if got["api/handler.go"].Severity != SeverityCritical {
		t.Errorf("a missing file named in prose stays critical, got %q", got["api/handler.go"].Severity)
	}
}

// Case 3: test data in prose cannot be told from a missing file, so it stays
// critical, but the finding names the way out that case 2 opens: a fenced
// block, rather than rewording the path.
func TestCheckCodeReferences_MissingFileNamesTheFenceForTestData(t *testing.T) {
	got := fileRefs(t, "A link to `claims/call-brief.md` should open the file.\n")
	is := got["claims/call-brief.md"]
	if is.Severity != SeverityCritical {
		t.Fatalf("a missing file in prose stays critical, got %q", is.Severity)
	}
	if !strings.Contains(is.Detail, "fenced code block") {
		t.Errorf("the finding should say test data belongs in a fenced code block: %s", is.Detail)
	}
}

// Case 4: node_modules is never tracked, and its path is relative to a
// package directory, not to the project root.
func TestCheckCodeReferences_NodeModulesIsNotChecked(t *testing.T) {
	got := fileRefs(t, "Run `node_modules/vitest/vitest.mjs` or `ui/node_modules/.bin/vite.js`.\n")
	if len(got) != 0 {
		t.Errorf("a node_modules path is not a project file: got %v", got)
	}
}

// bts #91: a backticked Android component name with a slash read as a
// file, its 12-letter class name cut to a 10-letter "extension".
func TestCheckCodeReferences_ComponentNameIsNotAFile(t *testing.T) {
	got := fileRefs(t, "Start `com.example/.MainActivity` and `com.example.app/com.example.app.SettingsActivity`.\n")
	if len(got) != 0 {
		t.Errorf("a component name is not a file: got %v", got)
	}
}

// Case 5: a URL path in a command is not a file outside the project.  A
// path under a directory a machine has at its root still is, with or
// without an extension.
func TestCheckEvidenceLocation_URLPathIsNotAFile(t *testing.T) {
	root := t.TempDir()
	doc := filepath.Join(root, "fix-spec.md")
	_ = os.WriteFile(doc, []byte("## Known Uncertainties\n\n"+
		"### U-001: Does the list route return the file?\n"+
		"Opens-with: `curl -s localhost:4111 /agui/files/list`\n\n"+
		"### U-002: A probe in /tmp, no extension\n"+
		"Opens-with: `/tmp/probes/check`\n"), 0644)

	var claims []string
	for _, is := range CheckEvidenceLocation(doc, root) {
		claims = append(claims, is.Claim)
	}
	got := strings.Join(claims, "; ")
	if strings.Contains(got, "U-001") {
		t.Errorf("a URL path is not evidence outside the project: got %s", got)
	}
	if !strings.Contains(got, "U-002") {
		t.Errorf("a probe under /tmp is still outside the project: got %s", got)
	}
}
