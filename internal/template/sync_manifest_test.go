package template

import (
	"io/fs"
	"strings"
	"testing"
)

// bts #43: /bts-sync told the session to register final.pre-sync.md in
// manifest.json by hand, a record bts owns, right below a line saying the
// sync log registers it.  `bts recipe log --action sync` now does.
func TestSyncSkill_LeavesTheManifestToRecipeLog(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(fsys, ".claude/skills/bts-sync/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "manifest.json") {
		t.Error("bts-sync must not send the session to manifest.json; bts recipe log registers its documents")
	}
	if !strings.Contains(text, "final.pre-sync.md") || !strings.Contains(text, "--action sync") {
		t.Error("bts-sync still makes the backup and logs the sync")
	}
}
