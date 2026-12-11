package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// reviewRound is one round of a build recipe's review of final.md for
// buildReviewRounds: its scope, the majors it found (the same two in the
// ledger each time), the revision it read ("" records none), and the rule
// that stopped the loop on it, if any.
type reviewRound struct {
	full     bool
	majors   int
	hash     string
	failedBy string
}

// buildReviewRounds is a build recipe ready for DONE but for its review of
// final.md, with the rounds given logged on it under settings.  It returns
// final.md's revision and the ledger's findings on it.
func buildReviewRounds(t *testing.T, settings string, rounds func(h string) []reviewRound) (root, id, h string, findings []string) {
	t.Helper()
	root, id = setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte(settings), 0644); err != nil {
		t.Fatal(err)
	}
	h = writeAndHash(t, filepath.Join(state.RecipeDir(root, id), "final.md"), "# Build spec\n")
	for i, r := range rounds(h) {
		e := &state.VerifyLogEntry{Iteration: i + 1, Doc: "final.md", Major: r.majors, FullPass: r.full, DocHash: r.hash,
			Dimensions: []string{"verify"}, Status: "continue", FailedBy: r.failedBy}
		switch r.failedBy {
		case state.FailedByRoundCap:
			e.Status, e.RoundCap = "failed", 3
		case state.FailedByConvergence:
			e.Status, e.Budget = "failed", 2
		}
		reported := []state.ReportedFinding{
			{Severity: "major", Title: "retry bound unstated", Anchor: "retry"},
			{Severity: "major", Title: "lock order unstated", Anchor: "lock"},
		}[:r.majors]
		if _, err := state.SyncFindings(root, id, e, reported, 0); err != nil {
			t.Fatal(err)
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	states, err := state.LoadFindings(root, id, "final.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range states {
		if state.NotClosed(st.Status) {
			findings = append(findings, st.ID)
		}
	}
	return root, id, h, findings
}

const (
	capSettings    = "verify:\n  max_iterations: 0\n  max_rounds: 3\n"
	budgetSettings = "verify:\n  max_iterations: 2\n  max_rounds: 0\n"
)

// hintOf is the next-step hint for the recipe as the session sees it.
func hintOf(t *testing.T, root, id string) string {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return nextStepHint(root, r)
}

// Issue #209's review, 209-S3: a review that stopped converging puts the
// two ways to the user, and the grant waits for their answer, which is its
// reason; the session does not grant it itself, as it does at the cap.
func TestBuildDone_AConvergenceStopPutsTheChoiceToTheUser(t *testing.T) {
	root, id, h, findings := buildReviewRounds(t, budgetSettings, func(h string) []reviewRound {
		return []reviewRound{{full: true, majors: 2, hash: h}, {majors: 2, hash: h}, {majors: 2, hash: h, failedBy: state.FailedByConvergence}}
	})
	out := buildDone(t, root)
	if out.Decision != "block" {
		t.Fatal("a stopped review with majors open holds DONE")
	}
	for _, want := range []string{"stopped converging at round 3", "bts recipe decision hold " + id,
		"--gate build_review_clean --finding ", "--reason \"<the user's answer>\"",
		"review final.md again at full scope"} {
		if !strings.Contains(out.Reason, want) {
			t.Errorf("the budget's order must say %q:\n%s", want, out.Reason)
		}
	}
	for _, never := range []string{"granted build_review_clean yourself", "the round cap stopped"} {
		if strings.Contains(out.Reason, never) {
			t.Errorf("the budget's order is not the cap's, but says %q:\n%s", never, out.Reason)
		}
	}
	if hint := hintOf(t, root, id); !strings.Contains(hint, "stopped converging") || !strings.Contains(hint, "decision hold") {
		t.Errorf("the hint is the stop's own line, got %q", hint)
	}
	if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: "build_review_clean", Doc: "final.md", DocHash: h,
		Findings: findings, Reason: "the user chose to finish with them open"}); err != nil {
		t.Fatal(err)
	}
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("with the user's answer granted DONE passes, blocked with:\n%s", out.Reason)
	}
}

// 209-S3 the other way: a grant made while the review runs on is read by
// no gate.  The stop hook says so instead of passing DONE under it.
func TestBuildDone_AGrantOffAStopIsNotRead(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, false, false)
	grantReview(t, root, id, h, findings)
	out := buildDone(t, root)
	if out.Decision != "block" {
		t.Fatal("an override of build_review_clean before the review stops must not carry DONE")
	}
	if !strings.Contains(out.Reason, "found 0 critical and 2 major") || !strings.Contains(out.Reason, "does not apply: final.md's review loop is not stopped") {
		t.Errorf("the block is the gate's own advice, and says why the override does not apply:\n%s", out.Reason)
	}
}

// Once the owner raises the cap, the review may run on, and the grant made
// at the cap is read no more: the gate's own advice holds again.
func TestBuildDone_ALiftedCapReadsNoGrant(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, true, false)
	grantReview(t, root, id, h, findings)
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte("verify:\n  max_iterations: 0\n  max_rounds: 6\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out := buildDone(t, root)
	if out.Decision != "block" || strings.Contains(out.Reason, "bts recipe override grant") {
		t.Fatalf("a lifted cap leaves the gate's own advice and no grant, got %q:\n%s", out.Decision, out.Reason)
	}
	if !strings.Contains(out.Reason, "does not apply") {
		t.Errorf("the block says why the grant on record does not apply:\n%s", out.Reason)
	}
}

// 209-S4: a round on another document after the capped review does not
// hide the order; build_review_clean reads final.md's last round.
func TestBuildDone_ARoundOnAnotherDocumentAfterTheCapKeepsTheOrder(t *testing.T) {
	root, id, _, _ := buildCappedFixture(t, true, false)
	hw, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "wireframe.md"))
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md", FullPass: true, DocHash: hw,
		Dimensions: []string{"verify"}, Status: "continue"}); err != nil {
		t.Fatal(err)
	}
	grant := "bts recipe override grant " + id + " --gate build_review_clean"
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, grant) {
		t.Errorf("DONE's block is still the cap's order with its grant:\n%s", out.Reason)
	}
	if blind := blindStop(t, root); blind.Decision != "block" || !strings.Contains(blind.Reason, grant) {
		t.Errorf("the turn does not end silently past the capped review:\n%s", blind.Reason)
	}
}

// The other usual way to the cap: three full reviews, each leaving
// majors.  The grant covers a full review's findings as it covers a
// delta's.
func TestBuildDone_ACappedRunOfFullReviewsGoesOnUnderTheGrant(t *testing.T) {
	root, id, h, findings := buildReviewRounds(t, capSettings, func(h string) []reviewRound {
		return []reviewRound{{full: true, majors: 2, hash: h}, {full: true, majors: 2, hash: h},
			{full: true, majors: 2, hash: h, failedBy: state.FailedByRoundCap}}
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "bts recipe override grant "+id) {
		t.Fatalf("the cap's order names the grant:\n%s", out.Reason)
	}
	grantReview(t, root, id, h, findings)
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("under the grant DONE passes, blocked with:\n%s", out.Reason)
	}
}

// The grant excuses what the review found, not the record: a last delta
// round that recorded no revision still holds DONE.
func TestBuildDone_TheGrantDoesNotExcuseADeltaThatRecordedNoRevision(t *testing.T) {
	root, id, _, findings := buildReviewRounds(t, capSettings, func(h string) []reviewRound {
		return []reviewRound{{full: true, majors: 2, hash: h}, {majors: 2, hash: h}, {majors: 2, failedBy: state.FailedByRoundCap}}
	})
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	grantReview(t, root, id, h, findings)
	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "recorded no revision") {
		t.Fatalf("a delta that recorded no revision holds DONE whatever is granted, got %q:\n%s", out.Decision, out.Reason)
	}
}

// A block about the record comes before the stop's order: a review of
// only delta rounds is held for its full one, and no grant is offered,
// since no grant would get DONE past it.
func TestBuildDone_ARecordBlockNamesNoGrantAtTheCap(t *testing.T) {
	root, _, _, _ := buildReviewRounds(t, capSettings, func(h string) []reviewRound {
		return []reviewRound{{majors: 2, hash: h}, {majors: 2, hash: h}, {majors: 2, hash: h, failedBy: state.FailedByRoundCap}}
	})
	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "only delta reviews") || strings.Contains(out.Reason, "override grant") {
		t.Fatalf("only delta reviews hold DONE before any grant, got %q:\n%s", out.Decision, out.Reason)
	}
}

// 209-B2: the next-step hint and assess-precheck read the same answer as
// DONE: the stop's order before the grant, and every gate holding under it.
func TestBuildSpecGate_TheHintAndThePrecheckReadTheStopAndTheGrant(t *testing.T) {
	root, id, h, findings := buildCappedFixture(t, true, false)
	r, _ := state.LoadRecipeState(root, id)
	gate, reason := BuildSpecGate(root, r)
	if gate != "build_review_clean" || !strings.Contains(reason, "bts recipe override grant "+id+" --gate build_review_clean") {
		t.Fatalf("the precheck's gate is the stop's order with its grant, got %s:\n%s", gate, reason)
	}
	if strings.Contains(reason, "review final.md again") {
		t.Errorf("the precheck does not send a stopped review into another round:\n%s", reason)
	}
	if hint := hintOf(t, root, id); !strings.Contains(hint, "stopped at the round cap") || strings.Contains(hint, "review final.md again") {
		t.Errorf("the hint is the stop's line, got %q", hint)
	}
	grantReview(t, root, id, h, findings)
	if gate, reason := BuildSpecGate(root, r); gate != "" {
		t.Errorf("under the grant every build gate holds, got %s: %s", gate, reason)
	}
	if hint := hintOf(t, root, id); !strings.Contains(hint, "Every build gate holds") || !strings.Contains(hint, "under the override in force") {
		t.Errorf("the hint says DONE is next, under the override, got %q", hint)
	}
}
