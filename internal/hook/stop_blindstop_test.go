package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// recordVerification marks the recipe's CURRENT verification.md as the
// one the verify-log already accounts for, by stamping its content hash
// onto every recorded round — what `bts recipe log --from-verification`
// does for real. This is the state the unrecorded-verification gate
// reads, and it is deliberately not an mtime: mtime says when this
// checkout materialised the file, not which verification it holds.
func recordVerification(t *testing.T, root, recipeID string) {
	t.Helper()
	hash, ok, err := state.FileContentHash(
		filepath.Join(state.RecipeDir(root, recipeID), "verification.md"))
	if err != nil || !ok {
		t.Fatalf("hash verification.md: err=%v exists=%v", err, ok)
	}
	entries, err := state.ReadVerifyLog(root, recipeID)
	if err != nil {
		t.Fatalf("read verify-log: %v", err)
	}
	for i := range entries {
		entries[i].VerificationHash = hash
	}
	writeVerifyLog(t, root, recipeID, entries)
}

// writeVerification replaces verification.md's content, standing in for
// a fresh verification round.
func writeVerification(t *testing.T, root, recipeID, content string) {
	t.Helper()
	path := filepath.Join(state.RecipeDir(root, recipeID), "verification.md")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write verification.md: %v", err)
	}
}

// blindStop runs the Stop hook with no completion marker.
func blindStop(t *testing.T, root string) *HookOutput {
	t.Helper()
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, SessionID: "s-1"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	return out
}

// A recipe mid-loop with open findings is the NORMAL state. Stopping for
// the day must stay possible — the backstop is not "you have work left".
func TestBlindStop_OpenFindingsAlone_Allows(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 2, Major: 1, Doc: "draft.md", Status: "continue",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("mid-loop open findings must not block a turn end, got: %s", out.Reason)
	}
}

// C: the convergence budget was exhausted. Ending quietly means the next
// session resumes as if the loop had not given up.
func TestBlindStop_ConvergenceFailed_Blocks(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 4, Critical: 1, Major: 2, Doc: "draft.md", Status: "failed",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	out := blindStop(t, root)
	if out.Decision != "block" {
		t.Fatal("convergence failure must not end the turn silently")
	}
	if !strings.Contains(out.Reason, "verify.max_iterations=3") {
		t.Errorf("reason must name the budget it failed under, got: %s", out.Reason)
	}
	if !strings.Contains(out.Reason, "draft.md") {
		t.Errorf("reason must name the document, got: %s", out.Reason)
	}
}

// A: a verification ran but was never recorded. verify-log is what every
// downstream gate reads, so an unlogged round is invisible work.
func TestBlindStop_UnloggedVerification_Blocks(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now().Add(-time.Hour)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 1, Doc: "draft.md", Status: "continue",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)
	// A second round rewrote verification.md and was never logged.
	writeVerification(t, root, recipeID, "round 2: 1 critical remains")

	out := blindStop(t, root)
	if out.Decision != "block" {
		t.Fatal("a verification the log does not account for must block")
	}
	if !strings.Contains(out.Reason, "--from-verification") {
		t.Errorf("reason must give the recovery command, got: %s", out.Reason)
	}
}

// verification.md with no verify-log at all is the same class: a round
// that was never recorded.
func TestBlindStop_VerificationWithNoLog_Blocks(t *testing.T) {
	root, _ := setupStopRoot(t)

	out := blindStop(t, root)
	if out.Decision != "block" {
		t.Fatal("verification.md with no verify-log must block")
	}
	if !strings.Contains(out.Reason, "verify-log.jsonl") {
		t.Errorf("reason must explain what is missing, got: %s", out.Reason)
	}
}

// bts #26: verify and audit run as one batch, recorded as one round with
// --merge.  The verify fork returns first and the orchestrator writes its
// block to verification.md; while the audit fork of the same batch is
// still running, the turn may end to wait for it.  Once no fork runs, the
// unlogged verification blocks again.
func TestBlindStop_UnloggedVerification_WaitsForTheBatchsAuditFork(t *testing.T) {
	start := func(root, id, agentType string) {
		t.Helper()
		if _, err := NewSubagentStartHandler().Handle(&HookInput{CWD: root, AgentID: id, AgentType: agentType}); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(root, id string) {
		t.Helper()
		if _, err := NewSubagentStopHandler().Handle(&HookInput{CWD: root, AgentID: id}); err != nil {
			t.Fatal(err)
		}
	}

	// A later round: the log accounts for round 1, verification.md now
	// holds round 2's verify block.
	root, recipeID := setupStopRoot(t)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 1, Doc: "draft.md", Status: "continue",
			Budget: 3, Timestamp: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)
	writeVerification(t, root, recipeID, "round 2: the verify fork's block")

	start(root, "agent-general", "general-purpose")
	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("a subagent that is not a verifier or auditor must not lift the block")
	}
	start(root, "agent-audit", "bts-auditor")
	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("the batch's audit fork is still running, so the turn may end to wait for it, got %q", out.Reason)
	}
	stop(root, "agent-audit")
	if out := blindStop(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "--from-verification") {
		t.Fatalf("once the fork has stopped and no round is logged, the block holds, got %q %q", out.Decision, out.Reason)
	}

	// A fork that died without a SubagentStop stops counting after the limit.
	start(root, "agent-audit-2", "auditor")
	old := time.Now().Add(-state.VerifyInFlightMaxAge - time.Minute).UTC().Format(time.RFC3339)
	marker := filepath.Join(state.LocalPath(root), "verify-inflight", "agent-audit-2.json")
	if err := os.WriteFile(marker, []byte(`{"agent_type":"auditor","started_at":"`+old+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("a stale in-flight record must not lift the block")
	}

	// The first round, with no verify-log yet, is the same batch.
	first, _ := setupStopRoot(t)
	start(first, "agent-audit", "bts-auditor")
	if out := blindStop(t, first); out.Decision == "block" {
		t.Fatalf("the first batch's audit fork is still running, so the turn may end, got %q", out.Reason)
	}
}

// B: a verified document edited after its verification (rule 3). This was
// enforced only on the DONE path before the backstop existed.
func TestBlindStop_DirtyVerifiedDoc_Blocks(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 0, Major: 0, Doc: "draft.md", Status: "converged",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	recipeDir := state.RecipeDir(root, recipeID)
	if err := os.WriteFile(filepath.Join(recipeDir, "draft.md"), []byte("edited after verify"), 0644); err != nil {
		t.Fatal(err)
	}
	snapDir := state.VerifySnapshotDir(root, recipeID)
	if err := os.MkdirAll(snapDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snapDir, "draft.md"), []byte("as verified"), 0644); err != nil {
		t.Fatal(err)
	}

	out := blindStop(t, root)
	if out.Decision != "block" {
		t.Fatal("a doc modified after verification must not pass a turn end silently")
	}
	if !strings.Contains(out.Reason, "draft.md") {
		t.Errorf("reason must name the dirty doc, got: %s", out.Reason)
	}

	// Trial problem #8: while the verify fork the agent started is still
	// running, the turn may end so the agent can wait for its notification.
	start := func(id, agentType string) {
		t.Helper()
		if _, err := NewSubagentStartHandler().Handle(&HookInput{CWD: root, AgentID: id, AgentType: agentType}); err != nil {
			t.Fatal(err)
		}
	}
	start("agent-general", "general-purpose")
	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("a subagent that is not a verifier must not lift rule 3")
	}
	start("agent-verify", "verifier")
	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("a running verify fork must let the turn end, got %q", out.Reason)
	}
	if _, err := NewSubagentStopHandler().Handle(&HookInput{CWD: root, AgentID: "agent-verify"}); err != nil {
		t.Fatal(err)
	}
	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("once the fork has stopped and no round is logged, rule 3 blocks again")
	}

	// A fork that died without a SubagentStop stops counting after the limit.
	start("agent-audit", "auditor")
	old := time.Now().Add(-state.VerifyInFlightMaxAge - time.Minute).UTC().Format(time.RFC3339)
	marker := filepath.Join(state.LocalPath(root), "verify-inflight", "agent-audit.json")
	if err := os.WriteFile(marker, []byte(`{"agent_type":"auditor","started_at":"`+old+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("a stale in-flight record must not lift rule 3")
	}

	// Logging a round clears every record.
	start("agent-verify-2", "bts-verifier")
	state.ClearVerifyInFlight(root)
	if running, _ := state.VerifyInFlight(root); running {
		t.Fatal("a logged round must clear the in-flight records")
	}
}

// The v0.13.0 regression, in the shape that produced it: a recipe carried
// into a fresh `git worktree`. Everything tracked comes across, .bts/local
// does not exist, and `git checkout` stamps every file it materialises
// with the checkout time — so verification.md is always "newer" than the
// round that recorded it. The old mtime comparison blocked every such
// turn for work that was already properly logged.
func TestBlindStop_FreshWorktreeMtimeDoesNotBlock(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 1, Doc: "draft.md", Status: "continue", Budget: 3,
			Timestamp: time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	// What the checkout does: content untouched, mtime set to now.
	now := time.Now()
	for _, name := range []string{"verification.md", "draft.md"} {
		p := filepath.Join(state.RecipeDir(root, recipeID), name)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
	}

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("a fresh checkout must not read as unrecorded work, got: %s", out.Reason)
	}
}

// The gate must not invent a verdict out of a missing hash: a round
// logged before the field existed says nothing about which verification
// is on disk, and treating that silence as a mismatch would block every
// upgraded project on its next turn.
func TestBlindStop_HashlessLegacyRound_DoesNotBlock(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 1, Doc: "draft.md", Status: "continue", Budget: 3,
			Timestamp: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
	})
	writeVerification(t, root, recipeID, "a verification with no recorded hash")

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("an absent hash must not manufacture a block, got: %s", out.Reason)
	}
}

// Implement-side phases run their own gates and stop mid-task by design;
// /bts-sync legitimately rewrites final.md there.
func TestBlindStop_ImplementPhase_Allows(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	recipe, err := state.LoadRecipeState(root, recipeID)
	if err != nil {
		t.Fatal(err)
	}
	recipe.Phase = "implement"
	if err := state.SaveRecipeState(root, recipe); err != nil {
		t.Fatal(err)
	}
	logged := time.Now().Add(-time.Hour)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 4, Critical: 1, Doc: "draft.md", Status: "failed",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)
	writeVerification(t, root, recipeID, "unlogged round")

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("implement phase is out of the backstop's scope, got: %s", out.Reason)
	}
}

// No bts project / no active recipe → the hook is inert.
func TestBlindStop_NoActiveRecipe_Allows(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".bts", "local"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("no active recipe must never block, got: %s", out.Reason)
	}
}

// The block budget bounds the loop: the same complaint three times, then
// bts stands down rather than letting Claude's opaque 8-block override
// decide.
func TestStopBlockBudget_StandsDownAfterThreeIdenticalBlocks(t *testing.T) {
	root, _ := setupStopRoot(t)

	for i := 1; i <= state.DefaultStopBlockBudget-1; i++ {
		out := blindStop(t, root)
		if out.Decision != "block" {
			t.Fatalf("block %d: expected block, got allow", i)
		}
	}
	final := blindStop(t, root)
	if final.Decision == "block" {
		t.Fatalf("budget of %d exhausted — must stand down", state.DefaultStopBlockBudget)
	}
	// The gate is not disarmed for good: a session that has not heard the
	// reason is blocked on it (the session that has is not; trial problem
	// #118, stop_standdown_test.go).
	if other := stopAs(t, root, "s-2"); other.Decision != "block" {
		t.Fatal("the gate must re-arm for another session after standing down")
	}
}

// Progress changes the reason text, which restarts the count. A model
// that is actually fixing things never exhausts the budget.
func TestStopBlockBudget_ProgressResetsCount(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()

	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 3, Major: 0, Doc: "draft.md", Status: "failed",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)
	for i := 0; i < 2; i++ {
		if out := blindStop(t, root); out.Decision != "block" {
			t.Fatalf("round %d: expected block", i)
		}
	}

	// One critical resolved: same gate, different message.
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 2, Critical: 2, Major: 0, Doc: "draft.md", Status: "failed",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	for i := 0; i < 2; i++ {
		if out := blindStop(t, root); out.Decision != "block" {
			t.Fatalf("after progress, round %d: budget should have restarted, got allow", i)
		}
	}
}

// An allowed stop clears the counter — a recipe that recovers must not
// carry a partially-spent budget into its next episode.
func TestStopBlockBudget_AllowClearsCounter(t *testing.T) {
	root, recipeID := setupStopRoot(t)

	if out := blindStop(t, root); out.Decision != "block" {
		t.Fatal("expected an initial block")
	}
	if state.LoadStopBudget(root).Count != 1 {
		t.Fatalf("expected count 1, got %d", state.LoadStopBudget(root).Count)
	}

	// Resolve the condition: a logged round newer than verification.md.
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 1, Doc: "draft.md", Status: "continue",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	if out := blindStop(t, root); out.Decision == "block" {
		t.Fatalf("condition resolved, expected allow, got: %s", out.Reason)
	}
	if c := state.LoadStopBudget(root).Count; c != 0 {
		t.Errorf("an allowed stop must clear the counter, got %d", c)
	}
}

// The DONE path keeps its own gates; the budget wraps it too, so a model
// that cannot satisfy a completion gate is not stuck re-emitting forever.
func TestStopBlockBudget_AppliesToDonePath(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 1, Critical: 2, Major: 0, Doc: "draft.md", Status: "continue", Budget: 3},
	})

	h := NewStopHandler()
	var last *HookOutput
	for i := 0; i < state.DefaultStopBlockBudget; i++ {
		out, err := h.Handle(&HookInput{CWD: root, SessionID: "s-1", StopHookContent: "<bts>DONE</bts>"})
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		last = out
	}
	if last.Decision == "block" {
		t.Fatal("the DONE path must also be bounded by the block budget")
	}
}

// C-bis: the ROUND CAP stopped the loop, not the convergence budget.
// Both write Status "failed" and their remedies are opposites — the
// budget says stop and ask the operator, the cap says stop arguing and
// go implement — so a recipe that improved every round and never
// stagnated once was told its verify.max_iterations had been exhausted
// and asked to hold a decision it did not need.
func TestBlindStop_RoundCapFailed_ReportsTheCap(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 6, Critical: 0, Major: 1, Doc: "draft.md", Status: "failed",
			Budget: 3, RoundCap: 6, FailedBy: state.FailedByRoundCap,
			DocHash: writeCappedDraft(t, root, recipeID), FullPass: true,
			Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	out := blindStop(t, root)
	if out.Decision != "block" {
		t.Fatal("a round-cap halt must not end the turn silently")
	}
	if !strings.Contains(out.Reason, "verify.max_rounds=6") {
		t.Errorf("reason must name the cap it hit, got: %s", out.Reason)
	}
	if strings.Contains(out.Reason, "max_iterations") {
		t.Errorf("reason must not blame a budget that was never exhausted, got: %s", out.Reason)
	}
	if !strings.Contains(out.Reason, "Known Uncertainties") {
		t.Errorf("reason must give the cap's remedy, not the budget's, got: %s", out.Reason)
	}
}

// bts #53: the owner raised verify.max_rounds after round 6 hit the cap of
// 6, to run two more rounds.  The hook judged by the cap round 6 recorded
// and kept blocking until another round was logged.  It reads the current
// setting: a cap raised above the rounds recorded, or turned off, lets the
// next round run, and a cap left as it was or lowered still blocks.
func TestBlindStop_RoundCapRaised_LetsTheNextRoundRun(t *testing.T) {
	for _, tc := range []struct {
		maxRounds string
		block     bool
	}{
		{"8", false}, // raised: rounds 7 and 8 may run
		{"0", false}, // turned off
		{"6", true},  // unchanged
		{"4", true},  // lowered
	} {
		root, recipeID := setupStopRoot(t)
		var entries []state.VerifyLogEntry
		for i := 1; i <= 6; i++ {
			e := state.VerifyLogEntry{Iteration: i, Critical: 0, Major: 0, MinorResolvable: 10, Doc: "draft.md",
				Status: "continue", Budget: 3, RoundCap: 6, Timestamp: time.Now().UTC().Format(time.RFC3339)}
			if i == 6 {
				e.Status, e.FailedBy = "failed", state.FailedByRoundCap
			}
			entries = append(entries, e)
		}
		writeVerifyLog(t, root, recipeID, entries)
		recordVerification(t, root, recipeID)
		if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"),
			[]byte("verify:\n  max_rounds: "+tc.maxRounds+"\n"), 0644); err != nil {
			t.Fatal(err)
		}

		out := blindStop(t, root)
		if blocked := out.Decision == "block"; blocked != tc.block {
			t.Errorf("verify.max_rounds now %s after 6 rounds hit a cap of 6: block=%v, want %v (%s)",
				tc.maxRounds, blocked, tc.block, out.Reason)
		}
	}
}

// writeCappedDraft writes the recipe's draft.md and returns its hash, for
// a round the cap stopped on readable text.
func writeCappedDraft(t *testing.T, root, recipeID string) string {
	t.Helper()
	path := filepath.Join(state.RecipeDir(root, recipeID), "draft.md")
	if err := os.WriteFile(path, []byte("# Draft\n\nText.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	h, _, err := state.FileContentHash(path)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// bts #53: a design or analyze recipe ends at its finalized document and
// has no implement phase, so the round cap's remedy for it ends there,
// not with implementing (bts #29: the remedy is engine.LoopStop's).  A
// build recipe's DONE reads no round of draft.md, so a cap there is given
// no grant, and goes on with the recipe's steps rather than implementing,
// which starts at DONE (#217, #219); its review of final.md at the cap is
// TestBuildDone_ACappedReviewGoesOnUnderTheGrant's.
func TestBlindStop_RoundCapAdviceFitsTheRecipeType(t *testing.T) {
	for _, tc := range []struct {
		recipeType, want, never string
	}{
		{"design", "if the design is to be built here, `/bts-implement r-001-test`", "has no implement phase"},
		{"analyze", "has no implement phase", "/bts-implement"},
		{"blueprint", "/bts-implement r-001-test", "has no implement phase"},
		{"build", "go on with the recipe's steps to its completion marker", "override grant"},
	} {
		root, recipeID := setupStopRoot(t)
		r, err := state.LoadRecipeState(root, recipeID)
		if err != nil {
			t.Fatal(err)
		}
		r.Type = tc.recipeType
		if err := state.SaveRecipeState(root, r); err != nil {
			t.Fatal(err)
		}
		writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
			{Iteration: 6, Critical: 0, Major: 1, Doc: "draft.md", Status: "failed",
				Budget: 3, RoundCap: 6, FailedBy: state.FailedByRoundCap,
				DocHash: writeCappedDraft(t, root, recipeID), FullPass: true,
				Timestamp: time.Now().UTC().Format(time.RFC3339)},
		})
		recordVerification(t, root, recipeID)

		out := blindStop(t, root)
		if out.Decision != "block" || !strings.Contains(out.Reason, tc.want) || strings.Contains(out.Reason, tc.never) {
			t.Errorf("a %s recipe at the round cap: want a block naming %q and not %q, got %q %q",
				tc.recipeType, tc.want, tc.never, out.Decision, out.Reason)
		}
	}
}

// A log written before FailedBy existed still has to say something
// useful, so an unstamped failure keeps the budget wording.
func TestBlindStop_LegacyFailedRound_KeepsBudgetWording(t *testing.T) {
	root, recipeID := setupStopRoot(t)
	logged := time.Now()
	writeVerifyLog(t, root, recipeID, []state.VerifyLogEntry{
		{Iteration: 4, Critical: 1, Major: 2, Doc: "draft.md", Status: "failed",
			Budget: 3, Timestamp: logged.UTC().Format(time.RFC3339)},
	})
	recordVerification(t, root, recipeID)

	out := blindStop(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "verify.max_iterations=3") {
		t.Errorf("an unstamped failure should read as before, got: %s", out.Reason)
	}
}
