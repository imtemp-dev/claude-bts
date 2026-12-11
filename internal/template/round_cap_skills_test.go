package template

import (
	"io/fs"
	"strings"
	"testing"
)

// bts #29: at the round cap a recipe follows the order `bts recipe log`
// prints, which writes final.md from the unedited draft.md with the open
// findings under its Known Uncertainties.  Each recipe whose DONE is the
// spec path says so where its loop stops, and its Finalize step keeps
// that final.md instead of copying draft.md over it.
func TestRoundCapSkills_FollowThePrintedOrderAndKeepItsFinal(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range []string{"bts-recipe-blueprint", "bts-recipe-design", "bts-recipe-analyze", "bts-recipe-debug"} {
		data, err := fs.ReadFile(fsys, ".claude/skills/"+skill+"/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(data)), " ")
		for _, want := range []string{
			"[ROUND CAP]",
			"follow the order `bts recipe log` printed",
			// The budget's finish-with-them-open path writes the same
			// final.md, so Finalize keeps it there too (Fable round 3, N-g).
			"unless a stopped loop's order ([ROUND CAP], or finishing open after [CONVERGENCE FAILED]) already wrote final.md from this draft.md",
			// The way out comes first where no override can apply (the
			// Fable review's finding 1).
			"the way out first",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", skill, want)
			}
		}
		if strings.Contains(text, "Move the open findings to") {
			t.Errorf("%s still gives the edit-first remedy", skill)
		}
	}

	data, err := fs.ReadFile(fsys, ".claude/rules/bts-verification-protocol.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(data)), " ")
	// The order is the protocol's to state: the round cap's paragraph does
	// not send a project to a source file it does not have.
	if strings.Contains(text, "internal/engine/loop_stop.go") {
		t.Error("bts-verification-protocol.md § Convergence cites loop_stop.go for the order")
	}
	for _, want := range []string{"leave draft.md as the capped round read it", "grant nothing before the answer",
		"the way out first", "only the full round clears rule 3"} {
		if !strings.Contains(text, want) {
			t.Errorf("bts-verification-protocol.md § Convergence does not say %q", want)
		}
	}
}
