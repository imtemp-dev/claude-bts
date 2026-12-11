package feature

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// bts #151 and #264: the texts a coordinator, a manager and a worker follow
// say whose answer a decision holds, and name an item's --notes and
// --issue.  A coordinator's answer is marked "Decided within confirmation
// <n>:", and the worker records it with --by manager; the user's words
// with --by user.

func TestOrcaBrief_RecordsAnAnswerByWhoseItIs(t *testing.T) {
	var b bytes.Buffer
	if err := orcaBriefTmpl.Execute(&b, map[string]any{
		"Feature": "f-001-x", "Item": "i1", "Title": "one", "Type": "build", "Base": "main",
	}); err != nil {
		t.Fatal(err)
	}
	brief := b.String()
	for _, want := range []string{
		"Decided within confirmation N:",
		"decision resolve <recipe> <key> --by manager",
		"\"The user's answer: ...\" is the user's words, `--by user`",
		"ask the coordinator whose it is",
		"this item's notes and issue",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the worker brief must contain %q", want)
		}
	}
}

func TestFeatureSkills_MarkTheManagersAnswerAndNameNotesAndIssue(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for path, wants := range map[string][]string{
		"../template/templates/.claude/skills/bts-feature-orca/SKILL.md": {
			"Decided within confirmation <n>:", "The user's answer: <their words>", "--notes", "--issue", "show each item's notes",
		},
		"../multica/skills/bts-feature-manager.md": {
			"Decided within confirmation <n>:", "The user's answer: <their words>", "[--notes \"<plan>\"] [--issue <n>]", "items with their notes",
		},
		"../multica/skills/bts-feature-worker.md": {
			"Decided within confirmation N:", "decision resolve <recipe> <key> --by manager", "is recorded with `--by user`",
			"ask the manager whose it is", "this item's notes and issue",
		},
	} {
		text := read(path)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s must contain %q", path, want)
			}
		}
	}
}
