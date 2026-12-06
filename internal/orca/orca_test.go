package orca

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// fake answers one command with a canned reply and records its arguments.
func fake(t *testing.T, reply string) *[]string {
	t.Helper()
	var got []string
	t.Cleanup(SetRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		got = args
		return []byte(reply), nil
	}))
	return &got
}

func TestGetStatus_ReadsTheEnvelope(t *testing.T) {
	args := fake(t, `{"ok":true,"result":{"app":{"running":true},"runtime":{"reachable":true,"appVersion":"1.4.262"}}}`)
	st, err := GetStatus(context.Background(), "/p")
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running || !st.Reachable || st.Version != "1.4.262" {
		t.Errorf("status %+v", st)
	}
	if !reflect.DeepEqual(*args, []string{"status", "--json"}) {
		t.Errorf("args %q", *args)
	}
}

// A refusal comes back in the envelope, with Orca's code and message.
func TestCall_ReportsARefusal(t *testing.T) {
	fake(t, `{"ok":false,"error":{"code":"runtime_unavailable","message":"Orca is restarting"}}`)
	_, err := GetStatus(context.Background(), "/p")
	var oe *Error
	if !errors.As(err, &oe) || oe.Code != "runtime_unavailable" || oe.Message != "Orca is restarting" {
		t.Fatalf("want the envelope's error, got %v", err)
	}
	fake(t, `not json`)
	if _, err := GetStatus(context.Background(), "/p"); err == nil {
		t.Error("an unreadable reply must be an error")
	}
}

// The launch asks for a terminal agent, passes --model only when one is
// named, and reads where the agent started.
func TestLaunchAgent(t *testing.T) {
	reply := `{"ok":true,"result":{"outcome":{"kind":"terminal","handle":"term_1","paneKey":"pk:1"},"worktreeId":"repo::/p","operationId":"op-9"}}`
	args := fake(t, reply)
	l, err := LaunchAgent(context.Background(), "/p", "claude", "", "hello")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agent", "launch", "--agent", "claude", "--surface", "terminal", "--prompt", "hello", "--json"}
	if !reflect.DeepEqual(*args, want) {
		t.Errorf("args %q, want %q", *args, want)
	}
	if l.Terminal != "term_1" || l.PaneKey != "pk:1" || l.WorktreeID != "repo::/p" || l.OperationID != "op-9" || l.Kind != "terminal" {
		t.Errorf("launch %+v", l)
	}
	args = fake(t, reply)
	if _, err := LaunchAgent(context.Background(), "/p", "claude", "claude-sonnet-5-5", "hi"); err != nil {
		t.Fatal(err)
	}
	if (*args)[len(*args)-3] != "--model" || (*args)[len(*args)-2] != "claude-sonnet-5-5" {
		t.Errorf("--model must be passed when named, args %q", *args)
	}
}

func TestBinary_PrefersORCA_CLI_COMMAND(t *testing.T) {
	t.Setenv("ORCA_CLI_COMMAND", "/opt/orca-dev")
	if b, err := Binary(); err != nil || b != "/opt/orca-dev" {
		t.Errorf("Binary() = %q, %v", b, err)
	}
}

// Outside Orca: none of the variables Orca sets.  So the tests run the
// same in a plain shell, an Orca terminal and an Orca chat session.
func clearOrca(t *testing.T) {
	t.Helper()
	for _, v := range append(Vars(), "ORCA_STRUCTURED_SESSION", "ORCA_ENVIRONMENT") {
		t.Setenv(v, "")
	}
}

// A terminal pane is in Orca and in an Orca terminal; a session Orca runs
// without one (a bot's chat, a chat worker) is in Orca, where it can
// coordinate workers, but has no terminal to split a browser tab beside.
// ORCA_STRUCTURED_SESSION alone names no caller, and ORCA_CLI_COMMAND or
// ORCA_ENVIRONMENT can be set outside any session.
func TestInOrca(t *testing.T) {
	cases := []struct {
		name           string
		env            map[string]string
		inOrca, inTerm bool
	}{
		{"outside", nil, false, false},
		{"terminal pane", map[string]string{"ORCA_PANE_KEY": "abc:def", "ORCA_TERMINAL_HANDLE": "term_1"}, true, true},
		{"older terminal pane", map[string]string{"ORCA_AGENT_PANE": "1"}, true, true},
		{"bot chat", map[string]string{"ORCA_AGENT_SESSION_ID": "s-1", "ORCA_STRUCTURED_SESSION": "1",
			"ORCA_CLI_COMMAND": "/opt/orca", "ORCA_ENVIRONMENT": "local"}, true, false},
		{"chat worker", map[string]string{"ORCA_TERMINAL_HANDLE": "structworker_1", "ORCA_STRUCTURED_SESSION": "1"}, true, false},
		{"marker alone", map[string]string{"ORCA_STRUCTURED_SESSION": "1"}, false, false},
		{"CLI and environment only", map[string]string{"ORCA_CLI_COMMAND": "/opt/orca", "ORCA_ENVIRONMENT": "local"}, false, false},
		{"blank values", map[string]string{"ORCA_PANE_KEY": " ", "ORCA_AGENT_SESSION_ID": ""}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearOrca(t)
			t.Setenv("ORCA_CLI_COMMAND", "")
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if got := InOrca(); got != c.inOrca {
				t.Errorf("InOrca() = %t, want %t", got, c.inOrca)
			}
			if got := InOrcaTerminal(); got != c.inTerm {
				t.Errorf("InOrcaTerminal() = %t, want %t", got, c.inTerm)
			}
		})
	}
}

// A caller in a folder workspace (a bot's chat) is refused without --repo:
// the start is repeated once with the repo selector.  A caller in a Git
// worktree starts as before, without --repo.
func TestWorkerStart_RepoOnlyWhenOrcaAsks(t *testing.T) {
	ok := `{"ok":true,"result":{"dispatchId":"ctx_1","taskId":"task_1","runId":"run_1","state":"ready"}}`
	refused := `{"ok":false,"error":{"code":"invalid_argument","message":"A worker started from a folder workspace needs --repo to create a worktree."}}`
	spec := WorkerSpec{SpecFile: "/b.md", Name: "f-001-i2", Agent: "claude", Repo: "path:/src/app"}

	var calls [][]string
	var replies []string
	seq := func(rs ...string) {
		calls, replies = nil, rs
		t.Cleanup(SetRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
			calls = append(calls, args)
			r := replies[0]
			replies = replies[1:]
			return []byte(r), nil
		}))
	}
	seq(refused, ok)
	w, err := WorkerStart(context.Background(), "/p", spec)
	if err != nil || w.Dispatch != "ctx_1" {
		t.Fatalf("WorkerStart = %+v, %v", w, err)
	}
	if len(calls) != 2 || contains(calls[0], "--repo") || !reflect.DeepEqual(calls[1][len(calls[1])-3:], []string{"--repo", "path:/src/app", "--json"}) {
		t.Errorf("calls %q", calls)
	}

	args := fake(t, ok)
	if _, err := WorkerStart(context.Background(), "/p", spec); err != nil || contains(*args, "--repo") {
		t.Errorf("a start Orca takes must not pass --repo: %q, %v", *args, err)
	}

	// Another refusal is not retried, and without a selector there is
	// nothing to retry with.
	other := `{"ok":false,"error":{"code":"invalid_argument","message":"unknown agent"}}`
	seq(other, ok)
	if _, err := WorkerStart(context.Background(), "/p", spec); err == nil || len(calls) != 1 {
		t.Errorf("another refusal: %v after %d calls", err, len(calls))
	}
	seq(refused, ok)
	spec.Repo = ""
	var oe *Error
	if _, err := WorkerStart(context.Background(), "/p", spec); !errors.As(err, &oe) || len(calls) != 1 {
		t.Errorf("no selector: %v after %d calls", err, len(calls))
	}
}

func contains(args []string, s string) bool {
	for _, a := range args {
		if a == s {
			return true
		}
	}
	return false
}

// The selector names the main checkout, from the checkout or any linked
// worktree of it; outside a repository there is none.
func TestRepoSelector(t *testing.T) {
	main := t.TempDir()
	if r, err := filepath.EvalSymlinks(main); err == nil {
		main = r
	}
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	git(main, "init", "-q", "-b", "main")
	git(main, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "c")
	sub := filepath.Join(main, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	git(main, "worktree", "add", "-q", wt)
	for _, dir := range []string{main, sub, wt} {
		if got := RepoSelector(dir); got != "path:"+main {
			t.Errorf("RepoSelector(%s) = %q, want path:%s", dir, got, main)
		}
	}
	if got := RepoSelector(t.TempDir()); got != "" {
		t.Errorf("outside a repository: %q", got)
	}
}
