package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #294 item 3: feature pr printed and recorded the base bts had
// recorded (the branch the item was stacked on) after a coordinator moved
// the pull request to main on GitHub, and --closes and --body-append did
// nothing to a pull request already open.

// The pull request's base on GitHub is the one recorded and printed.
func TestOpenPR_BaseMovedOnGitHub(t *testing.T) {
	s := stackedPair(t)
	turn := s.gh.byHead["me/NA-turn"]
	s.gh.baseOfURL = map[string]string{turn: "master"} // moved by hand on GitHub
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	pr, created, err := feature.OpenDraftPR(s.wb, s.fid, s.i2)
	if err != nil || created {
		t.Fatalf("a push to the open pull request: %+v %v %v", pr, created, err)
	}
	if pr.ShownBase() != "master" {
		t.Errorf("the line names GitHub's base: %q", pr.ShownBase())
	}
	// The record keeps where bts stacked it: dispatch reads it to ask for a
	// restack once the item under it merged.
	if pr.Base != "me/NA-door" {
		t.Errorf("the record keeps the stacked base: %q", pr.Base)
	}
}

// A body edit that fails after a rebased push keeps the push's record, so
// a later restack replays from where the rebase put the commits.
func TestOpenPR_FailedBodyEditKeepsTheRebaseRecord(t *testing.T) {
	s := stackedPair(t)
	commitFile(t, s.wb, "turn-z.txt", "z\n")
	if _, _, err := feature.OpenDraftPR(s.wb, s.fid, s.i2); err != nil {
		t.Fatal(err)
	}
	// Rebase onto a newer door, then push with --body-append while the body
	// cannot be read.
	commitFile(t, s.wa, "door-late.txt", "late\n")
	if _, _, err := feature.OpenDraftPR(s.wa, s.fid, s.i1); err != nil {
		t.Fatal(err)
	}
	gitT(t, s.wb, "fetch", "-q", "origin")
	gitT(t, s.wb, "rebase", "-q", "origin/me/NA-door")
	s.gh.failBodies = 1
	if _, _, err := feature.OpenDraftPRWith(s.wb, s.fid, s.i2, feature.PROptions{BodyAppend: "device runs"}); err == nil || !strings.Contains(err.Error(), "body could not be updated") {
		t.Fatalf("the body edit fails after the push: %v", err)
	}
	ad := filepath.Join(s.dir, feature.ItemsDir, s.i2, "a1")
	var list []feature.RestackRecord
	if err := state.ReadJSON(filepath.Join(ad, feature.RestackFile), &list); err != nil || len(list) == 0 {
		t.Fatalf("the rebased push is recorded before the body edit: %v %v", list, err)
	}
	if got := gitT(t, s.bare, "log", "--format=%s", "me/NA-door..me/NA-turn"); !strings.Contains(got, "turn-z") {
		t.Errorf("the push went through: %s", got)
	}
}

// --closes and --body-append add what the open pull request's body lacks,
// once: the same command again changes nothing.
func TestOpenPR_BodyAppendAndClosesOnAnOpenPullRequest(t *testing.T) {
	_, main, fid, _, items, gh := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wa, "door.txt", "door\n")
	complete(t, wa, id)
	pr, created, err := feature.OpenDraftPR(wa, fid, items[0])
	if err != nil || !created {
		t.Fatal(err)
	}
	commitFile(t, wa, "door2.txt", "door2\n")
	o := feature.PROptions{Closes: []int{42}, BodyAppend: "Device runs: all journeys passed on the iPhone 15 simulator."}
	got, created, err := feature.OpenDraftPRWith(wa, fid, items[0], o)
	if err != nil || created || !got.BodyEdited {
		t.Fatalf("the open pull request's body is updated: %+v %v %v", got, created, err)
	}
	body := gh.bodies[0]
	if !strings.HasPrefix(body, "Closes #42\n") || !strings.HasSuffix(strings.TrimSpace(body), o.BodyAppend) {
		t.Errorf("Closes before, the text after: %q", body)
	}
	if !strings.Contains(gh.edits[len(gh.edits)-1], "pr edit "+pr.URL+" --body-file -") {
		t.Errorf("edited with gh pr edit: %v", gh.edits)
	}
	// Again: nothing to add.
	commitFile(t, wa, "door3.txt", "door3\n")
	edits := len(gh.edits)
	got, _, err = feature.OpenDraftPRWith(wa, fid, items[0], o)
	if err != nil || got.BodyEdited || len(gh.edits) != edits {
		t.Errorf("the same text again changes nothing: %+v %v %v", got, err, gh.edits[edits:])
	}
	if strings.Count(gh.bodies[0], o.BodyAppend) != 1 || strings.Count(gh.bodies[0], "Closes #42") != 1 {
		t.Errorf("each appears once: %q", gh.bodies[0])
	}
	// A body GitHub stores with CRLF line ends still holds the text.
	gh.bodies[0] = strings.ReplaceAll(gh.bodies[0], "\n", "\r\n")
	commitFile(t, wa, "door3b.txt", "b\n")
	if got, _, err = feature.OpenDraftPRWith(wa, fid, items[0], o); err != nil || got.BodyEdited {
		t.Errorf("CRLF line ends do not read as missing text: %+v %v", got, err)
	}
	// A plain push edits no body.
	commitFile(t, wa, "door4.txt", "door4\n")
	if got, _, err = feature.OpenDraftPR(wa, fid, items[0]); err != nil || got.BodyEdited || len(gh.edits) != edits {
		t.Errorf("a push without --closes or --body-append leaves the body: %+v %v", got, err)
	}
}

// The item's own issue is written when bts opens the pull request; on one
// already open, --body-append adds only the text it names.
func TestOpenPR_TheItemsIssueIsNotAddedToAnOpenBody(t *testing.T) {
	_, main, fid, dir, items, gh := prSetup(t)
	if err := feature.EditItem(dir, items[0], feature.ItemSpec{Issue: ptrInt(77)}); err != nil {
		t.Fatal(err)
	}
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wa, "door.txt", "door\n")
	complete(t, wa, id)
	if _, _, err := feature.OpenDraftPR(wa, fid, items[0]); err != nil {
		t.Fatal(err)
	}
	gh.bodies[0] = "a teammate rewrote it" // no Closes #77 any more
	commitFile(t, wa, "door2.txt", "door2\n")
	if _, _, err := feature.OpenDraftPRWith(wa, fid, items[0], feature.PROptions{BodyAppend: "device runs"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gh.bodies[0], "Closes #77") || !strings.Contains(gh.bodies[0], "device runs") {
		t.Errorf("only what was named is added: %q", gh.bodies[0])
	}
}

func ptrInt(n int) *int { return &n }

// A pull request bts adopts (a teammate's draft on the branch, #50) takes
// what --closes and --body-append name.
func TestOpenPR_AdoptedPullRequestTakesTheBodyOptions(t *testing.T) {
	_, main, fid, _, items, gh := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, wa, "door.txt", "door\n")
	complete(t, wa, id)
	gitT(t, wa, "push", "-q", "origin", "HEAD:refs/heads/agent/bts-worker/aaa")
	gh.byHead["agent/bts-worker/aaa"] = "https://github.com/org/app/pull/1"
	gh.bodies = append(gh.bodies, "teammate's body")
	pr, created, err := feature.OpenDraftPRWith(wa, fid, items[0], feature.PROptions{Closes: []int{42}, BodyAppend: "device runs"})
	if err != nil || created || pr.URL != "https://github.com/org/app/pull/1" || !pr.BodyEdited {
		t.Fatalf("the teammate's pull request is adopted and its body updated: %+v %v %v", pr, created, err)
	}
	if !strings.HasPrefix(gh.bodies[0], "Closes #42\n") || !strings.Contains(gh.bodies[0], "teammate's body") || !strings.Contains(gh.bodies[0], "device runs") {
		t.Errorf("what was named is added to the teammate's body: %q", gh.bodies[0])
	}
}
