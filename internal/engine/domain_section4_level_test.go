package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// bts #4: the domain-model skill writes every domain.md section at level 3
// (`### 4. Combinatorial State Space`), and the § 4 readers found only
// `## 4.`.  Such a domain.md declared no illegal cell, so the untested-cell
// and unlabelled-row checks (trial problems #68, #74) passed silently and
// the falsifier table carried no [illegal-cell] tag.  § 4 is found at level
// 2 or 3, as § 2 is, and ends at the next heading of its level or above; a
// deeper heading inside it does not end it.
const skillLevelDomain = `# Domain Model: relay

### 1. Entities

| Entity | Role |
|---|---|
| Reference | a mention |

### 2. Invariants (SINGLE OWNER per invariant)

| ID | Statement | Owner |
|---|---|---|
| INV-004 | one record per reference | grounding |

### 3. State Partitioning

Transient: the match count.

### 4. Combinatorial State Space

| Cell | Status | Note |
|---|---|---|
| an ambiguous Reference | **ILLEGAL: guessed record** | prevented by grounding's match count (INV-004) |
| a draft without a PR | **ILLEGAL** | refused at the binder |

#### Second axis

| Cell | Status | Note |
|---|---|---|
| a second issue for one PR | **ILLEGAL: second issue** | prevented by INV-004 |

### 5. Invariant Test Matrix

| INV-004 | ILLEGAL: not a section 4 cell | x |
`

func TestDomainSection4_FoundAtTheSkillsHeadingLevel(t *testing.T) {
	dir := t.TempDir()
	domainPath := filepath.Join(dir, "domain.md")
	finalPath := filepath.Join(dir, "final.md")
	if err := os.WriteFile(domainPath, []byte(skillLevelDomain), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(finalPath, []byte("## 2. Invariants and their falsifiers\n\n| Invariant | Test |\n|---|---|\n| INV-004 | t1 |\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cells, err := parseIllegalCells(domainPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"guessed record", "second issue"}; !reflect.DeepEqual(cells, want) {
		t.Errorf("cells of a level-3 § 4, through its level-4 sub-heading and not past § 5:\n got %q\nwant %q", cells, want)
	}

	var untested []string
	for _, is := range CheckIllegalCellFalsifiers(domainPath, finalPath) {
		untested = append(untested, is.Claim)
	}
	if want := []string{"untested_illegal_cell: guessed record", "untested_illegal_cell: second issue"}; !reflect.DeepEqual(untested, want) {
		t.Errorf("final.md tags neither cell, so both are untested:\n got %q\nwant %q", untested, want)
	}

	unlabelled := CheckUnlabelledIllegalCells(domainPath)
	if len(unlabelled) != 1 || !strings.Contains(unlabelled[0].Claim, "a draft without a PR") {
		t.Errorf("the ILLEGAL row with no label must be named, got %+v", unlabelled)
	}

	if got := illegalCellsByInvariant(domainPath)["INV-004"]; !reflect.DeepEqual(got, []string{"guessed record", "second issue"}) {
		t.Errorf("the falsifier table's tags for INV-004: got %q", got)
	}
}

// A level-2 § 4 keeps working, and a level-3 heading inside it does not
// end it.
func TestDomainSection4_Level2WithASubHeading(t *testing.T) {
	domainPath := filepath.Join(t.TempDir(), "domain.md")
	body := "## 4. Combinatorial State Space\n\n" +
		"| Cell | Status | Note |\n|---|---|---|\n| a | **ILLEGAL: first** | INV-001 |\n\n" +
		"### Second axis\n\n| Cell | Status | Note |\n|---|---|---|\n| b | **ILLEGAL: second** | INV-001 |\n\n" +
		"## 5. Invariant Test Matrix\n\n| INV-001 | ILLEGAL: not a cell | x |\n"
	if err := os.WriteFile(domainPath, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	cells, err := parseIllegalCells(domainPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"first", "second"}; !reflect.DeepEqual(cells, want) {
		t.Errorf("cells: got %q, want %q", cells, want)
	}
	if got := illegalCellsByInvariant(domainPath)["INV-001"]; !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Errorf("tags for INV-001: got %q", got)
	}
}
