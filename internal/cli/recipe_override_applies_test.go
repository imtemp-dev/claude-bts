package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// overrideRecipe makes a project in a git repository (a fix recipe's code
// fingerprint is the tree's) with one recipe of the given type and phase,
// and the spec documents a --doc can name.
func overrideRecipe(t *testing.T, typ, phase string) (root, id string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root = t.TempDir()
	id = "r-001-override"
	dir := state.RecipeDir(root, id)
	for _, d := range []string{dir, filepath.Join(root, ".bts", "local"), filepath.Join(root, "src")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(root, "src", "login.py"): "ok = given == stored\n",
		filepath.Join(root, "README.md"):       "readme\n",
		filepath.Join(dir, "draft.md"):         "# Draft\n",
		filepath.Join(dir, "final.md"):         "# Final\n",
		filepath.Join(dir, "fix-spec.md"):      "# Fix\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: typ, Phase: phase}); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(root)
	return root, id
}

// grantArgs are the arguments of `bts recipe override grant` for gate:
// --doc for a gate about a document, nothing for one about the code.
func grantArgs(id, gate, doc string) []string {
	args := []string{"recipe", "override", "grant", id, "--gate", gate, "--no-findings", "--reason", "the user decided"}
	if doc != "" {
		args = append(args, "--doc", doc)
	}
	return args
}

// Issue #176: grant accepted an override of a gate the stop hook never
// checks for the recipe, and status, doctor and stats then reported the
// recipe as overridden while nothing had changed.  A fix recipe's FIX DONE
// checks neither the review, the sync nor the falsifiers, nor any DONE gate;
// a handler that checks a gate only for one type (falsifier_assigned for a
// blueprint, the falsifier gates for a build recipe) does not check it for
// the others.
func TestOverrideGrant_RefusesAGateTheRecipeNeverChecks(t *testing.T) {
	cases := []struct{ typ, phase, gate, doc string }{
		{"fix", "test", "review_before_done", ""},
		{"fix", "test", "sync_after_test", ""},
		{"fix", "test", "falsifiers_green", ""},
		{"fix", "test", "falsifiers_able_to_fail", ""},
		{"fix", "test", "replicated_clean_pass", "fix-spec.md"},
		{"blueprint", "test", "falsifiers_green", ""},
		{"debug", "test", "falsifiers_able_to_fail", ""},
		{"", "test", "falsifiers_green", ""},
		{"debug", "draft", "falsifier_assigned", "final.md"},
		{"design", "draft", "falsifier_assigned", "final.md"},
		{"analyze", "draft", "review_before_done", ""},
		{"analyze", "draft", "app_proven", ""},
		{"build", "skeleton", "verification_not_passed", "final.md"},
	}
	for _, c := range cases {
		t.Run(c.typ+"/"+c.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, c.typ, c.phase)
			err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, c.gate, c.doc)...)
			if err == nil || !strings.Contains(err.Error(), "not checked for") {
				t.Fatalf("a %q recipe's completion gates never check %s, so grant must refuse it; got %v", c.typ, c.gate, err)
			}
			if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
				t.Fatalf("a refused grant must record nothing, got %+v", recs)
			}
		})
	}
}

// The overrides each recipe type's gates do read stay grantable.
func TestOverrideGrant_AcceptsAGateTheRecipeChecks(t *testing.T) {
	cases := []struct{ typ, phase, gate, doc string }{
		{"fix", "test", "interrogate_clean", ""},
		{"fix", "test", "app_proven", ""},
		{"build", "test", "falsifiers_green", ""},
		{"blueprint", "test", "review_before_done", ""},
		{"debug", "review", "sync_after_test", ""},
		{"blueprint", "draft", "falsifier_assigned", "final.md"},
		{"design", "draft", "replicated_clean_pass", "draft.md"},
		{"", "draft", "verification_not_passed", "draft.md"},
	}
	for _, c := range cases {
		t.Run(c.typ+"/"+c.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, c.typ, c.phase)
			if c.doc == "draft.md" {
				// A gate about the verify round judges the text a round
				// read; with no round it has nothing to judge yet.
				verifyRoundOn(t, root, id, "draft.md", true)
			}
			if err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, c.gate, c.doc)...); err != nil {
				t.Fatalf("a %q recipe in phase %s has %s checked ahead of it, so grant must accept it: %v", c.typ, c.phase, c.gate, err)
			}
			if recs, _ := state.ReadOverrides(root, id); len(recs) != 1 || recs[0].Gate != c.gate {
				t.Fatalf("the grant must be recorded, got %+v", recs)
			}
		})
	}
}

// Issue #176, the phase half: a gate is checked when its completion marker
// is decided.  Once the recipe is past that marker, or was cancelled, its
// lifecycle does not reach the gate again, and a grant made then would
// report the recipe as overridden after the fact.
func TestOverrideGrant_RefusesAGateWhoseMarkerHasPassed(t *testing.T) {
	const past = "past every completion marker that checks"
	cases := []struct{ typ, phase, gate, doc, want string }{
		{"fix", "complete", "app_proven", "", past},
		{"blueprint", "complete", "interrogate_clean", "", past},
		{"blueprint", "test", "replicated_clean_pass", "draft.md", past},
		{"design", "finalize", "verification_not_passed", "draft.md", past},
		{"", "complete", "interrogate_clean", "", past},
		{"fix", "cancelled", "app_proven", "", "cancelled"},
	}
	for _, c := range cases {
		t.Run(c.typ+"/"+c.phase+"/"+c.gate, func(t *testing.T) {
			root, id := overrideRecipe(t, c.typ, c.phase)
			err := runQuiet(t, recipeOverrideGrantCmd, grantArgs(id, c.gate, c.doc)...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("nothing checks %s on a %s recipe in phase %s, so grant must refuse it naming %q; got %v",
					c.gate, c.typ, c.phase, c.want, err)
			}
			if recs, _ := state.ReadOverrides(root, id); len(recs) != 0 {
				t.Fatalf("a refused grant must record nothing, got %+v", recs)
			}
		})
	}
}

// A ledger can still hold an override grant now refuses: granted before
// it did, or written by hand.  The recipe's completion gates never read it
// (overrideAllows re-checks the gate itself), so status and stats must not
// report it as in force, and doctor must say it has no effect and how to
// clear it, for the ones pinned to the code as it is: those are the ones
// it reported in force before.  The way it names must work.
func TestReports_IgnoreAnOverrideNoGateReads(t *testing.T) {
	root, id := overrideRecipe(t, "fix", "test")
	hash, err := state.RecipeImplHash(root, id)
	if err != nil || hash == "" {
		t.Fatalf("fingerprint: %q %v", hash, err)
	}
	for gate, pin := range map[string]string{
		"review_before_done":       hash,
		"tests_cover_current_code": hash,
		"sync_after_test":          "sha256:" + strings.Repeat("b", 64),
	} {
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: gate, Doc: state.CodeDoc, DocHash: pin, Reason: "granted before grant refused it",
		}); err != nil {
			t.Fatal(err)
		}
	}

	out, err := runOutput(t, recipeStatusCmd, "recipe", "status")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Overrides:") {
		t.Errorf("status must not report an override no gate reads as one in force:\n%s", out)
	}
	outs, err := gatherOutcomes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 || len(outs[0].Overrides) != 0 {
		t.Errorf("stats must not exclude the recipe for an override no gate reads, got %+v", outs)
	}
	issues := checkActiveOverrides(root, id)
	if len(issues) != 2 {
		t.Fatalf("doctor must name each current override no gate reads, and not the stale one, got %+v", issues)
	}
	for _, iss := range issues {
		if strings.Contains(iss.message, "in force") || !strings.Contains(iss.message, "no effect") ||
			!strings.Contains(iss.fix, "override revoke "+id) {
			t.Errorf("doctor must say the override has no effect and how to revoke it, got %+v", iss)
		}
		cmd, _, ok := strings.Cut(strings.TrimPrefix(iss.fix, "`"), "`")
		if !ok {
			t.Fatalf("doctor's fix names no command: %q", iss.fix)
		}
		args, err := splitCommand(strings.TrimPrefix(cmd, "bts "))
		if err != nil {
			t.Fatal(err)
		}
		out, err := runOutput(t, recipeOverrideRevokeCmd, args...)
		if err != nil {
			t.Fatalf("doctor's fix %q must work: %v", cmd, err)
		}
		if strings.Contains(out, "enforced again") {
			t.Errorf("revoking an override no gate read must not say a gate is enforced again:\n%s", out)
		}
	}
	if issues := checkActiveOverrides(root, id); len(issues) != 0 {
		t.Errorf("after doctor's fixes nothing is left to report, got %+v", issues)
	}
}

// splitCommand splits a command line on spaces, keeping a double-quoted
// argument whole.
func splitCommand(line string) ([]string, error) {
	var args []string
	for line = strings.TrimSpace(line); line != ""; line = strings.TrimSpace(line) {
		if strings.HasPrefix(line, `"`) {
			arg, rest, ok := strings.Cut(line[1:], `"`)
			if !ok {
				return nil, fmt.Errorf("unclosed quote in %q", line)
			}
			args, line = append(args, arg), rest
			continue
		}
		arg, rest, _ := strings.Cut(line, " ")
		args, line = append(args, arg), rest
	}
	return args, nil
}

// `override list` says what each record means now.  It printed a stale
// grant the same as a live one under --all, a revoked grant the same as a
// standing one, and listed an override no gate reads as in force.  Records
// are told apart by position: these all carry the same second, and the
// first two are the same grant made twice.
func TestOverrideList_SaysWhatEachRecordMeansNow(t *testing.T) {
	root, id := overrideRecipe(t, "fix", "test")
	hash, _ := state.RecipeImplHash(root, id)
	const when = "2026-12-01T00:00:00Z"
	ledger := []struct {
		rec   state.OverrideRecord
		state string
	}{
		{state.OverrideRecord{Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: hash, Reason: "live", Timestamp: when}, "superseded"},
		{state.OverrideRecord{Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: hash, Reason: "live", Timestamp: when}, "in force"},
		{state.OverrideRecord{Gate: "app_proven", Doc: state.CodeDoc, DocHash: "sha256:" + strings.Repeat("a", 64), Reason: "old code", Timestamp: when}, "stale"},
		{state.OverrideRecord{Gate: "review_before_done", Doc: state.CodeDoc, DocHash: hash, Reason: "by hand", Timestamp: when}, "not checked"},
		{state.OverrideRecord{Gate: "sync_after_test", Doc: state.CodeDoc, DocHash: hash, Reason: "by hand", Timestamp: when}, "revoked"},
		{state.OverrideRecord{Gate: "sync_after_test", Reason: "taken back", Revoked: true, Timestamp: when}, "revocation"},
	}
	for _, l := range ledger {
		if err := state.AppendOverride(root, id, &l.rec); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "interrogate_clean") != 1 || strings.Contains(out, "app_proven") ||
		strings.Contains(out, "review_before_done") || strings.Contains(out, "sync_after_test") {
		t.Errorf("without --all the list is the overrides in force, got:\n%s", out)
	}
	all, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id, "--all")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(all), "\n")
	if len(rows) != len(ledger)+1 {
		t.Fatalf("--all must show every record under a header, got:\n%s", all)
	}
	for i, l := range ledger {
		if row := rows[i+1]; !strings.HasPrefix(row, l.rec.Gate+" ") || !strings.Contains(row, "  "+l.state+"  ") {
			t.Errorf("record %d (%s) must read %q, got row %q in:\n%s", i, l.rec.Gate, l.state, row, all)
		}
	}
	js, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id, "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var decoded []struct {
		Gate  string `json:"gate"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(js), &decoded); err != nil || len(decoded) != len(ledger) {
		t.Fatalf("--json --all must give every record: %v\n%s", err, js)
	}
	for i, l := range ledger {
		if decoded[i].State != l.state {
			t.Errorf("--json record %d (%s) must carry state %q, got %q", i, l.rec.Gate, l.state, decoded[i].State)
		}
	}
}

// With recipe.json unreadable, `override list` cannot tell what a record
// means now, since that depends on the recipe's type and phase.  It lists
// every record as unknown, where it judged them as a recipe with no type
// and called a grant the recipe checks "not checked".
func TestOverrideList_UnreadableRecipeIsUnknown(t *testing.T) {
	root, id := overrideRecipe(t, "fix", "test")
	hash, _ := state.RecipeImplHash(root, id)
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "app_proven", Doc: state.CodeDoc, DocHash: hash, Reason: "the user decided",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "recipe.json"), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := runOutput(t, recipeOverrideListCmd, "recipe", "override", "list", id)
	if err != nil {
		t.Fatal(err)
	}
	if rows := strings.Split(strings.TrimSpace(out), "\n"); len(rows) != 2 ||
		!strings.HasPrefix(rows[1], "app_proven ") || !strings.Contains(rows[1], "  unknown  ") {
		t.Errorf("the grant must be listed, as unknown, got:\n%s", out)
	}
}
