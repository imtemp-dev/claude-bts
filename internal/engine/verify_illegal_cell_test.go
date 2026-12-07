package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #57: draft.md passed nine verify rounds, and the 17 untagged illegal
// cells surfaced only when final.md was copied from it, when adding the
// tags is a change that needs another full round.  `bts verify draft.md`
// names an untagged cell while the loop can still fix it.
func TestVerifyDocument_DraftNamesAnUntaggedIllegalCell(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("domain.md", "## 4. Combinatorial State Space\n\n| x | ILLEGAL: second owner for one run |\n| y | ILLEGAL: lease after release |\n")
	draft := write("draft.md", "## 15. Falsifiers\n\n| Invariant | Test |\n|---|---|\n"+
		"| INV-001 [illegal-cell: second owner for one run] | test_one_owner |\n| INV-002 | test_no_lease_after_release |\n")

	cells := func(path string) []Issue {
		t.Helper()
		res, err := VerifyDocument(path, "", false)
		if err != nil {
			t.Fatal(err)
		}
		var out []Issue
		for _, is := range res.Issues {
			if strings.HasPrefix(is.Claim, "untested_illegal_cell") {
				out = append(out, is)
			}
		}
		return out
	}
	got := cells(draft)
	if len(got) != 1 || got[0].Claim != "untested_illegal_cell: lease after release" || got[0].Severity != "critical" {
		t.Fatalf("verify on draft.md must name the one untagged cell as critical, got %+v", got)
	}
	if !strings.Contains(got[0].Detail, "draft.md") || strings.Contains(got[0].Detail, "final.md") {
		t.Errorf("the issue names the document verified, not final.md: %s", got[0].Detail)
	}

	write("draft.md", "| INV-001 [illegal-cell: second owner for one run] | a |\n| INV-002 [illegal-cell: Lease after release] | b |\n")
	if got := cells(draft); len(got) != 0 {
		t.Fatalf("every cell tagged in draft.md is clean, got %+v", got)
	}

	// Another document in the recipe directory is not checked for tags.
	other := write("research.md", "# Research\n")
	if got := cells(other); len(got) != 0 {
		t.Fatalf("only draft.md and final.md carry the tags, got %+v", got)
	}
}
