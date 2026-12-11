package state

import "testing"

// KeepCodeFiles keeps one entry per fingerprint a finding's verify or
// recheck still names, so interrogate.json does not grow with every
// recheck, and keeps none for a fingerprint with no files (one over the
// whole tree) (bts #162).
func TestKeepCodeFiles_KeepsOnlyTheFingerprintsInUse(t *testing.T) {
	run := &InterrogateRun{Findings: []*InterrogateFinding{
		{ID: "F-001", Verify: &CommandRun{CodeHash: "v"}, Recheck: &CommandRun{CodeHash: "r1"}},
		{ID: "F-002", Verify: &CommandRun{CodeHash: "v"}},
	}}
	run.KeepCodeFiles("v", map[string]string{"a.go": "1"})
	run.KeepCodeFiles("r1", map[string]string{"a.go": "2"})
	run.KeepCodeFiles("old", map[string]string{"a.go": "0"})
	if len(run.CodeFiles) != 3 {
		t.Fatalf("the fingerprint just recorded is kept even before a finding names it: %v", run.CodeFiles)
	}

	run.Findings[0].Recheck = &CommandRun{CodeHash: "r2"}
	run.KeepCodeFiles("r2", map[string]string{"a.go": "3"})
	if _, ok := run.CodeFiles["r1"]; ok || len(run.CodeFiles) != 2 || run.CodeFiles["r2"]["a.go"] != "3" || run.CodeFiles["v"]["a.go"] != "1" {
		t.Errorf("want v and r2 only, got %v", run.CodeFiles)
	}

	run.KeepCodeFiles("tree", nil)
	if _, ok := run.CodeFiles["tree"]; ok {
		t.Errorf("a fingerprint with no files keeps no entry: %v", run.CodeFiles)
	}

	run.Findings = nil
	run.KeepCodeFiles("", nil)
	if run.CodeFiles != nil {
		t.Errorf("with no fingerprint in use the record is dropped, got %v", run.CodeFiles)
	}
}
