package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// attachOrca answers the calls attach makes, with current as the Run bound
// to the caller, and records each call.
func attachOrca(t *testing.T, current *string) *[][]string {
	t.Helper()
	var calls [][]string
	t.Cleanup(orca.SetRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, args)
		var res any
		switch args[1] {
		case "run-current":
			if *current == "" {
				res = map[string]any{"runId": nil}
			} else {
				res = map[string]any{"runId": *current}
			}
		case "run-use":
			*current = args[3]
			res = map[string]any{"runId": *current}
		case "inbox":
			res = map[string]any{"messages": []map[string]any{{"id": "msg_1", "type": "question", "from": "ctx_1", "to": "run:run_1",
				"handled": false, "body": "scope?", "payload": map[string]any{"dispatchId": "ctx_1"}}}}
		case "worker-list":
			res = map[string]any{"workers": []map[string]any{{"dispatchId": "ctx_1", "state": "ready", "outcome": "in_progress",
				"liveness": "live", "terminal": "structworker_a"}}}
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": res})
		return b, nil
	}))
	return &calls
}

// attach binds the feature's run to this session and prints the report;
// a session that coordinates another run is refused until --switch.
func TestFeatureAttach_BindsAndReports(t *testing.T) {
	dir, fid, item := confirmedOrcaFeature(t)
	if _, err := feature.Mutate(dir, "test", func(f *feature.Feature) (string, error) {
		f.Orca = &feature.OrcaLink{Run: "run_1", Items: map[string]*feature.OrcaItem{item: {Dispatch: "ctx_1"}}}
		return "dispatched", nil
	}); err != nil {
		t.Fatal(err)
	}
	outsideOrca(t)
	t.Setenv("ORCA_AGENT_SESSION_ID", "sess-cli")
	t.Chdir(t.TempDir())
	current := ""
	attachOrca(t, &current)

	out, err := runOutput(t, featureAttachCmd, "feature", "attach", fid)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run_1 (bound now)", item + " worker ctx_1: live, in_progress", "Unhandled coordinator mail: 1 (question 1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("attach must print %q:\n%s", want, out)
		}
	}

	current = "run_2"
	if _, err := runOutput(t, featureAttachCmd, "feature", "attach", fid); err == nil || !strings.Contains(err.Error(), "--switch") {
		t.Fatalf("a session on another run is refused: %v", err)
	}
	out, err = runOutput(t, featureAttachCmd, "feature", "attach", fid, "--switch")
	if err != nil || !strings.Contains(out, "It left run run_2") {
		t.Fatalf("--switch binds and names the run it left: %v\n%s", err, out)
	}
}
