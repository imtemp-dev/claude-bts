package template

import (
	"strings"
	"testing"
)

// bts #275 item 5, #293: `bts review import` records the user's rejections
// from the page's proposal documents, since rejecting every proposal sends
// no round; it can do that only when the skill exports them.  Every place
// the review-page skill tells the session to export a claude.ai page's
// collections names proposals beside rounds and notes, and a move goes to
// a local page, never to a new claude.ai artifact.
func TestReviewPageSkill_ExportsProposals(t *testing.T) {
	skill := readKit(t, ".claude/skills/bts-review-page/SKILL.md")
	for _, want := range []string{
		"ArtifactData `list` of `notes`, of `rounds` and of `proposals`",
		"Export rounds, notes and proposals to `.bts/local/features/{f}/review/export`",
		"export the claude.ai page's\n  rounds, notes and proposals and import them",
		"never to a new claude.ai artifact",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("the review-page skill must say %q", want)
		}
	}
	if strings.Contains(skill, "of `notes` and of `rounds`,") || strings.Contains(skill, "Export rounds and notes to") {
		t.Error("an export step still leaves proposals out")
	}
}
