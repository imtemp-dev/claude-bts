package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #167: the annotations the agent adds to test-results.json after a
// run (test_files, scenario_coverage, notes) survive the next `bts test
// run`; the previous run's failures do not, since they described that run.
func TestExecuteTestRun_KeepsTheSuitesAnnotations(t *testing.T) {
	root, id := newTestRunFixture(t)
	if _, err := executeTestRun(root, id, "exit 1", "go", 30, testCounts{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state.RecipeDir(root, id), "test-results.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["test_files"] = []string{"tests/test_relay.py"}
	doc["scenario_coverage"] = map[string]any{"S-1": "tests/test_relay.py::test_one"}
	doc["notes"] = []string{"fixed the off-by-one in expiry"}
	doc["failures"] = []map[string]string{{"test": "test_one", "error": "boom"}}
	data, _ = json.Marshal(doc)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := executeTestRun(root, id, "exit 0", "go", 30, testCounts{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	var after map[string]any
	if err := json.Unmarshal(data, &after); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"test_files", "scenario_coverage", "notes"} {
		if _, ok := after[k]; !ok {
			t.Errorf("%s was dropped by the next run:\n%s", k, data)
		}
	}
	if _, ok := after["failures"]; ok {
		t.Errorf("the previous run's failures must not carry over:\n%s", data)
	}
	if after["status"] != "pass" || after["iterations"] != float64(2) {
		t.Errorf("the run's own fields are the new run's: %s", data)
	}
}
