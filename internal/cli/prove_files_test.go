package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #271: one edit to any code file made every driven journey stale, the
// ones it could not affect included.  A journey may name the files it
// depends on before it is driven: only an edit to those makes it stale,
// and an edit outside them holds the gate until the journey is driven
// again or the user says it need not be.

const passDrive = `mkdir -p .verify && printf '{"checks":[{"check":"ok","pass":true}]}' > .verify/verdict.json`

// filesProject: a build recipe whose tasks name src/a.js and src/b.js,
// with journeys a and b planned.
func filesProject(t *testing.T) (root, id string) {
	t.Helper()
	root = newModeProject(t)
	writeGraphFile(t, root, "src/a.js", "a v1\n")
	writeGraphFile(t, root, "src/b.js", "b v1\n")
	var err error
	id, err = executeRecipeCreate(root, "build", "two screens", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	tasks := `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "src/a.js"}, {"id": "t2", "file": "src/b.js"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644)
	return root, id
}

func drive(t *testing.T, root, id, journey string) {
	t.Helper()
	j, err := executeProveRun(root, id, journey, passDrive, nil, ".verify/verdict.json", 30, io.Discard)
	if err != nil || !j.Passed() {
		t.Fatalf("drive %s: %+v %v", journey, j, err)
	}
}

// stateNow is the state id the gate prints for the journey's files asked
// about now, or "" when it asks about none.
func stateNow(t *testing.T, root, id, journey string) string {
	t.Helper()
	rec, _ := state.LoadProveRecord(root, id)
	hash, _ := engine.CodeHash(root, id)
	if rec == nil || rec.Journeys[journey] == nil {
		return ""
	}
	fr := engine.JourneyStale(root, id, rec.Journeys[journey], hash)
	if len(fr.Kept) == 0 {
		return ""
	}
	return engine.KeepStateID(root, fr.Kept)
}

// keepNow keeps the journey with the state the gate shows now, as an
// agent that asked the user about the files as they are does.
func keepNow(t *testing.T, root, id, journey, answer string) ([]string, error) {
	t.Helper()
	s := stateNow(t, root, id, journey)
	if s == "" {
		s = "none"
	}
	return executeProveKeep(root, id, journey, s, answer)
}

func gate(t *testing.T, root, id string) string {
	t.Helper()
	rec, _ := state.LoadProveRecord(root, id)
	hash, _ := engine.CodeHash(root, id)
	return engine.CheckAppProvenAt(root, rec, hash, id)
}

func TestProveFiles_OnlyAListedFileMakesItStale(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	if _, err := executeProvePlanWith(root, id, []string{"b"}, "", "", nil, []string{"src/b.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	drive(t, root, id, "b")
	rec, _ := state.LoadProveRecord(root, id)
	if j := rec.Journeys["a"]; state.ImplHashOf(j.RunFiles) != j.Run.CodeHash {
		t.Errorf("the drive's files are those behind its hash: %v", j.RunFiles)
	}

	writeGraphFile(t, root, "src/b.js", "b v2\n")
	got := gate(t, root, id)
	if !strings.Contains(got, "the code changed after b (src/b.js) was driven") {
		t.Errorf("b is stale, naming its file: %q", got)
	}
	if strings.Contains(got, "the code changed after a") || strings.Contains(got, "b (src/b.js), a") {
		t.Errorf("a does not depend on src/b.js and is not stale: %q", got)
	}
	// a's list left src/b.js out: the gate asks for the user's word on it.
	if !strings.Contains(got, "files outside its list changed after a (src/b.js; state "+stateNow(t, root, id, "a")+") was driven") {
		t.Errorf("a's drive is held for the user's word: %q", got)
	}
}

// The user's word keeps a drive for the files as they are; a later edit
// to them asks again, and a new drive answers it.
func TestProveFiles_TheUsersWordKeepsADrive(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	if _, err := keepNow(t, root, id, "a","it does"); err == nil || !strings.Contains(err.Error(), "needs no word") {
		t.Errorf("nothing outside the list changed: no word to record: %v", err)
	}
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if _, err := keepNow(t, root, id, "a",""); err == nil {
		t.Error("the user's words are required")
	}
	files, err := keepNow(t, root, id, "a","Yes, the alignment fix does not reach the a screen.")
	if err != nil || strings.Join(files, ",") != "src/b.js" {
		t.Fatalf("kept for src/b.js: %v %v", files, err)
	}
	if got := gate(t, root, id); got != "" {
		t.Errorf("the kept drive passes: %q", got)
	}
	if l := proveAlready(root, id, "a", passDrive, nil, ".verify/verdict.json"); l == "" {
		t.Error("--resume skips a drive the gate accepts")
	}
	writeGraphFile(t, root, "src/b.js", "b v3\n")
	if got := gate(t, root, id); !strings.Contains(got, "files outside its list changed after a (src/b.js;") {
		t.Errorf("a later edit asks again: %q", got)
	}
	writeGraphFile(t, root, "src/a.js", "a v2\n")
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a (src/a.js) was driven") {
		t.Errorf("an edit to a listed file makes it stale: %q", got)
	}
	if _, err := keepNow(t, root, id, "a","keep it"); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Errorf("a stale drive is not kept by a word: %v", err)
	}
	drive(t, root, id, "a")
	if got := gate(t, root, id); got != "" {
		t.Errorf("a new drive answers it: %q", got)
	}
}

// A journey with no list is stale on any edit, as before, now naming the
// file; one recorded before the files were kept falls back to the hash.
func TestProveFiles_NoListAsBefore(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlan(root, id, []string{"a"}, "", ""); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a (src/b.js) was driven") {
		t.Errorf("stale on any edit, naming it: %q", got)
	}
	// An old drive record: no files kept, a list or not.
	_ = state.UpdateProveRecord(root, id, func(rec *state.ProveRecord) error {
		rec.Journeys["a"].RunFiles, rec.Journeys["a"].Files = nil, []string{"src/a.js"}
		return nil
	})
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a was driven") {
		t.Errorf("an old record is judged by its hash: %q", got)
	}
}

// A file the code covers now that the drive did not record makes it stale,
// with or without other edits and after a keep: nothing says the drive saw
// it.
func TestProveFiles_AFileAddedAfterTheDrive(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if _, err := keepNow(t, root, id, "a","the b change does not reach a"); err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "src/c.js", "c v1\n")
	tasks := `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "src/a.js"}, {"id": "t2", "file": "src/b.js"}, {"id": "t3", "file": "src/c.js"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644)
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a (") || !strings.Contains(got, "src/c.js") {
		t.Errorf("a file added after the drive and its keep makes it stale, named: %q", got)
	}
	if l := proveAlready(root, id, "a", passDrive, nil, ".verify/verdict.json"); l != "" {
		t.Errorf("--resume drives it again: %q", l)
	}
}

// --resume does not skip a drive the gate holds for the user's word, and a
// new drive clears an earlier word.
func TestProveFiles_ResumeAndANewDrive(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if l := proveAlready(root, id, "a", passDrive, nil, ".verify/verdict.json"); l != "" {
		t.Errorf("--resume does not skip a drive held for the user's word: %q", l)
	}
	if _, err := keepNow(t, root, id, "a","fine"); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	rec, _ := state.LoadProveRecord(root, id)
	if rec.Journeys["a"].Kept != nil {
		t.Error("a new drive clears the earlier word")
	}
}

// Whose word keeps a drive: the user's, with words; a passing drive only.
func TestProveFiles_KeepIsTheUsersWord(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	if _, err := keepNow(t, root, id, "a","ok"); err == nil || !strings.Contains(err.Error(), "no passing drive") {
		t.Errorf("an undriven journey has nothing to keep: %v", err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if _, err := keepNow(t, root, id, "a","Decided within confirmation 2: no need"); err == nil || !strings.Contains(err.Error(), "the user's word") {
		t.Errorf("the coordinator's mark is refused: %v", err)
	}
	if _, err := keepNow(t, root, id, "a","The user's answer:"); err == nil || !strings.Contains(err.Error(), "no words after it") {
		t.Errorf("a user mark with no words is refused: %v", err)
	}
	if _, err := keepNow(t, root, id, "a","The user's answer: yes, keep it"); err != nil {
		t.Errorf("the user's relayed words are taken: %v", err)
	}
}

// A prompt-guarded invariant's guard files count as listed: an edit to
// them makes the journey stale, and no word keeps it.
func TestProveFiles_PromptGuardFilesCountAsListed(t *testing.T) {
	root, id := filesProject(t)
	writeGraphFile(t, root, "skills/x/SKILL.md", "follow this\n")
	tasks := `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "src/a.js"}, {"id": "t2", "file": "src/b.js"}, {"id": "t3", "file": "skills/x/SKILL.md"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644)
	_ = state.SaveBuildEvidence(root, id, &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "pytest t.py", Mutation: &state.MutationRun{Files: []string{"skills/x/SKILL.md"}}},
	}})
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", []string{"INV-001"}, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "skills/x/SKILL.md", "follow this, changed\n")
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a (skills/x/SKILL.md) was driven") {
		t.Errorf("an edit to the guard is stale, not kept: %q", got)
	}
	if _, err := keepNow(t, root, id, "a","fine"); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Errorf("no word keeps a drive past its guard: %v", err)
	}
}

// What --files takes: files the code hash covers, before the first drive,
// only widening.
func TestProveFiles_PlanRefusals(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/typo.js"}); err == nil || !strings.Contains(err.Error(), "not among the code files") {
		t.Errorf("a file the hash does not cover is refused: %v", err)
	}
	if _, err := executeProvePlanWith(root, id, nil, "", "", nil, []string{"src/a.js"}); err == nil {
		t.Error("--files needs a journey")
	}
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	rec, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/b.js"})
	if err != nil || strings.Join(rec.Journeys["a"].Files, ",") != "src/a.js,src/b.js" {
		t.Errorf("a list only widens: %v %v", rec.Journeys["a"].Files, err)
	}
	// A fix recipe's fingerprint is the whole tree.
	fix, _ := executeRecipeCreate(root, "fix", "a bug", "", "", false)
	if _, err := executeProvePlanWith(root, fix, []string{"x"}, "", "", nil, []string{"src/a.js"}); err == nil || !strings.Contains(err.Error(), "whole project") {
		t.Errorf("a fix recipe takes no list: %v", err)
	}
}

// bts #331: a journey driven once with no list, its drive failed or
// stale, takes a list; that drive saw none, so the journey is judged with
// none until it is driven again.
func TestProveFiles_AListOnADrivenJourneyCountsFromItsNextDrive(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlan(root, id, []string{"a"}, "", ""); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	rec, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"})
	if err != nil {
		t.Fatalf("a driven journey takes a list: %v", err)
	}
	if j := rec.Journeys["a"]; !j.FilesPending || strings.Join(j.Files, ",") != "src/a.js" {
		t.Errorf("the list waits for the next drive: %+v", j)
	}
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if got := gate(t, root, id); !strings.Contains(got, "the code changed after a (src/b.js) was driven") {
		t.Errorf("judged with no list until driven again: %q", got)
	}
	if _, err := keepNow(t, root, id, "a", "fine"); err == nil || !strings.Contains(err.Error(), "next drive") {
		t.Errorf("no word keeps a drive its list did not shape: %v", err)
	}
	drive(t, root, id, "a")
	rec, _ = state.LoadProveRecord(root, id)
	if rec.Journeys["a"].FilesPending {
		t.Error("the next drive puts the list in force")
	}
	writeGraphFile(t, root, "src/b.js", "b v3\n")
	if got := gate(t, root, id); !strings.Contains(got, "files outside its list changed after a (src/b.js;") {
		t.Errorf("from its next drive the list holds: %q", got)
	}
}

// bts #330: keep reads the marks decisions read, refusing an answer that
// names a confirmation or carries a scope or spec mark.
func TestProveFiles_KeepReadsTheDecisionMarks(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	for _, answer := range []string{
		"Decided (within confirmation 2): no need to drive it again",
		"Spec confirmed by the user: looks good",
		"Scope confirmed by the user: fine",
	} {
		if _, err := keepNow(t, root, id, "a", answer); err == nil {
			t.Errorf("%q is not the user's word on a drive", answer)
		}
	}
	rec, _ := state.LoadProveRecord(root, id)
	if rec.Journeys["a"].Kept != nil {
		t.Error("nothing was recorded")
	}
}

// bts #330: the gate names the state of the files it asks about; keep
// refuses that id once they moved, so an answer is never stretched over
// an edit made after the user was asked.
func TestProveFiles_KeepRefusesFilesThatMovedAfterTheAsk(t *testing.T) {
	root, id := filesProject(t)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	asked := stateNow(t, root, id, "a")
	got := gate(t, root, id)
	if !strings.Contains(got, "state "+asked) || !strings.Contains(got, "--state <state>") {
		t.Errorf("the gate prints the state and the keep command takes it: %q", got)
	}
	// bts #332: the hold names the widen path before the user's word.
	if !strings.Contains(got, "bts prove plan "+id+" --journey <name> --files <changed files>") {
		t.Errorf("the gate names the widen command: %q", got)
	}
	if _, err := executeProveKeep(root, id, "a", "", "fine"); err == nil || !strings.Contains(err.Error(), "--state") {
		t.Errorf("--state is required: %v", err)
	}
	writeGraphFile(t, root, "src/b.js", "b v3\n")
	if _, err := executeProveKeep(root, id, "a", asked, "the b change does not reach a"); err == nil || !strings.Contains(err.Error(), "moved after the user was asked") {
		t.Errorf("an answer for v2 does not keep v3: %v", err)
	}
	if _, err := executeProveKeep(root, id, "a", stateNow(t, root, id, "a"), "the b change does not reach a"); err != nil {
		t.Errorf("asked again about the files as they are: %v", err)
	}
}

// bts #330: a second edit after a keep asks only about what the earlier
// word does not cover, and the new word keeps both.
func TestProveFiles_TheReAskNamesOnlyWhatIsNotKept(t *testing.T) {
	root, id := filesProject(t)
	writeGraphFile(t, root, "src/c.js", "c v1\n")
	tasks := `{"recipe_id": "` + id + `", "tasks": [{"id": "t1", "file": "src/a.js"}, {"id": "t2", "file": "src/b.js"}, {"id": "t3", "file": "src/c.js"}]}`
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), []byte(tasks), 0644)
	if _, err := executeProvePlanWith(root, id, []string{"a"}, "", "", nil, []string{"src/a.js"}); err != nil {
		t.Fatal(err)
	}
	drive(t, root, id, "a")
	writeGraphFile(t, root, "src/b.js", "b v2\n")
	if _, err := keepNow(t, root, id, "a", "b does not reach a"); err != nil {
		t.Fatal(err)
	}
	writeGraphFile(t, root, "src/c.js", "c v2\n")
	got := gate(t, root, id)
	if !strings.Contains(got, "after a (src/c.js;") || strings.Contains(got, "src/b.js") {
		t.Errorf("the re-ask names only src/c.js: %q", got)
	}
	files, err := keepNow(t, root, id, "a", "c does not reach a either")
	if err != nil || strings.Join(files, ",") != "src/c.js" {
		t.Fatalf("kept for src/c.js: %v %v", files, err)
	}
	if got := gate(t, root, id); got != "" {
		t.Errorf("both words keep the drive: %q", got)
	}
	rec, _ := state.LoadProveRecord(root, id)
	k := rec.Journeys["a"].Kept
	if len(k.Files) != 2 || len(k.Earlier) != 1 || k.Earlier[0].Answer != "b does not reach a" {
		t.Errorf("the new word carries the earlier one's files and keeps it: %+v", k)
	}
}
