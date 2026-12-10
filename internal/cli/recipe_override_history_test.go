package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #174: once a completion gate passed under an override, the reports
// dropped the override as soon as the code or document it was pinned to
// changed, so a recipe that finished past its gates read as one that
// passed them, and `bts stats` put it back into its means.  The Stop hook
// now records which overrides carried the recipe past each marker, and the
// reports read that record.  These tests compile against the code before
// the fix, so each can be shown failing there.

// fixRecipeAtFixDone makes a fix recipe in phase test whose FIX DONE gates
// all hold but the two prove gates, with test results on the code as it is.
// It returns a function that records the test results again, for after an
// edit.
func fixRecipeAtFixDone(t *testing.T) (root, id string, recordTests func()) {
	t.Helper()
	root, id = overrideRecipe(t, "fix", "test")
	t.Setenv("HOME", t.TempDir())
	_ = os.MkdirAll(filepath.Join(root, ".bts", "config"), 0755)
	_ = os.WriteFile(filepath.Join(root, ".bts", "config", ".template-version"), []byte("test"), 0644)
	recordTests = func() {
		t.Helper()
		h, err := state.RecipeImplHash(root, id)
		if err != nil || h == "" {
			t.Fatalf("fingerprint: %q %v", h, err)
		}
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "test-results.json"), []byte(fmt.Sprintf(
			`{"recipe_id":%q,"status":"pass","total":1,"passed":1,"recorded_by":"bts","impl_hash":%q}`, id, h)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	recordTests()
	return root, id, recordTests
}

// grantOnCode records an override of each gate pinned to the code as it is.
func grantOnCode(t *testing.T, root, id string, gates ...string) {
	t.Helper()
	h, err := state.RecipeImplHash(root, id)
	if err != nil || h == "" {
		t.Fatalf("fingerprint: %q %v", h, err)
	}
	for _, g := range gates {
		if err := state.AppendOverride(root, id, &state.OverrideRecord{
			Gate: g, Doc: state.CodeDoc, DocHash: h, Reason: "the user decided to finish the fix",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// fixDone ends a turn with FIX DONE and requires the recipe to complete.
func fixDone(t *testing.T, root, id string) {
	t.Helper()
	out, err := hook.NewStopHandler().Handle(&hook.HookInput{CWD: root, LastAssistantMessage: "<bts>FIX DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("FIX DONE must pass: %s", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "complete" {
		t.Fatalf("FIX DONE must complete the recipe, got phase %q", r.Phase)
	}
}

// completeFixUnderOverrides completes a fix recipe past both prove gates
// under overrides pinned to the code, then edits the code.
func completeFixUnderOverrides(t *testing.T) (root, id string) {
	t.Helper()
	root, id, _ = fixRecipeAtFixDone(t)
	grantOnCode(t, root, id, "interrogate_clean", "app_proven")
	fixDone(t, root, id)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("readme, edited after the fix\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return root, id
}

// overrideMessages are doctor's override rows, as "level: message".
func overrideMessages(root, id string) []string {
	var out []string
	for _, iss := range checkActiveOverrides(root, id) {
		out = append(out, iss.level+": "+iss.message)
	}
	return out
}

// statsOverrides are the gates `bts stats` names for the one recipe.
func statsOverrides(t *testing.T, root string) []string {
	t.Helper()
	outs, err := gatherOutcomes(root)
	if err != nil || len(outs) != 1 {
		t.Fatalf("outcomes: %+v %v", outs, err)
	}
	got := append([]string{}, outs[0].Overrides...)
	slices.Sort(got)
	return got
}

// listRows are `override list` rows (header dropped) by gate, in order.
func listRows(t *testing.T, id string, all bool) map[string][]string {
	t.Helper()
	args := []string{"recipe", "override", "list", id}
	if all {
		args = append(args, "--all")
	}
	out, err := runOutput(t, recipeOverrideListCmd, args...)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string][]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		gate, _, _ := strings.Cut(l, " ")
		rows[gate] = append(rows[gate], l)
	}
	return rows
}

// T6: a fix completed past its prove gates under overrides, then the code
// changed.  The overrides are no longer in force, but FIX DONE passed under
// them, and the record says so.
func TestFixDone_AnOverrideItPassedStaysOnRecord(t *testing.T) {
	root, id := completeFixUnderOverrides(t)

	msgs := overrideMessages(root, id)
	for _, gate := range []string{"interrogate_clean", "app_proven"} {
		if !slices.ContainsFunc(msgs, func(m string) bool {
			return strings.Contains(m, gate) && strings.Contains(m, "passed <bts>FIX DONE</bts> under it")
		}) {
			t.Errorf("doctor must keep %s on the record of FIX DONE after the code changed, got %q", gate, msgs)
		}
	}
	if got := statsOverrides(t, root); !slices.Equal(got, []string{"app_proven", "interrogate_clean"}) {
		t.Errorf("stats must keep the recipe out of the means: it passed FIX DONE under both, got %v", got)
	}
	rows := listRows(t, id, false)
	for _, gate := range []string{"interrogate_clean", "app_proven"} {
		if len(rows[gate]) != 1 || !strings.Contains(rows[gate][0], "passed FIX DONE") {
			t.Errorf("`override list` must show %s as passed FIX DONE, got %q", gate, rows[gate])
		}
	}
}

// T8: a revoke after the marker does not erase the record that the marker
// passed under the override.  (What revoke prints on a completed recipe is
// issue #181.)
func TestRevokeAfterCompletionKeepsHistory(t *testing.T) {
	root, id := completeFixUnderOverrides(t)
	if _, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "app_proven", "--reason", "taken back after the fix"); err != nil {
		t.Fatal(err)
	}
	if got := statsOverrides(t, root); !slices.Contains(got, "app_proven") {
		t.Errorf("FIX DONE passed under app_proven; a later revoke must not take that off the record, got %v", got)
	}
	if msgs := overrideMessages(root, id); !slices.ContainsFunc(msgs, func(m string) bool {
		return strings.Contains(m, "app_proven") && strings.Contains(m, "passed <bts>FIX DONE</bts>")
	}) {
		t.Errorf("doctor must keep the passed override after a revoke, got %q", msgs)
	}
	rows := listRows(t, id, true)
	if len(rows["app_proven"]) != 2 || !strings.Contains(rows["app_proven"][0], "passed FIX DONE") ||
		!strings.Contains(rows["app_proven"][1], "revocation") {
		t.Errorf("--all must show the grant FIX DONE passed under and the later revocation, got %q", rows["app_proven"])
	}
}

// T9: a grant that went stale before the marker, and was not needed,
// is not recorded as passed: the marker records what its gates applied,
// not what the ledger held.
func TestStaleBeforeTheMarkerIsNotRecordedAsPassed(t *testing.T) {
	root, id, recordTests := fixRecipeAtFixDone(t)
	grantOnCode(t, root, id, "interrogate_clean", "app_proven")
	if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = check(given, stored)\n"), 0644); err != nil {
		t.Fatal(err)
	}
	recordTests()
	grantOnCode(t, root, id, "interrogate_clean")
	if err := state.SaveProveRecord(root, id, &state.ProveRecord{NoSurface: "a change to a library internal"}); err != nil {
		t.Fatal(err)
	}
	fixDone(t, root, id)

	for _, m := range overrideMessages(root, id) {
		if strings.Contains(m, "app_proven") {
			t.Errorf("app_proven passed on its record, not under the stale grant, so no report may name it: %q", m)
		}
	}
	if msgs := overrideMessages(root, id); !slices.ContainsFunc(msgs, func(m string) bool {
		return strings.Contains(m, "interrogate_clean") && strings.Contains(m, "passed <bts>FIX DONE</bts> under it")
	}) {
		t.Errorf("FIX DONE passed under the second interrogate_clean grant, got %q", msgs)
	}
	if got := statsOverrides(t, root); !slices.Equal(got, []string{"interrogate_clean"}) {
		t.Errorf("stats must name only the override FIX DONE passed under, got %v", got)
	}
	rows := listRows(t, id, true)
	if len(rows["app_proven"]) != 1 || !strings.Contains(rows["app_proven"][0], "not applied") {
		t.Errorf("the stale app_proven grant must read as not applied, got %q", rows["app_proven"])
	}
	if len(rows["interrogate_clean"]) != 2 || !strings.Contains(rows["interrogate_clean"][0], "superseded") ||
		!strings.Contains(rows["interrogate_clean"][1], "passed FIX DONE") {
		t.Errorf("interrogate_clean's first grant was replaced and its second carried FIX DONE, got %q", rows["interrogate_clean"])
	}
}

// T7b: a blueprint passed DONE under falsifier_assigned on final.md, and
// /bts-sync rewrote final.md during implementation, which rule 3 allows.
// The override is stale against final.md now; DONE passed under it.
func TestSpecDone_FalsifierOverridePassedSurvivesSync(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "sync")
	dir := state.RecipeDir(root, id)
	h, _, _ := state.FileContentHash(filepath.Join(dir, "final.md"))
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "falsifier_assigned", Doc: "final.md", DocHash: h, Reason: "the probe ships with the migration",
		Timestamp: "2026-12-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	appendChangelogLine(t, root, id, fmt.Sprintf(
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"gate","passed":{"marker":"DONE","overrides":[{"gate":"falsifier_assigned","doc":"final.md","doc_hash":%q}]}}`, h))
	appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:01:00Z","action":"phase","result":"finalize → sync","via":"cli"}`)
	if err := os.WriteFile(filepath.Join(dir, "final.md"), []byte("# Final, synced with the code\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := runOutput(t, recipeStatusCmd, "recipe", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Passed under:") || !strings.Contains(out, "falsifier_assigned on final.md at DONE") {
		t.Errorf("status must keep the override DONE passed under after final.md changed:\n%s", out)
	}
	if got := statsOverrides(t, root); !slices.Equal(got, []string{"falsifier_assigned"}) {
		t.Errorf("stats must name falsifier_assigned, got %v", got)
	}
}

// T10: a recipe completed before the hook recorded what it applied, or
// moved past its marker without the gate.  The reports fall back to the
// grants that stood when it moved, of a gate the marker checks, and say
// that whether each was applied is not known, or that no gate ran.
func TestRecipeOverrides_FallbackForAnOlderCompletion(t *testing.T) {
	const unrecorded, forced = "whether it was applied was not recorded", "without its gate"
	for _, c := range []struct{ name, entry, want, row string }{
		{"gate", `"via":"gate"`, unrecorded, "before FIX DONE, unrecorded"},
		{"no via", `"via":""`, unrecorded, "before FIX DONE, unrecorded"},
		{"cli", `"via":"cli"`, forced, "before FIX DONE, no gate ran"},
		// `bts recipe reconcile` writes the phase change with no via, then
		// a finalize entry; it reads the verify log, not the gates.
		{"reconcile", `"via":""}` + "\n" +
			`{"time":"2026-12-01T00:00:05Z","action":"finalize","result":"reconciled from phase=test level=3.0 iter=2 (force=false)"`,
			forced, "before FIX DONE, no gate ran"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, id := overrideRecipe(t, "fix", "complete")
			grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:00Z")
			grantAt(t, root, id, "interrogate_clean", fakeHash('d'), "2026-12-01T00:00:10Z")
			appendChangelogLine(t, root, id,
				`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"test → complete",`+c.entry+`}`)

			msgs := overrideMessages(root, id)
			if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, "app_proven") && strings.Contains(m, c.want) }) {
				t.Errorf("the grant that stood at FIX DONE must be listed, %q, got %q", c.want, msgs)
			}
			if slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, "interrogate_clean") }) {
				t.Errorf("a grant made after the marker passed is not on its record, got %q", msgs)
			}
			if got := statsOverrides(t, root); !slices.Equal(got, []string{"app_proven"}) {
				t.Errorf("stats must name the grant that stood at FIX DONE, got %v", got)
			}
			if rows := listRows(t, id, true); len(rows["app_proven"]) != 1 || !strings.Contains(rows["app_proven"][0], c.row) {
				t.Errorf("--all must mark the grant %q, got %q", c.row, rows["app_proven"])
			}
		})
	}
}

// T11: an override a completed recipe passed under is history, with
// nothing to fix: doctor reports it as info, which `bts doctor --strict`
// does not count, where it reported a warning that failed --strict for
// good once the record was kept.
func TestDoctorStrict_PassedOverrideIsInfo(t *testing.T) {
	root, id, _ := fixRecipeAtFixDone(t)
	grantOnCode(t, root, id, "interrogate_clean", "app_proven")
	fixDone(t, root, id)
	issues := checkActiveOverrides(root, id)
	if len(issues) != 2 {
		t.Fatalf("doctor must name both overrides FIX DONE passed under, got %+v", issues)
	}
	for _, iss := range issues {
		if iss.level != "info" || iss.fix != "" {
			t.Errorf("a passed override is info with no fix, got %+v", iss)
		}
	}
	if errs, warns := tallyIssues(issues); errs != 0 || warns != 0 {
		t.Errorf("info counts as neither error nor warning, so --strict passes, got %d errors, %d warnings", errs, warns)
	}
	if errs, warns := tallyIssues([]doctorIssue{{level: "error"}, {level: "warning"}, {level: "info"}, {level: "notice"}}); errs != 1 || warns != 2 {
		t.Errorf("an error counts as one, info as nothing, any other level as a warning, got %d errors, %d warnings", errs, warns)
	}
}

// T12: `override list` tells in force, stale, passed and revoked apart on
// a recipe between its markers: a blueprint in phase test passed DONE and
// has IMPLEMENT DONE ahead.
func TestOverrideList_ShowsState(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "test")
	dir := state.RecipeDir(root, id)
	final, _, _ := state.FileContentHash(filepath.Join(dir, "final.md"))
	code, err := state.RecipeImplHash(root, id)
	if err != nil || code == "" {
		t.Fatalf("fingerprint: %q %v", code, err)
	}
	ledger := []struct {
		rec   state.OverrideRecord
		state string
	}{
		{state.OverrideRecord{Gate: "falsifier_assigned", Doc: "final.md", DocHash: final, Reason: "probe ships later", Timestamp: "2026-12-01T00:00:00Z"}, "passed DONE"},
		{state.OverrideRecord{Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: code, Reason: "the user decided", Timestamp: "2026-12-01T00:10:00Z"}, "in force"},
		{state.OverrideRecord{Gate: "app_proven", Doc: state.CodeDoc, DocHash: "sha256:" + strings.Repeat("e", 64), Reason: "old code", Timestamp: "2026-12-01T00:10:00Z"}, "stale"},
		{state.OverrideRecord{Gate: "review_before_done", Doc: state.CodeDoc, DocHash: code, Reason: "the user decided", Timestamp: "2026-12-01T00:10:00Z"}, "revoked"},
		{state.OverrideRecord{Gate: "review_before_done", Reason: "taken back", Revoked: true, Timestamp: "2026-12-01T00:11:00Z"}, "revocation"},
	}
	for _, l := range ledger {
		if err := state.AppendOverride(root, id, &l.rec); err != nil {
			t.Fatal(err)
		}
	}
	appendChangelogLine(t, root, id, fmt.Sprintf(
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"gate","passed":{"marker":"DONE","overrides":[{"gate":"falsifier_assigned","doc":"final.md","doc_hash":%q}]}}`, final))
	if err := os.WriteFile(filepath.Join(dir, "final.md"), []byte("# Final, synced\n"), 0644); err != nil {
		t.Fatal(err)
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
			t.Errorf("record %d (%s) must read %q, got row %q", i, l.rec.Gate, l.state, row)
		}
	}
	shown := listRows(t, id, false)
	if len(shown["falsifier_assigned"]) != 1 || len(shown["interrogate_clean"]) != 1 || len(shown) != 2 {
		t.Errorf("without --all the list is what counts: in force, and passed, got %q", shown)
	}
	if got := statsOverrides(t, root); !slices.Equal(got, []string{"falsifier_assigned", "interrogate_clean"}) {
		t.Errorf("stats must name the override DONE passed under and the one in force, not the stale or revoked, got %v", got)
	}
}

// T13: an entry that records an empty list is not an entry that records
// nothing: a grant that stood when the marker passed was not applied.
func TestPassedRecord_AnEmptyListMeansNoneApplied(t *testing.T) {
	root, id := overrideRecipe(t, "fix", "complete")
	grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:00Z")
	appendChangelogLine(t, root, id,
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"test → complete","via":"gate","passed":{"marker":"FIX DONE","overrides":[]}}`)

	if msgs := overrideMessages(root, id); len(msgs) != 0 {
		t.Errorf("FIX DONE recorded passing with no override, so doctor names none, got %q", msgs)
	}
	if got := statsOverrides(t, root); len(got) != 0 {
		t.Errorf("FIX DONE recorded passing with no override, so stats names none, got %v", got)
	}
	if rows := listRows(t, id, true); len(rows["app_proven"]) != 1 || !strings.Contains(rows["app_proven"][0], "not applied") {
		t.Errorf("the grant FIX DONE did not apply must read as not applied, got %q", rows["app_proven"])
	}
}

// T14: what a marker passed under is read from the last time the recipe
// passed it, and only while the recipe is past it.
func TestPassedRecord_TheLastPassDecides(t *testing.T) {
	recorded := func(t *testing.T, root, id, ts, refs string) {
		appendChangelogLine(t, root, id, fmt.Sprintf(
			`{"time":%q,"action":"phase","result":"test → complete","via":"gate","passed":{"marker":"FIX DONE","overrides":[%s]}}`, ts, refs))
	}
	appRef := fmt.Sprintf(`{"gate":"app_proven","doc":"(code)","doc_hash":%q}`, fakeHash('c'))

	t.Run("completed again without it", func(t *testing.T) {
		root, id := overrideRecipe(t, "fix", "complete")
		grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:00Z")
		recorded(t, root, id, "2026-12-01T00:00:05Z", appRef)
		appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:01:00Z","action":"phase","result":"complete → test","via":"cli"}`)
		recorded(t, root, id, "2026-12-01T00:02:00Z", "")
		if got := statsOverrides(t, root); len(got) != 0 {
			t.Errorf("the recipe completed again with no override, got %v", got)
		}
		if rows := listRows(t, id, true); len(rows["app_proven"]) != 1 || !strings.Contains(rows["app_proven"][0], "not applied") {
			t.Errorf("the last FIX DONE did not apply the grant, got %q", rows["app_proven"])
		}
	})

	t.Run("moved back and revoked", func(t *testing.T) {
		root, id := overrideRecipe(t, "fix", "test")
		grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:00Z")
		recorded(t, root, id, "2026-12-01T00:00:05Z", appRef)
		appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:01:00Z","action":"phase","result":"complete → test","via":"cli"}`)
		if err := state.AppendOverride(root, id, &state.OverrideRecord{Gate: "app_proven", Reason: "taken back", Revoked: true}); err != nil {
			t.Fatal(err)
		}
		if msgs := overrideMessages(root, id); len(msgs) != 0 {
			t.Errorf("a recipe back before FIX DONE has no marker past it, got %q", msgs)
		}
		if got := statsOverrides(t, root); len(got) != 0 {
			t.Errorf("a recipe back before FIX DONE, with the grant revoked, names none, got %v", got)
		}
		if rows := listRows(t, id, true); len(rows["app_proven"]) != 2 || !strings.Contains(rows["app_proven"][0], "revoked") {
			t.Errorf("the grant reads as revoked, got %q", rows["app_proven"])
		}
	})
}

// T15: a recipe moved out of the spec loop on the command line passed DONE
// without its gate.  The grant that stood then is on the record as one no
// gate ran under.
func TestPassedRecord_ASpecLoopLeftByHand(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "implement")
	final, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "falsifier_assigned", Doc: "final.md", DocHash: final, Reason: "probe ships later", Timestamp: "2026-12-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → implement","via":"cli"}`)

	if msgs := overrideMessages(root, id); !slices.ContainsFunc(msgs, func(m string) bool {
		return strings.HasPrefix(m, "info: ") && strings.Contains(m, "falsifier_assigned") &&
			strings.Contains(m, "moved past <bts>DONE</bts> without its gate")
	}) {
		t.Errorf("doctor must name the grant that stood when the recipe left the spec loop by hand, got %q", msgs)
	}
	if rows := listRows(t, id, true); len(rows["falsifier_assigned"]) != 1 || !strings.Contains(rows["falsifier_assigned"][0], "before DONE, no gate ran") {
		t.Errorf("--all must mark the grant as one no gate ran under, got %q", rows["falsifier_assigned"])
	}
}

// T16: a recorded override is matched to the grant that stood when the
// marker passed: the newest of that gate, document and revision made no
// later than the entry, or, when the clocks disagree, the newest at all.
func TestPassedRecord_MatchesTheGrantThatStood(t *testing.T) {
	ref := fmt.Sprintf(`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"test → complete","via":"gate",`+
		`"passed":{"marker":"FIX DONE","overrides":[{"gate":"app_proven","doc":"(code)","doc_hash":%q}]}}`, fakeHash('c'))

	t.Run("granted again after", func(t *testing.T) {
		root, id := overrideRecipe(t, "fix", "complete")
		grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:00Z")
		appendChangelogLine(t, root, id, ref)
		grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:01:00Z")
		rows := listRows(t, id, true)["app_proven"]
		if len(rows) != 2 || !strings.Contains(rows[0], "passed FIX DONE") || !strings.Contains(rows[1], "not applied") {
			t.Errorf("FIX DONE passed under the first grant; the same grant made after it was not applied, got %q", rows)
		}
	})

	t.Run("clock skew", func(t *testing.T) {
		root, id := overrideRecipe(t, "fix", "complete")
		grantAt(t, root, id, "app_proven", fakeHash('c'), "2026-12-01T00:00:09Z")
		appendChangelogLine(t, root, id, ref)
		rows := listRows(t, id, true)["app_proven"]
		if len(rows) != 1 || !strings.Contains(rows[0], "passed FIX DONE") {
			t.Errorf("the only grant the record names is the one FIX DONE passed under, whatever its clock says, got %q", rows)
		}
	})
}

// T17: a cancelled recipe keeps what it passed before it was cancelled,
// and a grant no marker passed under is cancelled with it: no gate reads
// it again, and doctor has nothing to warn about.
func TestPassedRecord_ACancelledRecipeKeepsItsHistory(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "cancelled")
	final, _, _ := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), "final.md"))
	code, err := state.RecipeImplHash(root, id)
	if err != nil || code == "" {
		t.Fatalf("fingerprint: %q %v", code, err)
	}
	for _, rec := range []state.OverrideRecord{
		{Gate: "falsifier_assigned", Doc: "final.md", DocHash: final, Reason: "probe ships later", Timestamp: "2026-12-01T00:00:00Z"},
		{Gate: "interrogate_clean", Doc: state.CodeDoc, DocHash: code, Reason: "the user decided", Timestamp: "2026-12-01T00:02:00Z"},
	} {
		if err := state.AppendOverride(root, id, &rec); err != nil {
			t.Fatal(err)
		}
	}
	appendChangelogLine(t, root, id, fmt.Sprintf(
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"verify → finalize","via":"gate","passed":{"marker":"DONE","overrides":[{"gate":"falsifier_assigned","doc":"final.md","doc_hash":%q}]}}`, final))
	appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:01:00Z","action":"phase","result":"finalize → implement","via":"cli"}`)
	appendChangelogLine(t, root, id, `{"time":"2026-12-01T00:03:00Z","action":"phase","result":"implement → cancelled","via":"cli"}`)

	issues := checkActiveOverrides(root, id)
	if len(issues) != 1 || issues[0].level != "info" || !strings.Contains(issues[0].message, "falsifier_assigned") {
		t.Errorf("doctor must keep the override DONE passed under as info and warn about nothing, got %+v", issues)
	}
	if got := statsOverrides(t, root); !slices.Equal(got, []string{"falsifier_assigned"}) {
		t.Errorf("stats must keep the override DONE passed under, got %v", got)
	}
	rows := listRows(t, id, true)
	if len(rows["falsifier_assigned"]) != 1 || !strings.Contains(rows["falsifier_assigned"][0], "passed DONE") {
		t.Errorf("the grant DONE passed under stays passed, got %q", rows["falsifier_assigned"])
	}
	if len(rows["interrogate_clean"]) != 1 || !strings.Contains(rows["interrogate_clean"][0], "cancelled") {
		t.Errorf("a grant no marker passed under is cancelled with the recipe, got %q", rows["interrogate_clean"])
	}
}

// T17b: a grant a marker recorded applying is history even when the
// recipe's type does not reach that marker (the hook dispatches on the
// marker's text, issue #180).  doctor lists it once, as info, and does not
// also warn that no gate reads it.
func TestPassedRecord_AppliedOutsideTheTypeIsHistoryOnly(t *testing.T) {
	root, id := overrideRecipe(t, "fix", "complete")
	code, err := state.RecipeImplHash(root, id)
	if err != nil || code == "" {
		t.Fatalf("fingerprint: %q %v", code, err)
	}
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "review_before_done", Doc: state.CodeDoc, DocHash: code, Reason: "the user decided", Timestamp: "2026-12-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	appendChangelogLine(t, root, id, fmt.Sprintf(
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"test → complete","via":"gate","passed":{"marker":"IMPLEMENT DONE","overrides":[{"gate":"review_before_done","doc":"(code)","doc_hash":%q}]}}`, code))

	issues := checkActiveOverrides(root, id)
	if len(issues) != 1 || issues[0].level != "info" || !strings.Contains(issues[0].message, "passed <bts>IMPLEMENT DONE</bts> under it") {
		t.Errorf("doctor must list the grant IMPLEMENT DONE applied once, as info, got %+v", issues)
	}
	if rows := listRows(t, id, true); len(rows["review_before_done"]) != 1 || !strings.Contains(rows["review_before_done"][0], "passed IMPLEMENT DONE") {
		t.Errorf("the grant reads as passed, not as not checked, got %q", rows["review_before_done"])
	}
}

// T18: the feature store's manifest counts the overrides on the record of
// a marker the recipe passed, as the reports do, after the code changed.
func TestFeatureManifest_CountsPassedOverrides(t *testing.T) {
	_, main, fid, _, items, _ := prSetup(t)
	wa := worktree(t, main, "agent/bts-worker/aaa", "master")
	id, err := createFeatureRecipe(wa, fid, items[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := state.LoadRecipeState(wa, id)
	if err != nil || r.Type != "build" {
		t.Fatalf("the fixture's item is a build: %+v %v", r, err)
	}
	r.Phase = "complete"
	if err := state.SaveRecipeState(wa, r); err != nil {
		t.Fatal(err)
	}
	grantAt(t, wa, id, "interrogate_clean", fakeHash('c'), "2026-12-01T00:00:00Z")
	appendChangelogLine(t, wa, id, fmt.Sprintf(
		`{"time":"2026-12-01T00:00:05Z","action":"phase","result":"test → complete","via":"gate","passed":{"marker":"IMPLEMENT DONE","overrides":[{"gate":"interrogate_clean","doc":"(code)","doc_hash":%q}]}}`, fakeHash('c')))
	if err := feature.Sync(wa, id); err != nil {
		t.Fatal(err)
	}

	var found []string
	_ = filepath.WalkDir(os.Getenv(feature.StoreEnv), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == feature.ManifestFile && filepath.Base(filepath.Dir(p)) == feature.SnapshotDir {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("one snapshot manifest, got %v", found)
	}
	var m feature.Manifest
	if err := state.ReadJSON(found[0], &m); err != nil {
		t.Fatal(err)
	}
	if m.PassedOverrides != 1 || m.ActiveOverrides != 0 {
		t.Errorf("the manifest must count the override IMPLEMENT DONE passed under, and none in force, got passed=%d active=%d",
			m.PassedOverrides, m.ActiveOverrides)
	}
}

// grantAt records an override of gate pinned to a code revision, with the
// time it was granted.
func grantAt(t *testing.T, root, id, gate, hash, ts string) {
	t.Helper()
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: gate, Doc: state.CodeDoc, DocHash: hash, Reason: "the user decided", Timestamp: ts,
	}); err != nil {
		t.Fatal(err)
	}
}

// fakeHash is a code fingerprint no tree in these tests has.
func fakeHash(c rune) string {
	return "sha256:" + strings.Repeat(string(c), 64)
}

// appendChangelogLine appends one raw line to a recipe's changelog, as an
// older or a newer bts would have written it.
func appendChangelogLine(t *testing.T, root, id, line string) {
	t.Helper()
	f, err := os.OpenFile(state.ChangelogPath(root, id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}
