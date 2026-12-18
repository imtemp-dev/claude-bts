package template

import (
	"io/fs"
	"strings"
	"testing"
)

// bts #322: the owner's choice of one pull request for the feature sat on
// the review page next to bts's per-item lines.  The review page skill
// records that choice as the feature's delivery setting.
func TestReviewPageSkill_OnePullRequestIsTheDeliverySetting(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(fsys, ".claude/skills/bts-review-page/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "bts feature delivery <f> single-pr --answer") {
		t.Error("the review page skill names `bts feature delivery <f> single-pr --answer` for a one-pull-request choice")
	}
}
