package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #85: bts validate names a U-NNN resolution line that the IMPLEMENT
// DONE gate will not count, when it is written, with the format it
// needs.  An entry not yet classified is not a format error.
func TestValidateRecipeDir_FlagsMalformedUncertaintyResolutions(t *testing.T) {
	dir := t.TempDir()
	final := `# Spec

## Notes
Resolved: a line outside the section is prose.

## Known Uncertainties

### U-001: cache expiry
Why-deferred: needs a clock.
Resolved: the review agreed it is fine.

### U-002: retry storm
Resolved [L3]: reasoned from the backoff code.

### U-003: list marker
- Resolved [L4]: ` + "`go test ./retry/...`" + ` passes.

### U-004: bold marker
**Diverged:** the code retries twice.

### U-005: spelled apart
Still unknown: needs a real device.

### U-006: resolution word
Resolution: covered by ` + "`TestExpiry`" + `.

### U-007: well formed
Resolved [L4]: ` + "`TestExpiry`" + ` covers it.

### U-008: by part
Resolved (reads) [L5]: the journey reads it back.
Still-unknown (writes): no device here.

### U-009: not yet classified
Why-deferred: only a run can tell.
Opens-with: ` + "`go test ./...`" + `

## Test Scenarios
Resolved: prose after the section.
`
	finalPath := filepath.Join(dir, "final.md")
	if err := os.WriteFile(finalPath, []byte(final), 0644); err != nil {
		t.Fatal(err)
	}
	errs, err := ValidateRecipeDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range errs {
		if e.File != "final.md" {
			continue
		}
		for _, id := range []string{"U-001", "U-002", "U-003", "U-004", "U-005", "U-006", "U-007", "U-008", "U-009"} {
			if strings.Contains(e.Message, id+" ") || strings.Contains(e.Message, id+":") {
				got[id] = e.Message
			}
		}
	}
	want := map[string]string{
		"U-001": "[L4]",
		"U-002": "[L3]",
		"U-003": "list marker",
		"U-004": "list marker",
		"U-005": "Still-unknown",
		"U-006": "Resolution:",
	}
	for id, hint := range want {
		msg, ok := got[id]
		if !ok {
			t.Errorf("%s: want a resolution format error; got %v", id, errs)
			continue
		}
		if !strings.Contains(msg, hint) {
			t.Errorf("%s: want %q in %q", id, hint, msg)
		}
		if !strings.Contains(msg, "Resolved [L4]:") {
			t.Errorf("%s: the message must state the format: %q", id, msg)
		}
	}
	for _, id := range []string{"U-007", "U-008", "U-009"} {
		if msg, ok := got[id]; ok {
			t.Errorf("%s is well formed or not yet classified: %q", id, msg)
		}
	}
	if len(got) != len(want) {
		t.Errorf("want %d final.md errors, got %d: %v", len(want), len(got), got)
	}
	if msg := got["U-001"]; !strings.Contains(msg, "line 10") {
		t.Errorf("U-001's resolution is on line 10: %q", msg)
	}

	// The check agrees with the gate: each flagged entry is one the gate
	// counts as unresolved, and each well-formed one it counts.
	_, unresolved, err := CheckKnownUncertainties(finalPath)
	if err != nil {
		t.Fatal(err)
	}
	open := map[string]bool{}
	for _, u := range unresolved {
		open[u.ID] = true
	}
	for id := range want {
		if !open[id] {
			t.Errorf("%s is flagged but the gate counts it as resolved", id)
		}
	}
	for _, id := range []string{"U-007", "U-008"} {
		if open[id] {
			t.Errorf("%s is well formed but the gate counts it as unresolved", id)
		}
	}
}
