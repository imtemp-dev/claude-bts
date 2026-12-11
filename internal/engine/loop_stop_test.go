package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

const loopStopDraft = "# Draft\n\n## Overview\n\nText.\n"

// loopStopFixture is a recipe of type typ whose verify loop the round cap
// stopped: three full rounds on draft.md, each with the same two majors
// and a deferred minor, the third logged failed by verify.max_rounds=3.
func loopStopFixture(t *testing.T, typ string) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-stop"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(t, root, 3)
	h := writeHashed(t, filepath.Join(dir, "draft.md"), loopStopDraft)
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: "verify"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		logLoopRound(t, root, id, &state.VerifyLogEntry{Iteration: i, Major: 2, MinorDeferred: 1, Doc: "draft.md",
			FullPass: true, DocHash: h, Dimensions: []string{"verify", "audit"}, Status: "continue"}, i == 3)
	}
	if err := state.SaveVerifySnapshot(root, id, filepath.Join(dir, "draft.md")); err != nil {
		t.Fatal(err)
	}
	return root, id
}

func writeSettings(t *testing.T, root string, maxRounds int) {
	t.Helper()
	body := fmt.Sprintf("verify:\n  max_iterations: 0\n  max_rounds: %d\n", maxRounds)
	if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// logLoopRound records e with its findings in the ledger; capped marks it
// failed by the round cap.
func logLoopRound(t *testing.T, root, id string, e *state.VerifyLogEntry, capped bool) {
	t.Helper()
	if capped {
		e.Status, e.FailedBy, e.RoundCap = "failed", state.FailedByRoundCap, 3
	}
	reported := []state.ReportedFinding{
		{Severity: "major", Title: "retry bound unstated", Anchor: "retry"},
		{Severity: "major", Title: "lock order unstated", Anchor: "lock"},
	}
	if _, err := state.SyncFindings(root, id, e, reported, 0); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendVerifyLog(root, id, e); err != nil {
		t.Fatal(err)
	}
}

func readStop(t *testing.T, root, id string) LoopStop {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := ReadLoopStop(root, r)
	if !ok {
		t.Fatal("ReadLoopStop: the loop has not stopped")
	}
	return s
}

func owedIDs(t *testing.T, root, id string) []string {
	t.Helper()
	states, err := state.LoadFindings(root, id, "draft.md")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range states {
		if state.NotClosed(s.Status) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

var grantGateRe = regexp.MustCompile(`bts recipe override grant \S+ --gate (\S+)`)

func printedGrants(remedy string) []string {
	var gates []string
	for _, m := range grantGateRe.FindAllStringSubmatch(remedy, -1) {
		gates = append(gates, m[1])
	}
	return gates
}

// The grants are exactly the gates DONE names on the stopped round, each
// naming the round's open findings and no others, and the remedy ends with
// what comes after for the recipe's type.
func TestLoopStop_TheCapRemedyFitsTheRecipeType(t *testing.T) {
	for typ, tail := range map[string]string{
		"blueprint": "`/bts-implement r-stop`", "debug": "`/bts-implement r-stop`", "": "`/bts-implement r-stop`",
		"design": "A design recipe has no implement phase", "analyze": "An analyze recipe has no implement phase",
	} {
		root, id := loopStopFixture(t, typ)
		s := readStop(t, root, id)
		if !s.Spec || !s.ByCap || s.Refusal != nil {
			t.Fatalf("%q: stop = %+v, want the spec round stopped by the cap with grants open", typ, s)
		}
		remedy := s.Remedy()
		want := "verification_not_passed,convergence_budget,absence_is_not_closure"
		if got := strings.Join(printedGrants(remedy), ","); got != want {
			t.Errorf("%q: grants %s, want exactly %s:\n%s", typ, got, want, remedy)
		}
		ids := owedIDs(t, root, id)
		for _, g := range s.Grants {
			if strings.Join(g.Findings, ",") != strings.Join(ids, ",") {
				t.Errorf("%q: %s excuses %v, want the round's open findings %v", typ, g.Gate, g.Findings, ids)
			}
		}
		if !strings.Contains(remedy, tail) {
			t.Errorf("%q: the remedy does not end with %q:\n%s", typ, tail, remedy)
		}
		if (typ == "design" || typ == "analyze") && strings.Contains(remedy, "/bts-implement") {
			t.Errorf("%q has no implement phase:\n%s", typ, remedy)
		}
		if got := strings.Contains(remedy, "`bts sync-check r-stop`"); got != (typ == "blueprint") {
			t.Errorf("%q: the sync-check step is printed=%v, want it for a blueprint only:\n%s", typ, got, remedy)
		}
		if strings.Contains(remedy, "<bts>") || strings.Contains(s.Summary(), "<bts>") {
			t.Errorf("%q: a literal marker in the remedy (#204):\n%s", typ, remedy)
		}
		if strings.Index(remedy, "Copy draft.md to final.md") > strings.Index(remedy, "bts recipe override grant") {
			t.Errorf("%q: the grants come before final.md is written:\n%s", typ, remedy)
		}
	}
}

// A build or fix recipe's loop capped on a document its marker does not
// read (here draft.md): no grant, and the remedy goes on with the
// recipe's steps, not "start implementing", which the implement phases
// refuse before the marker (#217, #219).
func TestLoopStop_BuildAndFixCappedOnAnotherDocumentGrantNothing(t *testing.T) {
	for _, typ := range []string{"build", "fix"} {
		root, id := loopStopFixture(t, typ)
		s := readStop(t, root, id)
		remedy := s.Remedy()
		if s.Spec || len(printedGrants(remedy)) > 0 || strings.Contains(remedy, "start implementing") ||
			!strings.Contains(remedy, "go on with the recipe's steps to its completion marker") {
			t.Errorf("%q: want no grant and the recipe's steps, got:\n%s", typ, remedy)
		}
	}
}

// cappedOn is a recipe of type typ whose loop on doc the round cap
// stopped at round 3, each round with the same two majors in the ledger.
func cappedOn(t *testing.T, typ, doc string) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-stop"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(t, root, 3)
	h := writeHashed(t, filepath.Join(dir, doc), "# "+doc+"\n\nText.\n")
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: "falsify"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		logLoopRound(t, root, id, &state.VerifyLogEntry{Iteration: i, Major: 2, Doc: doc, FullPass: i == 1, DocHash: h,
			Dimensions: []string{"verify"}, Status: "continue"}, i == 3)
	}
	return root, id
}

// Issue #209: a build recipe whose review of final.md stopped at the cap
// had no exit.  The order grants build_review_clean on the text the last
// round read, naming the ledger's open findings, says the grant is the
// session's own, then DONE and implementing; once granted, it is in force.
func TestLoopStop_ABuildRecipeCappedOnFinalMdGrantsTheReviewGate(t *testing.T) {
	root, id := cappedOn(t, "build", "final.md")
	s := readStop(t, root, id)
	remedy := s.Remedy()
	if got := strings.Join(printedGrants(remedy), ","); got != "build_review_clean" {
		t.Fatalf("want one grant of build_review_clean, got %q:\n%s", got, remedy)
	}
	states, _ := state.LoadFindings(root, id, "final.md")
	for _, st := range states {
		if !strings.Contains(remedy, "--finding "+st.ID) {
			t.Errorf("the grant must name open finding %s:\n%s", st.ID, remedy)
		}
	}
	for _, want := range []string{
		"Leave final.md as round 3 read it",
		"--reason \"the round cap stopped final.md's review at round 3\"",
		"nobody approved it", "stay open in the findings ledger",
		"Emit the DONE marker", "`/bts-implement r-stop`",
	} {
		if !strings.Contains(remedy, want) {
			t.Errorf("want %q in:\n%s", want, remedy)
		}
	}
	for _, never := range []string{"Known Uncertainties", "start implementing"} {
		if strings.Contains(remedy, never) {
			t.Errorf("%q: the findings stay in the ledger and implementing starts at DONE:\n%s", never, remedy)
		}
	}
	if !strings.Contains(s.Summary(), "grant build_review_clean") {
		t.Errorf("the summary names the grant: %s", s.Summary())
	}
	if strings.Index(remedy, "bts recipe override grant") > strings.Index(remedy, "Emit the DONE marker") {
		t.Errorf("the grant comes before the marker:\n%s", remedy)
	}

	// Granted as printed, it is in force and the order says so.
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	var ids []string
	for _, st := range states {
		ids = append(ids, st.ID)
	}
	if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: "build_review_clean", Doc: "final.md", DocHash: h,
		Findings: ids, Reason: "the round cap stopped final.md's review at round 3"}); err != nil {
		t.Fatal(err)
	}
	s = readStop(t, root, id)
	if len(s.InForce) != 1 || len(printedGrants(s.Remedy())) != 0 || !strings.Contains(s.Remedy(), "Recorded: build_review_clean") {
		t.Errorf("granted, it is in force and the order names no grant:\n%s", s.Remedy())
	}
}

// A fix recipe whose review of fix-spec.md stopped at the cap: FIX DONE
// reads no round's findings, so nothing is granted; the order leaves
// fix-spec.md as the round read it, since rule 3 holds an edit at FIX DONE,
// and goes on with the recipe's steps.
func TestLoopStop_AFixRecipeCappedOnFixSpecLeavesItAndGoesOn(t *testing.T) {
	root, id := cappedOn(t, "fix", "fix-spec.md")
	s := readStop(t, root, id)
	remedy := s.Remedy()
	if len(printedGrants(remedy)) != 0 {
		t.Errorf("nothing is granted:\n%s", remedy)
	}
	for _, want := range []string{"Leave fix-spec.md as round 3 read it", "rule 3", "stay in the findings ledger",
		"`bts recipe findings list r-stop --doc fix-spec.md --open`", "implementing, testing and FIX DONE"} {
		if !strings.Contains(remedy, want) {
			t.Errorf("want %q in:\n%s", want, remedy)
		}
	}
	if strings.Contains(remedy, "Known Uncertainties") {
		t.Errorf("an entry in fix-spec.md is an edit rule 3 holds:\n%s", remedy)
	}
	if !strings.Contains(s.Summary(), "leave fix-spec.md as round 3 read it") {
		t.Errorf("the summary leaves fix-spec.md alone: %s", s.Summary())
	}
}

// A cap on another document does not hold DONE on draft.md: its remedy
// grants nothing and carries the findings into draft.md, while draft.md's
// own loop runs.  While draft.md's loop is stopped too, draft.md's stop is
// the one the printers read, and the other document's findings go to
// final.md, since an edit to draft.md would take it off the text its
// order grants on.
func TestLoopStop_ACapOnAnotherDocumentGrantsNothing(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	dir := state.RecipeDir(root, id)
	hd, _, _ := state.FileContentHash(filepath.Join(dir, "draft.md"))
	h := writeHashed(t, filepath.Join(dir, "wireframe.md"), "# Wireframe\n")
	wireframeCap := &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "wireframe.md", FullPass: true,
		DocHash: h, Dimensions: []string{"verify"}}
	logLoopRound(t, root, id, wireframeCap, true)

	s := readStop(t, root, id)
	if !s.Spec || s.Round.Doc != "draft.md" {
		t.Fatalf("both loops stopped: the stop read is round %d of %s, want draft.md's", s.Round.Iteration, s.Round.Doc)
	}
	r, _ := state.LoadRecipeState(root, id)
	other := LoopStopAt(root, r, *wireframeCap).Remedy()
	// The entries wait for the order's step 2: a final.md written before
	// it is one the order deletes (Fable round 4, S-C).
	if len(printedGrants(other)) > 0 || !strings.Contains(other, "go under final.md's '## Known Uncertainties'") ||
		!strings.Contains(other, "add them when that order's step 2 writes final.md, or to the final.md it wrote") ||
		!strings.Contains(other, "leaving draft.md as its round read it") {
		t.Errorf("wireframe.md capped while draft.md's loop is stopped: want its findings into the final.md step 2 writes, draft.md left:\n%s", other)
	}

	// draft.md's loop going again: a clean full round after the cap.
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 4, Doc: "draft.md", FullPass: true, DocHash: hd,
		Dimensions: []string{"verify", "audit"}, Status: "continue"}); err != nil {
		t.Fatal(err)
	}
	logLoopRound(t, root, id, &state.VerifyLogEntry{Iteration: 5, Major: 2, Doc: "wireframe.md", FullPass: true,
		DocHash: h, Dimensions: []string{"verify"}}, true)
	s = readStop(t, root, id)
	remedy := s.Remedy()
	if s.Spec || len(printedGrants(remedy)) > 0 || !strings.Contains(remedy, "Stop verifying wireframe.md") ||
		!strings.Contains(remedy, "draft.md's '## Known Uncertainties'") {
		t.Errorf("a cap on wireframe.md: want no grant, its findings into draft.md, got:\n%s", remedy)
	}
}

// A gate whose override is in force on the round is not granted again,
// and the remedy says the decision is recorded.  A revoked grant, or one
// pinned to another revision, is not in force.
func TestLoopStop_OnlyGrantsInForceCountAsRecorded(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	ids := owedIDs(t, root, id)
	grant := func(rec state.OverrideRecord) {
		t.Helper()
		rec.Timestamp = "2026-12-11T00:00:00Z"
		if err := state.AppendOverride(root, id, &rec); err != nil {
			t.Fatal(err)
		}
	}
	grant(state.OverrideRecord{Gate: "convergence_budget", Doc: "draft.md", DocHash: "sha256:other", Findings: ids, Reason: "stale"})
	grant(state.OverrideRecord{Gate: "absence_is_not_closure", Doc: "draft.md", DocHash: h, Findings: ids, Reason: "x"})
	grant(state.OverrideRecord{Gate: "absence_is_not_closure", Doc: "draft.md", Revoked: true, Reason: "taken back"})
	grant(state.OverrideRecord{Gate: "falsifier_assigned", Doc: "draft.md", DocHash: h, Reason: "not a round gate"})
	if s := readStop(t, root, id); len(s.InForce) != 0 || len(s.Grants) != 3 {
		t.Fatalf("stale, revoked and other gates' grants count as recorded: in force %v, grants %d", s.InForce, len(s.Grants))
	}

	grant(state.OverrideRecord{Gate: "verification_not_passed", Doc: "draft.md", DocHash: h, Findings: ids, Reason: "cap"})
	s := readStop(t, root, id)
	remedy := s.Remedy()
	if strings.Join(s.InForce, ",") != "verification_not_passed" || !strings.Contains(remedy, "are recorded (verification_not_passed)") {
		t.Fatalf("in force %v; remedy:\n%s", s.InForce, remedy)
	}
	if got := strings.Join(printedGrants(remedy), ","); got != "convergence_budget,absence_is_not_closure" {
		t.Errorf("grants %s, want the two not in force:\n%s", got, remedy)
	}
}

// Step 2 says where final.md stands: missing, written from this draft.md,
// or written from other text, which is deleted first.
func TestLoopStop_StepTwoReadsFinalMd(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	final := filepath.Join(state.RecipeDir(root, id), "final.md")
	for _, tc := range []struct {
		body, want string
	}{
		{"", "Copy draft.md to final.md"},
		{loopStopDraft + "\n## Known Uncertainties\n\n### U-001: retry\nOpens-with: go test\n", "final.md is draft.md with its '## Known Uncertainties'"},
		{"# Draft\n\n## Overview\n\nAn older text.\n\n## Known Uncertainties\n", "delete it, copy draft.md to final.md"},
	} {
		_ = os.Remove(final)
		if tc.body != "" {
			if err := os.WriteFile(final, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if remedy := readStop(t, root, id).Remedy(); !strings.Contains(remedy, tc.want) {
			t.Errorf("final.md %q: want %q in:\n%s", tc.body, tc.want, remedy)
		}
	}
}

// After an edit to draft.md no grant applies to the round: the remedy
// names the exits, the restore only when the snapshot is the round's text,
// and prints no grant.
func TestLoopStop_AnEditedDraftNamesTheExits(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	dir := state.RecipeDir(root, id)
	if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte(loopStopDraft+"\nedited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := readStop(t, root, id)
	remedy := s.Remedy()
	restore := "`cp .bts/local/recipes/r-stop/verify-snapshots/draft.md .bts/specs/recipes/r-stop/draft.md" + restoreLog("r-stop", "draft.md") + "`"
	if s.Refusal == nil || len(printedGrants(remedy)) > 0 || !strings.Contains(remedy, restore) ||
		!strings.Contains(remedy, "full verify round on the current text") {
		t.Fatalf("an edited draft: want the restore %s and the full round, no grant:\n%s", restore, remedy)
	}
	if err := os.WriteFile(state.VerifySnapshotPath(root, id, "draft.md"), []byte("# another text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if remedy := readStop(t, root, id).Remedy(); strings.Contains(remedy, "`cp ") {
		t.Errorf("a snapshot that is not the round's text is named as a restore:\n%s", remedy)
	}
}

// The restore writes where the round read the document, which need not be
// the recipe's directory.
func TestRestoreCommand_WritesWhereTheRoundReadIt(t *testing.T) {
	root, id, _, hDocs := roundSubjectFixture(t)
	docs := filepath.Join(root, "docs", "draft.md")
	if err := state.SaveVerifySnapshot(root, id, docs); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, docs, "# edited after the round\n")
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocPath: "docs/draft.md", DocHash: hDocs}
	want := "cp .bts/local/recipes/r-001-round/verify-snapshots/draft.md docs/draft.md" + restoreLog("r-001-round", "draft.md")
	if got := RestoreCommand(root, id, RoundSubject(root, id, e)); got != want {
		t.Errorf("restore = %q, want %q", got, want)
	}
}

// restoreLog is the step RestoreCommand appends: the copy is recorded as a
// restore of doc as it is made (issue #210).
func restoreLog(id, doc string) string {
	return " && bts recipe log " + id + " --action restore --output " + doc
}

// A path the shell would split is quoted, so the command runs as printed.
func TestRestoreCommand_QuotesAPathTheShellWouldSplit(t *testing.T) {
	root, id := t.TempDir(), "r-stop"
	doc := filepath.Join(root, "my docs", "draft.md")
	if err := os.MkdirAll(filepath.Dir(doc), 0o755); err != nil {
		t.Fatal(err)
	}
	h := writeHashed(t, doc, "# round text\n")
	if err := state.SaveVerifySnapshot(root, id, doc); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, doc, "# edited\n")
	e := &state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocPath: "my docs/draft.md", DocHash: h}
	want := "cp .bts/local/recipes/r-stop/verify-snapshots/draft.md 'my docs/draft.md'" + restoreLog("r-stop", "draft.md")
	if got := RestoreCommand(root, id, RoundSubject(root, id, e)); got != want {
		t.Errorf("restore = %q, want %q", got, want)
	}
}

// The grants name the round's document's open findings only: not one
// dismissed, and not another document's.
func TestLoopStop_GrantsNameOnlyTheRoundsOpenFindings(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	ids := owedIDs(t, root, id)
	if err := state.DismissFinding(root, id, ids[0], "not a defect"); err != nil {
		t.Fatal(err)
	}
	if _, err := state.SyncFindings(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md"},
		[]state.ReportedFinding{{Severity: "major", Title: "a wireframe gap", Anchor: "w"}}, 0); err != nil {
		t.Fatal(err)
	}
	for _, g := range readStop(t, root, id).Grants {
		if strings.Join(g.Findings, ",") != ids[1] {
			t.Errorf("%s excuses %v, want only %s", g.Gate, g.Findings, ids[1])
		}
	}
}

// A blueprint whose spec names an invariant with no falsifier owes that
// grant too, on final.md, so after step 2; open decisions and other edited
// documents come before the marker.
func TestLoopStop_FalsifierAndOtherBlockersAreListed(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	dir := state.RecipeDir(root, id)
	body := loopStopDraft + "\n## Invariants\n\nINV-1: one writer at a time.\n"
	h := writeHashed(t, filepath.Join(dir, "draft.md"), body)
	logLoopRound(t, root, id, &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "draft.md", FullPass: true, DocHash: h,
		Dimensions: []string{"verify", "audit"}}, true)
	hw := writeHashed(t, filepath.Join(dir, "wireframe.md"), "# Wireframe\n")
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md", FullPass: true,
		DocHash: hw, Status: "converged"}); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, filepath.Join(dir, "wireframe.md"), "# Wireframe, edited\n")
	// The wireframe round is the log's last and did not fail: the stop is
	// read on the draft.md round, as the DONE path reads it.
	if _, err := state.HoldDecision(root, id, &state.DecisionEvent{Key: "scope", Question: "q?", Status: "open"}); err != nil {
		t.Fatal(err)
	}
	s := readStop(t, root, id)
	if s.Round.Doc != "draft.md" || s.Round.Iteration != 4 {
		t.Fatalf("the stop is round %d of %s, want draft.md's round 4", s.Round.Iteration, s.Round.Doc)
	}
	remedy := s.Remedy()
	gates := printedGrants(remedy)
	// The note is a shell comment on its own line, so the grant line runs
	// as printed.
	if len(gates) != 4 || gates[3] != "falsifier_assigned" ||
		!regexp.MustCompile(`(?m)^\s*# after step 2, since it reads final\.md:\n\s*bts recipe override grant r-stop --gate falsifier_assigned --no-findings --reason "[^"]*"$`).MatchString(remedy) {
		t.Errorf("want the falsifier grant last, --no-findings, after step 2, its line ending at the reason:\n%s", remedy)
	}
	// Rule 3 on wireframe.md: a full round, or its verified text back; not
	// a delta round, which does not clear it.
	for _, want := range []string{"resolve the open decision scope",
		"run a full verify round on wireframe.md (rule 3 takes no override, and a delta round does not clear it), or put back the text its last full pass read " +
			"and record it with `bts recipe log r-stop --action restore --output wireframe.md`"} {
		if !strings.Contains(remedy, want) {
			t.Errorf("want %q before the marker:\n%s", want, remedy)
		}
	}
}

// Issue #199 review S4: another verified document that is gone is put
// back or written again, not verified as it is.
func TestLoopStop_AnotherDocumentThatIsGoneIsPutBack(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	wf := filepath.Join(state.RecipeDir(root, id), "wireframe.md")
	hw := writeHashed(t, wf, "# Wireframe\n")
	if err := state.SaveVerifySnapshot(root, id, wf); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md", FullPass: true,
		DocHash: hw, Status: "converged"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(wf); err != nil {
		t.Fatal(err)
	}
	s := readStop(t, root, id)
	snap, _ := filepath.Rel(root, state.VerifySnapshotPath(root, id, "wireframe.md"))
	want := "wireframe.md is missing: put back the text its last full pass read with `cp " + filepath.ToSlash(snap) +
		" .bts/specs/recipes/" + id + "/wireframe.md" + restoreLog(id, "wireframe.md") + "`, run from the project root, or write it again and run a full verify round on it"
	if remedy := s.Remedy(); !strings.Contains(remedy, want) || strings.Contains(remedy, "run a full verify round on wireframe.md") {
		t.Errorf("want %q before the marker, and no round on the file as it is:\n%s", want, remedy)
	}
	if left := strings.Join(s.left(), ", "); !strings.Contains(left, "wireframe.md put back") {
		t.Errorf("what is left names wireframe.md put back: %s", left)
	}

	// Without the snapshot, a restore made some other way is recorded with
	// the command the copy would have run (issue #210 review S2).
	if err := os.Remove(state.VerifySnapshotPath(root, id, "wireframe.md")); err != nil {
		t.Fatal(err)
	}
	want = "wireframe.md is missing: put back the text its last full pass read and record it with `bts recipe log " + id +
		" --action restore --output wireframe.md`, or write it again and run a full verify round on it"
	if remedy := readStop(t, root, id).Remedy(); !strings.Contains(remedy, want) {
		t.Errorf("no snapshot: want %q before the marker:\n%s", want, remedy)
	}
}

// The record names the recipe and the document as the shell reads them.
func TestRestoreRecord_QuotesWhatTheShellWouldSplit(t *testing.T) {
	if got, want := RestoreRecord("r 1", "it's a draft.md"), `bts recipe log 'r 1' --action restore --output 'it'\''s a draft.md'`; got != want {
		t.Errorf("record = %q, want %q", got, want)
	}
}

// Issue #199 review S4: with the round's document gone and the text the
// round read not restorable, the summary says to write it again, not to
// run a round on a current text there is not.
func TestLoopStop_TheRoundsDocumentGoneIsWrittenAgain(t *testing.T) {
	root, id := deltaCappedFixture(t)
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "draft.md")); err != nil {
		t.Fatal(err)
	}
	if sum := readStop(t, root, id).Summary(); !strings.Contains(sum, "write draft.md again and run one more full verify round on it") ||
		strings.Contains(sum, "current text") {
		t.Errorf("the summary must say to write draft.md again: %s", sum)
	}
}

// The refusal for a round whose document is gone names its way back:
// the snapshot's copy when it holds the round's text, else putting the
// text back by other means, or a new document and a full round.
func TestOverridePinFor_AMissingDocumentsWayBack(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	draft := filepath.Join(state.RecipeDir(root, id), "draft.md")
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	entries, err := state.ReadVerifyLog(root, id)
	if err != nil {
		t.Fatal(err)
	}
	remedy := func() string {
		t.Helper()
		_, err := OverridePinFor(root, id, "verification_not_passed", RoundSubject(root, id, &entries[len(entries)-1]))
		var refusal *PinRefusal
		if !errors.As(err, &refusal) {
			t.Fatalf("a round whose document is gone takes no grant, got %v", err)
		}
		return refusal.Remedy
	}
	snap, _ := filepath.Rel(root, state.VerifySnapshotPath(root, id, "draft.md"))
	if got, want := remedy(), "Put back the text the round read with `cp "+filepath.ToSlash(snap)+" .bts/specs/recipes/"+id+
		"/draft.md"+restoreLog(id, "draft.md")+"`, run from the project root, or write draft.md again, run a full verify round on it and grant on its findings."; got != want {
		t.Errorf("with the snapshot:\n got  %q\n want %q", got, want)
	}
	if err := os.Remove(state.VerifySnapshotPath(root, id, "draft.md")); err != nil {
		t.Fatal(err)
	}
	if got, want := remedy(), "Put back the text the round read and record it with `bts recipe log "+id+" --action restore --output draft.md`, "+
		"or write draft.md again, run a full verify round on it and grant on its findings."; got != want {
		t.Errorf("without it:\n got  %q\n want %q", got, want)
	}
}

// The same for a round's document edited since its full round: with no
// snapshot to copy from, the restore made some other way is recorded with
// the command the copy would have run (issue #210 review S2).
func TestOverridePinFor_AnEditedDocumentsWayBackIsRecorded(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	writeHashed(t, filepath.Join(state.RecipeDir(root, id), "draft.md"), "# Draft, edited after the round\n")
	if err := os.Remove(state.VerifySnapshotPath(root, id, "draft.md")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	entries, err := state.ReadVerifyLog(root, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = OverridePinFor(root, id, "verification_not_passed", RoundSubject(root, id, &entries[len(entries)-1]))
	var refusal *PinRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("an edited round document takes no grant, got %v", err)
	}
	if want := "Restore the text the round read and record it with `bts recipe log " + id + " --action restore --output draft.md`, " +
		"or run a full verify round on the current text and grant on its findings."; refusal.Remedy != want {
		t.Errorf("remedy:\n got  %q\n want %q", refusal.Remedy, want)
	}
}

// A document stale only because a document its round read changed has
// its verified text already: no restore clears it, only a full round.
func TestLoopStop_AStaleReviewIsClearedOnlyByAFullRound(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	dir := state.RecipeDir(root, id)
	hd := writeHashed(t, filepath.Join(dir, "domain.md"), "# Domain\n")
	hw := writeHashed(t, filepath.Join(dir, "wireframe.md"), "# Wireframe\n")
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md", FullPass: true,
		DocHash: hw, CitedHashes: map[string]string{"domain.md": hd}, Status: "converged"}); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, filepath.Join(dir, "domain.md"), "# Domain, edited\n")
	remedy := readStop(t, root, id).Remedy()
	line := ""
	for _, l := range strings.Split(remedy, "\n") {
		if strings.Contains(l, "on wireframe.md") {
			line = l
		}
	}
	if !strings.Contains(line, "run a full verify round on wireframe.md") || strings.Contains(line, "put back") {
		t.Errorf("wireframe.md's own text is its verified text: want the full round alone, got %q in:\n%s", line, remedy)
	}
	// The one-line summary names the same way out.
	if sum := readStop(t, root, id).Summary(); !strings.Contains(sum, "a full verify round on wireframe.md") {
		t.Errorf("the summary does not name the full round on wireframe.md: %s", sum)
	}
}

// Another document's restore writes where its last full pass read it,
// and says it discards the edits made since.
func TestLoopStop_AnotherDocumentIsRestoredWhereItsFullPassReadIt(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	doc := filepath.Join(root, "docs", "wireframe.md")
	if err := os.MkdirAll(filepath.Dir(doc), 0o755); err != nil {
		t.Fatal(err)
	}
	hw := writeHashed(t, doc, "# Wireframe\n")
	if err := state.SaveVerifySnapshot(root, id, doc); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendVerifyLog(root, id, &state.VerifyLogEntry{Iteration: 1, Doc: "wireframe.md", DocPath: "docs/wireframe.md",
		FullPass: true, DocHash: hw, Status: "converged"}); err != nil {
		t.Fatal(err)
	}
	writeHashed(t, doc, "# Wireframe, edited\n")
	remedy := readStop(t, root, id).Remedy()
	want := "`cp .bts/local/recipes/r-stop/verify-snapshots/wireframe.md docs/wireframe.md" + restoreLog("r-stop", "wireframe.md") + "`, run from the project root, " +
		"which discards the edits made since"
	if !strings.Contains(remedy, want) {
		t.Errorf("want the restore of wireframe.md where its full pass read it, %q, in:\n%s", want, remedy)
	}
}

// The budget asks the user first: the question is held, nothing granted
// before the answer, and the answer is each grant's reason.
func TestLoopStop_TheBudgetAsksBeforeGranting(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	dir := state.RecipeDir(root, id)
	h, _, _ := state.FileContentHash(filepath.Join(dir, "draft.md"))
	e := &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "draft.md", FullPass: true, DocHash: h,
		Dimensions: []string{"verify", "audit"}, Status: "failed", FailedBy: state.FailedByConvergence, Budget: 3}
	if _, err := state.SyncFindings(root, id, e, []state.ReportedFinding{
		{Severity: "major", Title: "retry bound unstated", Anchor: "retry"},
		{Severity: "major", Title: "lock order unstated", Anchor: "lock"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendVerifyLog(root, id, e); err != nil {
		t.Fatal(err)
	}
	s := readStop(t, root, id)
	remedy := s.Remedy()
	if s.ByCap || !strings.Contains(remedy, "bts recipe decision hold r-stop") || !strings.Contains(remedy, "grant nothing before they answer") {
		t.Fatalf("the budget's remedy does not ask first:\n%s", remedy)
	}
	if strings.Contains(remedy, "round cap verify.max_rounds") || !strings.Contains(remedy, `--reason "<the user's answer>"`) {
		t.Errorf("the budget's grants must take the user's answer as reason:\n%s", remedy)
	}
}

// At the cap the session grants the overrides itself, with the cap as the
// reason.  The order tells it to say so to the user plainly: it granted
// them, nobody approved them, and the open findings are in final.md's
// Known Uncertainties; nothing calls them approved.  At the budget the
// user's answer is the decision, and the order says nothing of the kind.
func TestLoopStop_TheCapTellsTheUserNobodyApprovedTheGrants(t *testing.T) {
	notice := "In your message to the user, say plainly that you granted these overrides yourself because the round cap " +
		"was reached, that nobody approved them, and that the open findings are recorded under final.md's " +
		"'## Known Uncertainties'.  Do not call them approved.  (If the user granted them, or told you to, say that instead.)"
	note := "tell the user you granted the overrides yourself because the round cap was reached, that nobody approved them, " +
		"and that the open findings are in final.md's Known Uncertainties"
	approvedOnlyIn := func(t *testing.T, kind, text, allowed string) {
		t.Helper()
		if rest := strings.ReplaceAll(text, allowed, ""); strings.Contains(strings.ToLower(rest), "approv") {
			t.Errorf("%s calls the grants approved outside the notice:\n%s", kind, text)
		}
	}
	for _, typ := range []string{"blueprint", "design", "analyze", "debug", ""} {
		root, id := loopStopFixture(t, typ)
		s := readStop(t, root, id)
		remedy, summary := s.Remedy(), s.Summary()
		if !strings.Contains(remedy, notice) {
			t.Errorf("%q: the cap's order does not tell the session what to say about its grants:\n%s", typ, remedy)
		}
		// It is part of the step that emits the marker, where the session
		// writes to the user, after the grants it speaks of.
		at := strings.Index(remedy, notice)
		if at < strings.LastIndex(remedy, "bts recipe override grant") || at < strings.Index(remedy, "emit the DONE marker.") ||
			at > strings.Index(remedy, "To fix findings instead") {
			t.Errorf("%q: the notice is not in the step that emits the DONE marker:\n%s", typ, remedy)
		}
		approvedOnlyIn(t, "the remedy", remedy, notice)
		if !strings.Contains(summary, note) {
			t.Errorf("%q: the summary does not carry the notice: %s", typ, summary)
		}
		approvedOnlyIn(t, "the summary", summary, note)

		// With the grants in force the order still ends with it.
		r, _ := state.LoadRecipeState(root, id)
		for _, g := range s.Grants {
			if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: g.Gate, Doc: s.Round.Doc, DocHash: s.Round.DocHash,
				Findings: g.Findings, Reason: "round cap", Timestamp: "2026-12-11T00:00:00Z"}); err != nil {
				t.Fatal(err)
			}
		}
		s, _ = ReadLoopStop(root, r)
		if len(s.InForce) == 0 || !strings.Contains(s.Remedy(), notice) || !strings.Contains(s.Summary(), note) {
			t.Errorf("%q: with the grants in force (%v), the order and summary still carry the notice:\n%s\n%s",
				typ, s.InForce, s.Remedy(), s.Summary())
		}
	}

	// The budget: the user's answer is each grant's reason.
	root, id := loopStopFixture(t, "blueprint")
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	logLoopRound(t, root, id, &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "draft.md", FullPass: true, DocHash: h,
		Dimensions: []string{"verify", "audit"}, Status: "failed", FailedBy: state.FailedByConvergence, Budget: 3}, false)
	s := readStop(t, root, id)
	noNotice := func(t *testing.T, kind string, s LoopStop) {
		t.Helper()
		if text := s.Remedy() + "\n" + s.Summary(); strings.Contains(strings.ToLower(text), "approv") {
			t.Errorf("%s speaks of approval:\n%s", kind, text)
		}
	}
	if s.ByCap {
		t.Fatal("the budget round reads as a cap stop")
	}
	noNotice(t, "the budget's order", s)
	// The user's answer granted: the order goes on, and says nothing of
	// grants nobody approved.
	for _, g := range s.Grants {
		if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: g.Gate, Doc: s.Round.Doc, DocHash: s.Round.DocHash,
			Findings: g.Findings, Reason: "finish with them open", Timestamp: "2026-12-11T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	if s = readStop(t, root, id); len(s.InForce) == 0 {
		t.Fatal("the budget's grants are not in force")
	}
	noNotice(t, "the budget's order with the user's grants in force", s)

	// A build or fix recipe, and a cap on another document, grant nothing.
	for _, typ := range []string{"build", "fix"} {
		root, id := loopStopFixture(t, typ)
		noNotice(t, typ+"'s cap", readStop(t, root, id))
	}
	root, id = loopStopFixture(t, "blueprint")
	hw := writeHashed(t, filepath.Join(state.RecipeDir(root, id), "wireframe.md"), "# Wireframe\n")
	wf := &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "wireframe.md", FullPass: true, DocHash: hw, Dimensions: []string{"verify"}}
	logLoopRound(t, root, id, wf, true)
	r, _ := state.LoadRecipeState(root, id)
	noNotice(t, "a cap on wireframe.md", LoopStopAt(root, r, *wf))
}

// The summary is one line a JSON string carries as is, for every kind.
func TestLoopStop_TheSummaryIsOneLine(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	summaries := []string{readStop(t, root, id).Summary()}
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "draft.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	summaries = append(summaries, readStop(t, root, id).Summary())
	root, id = loopStopFixture(t, "build")
	summaries = append(summaries, readStop(t, root, id).Summary())
	root, id = deltaCappedFixture(t)
	summaries = append(summaries, readStop(t, root, id).Summary())
	root, id = unscopedCappedFixture(t)
	summaries = append(summaries, readStop(t, root, id).Summary())
	for _, s := range summaries {
		if strings.ContainsAny(s, "\n\"<>") {
			t.Errorf("summary is not one plain line: %q", s)
		}
	}
}

// deltaCappedFixture is loopStopFixture with a fourth round, a delta round
// on draft.md edited since its full passes, logged failed by the cap.
func deltaCappedFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = loopStopFixture(t, "blueprint")
	writeSettings(t, root, 4)
	h := writeHashed(t, filepath.Join(state.RecipeDir(root, id), "draft.md"), loopStopDraft+"\nedited before round 4\n")
	e := &state.VerifyLogEntry{Iteration: 4, Major: 2, Doc: "draft.md", DocHash: h, Dimensions: []string{"verify", "audit"}}
	logLoopRound(t, root, id, e, true)
	return root, id
}

// unscopedCappedFixture is a recipe whose rounds recorded no document and
// no revision (logged without --doc), the third failed by the cap.
func unscopedCappedFixture(t *testing.T) (root, id string) {
	t.Helper()
	root, id = t.TempDir(), "r-stop"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(t, root, 3)
	writeHashed(t, filepath.Join(dir, "draft.md"), loopStopDraft)
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "design", Phase: "verify"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		e := &state.VerifyLogEntry{Iteration: i, Major: 2, Status: "continue"}
		if i == 3 {
			e.Status, e.FailedBy, e.RoundCap = "failed", state.FailedByRoundCap, 3
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	return root, id
}

// [ROUND CAP]'s headline says another round is not the answer only where
// the order applies; where no override can apply to the round, the way
// out (a restore, or one more full round) comes first.
func TestLoopStop_TheHeadlineFollowsTheWayOut(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	if h := readStop(t, root, id).CapHeadline(); !strings.Contains(h, "another round is not the answer") {
		t.Errorf("at the cap: %q", h)
	}
	for name, fixture := range map[string]func(*testing.T) (string, string){
		"capped on a delta round on edited text": deltaCappedFixture,
		"capped on a round with no revision":     unscopedCappedFixture,
	} {
		root, id = fixture(t)
		if h := readStop(t, root, id).CapHeadline(); strings.Contains(h, "another round is not the answer") ||
			!strings.Contains(h, "the way out below comes first") {
			t.Errorf("%s, whose way out is a full round: %q", name, h)
		}
	}
}

// A restore is offered only where the round's text passes rule 3 too: the
// round's revision is the one rule 3 counts as verified.  After a delta
// round on edited text, the way out is the full round alone, in the
// remedy and the summary.
func TestLoopStop_ARestoreIsOfferedOnlyWhereItClearsRuleThree(t *testing.T) {
	root, id := deltaCappedFixture(t)
	dir := state.RecipeDir(root, id)
	round4, _ := os.ReadFile(filepath.Join(dir, "draft.md"))

	for _, tc := range []struct{ name, text string }{
		{"rule 3 holds the round's text", string(round4)},
		{"edited after the round", string(round4) + "\nedited after the cap\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte(tc.text), 0o644); err != nil {
			t.Fatal(err)
		}
		s := readStop(t, root, id)
		remedy, summary := s.Remedy(), s.Summary()
		if s.Refusal == nil || strings.Contains(remedy, "Restore") || strings.Contains(remedy, "`cp ") ||
			!strings.Contains(remedy, "full verify round on the current text") {
			t.Errorf("%s: want the full round alone, no restore:\n%s", tc.name, remedy)
		}
		if strings.Contains(summary, "restore") || !strings.Contains(summary, "run one more full verify round on the current text") {
			t.Errorf("%s: the summary must name the same way out: %q", tc.name, summary)
		}
		if strings.Contains(remedy, "Delete final.md") {
			t.Errorf("%s: no final.md was written, so none is to delete:\n%s", tc.name, remedy)
		}
	}

	// A restorable round with final.md written: deleting final.md belongs to
	// the full-round exit only, since after the restore it is still right.
	root, id = loopStopFixture(t, "blueprint")
	dir = state.RecipeDir(root, id)
	draft, _ := os.ReadFile(filepath.Join(dir, "draft.md"))
	writeHashed(t, filepath.Join(dir, "final.md"), string(draft)+"\n## Known Uncertainties\n\n### U-001: retry\nOpens-with: go test\n")
	if err := os.WriteFile(filepath.Join(dir, "draft.md"), append(draft, []byte("\nedited\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	s := readStop(t, root, id)
	if remedy := s.Remedy(); !strings.Contains(remedy, "`cp ") ||
		!strings.Contains(remedy, "If you run the full round instead of restoring, delete final.md as well") {
		t.Errorf("restorable, final.md written: want the restore, and final.md deleted on the full round only:\n%s", remedy)
	}
	if summary := s.Summary(); !strings.Contains(summary, "restore its text or run one more full verify round") {
		t.Errorf("restorable: the summary must offer the restore: %q", summary)
	}
}

// A round that recorded no revision cannot be recorded again at the cap
// (the same content): the way out is one more full round recorded with
// its document.
func TestLoopStop_ARoundWithNoRevisionTakesAFullRoundWithItsDocument(t *testing.T) {
	root, id := unscopedCappedFixture(t)
	s := readStop(t, root, id)
	remedy := s.Remedy()
	want := "--doc .bts/specs/recipes/r-stop/draft.md --scope full"
	if s.Refusal == nil || strings.Contains(remedy, "Record the round again") || !strings.Contains(remedy, want) ||
		len(printedGrants(remedy)) > 0 {
		t.Errorf("no revision recorded: want one more full round with %q, no grant:\n%s", want, remedy)
	}
	if summary := s.Summary(); !strings.Contains(summary, "recorded with --doc") {
		t.Errorf("the summary must name the same way out: %q", summary)
	}
}

// A round whose block listed no findings array leaves the ledger nothing
// to name: the grants take --no-findings, which grant accepts, and step 2
// says where the findings are, rather than print a placeholder that is not
// a command.
func TestLoopStop_AnEmptyLedgerGrantsWithNoFindings(t *testing.T) {
	root, id := t.TempDir(), "r-stop"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(t, root, 3)
	h := writeHashed(t, filepath.Join(dir, "draft.md"), loopStopDraft)
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "design", Phase: "verify"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		e := &state.VerifyLogEntry{Iteration: i, Major: 2, Doc: "draft.md", FullPass: true, DocHash: h,
			Dimensions: []string{"verify", "audit"}, Status: "continue"}
		if i == 3 {
			e.Status, e.FailedBy, e.RoundCap = "failed", state.FailedByRoundCap, 3
		}
		if err := state.AppendVerifyLog(root, id, e); err != nil {
			t.Fatal(err)
		}
	}
	remedy := readStop(t, root, id).Remedy()
	if strings.Contains(remedy, "<F-") || !strings.Contains(remedy, "--gate verification_not_passed --no-findings") ||
		!strings.Contains(remedy, "the ledger holds no open finding on draft.md to name") {
		t.Errorf("an empty ledger: want --no-findings and step 2 naming where the findings are:\n%s", remedy)
	}
}

// Past the spec loop the stop is history: DONE passed, and nothing is
// left of the order.
func TestLoopStop_AfterDoneNothingIsStopped(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	for _, phase := range []string{"finalize", "implement", "complete"} {
		if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "blueprint", Phase: phase}); err != nil {
			t.Fatal(err)
		}
		r, _ := state.LoadRecipeState(root, id)
		if _, ok := ReadLoopStop(root, r); ok {
			t.Errorf("phase %s: the loop still reads as stopped", phase)
		}
	}
}

// Where the order does not apply, DONE's convergence_budget block says
// what holds: a raised cap lets the next round run, and otherwise the
// protocol's order, not a precheck that does not print it there.
func TestSpecRoundGates_TheCapBodyFitsWhereItIsRead(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	body := func() string {
		_, fails, _ := SpecRoundGates(root, id)
		for _, f := range fails {
			if f.Gate == "convergence_budget" {
				return f.Body
			}
		}
		t.Fatal("no convergence_budget failure on a capped round")
		return ""
	}
	if b := body(); strings.Contains(b, "assess-precheck") || !strings.Contains(b, "Another round is not the answer") {
		t.Errorf("at the cap: %q", b)
	}
	writeSettings(t, root, 9)
	if b := body(); strings.Contains(b, "assess-precheck") || !strings.Contains(b, "verify.max_rounds is now 9") ||
		!strings.Contains(b, "run the next verify round") {
		t.Errorf("cap raised to 9: %q", b)
	}
}

// A spec stop the raised cap lifted gives way to another document's stop
// that still holds, and that stop's remedy reads draft.md's loop as
// running: its findings go into draft.md, as draft.md's own rounds judge
// any edit.
func TestLoopStop_ALiftedSpecStopGivesWayToAnotherDocument(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	writeSettings(t, root, 9)
	h := writeHashed(t, filepath.Join(state.RecipeDir(root, id), "wireframe.md"), "# Wireframe\n")
	wf := &state.VerifyLogEntry{Iteration: 1, Major: 2, Doc: "wireframe.md", FullPass: true, DocHash: h,
		Dimensions: []string{"verify"}, Status: "failed", FailedBy: state.FailedByConvergence}
	logLoopRound(t, root, id, wf, false)

	s := readStop(t, root, id)
	if s.Round.Doc != "wireframe.md" || s.Lifted != "" {
		t.Fatalf("the stop read is round %d of %s (lifted %q), want wireframe.md's budget stop", s.Round.Iteration, s.Round.Doc, s.Lifted)
	}
	if remedy := s.Remedy(); strings.Contains(remedy, "stopped loop prints") {
		t.Errorf("draft.md's loop runs again under the raised cap, yet the remedy sends wireframe.md's findings to its order:\n%s", remedy)
	}
	r, _ := state.LoadRecipeState(root, id)
	capped := *wf
	capped.FailedBy, capped.RoundCap = state.FailedByRoundCap, 1
	writeSettings(t, root, 1)
	if remedy := LoopStopAt(root, r, capped).Remedy(); !strings.Contains(remedy, "stopped loop prints") {
		t.Errorf("with draft.md's cap back in force, wireframe.md's findings go to final.md:\n%s", remedy)
	}
	// A cap of 4 lifts draft.md's (3 rounds, capped at 3) and holds a
	// wireframe.md round capped at 4.
	writeSettings(t, root, 4)
	capped.RoundCap = 4
	if remedy := LoopStopAt(root, r, capped).Remedy(); strings.Contains(remedy, "stopped loop prints") ||
		!strings.Contains(remedy, "draft.md's '## Known Uncertainties'") {
		t.Errorf("draft.md's cap lifted, wireframe.md's holding: its findings go into draft.md:\n%s", remedy)
	}
}

// Raising verify.max_rounds above the rounds recorded lifts the stop.
func TestLoopStop_ARaisedCapLiftsIt(t *testing.T) {
	root, id := loopStopFixture(t, "blueprint")
	writeSettings(t, root, 9)
	if s := readStop(t, root, id); s.Lifted != "9" {
		t.Errorf("max_rounds raised to 9: Lifted = %q", s.Lifted)
	}
}
