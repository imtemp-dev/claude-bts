package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// statusOrca answers what status reads of a run: run-current with current,
// inbox and worker-list with mail and workers; with down set, Orca cannot
// be reached.  Every call is recorded.
type statusOrca struct {
	current string
	down    bool
	mail    []map[string]any
	workers []map[string]any
	calls   [][]string
}

func (so *statusOrca) install(t *testing.T) {
	t.Helper()
	t.Cleanup(orca.SetRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		so.calls = append(so.calls, args)
		if so.down {
			return nil, errors.New("orca orchestration: the runtime is not running")
		}
		var res any
		switch args[1] {
		case "run-current":
			if so.current == "" {
				res = map[string]any{"runId": nil}
			} else {
				res = map[string]any{"runId": so.current}
			}
		case "inbox":
			res = map[string]any{"messages": so.mail}
		case "worker-list":
			res = map[string]any{"workers": so.workers}
		default:
			b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]string{"code": "unexpected", "message": strings.Join(args, " ")}})
			return b, nil
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": res})
		return b, nil
	}))
}

func (so *statusOrca) called(cmd string) bool {
	for _, c := range so.calls {
		if len(c) > 1 && c[1] == cmd {
			return true
		}
	}
	return false
}

// A feature on Orca shows its run in bts feature status: where it is
// coordinated from, whether this session holds it, the unhandled
// coordinator mail, each item's worker and a worker that missed its
// answer.  Outside Orca the mail and workers still show; when Orca cannot
// be reached the block says so.  --json adds the live block only with
// --orca, and status never binds or takes mail.
func TestFeatureStatus_ShowsTheOrcaRun(t *testing.T) {
	dir, fid, item := confirmedOrcaFeature(t)
	if _, err := feature.Mutate(dir, "test", func(f *feature.Feature) (string, error) {
		f.Orca = &feature.OrcaLink{Run: "run_1", Home: "/work/coord", Bound: &feature.OrcaBound{Session: "sess-old", At: "2026-12-01T00:00:00Z"},
			Items: map[string]*feature.OrcaItem{item: {Dispatch: "ctx_1"}}}
		return "dispatched", nil
	}); err != nil {
		t.Fatal(err)
	}
	outsideOrca(t)
	t.Setenv("ORCA_AGENT_SESSION_ID", "sess-new")
	t.Chdir(t.TempDir())
	so := &statusOrca{
		mail: []map[string]any{
			{"id": "msg_3", "type": "worker_done", "from": "structworker_a", "to": "run:run_1", "handled": false, "body": "reported", "payload": map[string]any{"dispatchId": "ctx_1"}},
			{"id": "msg_2", "type": "status", "from": "run:run_1", "to": "dispatch:ctx_1", "subject": "Re: Question", "handled": true,
				"body": "Your coordinator stopped without answering your question and has no worker running for it."},
			{"id": "msg_1", "type": "question", "from": "ctx_1", "to": "run:run_1", "handled": true, "body": "two endpoints?", "payload": map[string]any{"dispatchId": "ctx_1"}},
		},
		workers: []map[string]any{{"dispatchId": "ctx_1", "state": "succeeded", "liveness": "exited", "terminal": "structworker_a"}},
	}
	so.install(t)
	status := func(args ...string) string {
		t.Helper()
		out, err := runOutput(t, featureStatusCmd, append([]string{"feature", "status", fid}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := status()
	for _, want := range []string{
		"Orca: run run_1, coordinated from /work/coord",
		"this session: not bound: run bts feature attach " + fid,
		"coordinator mail: 1 unhandled (worker_done 1)",
		item + " worker ctx_1: exited, succeeded",
		item + "'s worker reported before an answer reached it (its question: two endpoints?)",
		"orca orchestration send --to dispatch:ctx_1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status must say %q:\n%s", want, out)
		}
	}
	if so.called("run-use") || so.called("check") {
		t.Fatalf("status never binds or takes mail: %q", so.calls)
	}

	so.current = "run_1"
	if out := status(); !strings.Contains(out, "this session: bound") {
		t.Errorf("a bound session:\n%s", out)
	}
	so.current = "run_9"
	if out := status(); !strings.Contains(out, "this session: coordinates run run_9, not this one") {
		t.Errorf("a session on another run:\n%s", out)
	}

	so.calls = nil
	outsideOrca(t)
	out = status()
	if !strings.Contains(out, "this session: outside Orca") || !strings.Contains(out, "coordinator mail: 1 unhandled") || so.called("run-current") {
		t.Errorf("outside Orca the mail still shows, without asking for a binding: %q\n%s", so.calls, out)
	}

	so.down = true
	if out := status(); !strings.Contains(out, "Orca: run run_1 (could not reach Orca:") || strings.Contains(out, "coordinator mail") {
		t.Errorf("an unreachable Orca:\n%s", out)
	}
	so.down = false

	so.calls = nil
	var plain map[string]any
	if err := json.Unmarshal([]byte(status("--json")), &plain); err != nil {
		t.Fatal(err)
	}
	if o, _ := plain["orca"].(map[string]any); o["home"] != "/work/coord" || plain["orca_live"] != nil || len(so.calls) != 0 {
		t.Errorf("--json keeps the stored link and asks Orca nothing: %v, calls %q", plain["orca"], so.calls)
	}
	var live struct {
		OrcaLive struct {
			Run       string         `json:"run"`
			Session   string         `json:"session"`
			Unhandled map[string]int `json:"unhandled"`
			Workers   []struct {
				Item   string `json:"item"`
				Worker struct {
					State string `json:"state"`
				} `json:"worker"`
			} `json:"workers"`
			Missed []struct {
				Item, Dispatch string
			} `json:"missed"`
		} `json:"orca_live"`
	}
	if err := json.Unmarshal([]byte(status("--json", "--orca")), &live); err != nil {
		t.Fatal(err)
	}
	l := live.OrcaLive
	if l.Run != "run_1" || l.Session != feature.SessionOutside || l.Unhandled["worker_done"] != 1 || len(l.Workers) != 1 ||
		l.Workers[0].Worker.State != "succeeded" || len(l.Missed) != 1 || l.Missed[0].Dispatch != "ctx_1" {
		t.Errorf("--json --orca adds the live block: %+v", l)
	}

	// A closed feature has no workers to coordinate: no block, no call.
	if err := feature.Close(dir, "cancelled", "dropped"); err != nil {
		t.Fatal(err)
	}
	so.calls = nil
	if out := status(); strings.Contains(out, "Orca: run") || len(so.calls) != 0 {
		t.Errorf("a closed feature reads no run: %q\n%s", so.calls, out)
	}
}
