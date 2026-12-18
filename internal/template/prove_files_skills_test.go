package template

import (
	"io/fs"
	"strings"
	"testing"
)

// bts #332: a journey's file list is built by following imports and the
// shared files a screen renders through, a hold is first checked for a
// listed file that reaches the change (widen and drive), the user's word
// is recorded with the state id the gate printed, and bts-implement
// follows the list rule and names each kept drive.
func TestProveSkills_FileListsHoldsAndKeptDrives(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	read := func(skill string) string {
		data, err := fs.ReadFile(fsys, ".claude/skills/"+skill+"/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(data)), " ")
	}
	prove := read("bts-prove")
	for _, want := range []string{
		"follow its imports among the recipe's files",
		"styles and themes, config, routes, and string or translation files",
		"takes a list that counts from its next drive",
		"first check whether a listed file reaches a changed one",
		"bts prove plan {id} --journey <name> --files <changed files>",
		"how you know the change does not reach the journey",
		"bts prove keep {id} --journey <name> --state <state> --answer",
	} {
		if !strings.Contains(prove, want) {
			t.Errorf("bts-prove does not say %q", want)
		}
	}
	for _, gone := range []string{"a journey already driven without one takes none", "render or call on the path"} {
		if strings.Contains(prove, gone) {
			t.Errorf("bts-prove still says %q", gone)
		}
	}
	implement := read("bts-implement")
	if strings.Contains(implement, "rerun `bts prove run` for any journey driven before the last code change") {
		t.Error("bts-implement still says to rerun every journey driven before the last code change")
	}
	for _, want := range []string{
		"driven on the current code, kept by the user's word, or deferred",
		"name each kept drive with its files",
	} {
		if !strings.Contains(implement, want) {
			t.Errorf("bts-implement does not say %q", want)
		}
	}
}
