package cli

// Regression tests for bts #29, part a: a verify loop the round cap (or
// the convergence budget) stopped must print one remedy, and following it
// as printed must reach DONE on the first marker.  The recipes are built
// through the CLI the way the loop builds them, and every command the
// remedy names is run as printed; only what a session writes by hand
// (final.md, the manifest's verified_by) is written by the test.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// capBlock is a verifier's findings block: the same two majors every
// round, so they stay open, and one deferred minor.
func capBlock(tag string) string {
	return "# Verification " + tag + "\n\n<bts-findings>\n{\n" +
		"  \"critical\": 0, \"major\": 2, \"minor_resolvable\": 0, \"minor_deferred\": 1, \"info\": 0,\n" +
		"  \"paths_total\": 3, \"paths_unspecified\": 0,\n" +
		"  \"findings\": [\n" +
		"    {\"severity\": \"major\", \"title\": \"retry bound unstated\", \"anchor\": \"retry\"},\n" +
		"    {\"severity\": \"major\", \"title\": \"lock order unstated\", \"anchor\": \"lock\"},\n" +
		"    {\"severity\": \"minor_deferred\", \"title\": \"log wording\", \"anchor\": \"log\"}\n" +
		"  ],\n  \"confirmed_fixed\": []\n}\n</bts-findings>\n"
}

// capRound records one verify round on draft.md and, as blueprint step 6
// does after every /verify, marks draft.md verified in the manifest.  It
// returns what `bts recipe log` printed.
func capRound(t *testing.T, root, id, scope, tag string) string {
	t.Helper()
	v := writeRecipeFile(t, root, id, "verification.md", capBlock(tag))
	out := runRecipeLog(t, root, id, "--from-verification", v, "--doc", "draft.md", "--scope", scope,
		"--dimension", "verify", "--dimension", "audit")
	m, err := state.LoadManifest(root, id)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	m.SetVerifiedBy("draft.md", "verification.md")
	if err := state.SaveManifest(root, id, m); err != nil {
		t.Fatalf("save manifest: %v", err)
	}
	return out
}

// capRecipe builds a recipe of type typ through the CLI until
// verify.max_rounds=3 stops its loop: draft.md written, then three rounds,
// draft.md edited before each one after the first.  Round 1 is full; the
// later ones take scope.  It returns what `bts recipe log` printed at the
// cap.
func capRecipe(t *testing.T, id, typ, scope string) (root, printed string) {
	t.Helper()
	return capRecipeWith(t, id, typ, capShape{scope: func(i int) string {
		if i == 1 {
			return "full"
		}
		return scope
	}})
}

// capShape varies what capRecipeWith records: draft.md's text before round
// i (a new text is logged as an edit), round i's scope, its findings block
// and its dimensions.  A nil field takes capRecipe's.
type capShape struct {
	body  func(i int) string
	scope func(i int) string
	block func(i int) string
	dims  []string
}

func capRecipeWith(t *testing.T, id, typ string, sh capShape) (root, printed string) {
	t.Helper()
	if sh.body == nil {
		sh.body = func(i int) string { return fmt.Sprintf("# Draft\n\n## Overview\n\nRevision %d.\n", i) }
	}
	if sh.scope == nil {
		sh.scope = func(int) string { return "full" }
	}
	if sh.block == nil {
		sh.block = func(i int) string { return capBlock(fmt.Sprintf("r%d", i)) }
	}
	if sh.dims == nil {
		sh.dims = []string{"verify", "audit"}
	}
	root = newRecipeFixture(t, id, "verify", 0, 0, nil)
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Type = typ
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 3\n")
	prev := ""
	for i := 1; i <= 3; i++ {
		if body := sh.body(i); body != prev {
			writeRecipeFile(t, root, id, "draft.md", body)
			action := "improve"
			if i == 1 {
				action = "draft"
			}
			runRecipeLog(t, root, id, "--action", action, "--output", "draft.md")
			prev = body
		}
		v := writeRecipeFile(t, root, id, "verification.md", sh.block(i))
		args := []string{id, "--from-verification", v, "--doc", "draft.md", "--scope", sh.scope(i)}
		for _, d := range sh.dims {
			args = append(args, "--dimension", d)
		}
		printed = runRecipeLog(t, root, args...)
		m, err := state.LoadManifest(root, id)
		if err != nil {
			t.Fatalf("manifest: %v", err)
		}
		m.SetVerifiedBy("draft.md", "verification.md")
		if err := state.SaveManifest(root, id, m); err != nil {
			t.Fatalf("save manifest: %v", err)
		}
	}
	last := lastRound(t, root, id)
	if last.Status != "failed" || last.FailedBy != state.FailedByRoundCap {
		t.Fatalf("round 3 = %s/%s, want failed by the round cap", last.Status, last.FailedBy)
	}
	return root, printed
}

func lastRound(t *testing.T, root, id string) state.VerifyLogEntry {
	t.Helper()
	es, err := state.ReadVerifyLog(root, id)
	if err != nil || len(es) == 0 {
		t.Fatalf("verify log: %v (%d entries)", err, len(es))
	}
	return es[len(es)-1]
}

// openFindings are the ledger's findings on draft.md still owed.
func openFindings(t *testing.T, root, id string) []string {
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

// markDone emits the DONE marker and returns the block, "" when it passed.
func markDone(t *testing.T, root string) string {
	t.Helper()
	out, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatalf("stop hook: %v", err)
	}
	if out != nil && out.Decision == "block" {
		return out.Reason
	}
	return ""
}

// blindStop ends a turn with no marker and returns the block, "" when the
// turn may end.
func blindStop(t *testing.T, root string) string {
	t.Helper()
	out, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, SessionID: "s-cap"})
	if err != nil {
		t.Fatalf("stop hook: %v", err)
	}
	if out != nil && out.Decision == "block" {
		return out.Reason
	}
	return ""
}

// printedArgs splits a printed command line into its arguments.
func printedArgs(t *testing.T, line string) []string {
	t.Helper()
	args, err := splitCommand(line)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

var (
	// A grant line is run whole: nothing after the command is dropped, so
	// a note on its line would fail the run as it fails a shell.
	grantLineRe  = regexp.MustCompile(`(?m)^\s*(bts recipe override grant [^\n]*)$`)
	finalizeRe   = regexp.MustCompile("`(bts recipe log [^`]*--action finalize[^`]*)`")
	syncCheckRe  = regexp.MustCompile("`(bts sync-check [^`]*)`")
	restoreCmdRe = regexp.MustCompile("`cp ([^` ]+) ([^` ]+) && (bts recipe log [^`]+--action restore[^`]*)`")
)

// runPrinted runs one printed bts command.
func runPrinted(t *testing.T, root, line, answer string) string {
	t.Helper()
	line = strings.ReplaceAll(line, "<the user's answer>", answer)
	args := printedArgs(t, line)
	if len(args) < 3 || args[0] != "bts" {
		t.Fatalf("not a bts command: %q", line)
	}
	t.Chdir(root)
	switch {
	case args[1] == "recipe" && args[2] == "log":
		return runRecipeLog(t, root, args[3:]...)
	case args[1] == "recipe" && args[2] == "override":
		out, err := runOutput(t, recipeOverrideGrantCmd, args[1:]...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", line, err, out)
		}
		return out
	case args[1] == "sync-check":
		out, err := runOutput(t, syncCheckCmd, args[1:]...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", line, err, out)
		}
		return out
	}
	t.Fatalf("no runner for %q", line)
	return ""
}

// writeFinal is step 2 as a session does it: draft.md as it is, with each
// open finding and the deferred minor under '## Known Uncertainties'.
func writeFinal(t *testing.T, root, id string) {
	t.Helper()
	draft, err := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.Write(draft)
	b.WriteString("\n## Known Uncertainties\n\n")
	n := 0
	for _, f := range openFindings(t, root, id) {
		n++
		fmt.Fprintf(&b, "### U-%03d: %s\nOpens-with: go test ./...\n\n", n, f)
	}
	fmt.Fprintf(&b, "### U-%03d: log wording\nWhy-deferred: cosmetic.\nOpens-with: read the log line in a run.\n", n+1)
	writeRecipeFile(t, root, id, "final.md", b.String())
}

// copyDraftToFinal copies draft.md to final.md as it is, as the Finalize
// step does first: no Known Uncertainties entries yet, so DONE reaches
// step 2c (#194 holds DONE until final.md is the round's text).
func copyDraftToFinal(t *testing.T, root, id string) {
	t.Helper()
	draft, err := os.ReadFile(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeRecipeFile(t, root, id, "final.md", string(draft))
}

// followRemedy does what printed says, in its order: final.md (step 2,
// written by hand) registered with the printed command, every printed
// grant, and the printed sync-check.  answer stands in for the user's
// answer where the remedy asks for it.
func followRemedy(t *testing.T, root, id, printed, answer string) {
	t.Helper()
	if !strings.Contains(printed, "Copy draft.md to final.md") {
		t.Fatalf("the remedy does not start the order with final.md:\n%s", printed)
	}
	writeFinal(t, root, id)
	m := finalizeRe.FindStringSubmatch(printed)
	if m == nil {
		t.Fatalf("the remedy names no command that registers final.md:\n%s", printed)
	}
	runPrinted(t, root, m[1], answer)
	grants := grantLineRe.FindAllStringSubmatch(printed, -1)
	if len(grants) == 0 {
		t.Fatalf("the remedy names no grant:\n%s", printed)
	}
	for _, g := range grants {
		runPrinted(t, root, strings.TrimSpace(g[1]), answer)
	}
	if s := syncCheckRe.FindStringSubmatch(printed); s != nil {
		runPrinted(t, root, s[1], answer)
	}
}

// printedRemedy is the remedy in what `bts recipe log` printed at the cap:
// from its first line to the end of the report, before the command's
// error, which runRecipeLog appends.
func printedRemedy(t *testing.T, printed string) string {
	t.Helper()
	start := strings.Index(printed, "Tell the user")
	if start < 0 {
		t.Fatalf("no remedy in the cap report:\n%s", printed)
	}
	remedy, _, _ := strings.Cut(printed[start:], "\nround cap reached:")
	return strings.TrimSpace(remedy)
}

func grantedGates(t *testing.T, printed string) []string {
	t.Helper()
	var gates []string
	for _, g := range grantLineRe.FindAllStringSubmatch(printed, -1) {
		args := printedArgs(t, strings.TrimSpace(g[1]))
		for i := range args {
			if args[i] == "--gate" && i+1 < len(args) {
				gates = append(gates, args[i+1])
			}
		}
	}
	return gates
}

// The printed order reaches DONE on the first marker for every type whose
// DONE is the spec path, and each says what comes after for its type.
func TestRoundCapRemedy_FollowedAsPrintedReachesDone(t *testing.T) {
	for _, tc := range []struct{ typ, tail string }{
		{"blueprint", "/bts-implement"},
		{"debug", "/bts-implement"},
		{"", "/bts-implement"},
		{"design", "if the design is to be built here, `/bts-implement"},
		{"analyze", "has no implement phase"},
	} {
		t.Run("type="+tc.typ, func(t *testing.T) {
			id := "r-cap-" + tc.typ
			root, printed := capRecipe(t, id, tc.typ, "full")
			if !strings.Contains(printed, "[ROUND CAP]") {
				t.Fatalf("`bts recipe log` printed no [ROUND CAP] report:\n%s", printed)
			}
			if !strings.Contains(printed, tc.tail) {
				t.Errorf("the remedy does not say %q for a %q recipe:\n%s", tc.tail, tc.typ, printed)
			}
			if strings.Contains(printed, "<bts>") {
				t.Errorf("the remedy prints a literal marker (#204):\n%s", printed)
			}
			// The session grants at the cap with no one asked: the order
			// tells it to say so, and calls the grants approved nowhere.
			notice := "say plainly that you granted these overrides yourself because the round cap was reached, " +
				"that nobody approved them, and that the open findings are recorded under final.md's '## Known Uncertainties'"
			if !strings.Contains(printed, notice) {
				t.Errorf("`bts recipe log` does not tell the session what to say about its own grants:\n%s", printed)
			}
			if rest := strings.ReplaceAll(strings.ReplaceAll(printed, "nobody approved them", ""), "Do not call them approved", ""); strings.Contains(strings.ToLower(rest), "approv") {
				t.Errorf("the cap report calls the grants approved:\n%s", printed)
			}
			want := []string{"verification_not_passed", "convergence_budget", "absence_is_not_closure"}
			if got := grantedGates(t, printed); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("grants = %v, want exactly %v", got, want)
			}
			ids := openFindings(t, root, id)
			for _, g := range grantLineRe.FindAllStringSubmatch(printed, -1) {
				if strings.Contains(g[1], "--no-findings") {
					t.Errorf("a finding gate's grant names no findings: %s", g[1])
				}
				for _, f := range ids {
					if !strings.Contains(g[1], "--finding "+f) {
						t.Errorf("grant does not name open finding %s: %s", f, g[1])
					}
				}
			}

			remedy := printedRemedy(t, printed)
			if reason := blindStop(t, root); !strings.Contains(reason, remedy) {
				t.Fatalf("the blind stop at the cap does not print the remedy `bts recipe log` printed:\n%s", reason)
			}
			reason := markDone(t, root)
			if !strings.Contains(reason, remedy) || strings.Contains(reason, "Fix and re-verify") {
				t.Fatalf("DONE at the cap does not print the remedy `bts recipe log` printed:\n%s", reason)
			}
			// The remedy is the way on; the gate's own grant footer would
			// be a second, different one.
			if strings.Contains(reason, "If proceeding is the right call") {
				t.Errorf("DONE at the cap appends the gate's grant footer to the remedy:\n%s", reason)
			}
			followRemedy(t, root, id, printed, "")
			if reason := blindStop(t, root); reason != "" {
				t.Errorf("the blind stop still blocks with the grants in force:\n%s", reason)
			}
			if reason := markDone(t, root); reason != "" {
				t.Fatalf("DONE blocked after the printed order:\n%s", reason)
			}
			// At the cap the order fills in the reason: the owner's decision
			// is that the cap itself is the reason (at the budget it is the
			// user's answer).
			recs, _ := state.ReadOverrides(root, id)
			for _, rec := range recs {
				if !strings.HasPrefix(rec.Reason, "round cap verify.max_rounds=3 reached") {
					t.Errorf("grant of %s recorded reason %q, want the cap's", rec.Gate, rec.Reason)
				}
			}
			r, _ := state.LoadRecipeState(root, id)
			view, _ := engine.RecipeOverrides(root, r)
			for _, is := range checkVerifyLog(root, id, view) {
				if is.level == "error" {
					t.Errorf("doctor errs after DONE passed at the cap: %s", is.message)
				}
			}
		})
	}
}

// A loop capped on a delta round, after edits since its last full pass,
// takes no override: the remedy names that exit, one more full round, and
// grants none.  Following it, the full round is capped too, and its order
// reaches DONE.
func TestRoundCapRemedy_DeltaCappedTakesOneFullRound(t *testing.T) {
	id := "r-cap-delta"
	root, printed := capRecipe(t, id, "blueprint", "delta")
	if got := grantedGates(t, printed); len(got) != 0 {
		t.Fatalf("a remedy no grant can pass prints grants %v:\n%s", got, printed)
	}
	if !strings.Contains(printed, "full verify round on the current text") {
		t.Fatalf("the remedy does not name the full round:\n%s", printed)
	}
	// The full round is the only way out here, so the report must not
	// open by forbidding another round (the Fable review's finding 1).
	if strings.Contains(printed, "another round is not the answer") || !strings.Contains(printed, "the way out below comes first") {
		t.Errorf("the report contradicts its own way out:\n%s", printed)
	}
	// Restoring the round's text is no way out: the round was a delta
	// round on edited text, and rule 3 would still hold it.
	if strings.Contains(printed, "Restore") || strings.Contains(printed, "`cp ") {
		t.Errorf("the report offers a restore rule 3 would refuse:\n%s", printed)
	}
	block := blindStop(t, root)
	if !strings.Contains(block, "full verify round on the current text") {
		t.Fatalf("the blind stop does not name the full round:\n%s", block)
	}
	// Edited again after the cap: still the full round alone.
	path := filepath.Join(state.RecipeDir(root, id), "draft.md")
	round3, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(round3, []byte("\nedited after the cap\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if block := blindStop(t, root); !strings.Contains(block, "full verify round on the current text") || strings.Contains(block, "Restore") {
		t.Errorf("edited after a delta cap: want the full round alone:\n%s", block)
	}

	printed = capRound(t, root, id, "full", "r4")
	if last := lastRound(t, root, id); last.FailedBy != state.FailedByRoundCap {
		t.Fatalf("round 4 = %s/%s, want failed by the cap", last.Status, last.FailedBy)
	}
	followRemedy(t, root, id, printed, "")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the full round's order:\n%s", reason)
	}
}

// Editing draft.md after the cap (the old remedy's first step) takes it
// off the round's text.  The DONE block names the exits, and restoring
// the round's text with the printed command puts the order back.
func TestRoundCapRemedy_EditFirstNamesARestoreThatPasses(t *testing.T) {
	id := "r-cap-edit"
	root, printed := capRecipe(t, id, "blueprint", "full")
	path := filepath.Join(state.RecipeDir(root, id), "draft.md")
	draft, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(draft, []byte("\n## Known Uncertainties\n\n### U-001: retry\nOpens-with: go test\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	block := markDone(t, root)
	m := restoreCmdRe.FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("DONE after an edit names no restore:\n%s", block)
	}
	if !strings.Contains(block, "full verify round") {
		t.Errorf("DONE after an edit does not name the full round:\n%s", block)
	}
	if blind := blindStop(t, root); !strings.Contains(blind, m[0]) {
		t.Errorf("the blind stop does not name the same restore:\n%s", blind)
	}
	runRestore(t, root, m)

	followRemedy(t, root, id, printed, "")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the restore and the order:\n%s", reason)
	}
}

// runRestore does what a printed restore says: the copy, then the record.
func runRestore(t *testing.T, root string, m []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, m[1]))
	if err != nil {
		t.Fatalf("restore source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, m[2]), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runPrinted(t, root, m[3], "")
}

// Issue #210: an improve logged after the cap, then the printed restore
// and the order.  The restore left no record, so doctor warned "improve
// before finalize without verify" on the finalized recipe for good.  The
// printed command records it, and doctor reads it.
func TestRoundCapRemedy_ARestoreAfterAnImproveLeavesNoFlowWarning(t *testing.T) {
	id := "r-cap-improve"
	root, printed := capRecipe(t, id, "blueprint", "full")
	path := filepath.Join(state.RecipeDir(root, id), "draft.md")
	draft, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(draft, []byte("\nimproved after the cap\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	runRecipeLog(t, root, id, "--action", "improve", "--output", "draft.md")

	m := restoreCmdRe.FindStringSubmatch(markDone(t, root))
	if m == nil {
		t.Fatal("DONE after the improve names no restore")
	}
	runRestore(t, root, m)
	followRemedy(t, root, id, printed, "")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the restore and the order:\n%s", reason)
	}

	r, _ := state.LoadRecipeState(root, id)
	view, _ := engine.RecipeOverrides(root, r)
	for _, is := range checkFlowCompliance(state.RecipeDir(root, id), r, view) {
		if strings.Contains(is.message, "improve before finalize") {
			t.Errorf("the improve was put back before finalize, yet doctor warns: %+v", is)
		}
	}
	entries, _ := state.ReadChangelog(root, id)
	var restores int
	for _, e := range entries {
		if e.Action == "restore" && e.Output == "draft.md" {
			restores++
		}
	}
	if restores != 1 {
		t.Errorf("the changelog must record the restore of draft.md once, got %d in %+v", restores, entries)
	}
	if manifest, _ := state.LoadManifest(root, id); manifest.Documents["draft.md"].Type != "draft" {
		t.Errorf("the restore must leave draft.md's manifest entry as it was, got %+v", manifest.Documents["draft.md"])
	}
}

// The budget's remedy asks the user first: it holds the question and
// grants nothing before the answer, which then is each grant's reason.
func TestRoundCapRemedy_BudgetAsksBeforeGranting(t *testing.T) {
	id := "r-budget"
	root := newRecipeFixture(t, id, "verify", 0, 0, nil)
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 2\n  max_rounds: 0\n")
	writeRecipeFile(t, root, id, "draft.md", "# Draft\n\n## Overview\n\nRevision 1.\n")
	runRecipeLog(t, root, id, "--action", "draft", "--output", "draft.md")
	var printed string
	for i := 1; i <= 3 && !strings.Contains(printed, "[CONVERGENCE FAILED]"); i++ {
		printed = capRound(t, root, id, "full", fmt.Sprintf("r%d", i))
	}
	if last := lastRound(t, root, id); last.FailedBy != state.FailedByConvergence {
		t.Fatalf("last round = %s/%s, want failed by the budget:\n%s", last.Status, last.FailedBy, printed)
	}
	if !strings.Contains(printed, "bts recipe decision hold") || !strings.Contains(printed, "grant nothing before they answer") {
		t.Fatalf("the budget's remedy does not ask first:\n%s", printed)
	}
	if !strings.Contains(printed, "<the user's answer>") {
		t.Fatalf("the budget's grants do not take the user's answer as their reason:\n%s", printed)
	}
	if strings.Contains(printed, "granted these overrides yourself") {
		t.Errorf("at the budget the user decides, yet the order says the session granted on its own:\n%s", printed)
	}
	followRemedy(t, root, id, printed, "finish with them open; the tests will tell")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the budget's order:\n%s", reason)
	}
	recs, _ := state.ReadOverrides(root, id)
	for _, r := range recs {
		if r.Reason != "finish with them open; the tests will tell" {
			t.Errorf("grant of %s recorded reason %q, not the user's answer", r.Gate, r.Reason)
		}
	}
}

// The blind stop at the cap lets the turn end once the decision is
// recorded (an override of a round gate in force on the round), or while
// a verify fork runs, and not on a grant that does not apply: revoked,
// pinned to another revision, or of a gate the round does not fail.
// Letting the turn end goes on to the other checks: a verified document
// edited since its round still blocks (rule 3).
func TestRoundCapRemedy_BlindStopEndsOnARecordedDecisionOnly(t *testing.T) {
	id := "r-cap-o2"
	root, printed := capRecipe(t, id, "blueprint", "full")
	ids := openFindings(t, root, id)
	h, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "draft.md"))
	for _, rec := range []state.OverrideRecord{
		{Gate: "verification_not_passed", Doc: "draft.md", DocHash: "sha256:" + strings.Repeat("0", 64), Findings: ids, Reason: "another revision"},
		{Gate: "convergence_budget", Doc: "draft.md", DocHash: h, Findings: ids, Reason: "granted"},
		{Gate: "convergence_budget", Doc: "draft.md", Revoked: true, Reason: "taken back"},
		{Gate: "falsifier_assigned", Doc: "draft.md", DocHash: h, Reason: "not a gate the round fails"},
	} {
		rec.Timestamp = "2026-12-11T00:00:00Z"
		if err := state.AppendOverride(root, id, &rec); err != nil {
			t.Fatal(err)
		}
	}
	if blindStop(t, root) == "" {
		t.Fatal("a stale, revoked or unrelated grant let the turn end at the cap")
	}

	if err := state.MarkVerifyStarted(root, "agent-cap", "verifier"); err != nil {
		t.Fatal(err)
	}
	if reason := blindStop(t, root); reason != "" {
		t.Fatalf("a verify fork is running (the full round): the turn may end, got:\n%s", reason)
	}
	state.ClearVerifyInFlight(root)

	// A verified wireframe.md, edited after its round.
	dir := state.RecipeDir(root, id)
	writeRecipeFile(t, root, id, "wireframe.md", "# Wireframe\n")
	hw, _, _ := state.FileContentHash(filepath.Join(dir, "wireframe.md"))
	entries, _ := state.ReadVerifyLog(root, id)
	entries = append([]state.VerifyLogEntry{{Iteration: 1, Doc: "wireframe.md", FullPass: true, DocHash: hw, Status: "converged"}}, entries...)
	var lines []string
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	writeRecipeFile(t, root, id, "verify-log.jsonl", strings.Join(lines, "\n")+"\n")
	writeRecipeFile(t, root, id, "wireframe.md", "# Wireframe, edited\n")

	followRemedyGrantsOnly(t, root, id, printed)
	reason := blindStop(t, root)
	if !strings.Contains(reason, "Rule 3") || !strings.Contains(reason, "wireframe.md") {
		t.Fatalf("with the decision recorded, the edited wireframe.md must still block (rule 3), got:\n%s", reason)
	}
}

// followRemedyGrantsOnly runs the printed grants and nothing else.
func followRemedyGrantsOnly(t *testing.T, root, id, printed string) {
	t.Helper()
	for _, g := range grantLineRe.FindAllStringSubmatch(printed, -1) {
		runPrinted(t, root, strings.TrimSpace(g[1]), "")
	}
}

// doctor's fix for a stopped loop is the stop's summary, not another round.
func TestRoundCapRemedy_DoctorNamesTheRemedy(t *testing.T) {
	id := "r-cap-doc"
	root, _ := capRecipe(t, id, "blueprint", "full")
	r, _ := state.LoadRecipeState(root, id)
	view, _ := engine.RecipeOverrides(root, r)
	issues := recipeVerifyIssues(root, r, view)
	if len(issues) != 1 || !strings.Contains(issues[0].fix, "stopped at the round cap") {
		t.Errorf("doctor at the cap: want the stop's summary as the fix, got %+v", issues)
	}
}

// When the cap and the budget fire on one round, the log records the
// budget, and every printer gives the budget's remedy.
func TestRoundCapRemedy_CapAndBudgetOnOneRoundPrintTheBudget(t *testing.T) {
	id := "r-cap-both"
	root := newRecipeFixture(t, id, "verify", 0, 0, nil)
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 2\n  max_rounds: 3\n")
	writeRecipeFile(t, root, id, "draft.md", "# Draft\n\n## Overview\n\nRevision 1.\n")
	runRecipeLog(t, root, id, "--action", "draft", "--output", "draft.md")
	var printed string
	for i := 1; i <= 3; i++ {
		printed = capRound(t, root, id, "full", fmt.Sprintf("r%d", i))
	}
	if last := lastRound(t, root, id); last.FailedBy != state.FailedByConvergence || last.RoundCap != 3 {
		t.Fatalf("round 3 = %s/%s (cap %d), want the budget recorded at the cap", last.Status, last.FailedBy, last.RoundCap)
	}
	if !strings.Contains(printed, "[CONVERGENCE FAILED]") || strings.Contains(printed, "[ROUND CAP]") ||
		!strings.Contains(printed, "grant nothing before they answer") {
		t.Fatalf("`bts recipe log` does not give the budget's remedy:\n%s", printed)
	}
	if reason := blindStop(t, root); !strings.Contains(reason, "gave up") || !strings.Contains(reason, "grant nothing before they answer") {
		t.Errorf("the blind stop does not give the budget's remedy:\n%s", reason)
	}
	if reason := markDone(t, root); !strings.Contains(reason, "grant nothing before they answer") || strings.Contains(reason, "round cap verify.max_rounds") {
		t.Errorf("DONE does not give the budget's remedy:\n%s", reason)
	}
	out, _ := runOutput(t, recipeAssessPrecheckCmd, "recipe", "assess-precheck", id)
	if !strings.Contains(out, "stopped converging") || !strings.Contains(out, "grant nothing before they answer") ||
		strings.Contains(out, "stopped at the round cap") {
		t.Errorf("assess-precheck does not give the budget's remedy:\n%s", out)
	}
}

// After the order's grants, an edit to draft.md takes the text off the
// round they were granted on: the blind stop blocks again and names the
// restore, which puts the grants back in force, and final.md, written
// from that text, stays.
func TestRoundCapRemedy_AnEditAfterTheGrantsBlocksAgain(t *testing.T) {
	id := "r-cap-regrant"
	root, printed := capRecipe(t, id, "blueprint", "full")
	followRemedy(t, root, id, printed, "")
	if reason := blindStop(t, root); reason != "" {
		t.Fatalf("with the grants in force the turn may end, got:\n%s", reason)
	}
	path := filepath.Join(state.RecipeDir(root, id), "draft.md")
	draft, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(draft, []byte("\nedited after the grants\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	block := blindStop(t, root)
	m := restoreCmdRe.FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("an edit after the grants: the blind stop must block and name the restore, got:\n%s", block)
	}
	if strings.Contains(block, "Delete final.md as well") || !strings.Contains(block, "If you run the full round instead of restoring, delete final.md") {
		t.Errorf("final.md stays right after a restore; deleting it belongs to the full round:\n%s", block)
	}
	if reason := markDone(t, root); reason == "" {
		t.Fatal("DONE passed on text no grant was weighed on")
	}
	data, err := os.ReadFile(filepath.Join(root, m[1]))
	if err != nil {
		t.Fatalf("restore source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, m[2]), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if reason := blindStop(t, root); reason != "" {
		t.Errorf("after the restore the grants apply again, got:\n%s", reason)
	}
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the restore:\n%s", reason)
	}
}

// A capped round that also misses completion evidence (a delta round on
// the full pass's text, or one dimension) names those gates too, with
// --no-findings, and following the order still reaches DONE.
func TestRoundCapRemedy_EvidenceGatesAreGrantedWithNoFindings(t *testing.T) {
	for _, tc := range []struct {
		name, typ string
		sh        capShape
		gate      string
	}{
		{"delta round on the full pass's text", "blueprint", capShape{
			body: func(i int) string {
				return fmt.Sprintf("# Draft\n\n## Overview\n\nRevision %d.\n", min(i, 2))
			},
			scope: func(i int) string {
				if i == 3 {
					return "delta"
				}
				return "full"
			},
		}, "full_pass_before_final"},
		{"one dimension", "design", capShape{dims: []string{"verify"}}, "all_dimensions_before_final"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "r-cap-ev"
			root, printed := capRecipeWith(t, id, tc.typ, tc.sh)
			want := []string{"verification_not_passed", "convergence_budget", tc.gate, "absence_is_not_closure"}
			if got := grantedGates(t, printed); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("grants = %v, want exactly %v:\n%s", got, want, printed)
			}
			if !strings.Contains(printed, "--gate "+tc.gate+" --no-findings") {
				t.Errorf("%s is not about findings: want --no-findings:\n%s", tc.gate, printed)
			}
			followRemedy(t, root, id, printed, "")
			if reason := markDone(t, root); reason != "" {
				t.Fatalf("DONE blocked after the printed order:\n%s", reason)
			}
		})
	}
}

// With the grants in force but step 2 skipped, the gates that read the
// spec file say where the entries and rows go at a stopped loop: final.md,
// not an edit to draft.md and another round.
func TestRoundCapRemedy_TheSpecFileGatesPointAtFinalMd(t *testing.T) {
	id := "r-cap-2c"
	root, printed := capRecipeWith(t, id, "blueprint", capShape{body: func(i int) string {
		return fmt.Sprintf("# Draft\n\n## Overview\n\nRevision %d.\n\n## Invariants\n\nINV-1: one writer at a time.\n", i)
	}})
	if !strings.Contains(printed, "--gate falsifier_assigned --no-findings") {
		t.Fatalf("an invariant with no falsifier: want its grant in the order:\n%s", printed)
	}
	for _, g := range grantLineRe.FindAllStringSubmatch(printed, -1) {
		if !strings.Contains(g[1], "falsifier_assigned") {
			runPrinted(t, root, strings.TrimSpace(g[1]), "")
		}
	}
	// Step 2c: a deferred minor, no Known Uncertainties anywhere.
	copyDraftToFinal(t, root, id)
	reason := markDone(t, root)
	if !strings.Contains(reason, "write them in final.md") || strings.Contains(reason, "re-run /bts-verify") {
		t.Errorf("step 2c at a stopped loop must point at final.md, not another round:\n%s", reason)
	}
	// Step 2c-bis: final.md written, the falsifier grant not yet.
	writeFinal(t, root, id)
	reason = markDone(t, root)
	if !strings.Contains(reason, "do not edit draft.md") || !strings.Contains(reason, "grant falsifier_assigned") ||
		strings.Contains(reason, "re-verify") {
		t.Errorf("step 2c-bis at a stopped loop must name the grant, not an edit and another round:\n%s", reason)
	}

	// With the cap raised the loop runs again, and 2c-bis keeps its
	// running-loop body (Fable round 4, N2).
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 9\n")
	reason = markDone(t, root)
	if !strings.Contains(reason, "Then re-verify") || strings.Contains(reason, "do not edit draft.md") {
		t.Errorf("step 2c-bis with the cap raised keeps its edit-and-reverify body:\n%s", reason)
	}
}

// A clean round on another document logged after the cap (the order's own
// "verify wireframe.md again") does not lift draft.md's stop: the blind
// stop, the hint, doctor and the precheck still read it.
func TestRoundCapRemedy_ALaterRoundOnAnotherDocumentKeepsTheStop(t *testing.T) {
	id := "r-cap-wf"
	root, printed := capRecipe(t, id, "blueprint", "full")
	writeRecipeFile(t, root, id, "wireframe.md", "# Wireframe\n")
	v := writeRecipeFile(t, root, id, "verification.md", "# V wf\n\n<bts-findings>\n{\"critical\":0,\"major\":0,"+
		"\"minor_resolvable\":0,\"minor_deferred\":0,\"info\":0,\"findings\":[],\"confirmed_fixed\":[]}\n</bts-findings>\n")
	runRecipeLog(t, root, id, "--from-verification", v, "--doc", "wireframe.md", "--scope", "full", "--dimension", "verify", "--dimension", "audit")
	if last := lastRound(t, root, id); last.Doc != "wireframe.md" || last.Status == "failed" {
		t.Fatalf("the log's last round = %s/%s, want a clean wireframe.md round", last.Doc, last.Status)
	}
	remedy := printedRemedy(t, printed)
	if reason := blindStop(t, root); !strings.Contains(reason, remedy) {
		t.Errorf("the blind stop lets the turn end with nothing recorded:\n%s", reason)
	}
	r, _ := state.LoadRecipeState(root, id)
	if stop, ok := engine.ReadLoopStop(root, r); !ok || stop.Round.Doc != "draft.md" {
		t.Errorf("ReadLoopStop = %v on %q, want draft.md's stop", ok, stop.Round.Doc)
	}
	view, _ := engine.RecipeOverrides(root, r)
	named := false
	for _, is := range recipeVerifyIssues(root, r, view) {
		named = named || strings.Contains(is.fix, "stopped at the round cap")
	}
	if !named {
		t.Errorf("doctor does not name the stop")
	}
	out, _ := runOutput(t, recipeAssessPrecheckCmd, "recipe", "assess-precheck", id)
	if !strings.Contains(out, "HALT_CONVERGENCE_FAILED") || !strings.Contains(out, remedy) {
		t.Errorf("precheck:\n%s", out)
	}

	// A wireframe.md round with a major open, logged last: DONE judges
	// draft.md's round, so doctor's error is that round's, with the stop's
	// summary as its fix, and none on wireframe.md's (issue #203).
	v = writeRecipeFile(t, root, id, "verification.md", "# V wf2\n\n<bts-findings>\n{\"critical\":0,\"major\":1,"+
		"\"minor_resolvable\":0,\"minor_deferred\":0,\"info\":0,\"findings\":[{\"severity\":\"major\",\"title\":\"wf gap\",\"anchor\":\"wf\"}],"+
		"\"confirmed_fixed\":[]}\n</bts-findings>\n")
	runRecipeLog(t, root, id, "--from-verification", v, "--doc", "wireframe.md", "--scope", "full", "--dimension", "verify", "--dimension", "audit")
	if last := lastRound(t, root, id); last.Doc != "wireframe.md" || last.Major != 1 {
		t.Fatalf("the log's last round = %s with %d majors, want wireframe.md's with one", last.Doc, last.Major)
	}
	r, _ = state.LoadRecipeState(root, id)
	view, _ = engine.RecipeOverrides(root, r)
	issues := recipeVerifyIssues(root, r, view)
	stopFix, wireframe := false, false
	for _, is := range issues {
		stopFix = stopFix || (is.level == "error" && strings.Contains(is.fix, "stopped at the round cap"))
		wireframe = wireframe || strings.Contains(is.message, "0 critical, 1 major")
	}
	if !stopFix || wireframe {
		t.Errorf("doctor errs on draft.md's stopped round with the stop's summary (%v), and not on wireframe.md's major (%v): %+v",
			stopFix, wireframe, issues)
	}
}

// A round whose block listed no findings array gives the ledger nothing to
// name: the grants take --no-findings, no placeholder is printed, and the
// order still reaches DONE.
func TestRoundCapRemedy_AnEmptyLedgerReachesDone(t *testing.T) {
	id := "r-cap-noledger"
	root, printed := capRecipeWith(t, id, "design", capShape{block: func(i int) string {
		return fmt.Sprintf("# V r%d\n\n<bts-findings>\n{\"critical\":0,\"major\":2,\"minor_resolvable\":0,\"minor_deferred\":0,\"info\":0}\n</bts-findings>\n", i)
	}})
	if strings.Contains(printed, "<F-") || !strings.Contains(printed, "--gate verification_not_passed --no-findings") ||
		!strings.Contains(printed, "the ledger holds no open finding") {
		t.Fatalf("an empty ledger: want --no-findings and where the findings are:\n%s", printed)
	}
	followRemedy(t, root, id, printed, "")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the printed order:\n%s", reason)
	}
}

// Rounds logged without --doc record no revision, and recording the
// capped round again is refused as the same content.  The remedy names
// one more full round recorded with its document, and that round, capped
// in turn, prints the order that reaches DONE.
func TestRoundCapRemedy_ARoundWithNoRevisionTakesAFullRoundWithItsDocument(t *testing.T) {
	id := "r-cap-unscoped"
	root := newRecipeFixture(t, id, "verify", 0, 0, nil)
	r, _ := state.LoadRecipeState(root, id)
	r.Type = "design"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 3\n")
	writeRecipeFile(t, root, id, "draft.md", "# Draft\n")
	runRecipeLog(t, root, id, "--action", "draft", "--output", "draft.md")
	var printed string
	for i := 1; i <= 3; i++ {
		v := writeRecipeFile(t, root, id, "verification.md", capBlock(fmt.Sprintf("r%d", i)))
		printed = runRecipeLog(t, root, id, "--from-verification", v, "--scope", "full", "--dimension", "verify", "--dimension", "audit")
	}
	if strings.Contains(printed, "Record the round again") || len(grantedGates(t, printed)) > 0 {
		t.Fatalf("no revision recorded: want no grant and no re-record:\n%s", printed)
	}
	m := regexp.MustCompile("`(bts recipe log [^`]*--doc [^`]*--scope full[^`]*)`").FindStringSubmatch(printed)
	if m == nil {
		t.Fatalf("the remedy names no full round recorded with --doc:\n%s", printed)
	}
	// The new round's verification, then the printed command as printed:
	// it carries the passes the capped round recorded.
	writeRecipeFile(t, root, id, "verification.md", capBlock("r4"))
	printed = runPrinted(t, root, m[1], "")
	if gates := grantedGates(t, printed); slices.Contains(gates, "all_dimensions_before_final") {
		t.Errorf("the printed round dropped the capped round's passes, so it owes %v:\n%s", gates, printed)
	}
	// Round 4 makes no progress either, so the budget fires with the cap and
	// the log records the budget, whose order asks the user first.
	if last := lastRound(t, root, id); last.Iteration != 4 || last.DocHash == "" || last.Status != "failed" {
		t.Fatalf("round 4 = %+v, want a recorded revision, failed", last)
	}
	followRemedy(t, root, id, printed, "finish with them open")
	if reason := markDone(t, root); reason != "" {
		t.Fatalf("DONE blocked after the full round's order:\n%s", reason)
	}
}

// After DONE passed under the order, the stop is history: the precheck no
// longer halts on it.  It runs in a child process, since an undecided
// precheck exits 10.
func TestRoundCapRemedy_ThePrecheckDoesNotHaltAfterDone(t *testing.T) {
	if os.Getenv("BTS_TEST_PRECHECK_CHILD") == "1" {
		id := "r-cap-after"
		root, printed := capRecipe(t, id, "blueprint", "full")
		followRemedy(t, root, id, printed, "")
		if reason := markDone(t, root); reason != "" {
			t.Fatalf("DONE blocked after the printed order:\n%s", reason)
		}
		if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
			t.Fatalf("phase after DONE = %q", r.Phase)
		}
		t.Chdir(root)
		fmt.Println("PRECHECK-START")
		_ = recipeAssessPrecheckCmd.RunE(recipeAssessPrecheckCmd, []string{id})
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRoundCapRemedy_ThePrecheckDoesNotHaltAfterDone$")
	cmd.Env = append(os.Environ(), "BTS_TEST_PRECHECK_CHILD=1")
	out, _ := cmd.CombinedOutput()
	_, precheck, ok := strings.Cut(string(out), "PRECHECK-START")
	if !ok {
		t.Fatalf("the child did not reach the precheck:\n%s", out)
	}
	if strings.Contains(precheck, "HALT_CONVERGENCE_FAILED") || strings.Contains(precheck, "emit the DONE marker") {
		t.Errorf("after DONE the precheck still halts on the stop:\n%s", precheck)
	}
}

// Another verified document edited after its full pass holds DONE by rule
// 3, which takes no override.  The order names the two exits that clear
// it, and each reaches DONE; a delta round, which does not clear it, is
// not one of them.
func TestRoundCapRemedy_AnotherEditedDocumentNamesExitsThatPass(t *testing.T) {
	cleanBlock := "# V wf %s\n\n<bts-findings>\n{\"critical\":0,\"major\":0,\"minor_resolvable\":0,\"minor_deferred\":0,\"info\":0," +
		"\"findings\":[],\"confirmed_fixed\":[]}\n</bts-findings>\n"
	wireframeRound := func(t *testing.T, root, id, scope, tag string) {
		t.Helper()
		v := writeRecipeFile(t, root, id, "verification.md", fmt.Sprintf(cleanBlock, tag))
		runRecipeLog(t, root, id, "--from-verification", v, "--doc", "wireframe.md", "--scope", scope,
			"--dimension", "verify", "--dimension", "audit")
	}
	// setup returns the project and the order the precheck prints.
	setup := func(t *testing.T, id string) (root, order string) {
		t.Helper()
		root, _ = capRecipe(t, id, "blueprint", "full")
		writeRecipeFile(t, root, id, "wireframe.md", "# Wireframe\n")
		wireframeRound(t, root, id, "full", "w1")
		writeRecipeFile(t, root, id, "wireframe.md", "# Wireframe, edited after its round\n")
		out, _ := runOutput(t, recipeAssessPrecheckCmd, "recipe", "assess-precheck", id)
		if !strings.Contains(out, "run a full verify round on wireframe.md") || !strings.Contains(out, "a delta round does not clear it") {
			t.Fatalf("the order does not name the full round on wireframe.md:\n%s", out)
		}
		return root, out
	}

	t.Run("restore", func(t *testing.T) {
		id := "r-cap-other-restore"
		root, order := setup(t, id)
		m := restoreCmdRe.FindStringSubmatch(order)
		if m == nil || !strings.HasSuffix(m[2], "wireframe.md") {
			t.Fatalf("the order names no restore of wireframe.md:\n%s", order)
		}
		runRestore(t, root, m)
		followRemedy(t, root, id, order, "")
		if reason := markDone(t, root); reason != "" {
			t.Fatalf("DONE blocked after the restore and the order:\n%s", reason)
		}
	})

	t.Run("full round", func(t *testing.T) {
		id := "r-cap-other-full"
		root, order := setup(t, id)
		followRemedy(t, root, id, order, "")
		wireframeRound(t, root, id, "delta", "w2")
		if reason := markDone(t, root); !strings.Contains(reason, "wireframe.md") {
			t.Fatalf("a delta round on wireframe.md does not clear rule 3, so DONE must still block on it, got:\n%s", reason)
		}
		wireframeRound(t, root, id, "full", "w3")
		if reason := markDone(t, root); reason != "" {
			t.Fatalf("DONE blocked after the full round on wireframe.md:\n%s", reason)
		}
	})
}

// A cap the owner raised after the stop lifts it: the printers go back to
// the running loop's words, and the next round may run.
func TestRoundCapRemedy_ARaisedCapLiftsEveryPrinter(t *testing.T) {
	if os.Getenv("BTS_TEST_LIFTED_CHILD") == "1" {
		id := "r-cap-lifted-pre"
		root, _ := capRecipe(t, id, "blueprint", "full")
		writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 9\n")
		t.Chdir(root)
		fmt.Println("PRECHECK-START")
		_ = recipeAssessPrecheckCmd.RunE(recipeAssessPrecheckCmd, []string{id})
		os.Exit(0)
	}
	id := "r-cap-lifted"
	root, printed := capRecipe(t, id, "blueprint", "full")
	followRemedyGrantsOnly(t, root, id, printed)
	writeProjectFile(t, root, ".bts/config/settings.yaml", "verify:\n  max_iterations: 0\n  max_rounds: 9\n")

	// Step 2c: with the stop lifted, the deferred minor's entry may go in
	// draft.md and the next round verify it.
	copyDraftToFinal(t, root, id)
	if reason := markDone(t, root); !strings.Contains(reason, "re-run /bts-verify") || strings.Contains(reason, "write them in final.md") {
		t.Errorf("step 2c with the cap lifted keeps its running-loop body:\n%s", reason)
	}
	r, _ := state.LoadRecipeState(root, id)
	view, _ := engine.RecipeOverrides(root, r)
	for _, is := range recipeVerifyIssues(root, r, view) {
		if strings.Contains(is.fix, "stopped at the round cap") {
			t.Errorf("doctor names a stop the raised cap lifted: %+v", is)
		}
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestRoundCapRemedy_ARaisedCapLiftsEveryPrinter$")
	cmd.Env = append(os.Environ(), "BTS_TEST_LIFTED_CHILD=1")
	out, _ := cmd.CombinedOutput()
	_, precheck, ok := strings.Cut(string(out), "PRECHECK-START")
	if !ok {
		t.Fatalf("the child did not reach the precheck:\n%s", out)
	}
	if strings.Contains(precheck, "HALT_CONVERGENCE_FAILED") {
		t.Errorf("the precheck halts on a stop the raised cap lifted:\n%s", precheck)
	}
}

// doctor names a loop stopped with minors only, which its criticals-and-
// majors check does not see (#29's second report had that shape).
func TestRoundCapRemedy_DoctorNamesAStopWithMinorsOnly(t *testing.T) {
	id := "r-cap-minor"
	root, _ := capRecipeWith(t, id, "design", capShape{block: func(i int) string {
		return fmt.Sprintf("# V r%d\n\n<bts-findings>\n{\"critical\":0,\"major\":0,\"minor_resolvable\":2,\"minor_deferred\":0,\"info\":0,\n"+
			"\"findings\":[{\"severity\":\"minor_resolvable\",\"title\":\"a\",\"anchor\":\"a\"},"+
			"{\"severity\":\"minor_resolvable\",\"title\":\"b\",\"anchor\":\"b\"}],\"confirmed_fixed\":[]}\n</bts-findings>\n", i)
	}})
	r, _ := state.LoadRecipeState(root, id)
	view, _ := engine.RecipeOverrides(root, r)
	issues := recipeVerifyIssues(root, r, view)
	if len(issues) != 1 || issues[0].level != "warning" || !strings.Contains(issues[0].fix, "stopped at the round cap") {
		t.Errorf("doctor at a cap with minors only: want one warning naming the stop, got %+v", issues)
	}
}

// assess-precheck halts on the stopped round with the one-line summary in
// its decision block and the remedy after it, as `bts recipe log` printed.
func TestRoundCapRemedy_PrecheckPrintsTheSameRemedy(t *testing.T) {
	id := "r-cap-pre"
	_, printed := capRecipe(t, id, "blueprint", "full")
	out, _ := runOutput(t, recipeAssessPrecheckCmd, "recipe", "assess-precheck", id)
	if !strings.Contains(out, `"action": "HALT_CONVERGENCE_FAILED"`) {
		t.Fatalf("precheck at the cap:\n%s", out)
	}
	remedy := printedRemedy(t, printed)
	if !strings.Contains(out, remedy) {
		t.Errorf("precheck's remedy differs from `bts recipe log`'s:\n--- log\n%s\n--- precheck\n%s", remedy, out)
	}
	dec := out[:strings.Index(out, "</bts-decision>")]
	if strings.Contains(dec, `\n`) {
		t.Errorf("the decision block's reason spans lines:\n%s", dec)
	}
}
