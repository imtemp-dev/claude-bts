package template

import (
	"strings"
	"testing"
)

// bts #312: repeatable --amends (#310) shipped without the schema listing
// amends_also or the fix recipe skill naming the repeat.
func TestAmendsRepeat_SchemaAndFixSkillNameIt(t *testing.T) {
	schema := readKit(t, ".claude/rules/bts-schema.md")
	if !strings.Contains(schema, "`amends_also`") {
		t.Error("bts-schema.md lists amends_also")
	}
	skill := readKit(t, ".claude/skills/bts-recipe-fix/SKILL.md")
	if !strings.Contains(skill, "--amends r-a --amends r-b") || !strings.Contains(skill, "keeps its drift warning") {
		t.Error("bts-recipe-fix names the repeated --amends and that an untouched target keeps its warning")
	}
}
