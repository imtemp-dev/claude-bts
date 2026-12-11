package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// fixedByRecheck is the interrogate fixture with F-001 reproduced at
// verify, fixed in src/relay.py and rechecked fixed; src/util.py exists,
// unchanged and unlisted.  script is the repro the finding runs.
func fixedByRecheck(t *testing.T, script string) (root, id string) {
	t.Helper()
	root, id, run := newInterrogateFixture(t)
	if err := os.WriteFile(filepath.Join(root, "src", "util.py"), []byte("def util():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(script), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil || rc.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the fixture's recheck: %+v %v", rc.Findings, err)
	}
	return root, id
}

// listTasks writes tasks.json naming files.
func listTasks(t *testing.T, root, id string, files ...string) {
	t.Helper()
	ts := state.TaskState{}
	for i, f := range files {
		ts.Tasks = append(ts.Tasks, state.Task{ID: fmt.Sprintf("t%d", i+1), File: f, Action: "modify", Status: "done"})
	}
	data, _ := json.MarshalIndent(ts, "", "  ")
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "tasks.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func interrogateGate(t *testing.T, root, id string) string {
	t.Helper()
	run, err := state.LoadInterrogateRun(root, id)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := engine.CodeHash(root, id)
	return engine.CheckInterrogateClean(root, run, hash, id)
}

// bts #162: a task list that names one more file moved the code
// fingerprint, and interrogate_clean read the fix's recheck as stale ("the
// code changed") with nothing changed.  A recheck is judged by the files
// it covered: one more unchanged file leaves it standing, a change to a
// covered file makes it stale, and the message names that file and asks
// for the recheck alone, since nothing is open to fix.
func TestInterrogateClean_ARecheckIsJudgedByTheFilesItCovered(t *testing.T) {
	root, id := fixedByRecheck(t, reproScript)
	before, _ := engine.CodeHash(root, id)
	if reason := interrogateGate(t, root, id); reason != "" {
		t.Fatalf("the recheck meets the gate: %s", reason)
	}

	listTasks(t, root, id, "src/relay.py", "src/util.py")
	if after, _ := engine.CodeHash(root, id); after == before {
		t.Fatal("the fixture's task list must move the fingerprint")
	}
	if reason := interrogateGate(t, root, id); reason != "" {
		t.Errorf("a task list that names one more unchanged file keeps the recheck: %s", reason)
	}

	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode+"# later edit\n"), 0644)
	reason := interrogateGate(t, root, id)
	for _, want := range []string{"The code changed after F-001 was rechecked (src/relay.py)", "nothing is open to fix",
		"Run `bts interrogate verify " + id + " --recheck`."} {
		if !strings.Contains(reason, want) {
			t.Errorf("a change to a covered file makes the recheck stale; want %q in:\n%s", want, reason)
		}
	}
	if strings.Contains(reason, "Fix each") || strings.Contains(reason, "src/util.py") {
		t.Errorf("a stale recheck with nothing open asks for no fix and names only the changed file:\n%s", reason)
	}
}

// A run recorded before the files were kept, and a fingerprint over the
// whole tree (no task or wireframe file), keep the fingerprint rule.
func TestInterrogateClean_ARecheckWithNoFilesKeepsTheFingerprintRule(t *testing.T) {
	t.Run("a run written before the record", func(t *testing.T) {
		root, id := fixedByRecheck(t, reproScript)
		if err := state.UpdateInterrogateRun(root, id, func(cur *state.InterrogateRun) error {
			if len(cur.CodeFiles) == 0 {
				return fmt.Errorf("the recheck recorded no files")
			}
			cur.CodeFiles = nil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		listTasks(t, root, id, "src/relay.py", "src/util.py")
		if reason := interrogateGate(t, root, id); !strings.Contains(reason, "changed after F-001 was rechecked") {
			t.Errorf("with no files recorded, another fingerprint is stale, got %q", reason)
		}
	})
	t.Run("a fingerprint over the tree", func(t *testing.T) {
		root, id := fixedByRecheck(t, reproScript)
		if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "wireframe.md")); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
		hash, _ := engine.CodeHash(root, id)
		if hash == "" {
			t.Fatal("the fixture's tree must have a fingerprint")
		}
		if _, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil {
			t.Fatal(err)
		}
		run, _ := state.LoadInterrogateRun(root, id)
		if got := run.Findings[0].Recheck; got == nil || got.CodeHash != hash {
			t.Fatalf("the recheck is on the tree's fingerprint: %+v, want %s", got, hash)
		}
		if _, kept := run.CodeFiles[hash]; kept {
			t.Errorf("a fingerprint over the tree keeps no files: %v", run.CodeFiles[hash])
		}
		_ = os.WriteFile(filepath.Join(root, "notes.txt"), []byte("anything\n"), 0644)
		if reason := interrogateGate(t, root, id); !strings.Contains(reason, "changed after F-001 was rechecked") {
			t.Errorf("in tree mode any change makes the recheck stale, got %q", reason)
		}
	})
}

// A run made in the project itself (a pin's test) keeps its files only
// when the code it ended on is the code now and did not change while it
// ran: a run that moved the fingerprint ran partly on other code, so the
// fingerprint rule judges it.
func TestSnapshotOf_OnlyARunTheCodeDidNotMoveUnder(t *testing.T) {
	root, id := newBuildFixture(t)
	hash, err := engine.CodeHash(root, id)
	if err != nil || hash == "" {
		t.Fatalf("the fixture's fingerprint: %q %v", hash, err)
	}
	if files := snapshotOf(root, id, &state.CommandRun{CodeHash: hash}); files["src/relay.py"] == "" {
		t.Errorf("a run on the code now keeps its files, got %v", files)
	}
	if files := snapshotOf(root, id, &state.CommandRun{CodeHash: hash, CodeHashAtStart: "before"}); files != nil {
		t.Errorf("a run the code changed under keeps none, got %v", files)
	}
	if files := snapshotOf(root, id, &state.CommandRun{CodeHash: "other"}); files != nil {
		t.Errorf("a run on other code than now keeps none, got %v", files)
	}
}

// The recheck's fingerprint is the code the command ran on, read before
// the copy: a fix taken back while the recheck ran was read after it, and
// the finding stood fixed on the buggy code (bts #162's review).
func TestInterrogateRecheck_RecordsTheCodeItsCopyWasTakenFrom(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	// Passes on the fixed code, and puts the bug back in the project as it
	// does.
	script := reproScript + fmt.Sprintf("printf 'def allow(x):\\n    return x >= 0\\n' > %q\n", filepath.Join(root, "src", "relay.py"))
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "zero.sh"), []byte(script), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/zero.sh", "repro_files": []string{"repro/zero.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	if rc, err := executeInterrogateRecheck(root, id, 30, io.Discard); err != nil || rc.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("the recheck passes on the fixed copy: %+v %v", rc.Findings, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "src", "relay.py")); string(got) != buggyCode {
		t.Fatalf("the fixture's command must put the bug back, got %q", got)
	}
	if reason := interrogateGate(t, root, id); !strings.Contains(reason, "changed after F-001 was rechecked (src/relay.py)") {
		t.Errorf("the recheck ran on the fixed code, so with the bug back it is stale, got %q", reason)
	}
}

// A finding that timed out at verify and stops before its assertion on a
// recheck is dropped by verify's rule only on the code verify ran.  A task
// list that names one more unchanged file is still that code (bts #162's
// review).
func TestInterrogateRecheck_ATaskListChangeIsStillTheCodeVerifyRan(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	if err := os.WriteFile(filepath.Join(root, "src", "util.py"), []byte("def util():\n    pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeReport(t, root, id, run.Adversaries[0], []map[string]any{
		{"title": "it hangs", "command": "sleep 2; echo boom; exit 1", "expect": "test_zero_is_refused"},
	})
	writeReport(t, root, id, run.Adversaries[1], []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 1, io.Discard); err != nil {
		t.Fatal(err)
	}
	listTasks(t, root, id, "src/relay.py", "src/util.py")
	rc, err := executeInterrogateRecheck(root, id, 30, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if f := rc.Findings[0]; f.Status != state.InterrogateDropped || !strings.Contains(f.DropReason, "after timing out at verify") {
		t.Errorf("on the code verify ran it is dropped as verify would have: %+v", f)
	}
}
