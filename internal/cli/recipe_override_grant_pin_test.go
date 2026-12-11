package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// grant records only an override a gate will apply: on the document the
// gate reads, at the revision it judges (D2 and D3 of the override
// liveness plan).  Before, it pinned whatever document --doc named as it
// was, so a grant on draft.md for falsifier_assigned once final.md existed
// (#179), or on draft.md edited after its last verify round (#182), was a
// record no gate applied that status, doctor and stats reported in force.

// verifyRoundOn records a verify round of doc on its text as it is: a full
// pass with two majors open, or a delta pass.
func verifyRoundOn(t *testing.T, root, id, doc string, full bool) string {
	t.Helper()
	h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), doc))
	if err != nil || !ok {
		t.Fatalf("hash %s: %v %v", doc, ok, err)
	}
	entries, _ := state.ReadVerifyLog(root, id)
	entries = append(entries, state.VerifyLogEntry{
		Iteration: len(entries) + 1, Doc: doc, DocHash: h, Major: 2, FullPass: full,
		Dimensions: []string{"audit", "simulate", "verify"}, Status: "continue",
	})
	writeVerifyLogEntries(t, root, id, entries...)
	return h
}

// writeDoc replaces a recipe document's text.
func writeDoc(t *testing.T, root, id, doc, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), doc), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

// Without --doc, a document gate's override names the document the gate
// reads, pinned to the revision the round recorded.
func TestOverrideGrant_DocDefaultsToTheDocumentTheGateReads(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	h := verifyRoundOn(t, root, id, "draft.md", true)
	if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "")...); err != nil {
		t.Fatalf("grant without --doc must take the document the gate reads: %v", err)
	}
	recs, _ := state.ReadOverrides(root, id)
	if len(recs) != 1 || recs[0].Doc != "draft.md" || recs[0].DocHash != h {
		t.Fatalf("the grant must name draft.md at the round's revision %s, got %+v", h, recs)
	}
}

// falsifier_assigned reads final.md once it exists: a grant on draft.md is
// refused, naming final.md, and one on final.md is recorded.
func TestOverrideGrant_RefusesADocumentTheGateDoesNotRead(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "falsifier_assigned", "draft.md")...)
	if err == nil || !strings.Contains(err.Error(), "reads final.md") {
		t.Fatalf("the gate reads final.md, so a grant on draft.md must be refused naming it; got %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
		t.Fatalf("a refused grant must record nothing, got %+v", recs)
	}
	if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "falsifier_assigned", "final.md")...); err != nil {
		t.Fatalf("a grant on final.md is one the gate applies: %v", err)
	}
}

// Issue #195: deferred_minors_declared reads the spec file's Known
// Uncertainties, final.md once it exists.  A grant on draft.md is refused
// naming final.md, and without --doc the grant is pinned to final.md as
// it is.
func TestOverrideGrant_DeferredMinorsIsPinnedToTheSpecFile(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	deferredMinorRound(t, root, id, 1)
	args := func(doc string) []string {
		a := []string{"recipe", "override", "grant", id, "--gate", "deferred_minors_declared", "--finding", "F-00000001", "--reason", "the user decided"}
		if doc != "" {
			a = append(a, "--doc", doc)
		}
		return a
	}
	err := runQuiet(t, recipeOverrideGrantCmd, args("draft.md")...)
	if err == nil || !strings.Contains(err.Error(), "reads final.md") {
		t.Fatalf("the gate reads final.md, so a grant on draft.md must be refused naming it; got %v", err)
	}
	if err := runQuiet(t, recipeOverrideGrantCmd, args("")...); err != nil {
		t.Fatalf("without --doc the grant takes the file the gate reads: %v", err)
	}
	h, ok, herr := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	if herr != nil || !ok {
		t.Fatalf("hash final.md: %v %v", ok, herr)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 1 || recs[0].Doc != "final.md" || recs[0].DocHash != h {
		t.Fatalf("the grant must be pinned to final.md as it is (%s), got %+v", h, recs)
	}
}

// deferredMinorRound records a full verify round of draft.md, the spec
// round, that deferred minors minor findings, with one deferred minor in
// the findings ledger, as the round recorded it; it returns that
// finding's ID.
func deferredMinorRound(t *testing.T, root, id string, minors int) string {
	t.Helper()
	h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	if err != nil || !ok {
		t.Fatalf("hash draft.md: %v %v", ok, err)
	}
	writeVerifyLogEntries(t, root, id,
		state.VerifyLogEntry{Iteration: 1, Doc: "draft.md", DocHash: h, FullPass: true, Status: "continue",
			Dimensions: []string{"audit", "simulate", "verify"}, Major: 1},
		state.VerifyLogEntry{Iteration: 2, Doc: "draft.md", DocHash: h, FullPass: true, Status: "converged",
			Dimensions: []string{"audit", "simulate", "verify"}, Minor: minors, MinorDeferred: minors})
	title := "the retry budget is a guess"
	fid := state.FindingID("draft.md", title)
	if err := state.AppendFindingEvents(root, id, []state.FindingEvent{{
		ID: fid, Doc: "draft.md", Iteration: 2, Severity: "minor", Title: title, Status: "deferred",
	}}); err != nil {
		t.Fatal(err)
	}
	return fid
}

// Issue #195, review: the grant the 2c block names is pinned to final.md,
// but the minors it excuses are in the ledger of the round's document,
// draft.md.  Looked up under final.md, every real ID was reported unknown,
// and a typo could not be told from a correct ID.  The record names the
// round that deferred them.
func TestOverrideGrant_DeferredMinorsFindsItsFindingsInTheRoundsLedger(t *testing.T) {
	grant := func(t *testing.T, finding string) (string, state.OverrideRecord) {
		t.Helper()
		root, id := overrideRecipe(t, "blueprint", "verify")
		fid := deferredMinorRound(t, root, id, 1)
		if finding == "" {
			finding = fid
		}
		var err error
		stderr := stderrOf(t, func() {
			err = runQuiet(t, recipeOverrideGrantCmd, "recipe", "override", "grant", id, "--gate", "deferred_minors_declared",
				"--finding", finding, "--reason", "the user settles it in implementation")
		})
		if err != nil {
			t.Fatalf("grant: %v", err)
		}
		recs, _ := state.ReadOverrides(root, id)
		if len(recs) != 1 {
			t.Fatalf("one grant recorded, got %+v", recs)
		}
		return stderr, recs[0]
	}
	stderr, rec := grant(t, "")
	if strings.Contains(stderr, "not found in the findings ledger") {
		t.Errorf("the deferred minor is in draft.md's ledger, so its ID is known; stderr: %s", stderr)
	}
	if rec.Doc != "final.md" || rec.Iteration != 2 {
		t.Errorf("the grant is on final.md and names round 2, the round that deferred the minor; got %+v", rec)
	}
	if stderr, _ := grant(t, "F-0000beef"); !strings.Contains(stderr, "F-0000beef not found in the findings ledger for draft.md") {
		t.Errorf("an ID in no ledger is still reported, naming the ledger it was looked up in; stderr: %s", stderr)
	}
}

// Issue #195, review: the gate fires only on a spec round that deferred a
// minor (stop hook step 2c).  With no round, or a round that deferred none,
// a grant is a record no gate reads, which status, doctor and stats would
// report in force (#176).
func TestOverrideGrant_DeferredMinorsIsRefusedWhileTheGateCannotFire(t *testing.T) {
	grant := func(id string) error {
		return runQuiet(t, recipeOverrideGrantCmd, "recipe", "override", "grant", id, "--gate", "deferred_minors_declared",
			"--finding", "F-00000001", "--reason", "the user decided")
	}
	t.Run("no round", func(t *testing.T) {
		root, id := overrideRecipe(t, "blueprint", "verify")
		err := grant(id)
		if err == nil || !strings.Contains(err.Error(), "no verify round is recorded") || !strings.Contains(err.Error(), "Run /bts-verify first") {
			t.Fatalf("with no verify round the gate has nothing to judge, so the grant must be refused; got %v", err)
		}
		if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
			t.Fatalf("a refused grant must record nothing, got %+v", recs)
		}
	})
	t.Run("a round that deferred no minor", func(t *testing.T) {
		root, id := overrideRecipe(t, "blueprint", "verify")
		deferredMinorRound(t, root, id, 0)
		err := grant(id)
		if err == nil || !strings.Contains(err.Error(), "round 2 deferred no minor finding") {
			t.Fatalf("the gate does not fire on a round that deferred no minor, so the grant must be refused; got %v", err)
		}
		if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
			t.Fatalf("a refused grant must record nothing, got %+v", recs)
		}
	})
}

// Issue #195, review: the help names both gates that judge the spec file,
// so a reader does not take deferred_minors_declared for a gate about the
// round and grant it on draft.md, which is refused.
func TestOverrideGrant_HelpNamesTheGatesThatReadTheSpecFile(t *testing.T) {
	for _, gate := range []string{"falsifier_assigned", "deferred_minors_declared"} {
		if !engine.GateReadsSpecFile(gate) {
			t.Fatalf("%s judges the spec file", gate)
		}
		if !strings.Contains(recipeOverrideCmd.Long, gate) {
			t.Errorf("the override help must name %s among the gates that judge the spec file", gate)
		}
	}
}

// A gate about the verify round judges the text the round read.  Edited
// since, the grant is refused and names the ways out; with no round, it has
// nothing to judge.
func TestOverrideGrant_RefusesTextTheRoundDidNotRead(t *testing.T) {
	t.Run("edited after the round", func(t *testing.T) {
		root, id := overrideRecipe(t, "blueprint", "verify")
		verifyRoundOn(t, root, id, "draft.md", true)
		writeDoc(t, root, id, "draft.md", "# Draft, edited after the round\n")
		err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "draft.md")...)
		if err == nil || !strings.Contains(err.Error(), "changed since") || !strings.Contains(err.Error(), "Restore the text the round read") {
			t.Fatalf("the round read another text, so the grant must be refused naming the ways out; got %v", err)
		}
		if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
			t.Fatalf("a refused grant must record nothing, got %+v", recs)
		}
	})
	t.Run("no round", func(t *testing.T) {
		_, id := overrideRecipe(t, "blueprint", "verify")
		err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "convergence_budget", "draft.md")...)
		if err == nil || !strings.Contains(err.Error(), "no verify round") {
			t.Fatalf("with no verify round the gate has nothing to judge, so the grant must be refused; got %v", err)
		}
	})
}

// A delta round on the edited text leaves draft.md changed since its last
// full pass, and rule 3 blocks DONE whatever is granted: a grant now would
// apply to the findings of a round nobody has run yet.
func TestOverrideGrant_RefusesWhileRule3BlocksDone(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	verifyRoundOn(t, root, id, "draft.md", true)
	writeDoc(t, root, id, "draft.md", "# Draft, the fix\n")
	verifyRoundOn(t, root, id, "draft.md", false)
	err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "full_pass_before_final", "draft.md")...)
	if err == nil || !strings.Contains(err.Error(), "rule 3 blocks DONE") {
		t.Fatalf("draft.md changed after its last full pass, so the grant must be refused; got %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
		t.Fatalf("a refused grant must record nothing, got %+v", recs)
	}
}

// Rule 3 blocks DONE while any verified document changed, but a re-verify
// of another document leaves draft.md's round, which the gate judges, as it
// is: a grant on that round applies once the other is verified, so it is
// not refused.  (A log with no draft.md round is judged on its last round
// of any document, where the other document's re-verify replaces it:
// engine.OverridePinFor says so.)
func TestOverrideGrant_AnotherDocumentChangingDoesNotRefuseIt(t *testing.T) {
	root, id := specRecipe(t)
	writeDoc(t, root, id, "domain.md", "# Domain\n")
	verifyRoundOn(t, root, id, "domain.md", true)
	writeDoc(t, root, id, "domain.md", "# Domain, edited after its round\n")
	verifyRoundOn(t, root, id, "draft.md", true)
	if dirty, err := state.DirtyVerifiedDocs(root, id); err != nil || !slices.Contains(dirty, "domain.md") {
		t.Fatalf("the fixture must leave domain.md changed since its round: %v %v", dirty, err)
	}
	if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "draft.md")...); err != nil {
		t.Fatalf("draft.md is as its round read it, so the grant must be recorded: %v", err)
	}
	verifyRoundOn(t, root, id, "domain.md", true)
	if reason := specDoneBlock(t, root); strings.Contains(reason, "Verification not passed") || strings.Contains(reason, "Rule 3") {
		t.Fatalf("with domain.md verified again, the grant must get DONE past verification_not_passed; got %q", reason)
	}
}

// A legacy round that recorded neither a document nor a revision gives no
// pin a gate could match: grant refuses rather than write a record the
// hook would read as stale for ever.
func TestOverrideGrant_RefusesARoundWithNoDocumentOrRevision(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	writeVerifyLogEntries(t, root, id, state.VerifyLogEntry{Iteration: 1, Major: 2, FullPass: true, Status: "continue"})
	err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "draft.md")...)
	if err == nil || !strings.Contains(err.Error(), "recorded no document or revision") {
		t.Fatalf("a round with no revision gives nothing to pin to, so the grant must be refused; got %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
		t.Fatalf("a refused grant must record nothing, got %+v", recs)
	}
}

// A --doc path that resolves outside the recipe's directory, to other text
// than the round read, would pin a revision the gate never judges.
func TestOverrideGrant_RefusesAPathToOtherText(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	verifyRoundOn(t, root, id, "draft.md", true)
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes", "draft.md"), []byte("# Another draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", filepath.Join("notes", "draft.md"))...)
	if err == nil || !strings.Contains(err.Error(), "other than the file --doc names") || !strings.Contains(err.Error(), "Leave --doc out") {
		t.Fatalf("--doc names other text than the round read, so the grant must be refused; got %v", err)
	}
	if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
		t.Fatalf("a refused grant must record nothing, got %+v", recs)
	}
}

// specRecipe makes a blueprint recipe in verify that the stop hook can
// judge at DONE, with no verify round yet.
func specRecipe(t *testing.T) (root, id string) {
	t.Helper()
	root, id = overrideRecipe(t, "blueprint", "verify")
	t.Setenv("HOME", t.TempDir())
	_ = os.MkdirAll(filepath.Join(root, ".bts", "config"), 0755)
	_ = os.WriteFile(filepath.Join(root, ".bts", "config", ".template-version"), []byte("test"), 0644)
	writeDoc(t, root, id, "verification.md", "stub")
	return root, id
}

// specRecipeAtDone makes a blueprint recipe whose DONE is blocked by
// verification_not_passed: one full round of draft.md with two majors.
func specRecipeAtDone(t *testing.T) (root, id string) {
	t.Helper()
	root, id = specRecipe(t)
	verifyRoundOn(t, root, id, "draft.md", true)
	return root, id
}

// specDoneBlock ends a turn with DONE and returns the block's text, or ""
// when DONE passed.
func specDoneBlock(t *testing.T, root string) string {
	t.Helper()
	out, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, LastAssistantMessage: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Decision != "block" {
		return ""
	}
	return out.Reason
}

var footerGrantRe = regexp.MustCompile(`bts recipe override grant (.+?) \\\n\s+(.+?) --reason`)

// The block of a gate names the grant command only when grant accepts it,
// and that grant gets DONE past the gate.  When grant would refuse, the
// block says why instead: before, it named a command grant refused, on
// draft.md edited after its round.
func TestOverrideGrant_TheBlockNamesOnlyACommandGrantAccepts(t *testing.T) {
	t.Run("the round's text", func(t *testing.T) {
		root, _ := specRecipeAtDone(t)
		reason := specDoneBlock(t, root)
		m := footerGrantRe.FindStringSubmatch(reason)
		if !strings.Contains(reason, "Verification not passed for draft.md") || m == nil {
			t.Fatalf("DONE must be blocked by verification_not_passed, naming the grant command; got %q", reason)
		}
		args := append([]string{"recipe", "override", "grant"}, strings.Fields(m[1])...)
		args = append(args, strings.Fields(strings.ReplaceAll(m[2], "<F-...>", "F-00000001"))...)
		args = append(args, "--reason", "the user decided")
		if err := runQuiet(t, recipeOverrideGrantCmd, args...); err != nil {
			t.Fatalf("grant must accept the command the block names (%v): %v", args, err)
		}
		if again := specDoneBlock(t, root); strings.Contains(again, "Verification not passed") {
			t.Fatalf("the grant the block named must get DONE past the gate; got %q", again)
		}
	})
	t.Run("edited after the round", func(t *testing.T) {
		root, id := specRecipeAtDone(t)
		writeDoc(t, root, id, "draft.md", "# Draft, edited after the round\n")
		reason := specDoneBlock(t, root)
		if !strings.Contains(reason, "Verification not passed for draft.md") {
			t.Fatalf("DONE must be blocked by verification_not_passed; got %q", reason)
		}
		if strings.Contains(reason, "bts recipe override grant") || !strings.Contains(reason, "No override granted now can get DONE through") {
			t.Fatalf("grant would refuse, so the block must say why rather than name a grant; got %q", reason)
		}
		if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, "verification_not_passed", "draft.md")...); err == nil {
			t.Fatal("grant must refuse what the block says no override can do")
		}
	})
}
