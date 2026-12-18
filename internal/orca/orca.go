// Package orca drives the CLI of Orca (Stably AI's desktop app for coding
// agents, https://github.com/stablyai/orca) so bts can start a Claude Code
// session in one of Orca's terminals.  bts keeps the recipe's state and
// gates; Orca keeps the sessions, terminals and worktrees
// (docs/research/orca-orchestration-design.md).
package orca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Runner runs the orca CLI in dir and returns its standard output.
type Runner func(ctx context.Context, dir string, args ...string) ([]byte, error)

var runner Runner = runCLI

// SetRunner replaces how the orca CLI is run and returns a function that
// restores the previous runner.  Tests never reach a real Orca.
func SetRunner(f Runner) (restore func()) {
	prev := runner
	runner = f
	return func() { runner = prev }
}

// appBundles are where the macOS app keeps its CLI, which is not on a login
// shell's PATH outside Orca's own terminals.
var appBundles = []string{
	"/Applications/Orca.app/Contents/Resources/bin/orca",
	"~/Applications/Orca.app/Contents/Resources/bin/orca",
}

// paneVars are what Orca sets in a terminal it manages: ORCA_PANE_KEY (or
// the older ORCA_AGENT_PANE).  Hooks inherit them from the Claude Code
// session they run in.
var paneVars = []string{"ORCA_PANE_KEY", "ORCA_AGENT_PANE"}

// sessionVars name the caller in an agent session Orca runs without a
// terminal pane: a bot's chat, or a supervised chat worker (a structured
// session).  The orca CLI resolves the orchestration caller from them, so
// a Run binds to that session and Orca wakes it like a terminal session.
// ORCA_STRUCTURED_SESSION alone is not enough: Orca calls it a marker that
// names no one, and refuses to guess the caller from it.
var sessionVars = []string{"ORCA_AGENT_SESSION_ID", "ORCA_TERMINAL_HANDLE"}

// Vars are every variable InOrca and InOrcaTerminal read, for tests that
// must run as if outside Orca whichever session runs them.
func Vars() []string { return append(append([]string{}, paneVars...), sessionVars...) }

func anySet(vars []string) bool {
	for _, v := range vars {
		if strings.TrimSpace(os.Getenv(v)) != "" {
			return true
		}
	}
	return false
}

// InOrcaTerminal reports whether this process runs in a terminal pane Orca
// manages, beside which Orca's browser can split a tab.
func InOrcaTerminal() bool { return anySet(paneVars) }

// Caller names this session the way Orca names an orchestration caller: its
// agent session id, else its terminal handle, else its pane key.  It is ""
// outside Orca.
func Caller() string {
	for _, v := range []string{"ORCA_AGENT_SESSION_ID", "ORCA_TERMINAL_HANDLE", "ORCA_PANE_KEY", "ORCA_AGENT_PANE"} {
		if s := strings.TrimSpace(os.Getenv(v)); s != "" {
			return s
		}
	}
	return ""
}

// InOrca reports whether this process runs in an agent session Orca
// manages and can wake: a terminal pane, or a session without one (a bot's
// chat, a chat worker).  Either one can coordinate workers: Orca binds
// them to the session that starts them and wakes it when they ask or
// finish.
func InOrca() bool { return InOrcaTerminal() || anySet(sessionVars) }

// Binary finds the orca CLI the way Orca's own guide does: ORCA_CLI_COMMAND
// when Orca set it; on Linux `orca-ide`, or `orca` only inside an Orca
// terminal, because outside one `orca` is the GNOME screen reader; `orca`
// on PATH elsewhere; then the macOS app bundle.
func Binary() (string, error) {
	if c := strings.TrimSpace(os.Getenv("ORCA_CLI_COMMAND")); c != "" {
		return c, nil
	}
	if runtime.GOOS == "linux" {
		if p, err := exec.LookPath("orca-ide"); err == nil {
			return p, nil
		}
		if !InOrca() {
			return "", errors.New("the Orca CLI was not found: on Linux bts runs `orca-ide`, or `orca` inside an Orca terminal")
		}
	}
	if p, err := exec.LookPath("orca"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, p := range appBundles {
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("the Orca CLI was not found: install Orca (https://github.com/stablyai/orca) or set ORCA_CLI_COMMAND")
}

func runCLI(ctx context.Context, dir string, args ...string) ([]byte, error) {
	bin, err := Binary()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("orca %s: %v: %s", strings.Join(args[:min(2, len(args))], " "), err, strings.TrimSpace(stderr.String()))
	}
	// A refused command still prints its JSON envelope, which names the
	// error better than the exit status does.
	return out, nil
}

// Error is a refusal Orca reported in its JSON envelope.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("orca refused (%s): %s", e.Code, e.Message) }

// call runs a command with --json and returns the envelope's result.
func call(ctx context.Context, dir string, args ...string) (json.RawMessage, error) {
	out, err := runner(ctx, dir, append(args, "--json")...)
	if err != nil {
		return nil, err
	}
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, fmt.Errorf("orca %s: unreadable reply: %v", args[0], err)
	}
	if !env.OK {
		if env.Error != nil {
			return nil, env.Error
		}
		return nil, fmt.Errorf("orca %s: refused without a reason", args[0])
	}
	return env.Result, nil
}

// Status is what `orca status` says about the app and its runtime.
type Status struct {
	Running   bool
	Reachable bool
	Version   string
}

// GetStatus asks whether Orca is running and its runtime reachable.
func GetStatus(ctx context.Context, dir string) (*Status, error) {
	res, err := call(ctx, dir, "status")
	if err != nil {
		return nil, err
	}
	var r struct {
		App struct {
			Running bool `json:"running"`
		} `json:"app"`
		Runtime struct {
			Reachable  bool   `json:"reachable"`
			AppVersion string `json:"appVersion"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("orca status: %v", err)
	}
	return &Status{Running: r.App.Running, Reachable: r.Runtime.Reachable, Version: r.Runtime.AppVersion}, nil
}

// Launch is the agent session `orca agent launch` started.
type Launch struct {
	Kind        string // "terminal" or "chat"
	Terminal    string // the terminal handle, for a terminal agent
	PaneKey     string
	WorktreeID  string
	OperationID string // what `--retry-launch` takes if the reply is lost
}

// WorkerSpec is one supervised worker to start in a child worktree of the
// caller's: `orca orchestration worker-start --worktree new-child`.
type WorkerSpec struct {
	SpecFile string // the task the worker gets, self-contained
	Title    string // the task's title
	Name     string // the child worktree's name
	Base     string // the branch the child worktree starts from
	Agent    string
	Model    string // "" for the person's own settings
	Run      string // the Run to join; "" makes Orca bind a new one to the caller
	// Repo is the Orca repo selector (path:<checkout>) of the repository
	// the child worktree belongs to.  It is passed only when Orca refuses
	// the start without it: a caller in a folder workspace (a bot's chat)
	// has no Git worktree for new-child to nest under, while a caller in a
	// Git worktree keeps the start Orca derives from that worktree.
	Repo string
	// Worktree, when set, is an existing worktree the worker starts in
	// (path:<dir>), in place of a new child: Orca refuses the creation
	// options there, so Name, Base and Repo are not passed.
	Worktree string
}

// Worker is what worker-start reported.
type Worker struct {
	Dispatch   string
	Task       string
	Run        string
	RunCreated bool
	State      string // "ready" once started; "outcome_unknown" when it was typed in but not seen starting
	Terminal   string
	Workspace  string // Orca's id of the worker's worktree
	Next       string // what Orca says to do next, if anything
}

// WorkerStart starts a supervised worker.  It must run from the
// coordinator's own Orca terminal: Orca binds the Run, and the worker's
// questions and reports, to the session that started it.
func WorkerStart(ctx context.Context, dir string, w WorkerSpec) (*Worker, error) {
	args := []string{"orchestration", "worker-start", "--spec-file", w.SpecFile}
	if w.Worktree != "" {
		args = append(args, "--worktree", w.Worktree, "--agent", w.Agent)
		w.Repo = ""
	} else {
		args = append(args, "--worktree", "new-child", "--name", w.Name, "--agent", w.Agent)
		if w.Base != "" {
			args = append(args, "--base-branch", w.Base)
		}
	}
	if w.Title != "" {
		args = append(args, "--task-title", w.Title)
	}
	if w.Model != "" {
		args = append(args, "--model", w.Model)
	}
	if w.Run != "" {
		args = append(args, "--run", w.Run)
	}
	res, err := call(ctx, dir, args...)
	if err != nil && w.Repo != "" && needsRepo(err) {
		res, err = call(ctx, dir, append(args, "--repo", w.Repo)...)
	}
	if err != nil {
		return nil, err
	}
	var r struct {
		DispatchID string `json:"dispatchId"`
		TaskID     string `json:"taskId"`
		RunID      string `json:"runId"`
		Run        *struct {
			ID      string `json:"id"`
			Created bool   `json:"created"`
		} `json:"run"`
		RunCreated  bool             `json:"runCreated"`
		State       string           `json:"state"`
		Terminal    string           `json:"terminal"`
		Workspace   string           `json:"workspace"`
		Effects     []map[string]any `json:"effects"`
		FailedStage string           `json:"failedStage"`
		LastError   string           `json:"lastError"`
		Next        string           `json:"next"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("orca orchestration worker-start: %v", err)
	}
	if r.DispatchID == "" {
		return nil, fmt.Errorf("orca orchestration worker-start: no dispatch in the reply (state %q, failed stage %q: %s)", r.State, r.FailedStage, r.LastError)
	}
	out := &Worker{Dispatch: r.DispatchID, Task: r.TaskID, Run: r.RunID, RunCreated: r.RunCreated,
		State: r.State, Terminal: r.Terminal, Workspace: r.Workspace, Next: r.Next}
	if r.Run != nil {
		if out.Run == "" {
			out.Run = r.Run.ID
		}
		out.RunCreated = out.RunCreated || r.Run.Created
	}
	for _, e := range r.Effects {
		id, _ := e["id"].(string)
		switch e["kind"] {
		case "worktree":
			if out.Workspace == "" {
				out.Workspace = id
			}
		case "terminal":
			if out.Terminal == "" {
				out.Terminal = id
			}
		}
	}
	if r.FailedStage != "" && r.State != "ready" && r.State != "outcome_unknown" {
		return out, fmt.Errorf("orca worker %s failed at %s: %s", r.DispatchID, r.FailedStage, r.LastError)
	}
	return out, nil
}

// needsRepo reports whether Orca refused a worker start because the caller
// is a folder workspace and the new worktree needs --repo.  The refusal
// comes before Orca creates anything, so the start can be repeated with it.
func needsRepo(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == "invalid_argument" && strings.Contains(e.Message, "--repo")
}

// RepoSelector is the Orca repo selector for the Git repository holding
// dir: path:<its main checkout>, the path `orca repo list` registers.  It
// is "" outside a Git repository or for a bare one.
func RepoSelector(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	common := filepath.Clean(strings.TrimSpace(string(out)))
	if filepath.Base(common) != ".git" {
		return "" // bare, or a separate git dir: no checkout to name
	}
	return "path:" + filepath.Dir(common)
}

// Send mails a message to one worker (dispatch id).  A working worker gets
// it when its turn ends; a finished one gets it as a follow-up task.
func Send(ctx context.Context, dir, dispatch, subject, body string) error {
	_, err := call(ctx, dir, "orchestration", "send", "--to", "dispatch:"+dispatch, "--subject", subject, "--body", body)
	return err
}

// RunCurrent returns the Run Orca binds to the caller, the session the orca
// CLI resolves in dir, or "" when none is.  A Run's mail wakes only the
// session bound to it.
func RunCurrent(ctx context.Context, dir string) (string, error) {
	res, err := call(ctx, dir, "orchestration", "run-current")
	if err != nil {
		return "", err
	}
	var r struct {
		RunID *string `json:"runId"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return "", fmt.Errorf("orca orchestration run-current: %v", err)
	}
	if r.RunID == nil {
		return "", nil
	}
	return *r.RunID, nil
}

// RunUse binds run to the caller, so Orca wakes this session with the
// Run's mail.  Orca keeps only that Run bound to the caller: any other Run
// it held is left with no coordinator.  A worker cannot bind its own Run.
func RunUse(ctx context.Context, dir, run string) error {
	_, err := call(ctx, dir, "orchestration", "run-use", "--id", run)
	return err
}

// Mail is one message in a Run, as `orca orchestration inbox --run` lists
// it: the coordinator's mailbox (To is run:<id>) and the mail to its
// workers (To is dispatch:<id>).
type Mail struct {
	ID       string
	Type     string // question, worker_done, escalation, status, ...
	From     string
	To       string
	Subject  string
	Body     string // a preview: Orca cuts it to 200 characters
	Handled  bool   // read by its recipient
	Dispatch string // the worker it is about, from its payload
}

// RunMail lists up to limit messages in run, newest first.  It reads and
// never takes mail: a plain `check` would hide it from the agent it is for.
func RunMail(ctx context.Context, dir, run string, limit int) ([]Mail, error) {
	res, err := call(ctx, dir, "orchestration", "inbox", "--run", run, "--limit", fmt.Sprint(limit))
	if err != nil {
		return nil, err
	}
	var r struct {
		Messages []struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			From    string `json:"from"`
			To      string `json:"to"`
			Subject string `json:"subject"`
			Body    string `json:"body"`
			Handled bool   `json:"handled"`
			Payload struct {
				DispatchID string `json:"dispatchId"`
			} `json:"payload"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("orca orchestration inbox: %v", err)
	}
	out := make([]Mail, 0, len(r.Messages))
	for _, m := range r.Messages {
		out = append(out, Mail{ID: m.ID, Type: m.Type, From: m.From, To: m.To, Subject: m.Subject,
			Body: m.Body, Handled: m.Handled, Dispatch: m.Payload.DispatchID})
	}
	return out, nil
}

// WorkerRow is one worker of a Run, as `orca orchestration worker-list`
// lists it.
type WorkerRow struct {
	Dispatch string `json:"dispatch"`
	Task     string `json:"task,omitempty"`
	State    string `json:"state"`             // ready while it works; succeeded, failed, ... once settled
	Outcome  string `json:"outcome,omitempty"` // in_progress while it works, when Orca says more than State
	Liveness string `json:"liveness,omitempty"`
	Terminal string `json:"terminal,omitempty"` // its agent's terminal: a follow-up Task keeps the worker's
}

// Settled reports whether the worker's Dispatch is over: it reported, or
// Orca stopped or failed it.  A state Orca may add later counts as not
// settled, so bts never claims a live worker finished.
func (w WorkerRow) Settled() bool {
	switch w.State {
	case "succeeded", "failed", "stopped", "cancelled", "abandoned", "circuit_broken":
		return true
	}
	return false
}

// RunWorkers lists run's workers, newest first: at most 100, Orca's page.
func RunWorkers(ctx context.Context, dir, run string) ([]WorkerRow, error) {
	res, err := call(ctx, dir, "orchestration", "worker-list", "--run", run, "--limit", "100")
	if err != nil {
		return nil, err
	}
	var r struct {
		Workers []struct {
			DispatchID string `json:"dispatchId"`
			TaskID     string `json:"taskId"`
			State      string `json:"state"`
			Outcome    string `json:"outcome"`
			Liveness   string `json:"liveness"`
			Terminal   string `json:"terminal"`
		} `json:"workers"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("orca orchestration worker-list: %v", err)
	}
	out := make([]WorkerRow, 0, len(r.Workers))
	for _, w := range r.Workers {
		out = append(out, WorkerRow{Dispatch: w.DispatchID, Task: w.TaskID, State: w.State, Outcome: w.Outcome,
			Liveness: w.Liveness, Terminal: w.Terminal})
	}
	return out, nil
}

// OpenTab opens url in a new tab of Orca's built-in browser, split to the
// right of the caller's terminal, in the worktree that holds dir.
func OpenTab(ctx context.Context, dir, url string) error {
	_, err := call(ctx, dir, "tab", "create", "--url", url, "--split", "right")
	return err
}

// LaunchAgent starts agent in a new terminal of the Orca worktree that
// holds dir, and submits prompt once the agent is ready.  model is passed
// only when set; otherwise the agent starts with the person's own settings.
func LaunchAgent(ctx context.Context, dir, agent, model, prompt string) (*Launch, error) {
	args := []string{"agent", "launch", "--agent", agent, "--surface", "terminal", "--prompt", prompt}
	if model != "" {
		args = append(args, "--model", model)
	}
	res, err := call(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var r struct {
		Outcome struct {
			Kind    string `json:"kind"`
			Handle  string `json:"handle"`
			PaneKey string `json:"paneKey"`
		} `json:"outcome"`
		WorktreeID  string `json:"worktreeId"`
		OperationID string `json:"operationId"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("orca agent launch: %v", err)
	}
	return &Launch{Kind: r.Outcome.Kind, Terminal: r.Outcome.Handle, PaneKey: r.Outcome.PaneKey,
		WorktreeID: r.WorktreeID, OperationID: r.OperationID}, nil
}
