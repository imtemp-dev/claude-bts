package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// restoresLogged counts the changelog's restores of doc.
func restoresLogged(t *testing.T, root, id, doc string) int {
	t.Helper()
	entries, _ := state.ReadChangelog(root, id)
	n := 0
	for _, e := range entries {
		if e.Action == "restore" && e.Output == doc {
			n++
		}
	}
	return n
}

// Issue #210 review S3: a restore record excuses the edits logged before
// it in doctor's flow check, so `--action restore` is recorded only once
// the document is back where its rounds read it, as the text rule 3 counts
// as verified.  A restore that did not happen, put back other text, or
// names a document no full round verified, logs nothing.
func TestRecipeLog_ARestoreIsRecordedOnlyWithTheVerifiedTextBack(t *testing.T) {
	id := "r-restore-check"
	root, _ := capRecipe(t, id, "blueprint", "full")
	draft := writeRecipeFile(t, root, id, "draft.md", "# Draft\n\n## Overview\n\nEdited after the cap.\n")
	for _, c := range []struct {
		name  string
		setup func()
		doc   string
		want  string
	}{
		{"other text", func() {}, "draft.md", "is not the text its rounds verified"},
		{"no full round", func() {}, "wireframe.md", "no full verify round of wireframe.md"},
		{"no document", func() {}, "", "needs --output"},
		{"a path, other text", func() {}, ".bts/specs/recipes/" + id + "/draft.md", "is not the text its rounds verified"},
		{"missing", func() {
			if err := os.Remove(filepath.Join(root, draft)); err != nil {
				t.Fatal(err)
			}
		}, "draft.md", "is not at .bts/specs/recipes/" + id + "/draft.md"},
	} {
		c.setup()
		args := []string{id, "--action", "restore"}
		if c.doc != "" {
			args = append(args, "--output", c.doc)
		}
		if out := runRecipeLog(t, root, args...); !strings.Contains(out, c.want) {
			t.Errorf("%s: want the refusal %q, got:\n%s", c.name, c.want, out)
		}
	}
	if out := runRecipeLog(t, root, id, "--action", "restore", "--output", "draft.md", "--doc-type", "spec"); !strings.Contains(out, "--doc-type does not apply") {
		t.Errorf("a restore registers no document: want --doc-type refused, got:\n%s", out)
	}
	if n := restoresLogged(t, root, id, "draft.md") + restoresLogged(t, root, id, "wireframe.md"); n != 0 {
		t.Fatalf("a refused restore logged %d record(s)", n)
	}

	snap, err := os.ReadFile(state.VerifySnapshotPath(root, id, "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeRecipeFile(t, root, id, "draft.md", string(snap))
	out := runRecipeLog(t, root, id, "--action", "restore", "--output", "draft.md")
	if n := restoresLogged(t, root, id, "draft.md"); n != 1 {
		t.Errorf("the verified text is back: want one restore of draft.md logged, got %d:\n%s", n, out)
	}
}
