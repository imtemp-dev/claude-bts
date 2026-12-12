package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #97: swift-eagle hand-wrote final.md § 2's 30 rows, which
// build-evidence.json already held.  The table renders from the records.
func TestRenderFalsifierTable(t *testing.T) {
	dir := t.TempDir()
	domain := filepath.Join(dir, "domain.md")
	_ = os.WriteFile(domain, []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-010 | ten | relay |\n| INV-002 | two | relay |\n| INV-004 | four | grounding |\n| INV-005 [carried] | five | relay |\n\n"+
		"## 4. Combinatorial State Space\n\n| Cell | Status | Note |\n|---|---|---|\n"+
		"| an ambiguous Reference | **ILLEGAL: guessed record** | prevented by grounding's match count (INV-004) |\n"), 0644)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-002": {Command: "uv run pytest -q tests/test_relay.py::test_two"},
		"INV-004": {Command: `uv run pytest -q tests/test_grounding.py -k "ambiguous or guessed"`},
		"INV-005": {Command: "dotnet test --filter Name~OldToken"},
	}}
	table, err := RenderFalsifierTable(ev, domain)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"| Invariant | Test | Command |",
		"| INV-002 | `tests/test_relay.py::test_two` | `uv run pytest -q tests/test_relay.py::test_two` |",
		"| INV-004 [illegal-cell: guessed record] | `ambiguous or guessed` |",
		"| INV-005 [carried] | `Name~OldToken` |",
		"| INV-010 | (none recorded) |",
	}
	for _, w := range want {
		if !strings.Contains(table, w) {
			t.Errorf("table lacks %q:\n%s", w, table)
		}
	}
	if strings.Index(table, "INV-002") > strings.Index(table, "INV-010") {
		t.Errorf("rows go in id order, INV-002 before INV-010:\n%s", table)
	}
}

// bts #42 and #73: a falsifier whose command names no pytest id, -k or
// --filter (jest -t, vitest, node --test) got an empty Test cell, though
// its mutation records the test id the failing run had to print.
func TestRenderFalsifierTableTestFromMutation(t *testing.T) {
	dir := t.TempDir()
	domain := filepath.Join(dir, "domain.md")
	_ = os.WriteFile(domain, []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | one | relay |\n| INV-002 | two | relay |\n| INV-003 | three | relay |\n"), 0644)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "npx vitest run test/relay.test.ts",
			Mutation: &state.MutationRun{Expect: "the relay opens one issue per PR"}},
		"INV-002": {Command: "uv run pytest -q tests/test_relay.py::test_two",
			Mutation: &state.MutationRun{Expect: "test_two"}},
		"INV-003": {Command: "node --test test/relay.test.mjs", NotMutable: "a type holds it"},
	}}
	table, err := RenderFalsifierTable(ev, domain)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"| INV-001 | `the relay opens one issue per PR` |",
		// The test the command selects still comes first.
		"| INV-002 | `tests/test_relay.py::test_two` |",
		// Nothing recorded names a test: the cell stays empty.
		"| INV-003 |  | `node --test test/relay.test.mjs` |",
	}
	for _, w := range want {
		if !strings.Contains(table, w) {
			t.Errorf("table lacks %q:\n%s", w, table)
		}
	}
}

// bts #270: final.md's table is written on the skeleton, before any
// mutation names a test, so a jest, vitest or node --test command must name
// its test by itself.  mocha's -t is a timeout, not a test name.
func TestNamePatternOf(t *testing.T) {
	for cmd, want := range map[string]string{
		"npx jest test/a.test.ts -t 'a is one'":                     "a is one",
		"npx vitest run test/a.test.ts -t \"^a is one$\"":           "a is one",
		"node_modules/.bin/jest -t one":                             "one",
		"npx jest --testNamePattern='a is one'":                     "a is one",
		"node --test --test-name-pattern 'a is one' test/a.test.js": "a is one",
		"node --test --test-name-pattern=one test/a.test.js":        "one",
		"npx mocha -t 5000 test/a.test.js":                          "",
		"npx mocha test/jest.test.js -t 5000":                       "",
		"node --test test/a.test.js":                                "",
	} {
		if got := namePatternOf(cmd); got != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
}

// The table's Test cell: the test the command names exactly, else the id
// a run recorded (the mutation's, then the falsifier's own --expect),
// else the name pattern, which is all a table written on the skeleton has.
func TestRenderFalsifierTableTestCellOrder(t *testing.T) {
	dir := t.TempDir()
	domain := filepath.Join(dir, "domain.md")
	_ = os.WriteFile(domain, []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | one | a |\n| INV-002 | two | a |\n| INV-003 [carried] | three | a |\n| INV-004 | four | a |\n"), 0644)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "npx jest -t 'opens'", Mutation: &state.MutationRun{Expect: "the relay opens one issue"}},
		"INV-002": {Command: "npx jest -t '^opens$'"},
		"INV-003": {Command: "node --test test/a.test.js", Expect: "a is one"},
		"INV-004": {Command: "uv run pytest tests/t.py::test_four", Mutation: &state.MutationRun{Expect: "other"}},
	}}
	table, err := RenderFalsifierTable(ev, domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"| INV-001 | `the relay opens one issue` |", // the recorded id over the pattern
		"| INV-002 | `opens` |",                     // the pattern, before any mutation
		"| INV-003 [carried] | `a is one` |",        // the falsifier's own --expect
		"| INV-004 | `tests/t.py::test_four` |",     // the command's exact selection
	} {
		if !strings.Contains(table, w) {
			t.Errorf("table lacks %q:\n%s", w, table)
		}
	}
}

func TestReplaceSectionTable(t *testing.T) {
	doc := "# Build\n\n## 1. What ships\nA thing.\n\n## 2. Invariants and their falsifiers\nThe invariants are domain.md § 2.\n\n" +
		"| Invariant | Test | Command |\n| --- | --- | --- |\n| INV-001 | old | old |\n\nA note after.\n\n## 3. Boundary contracts\nKept.\n"
	got, ok := ReplaceSectionTable(doc, "## 2.", "| Invariant | Test | Command |\n| --- | --- | --- |\n| INV-001 | new | new |\n")
	if !ok || strings.Contains(got, "| old |") || !strings.Contains(got, "| INV-001 | new | new |") ||
		!strings.Contains(got, "A note after.") || !strings.Contains(got, "## 3. Boundary contracts\nKept.") {
		t.Fatalf("the table is replaced in place, the rest kept:\n%s", got)
	}
	if _, ok := ReplaceSectionTable("# Build\n\n## 1. What ships\n", "## 2.", "| x |\n"); ok {
		t.Error("no § 2 heading: nothing to replace")
	}
}
