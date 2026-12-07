package template

import (
	"io/fs"
	"strings"
	"testing"
)

// bts #52: the verify loop calls /bts-verify and /bts-audit with
// `<doc> --scope full`.  /bts-verify takes the path alone for its commands
// since bb0d912, but /bts-audit still ran `bts graph paths $ARGUMENTS` and
// `carry-forward --doc $ARGUMENTS`, and both refused `--scope` (an
// agent-server-scale-out audit fork hit it two rounds running).  Each
// instrument says it takes a scope, and no command in it gets $ARGUMENTS
// whole.
func TestVerifyLoopInstruments_PassOnlyTheDocumentToCommands(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range []string{"bts-verify", "bts-audit"} {
		data, err := fs.ReadFile(fsys, ".claude/skills/"+skill+"/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, `argument-hint: "[file-path] [--scope full|delta|confirm]"`) {
			t.Errorf("%s: the argument hint names the scope the verify loop passes", skill)
		}
		inFence := false
		for i, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if inFence && strings.Contains(line, "$ARGUMENTS") {
				t.Errorf("%s:%d passes $ARGUMENTS, scope and all, to a command: %s", skill, i+1, strings.TrimSpace(line))
			}
		}
	}
}
