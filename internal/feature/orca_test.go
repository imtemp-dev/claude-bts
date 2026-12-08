package feature

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// fakeOrca answers worker-start, send, run-current, run-use, inbox and
// worker-list the way the Orca CLI's --json envelope does, and records each
// call.
type fakeOrca struct {
	mu      sync.Mutex
	folder  bool // the caller is a folder workspace: a start without --repo is refused
	refused int
	starts  [][]string
	sends   [][]string
	uses    [][]string
	calls   [][]string // every call, in order
	dirs    []string
	// current is the Run bound to the caller: a start without --run makes
	// run_1 and binds it, and run-use binds the Run it names.
	current string
	useErr  map[string]string // run-use refuses with this code and message
	mail    []map[string]any  // inbox --run, newest first
	workers []map[string]any  // worker-list --run, newest first
}

func newFakeOrca(t *testing.T) *fakeOrca {
	fo := &fakeOrca{}
	t.Cleanup(orca.SetRunner(fo.run))
	return fo
}

func (fo *fakeOrca) run(_ context.Context, dir string, args ...string) ([]byte, error) {
	fo.mu.Lock()
	defer fo.mu.Unlock()
	fo.dirs = append(fo.dirs, dir)
	fo.calls = append(fo.calls, args)
	reply := func(v any) []byte {
		b, _ := json.Marshal(map[string]any{"ok": true, "result": v})
		return b
	}
	switch strings.Join(args[:2], " ") {
	case "orchestration run-current":
		if fo.current == "" {
			return reply(map[string]any{"runId": nil}), nil
		}
		return reply(map[string]any{"runId": fo.current, "objective": "o"}), nil
	case "orchestration run-use":
		if fo.useErr != nil {
			b, _ := json.Marshal(map[string]any{"ok": false, "error": fo.useErr})
			return b, nil
		}
		fo.uses = append(fo.uses, args)
		fo.current = flag(args, "--id")
		return reply(map[string]any{"runId": fo.current, "objective": "o"}), nil
	case "orchestration inbox":
		return reply(map[string]any{"messages": fo.mail}), nil
	case "orchestration worker-list":
		return reply(map[string]any{"workers": fo.workers, "scope": map[string]any{"run": flag(args, "--run"), "source": "flag"}}), nil
	case "orchestration worker-start":
		if fo.folder && flag(args, "--repo") == "" {
			fo.refused++
			b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]string{"code": "invalid_argument",
				"message": "A worker started from a folder workspace needs --repo to create a worktree."}})
			return b, nil
		}
		fo.starts = append(fo.starts, args)
		if flag(args, "--run") == "" {
			fo.current = "run_1"
		}
		n := itoa(len(fo.starts))
		return reply(map[string]any{"dispatchId": "ctx_" + n, "taskId": "task_" + n, "state": "ready",
			"run":     map[string]any{"id": "run_1", "created": len(fo.starts) == 1},
			"effects": []map[string]any{{"kind": "worktree", "id": "ws_" + n}, {"kind": "terminal", "id": "term_" + n}}}), nil
	case "orchestration send":
		fo.sends = append(fo.sends, args)
		return reply(map[string]any{"messageId": "msg_1"}), nil
	}
	b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]string{"code": "unknown", "message": "unexpected " + strings.Join(args, " ")}})
	return b, nil
}

// startedFor returns the worker-start call that started item, or nil.
func (fo *fakeOrca) startedFor(f *Feature, item string) []string {
	for _, a := range fo.starts {
		if flag(a, "--name") == orcaWorktreeName(f, item) {
			return a
		}
	}
	return nil
}

// Each ready item starts as a worker in a child worktree on the base
// chooseBase picks; the first start's Run is joined by the later ones; a
// worker is started once; a merge asks the stacked item's worker, once, to
// restack; and the brief the worker gets names its feature, item and base.
func TestDispatchOrca_StartsStacksAndRestacks(t *testing.T) {
	fm := newFakeMultica(t) // its gh answers the pull request reads
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	i3, _ := AddItem(dir, ItemSpec{Title: ptr("three"), Type: ptr("build"), DependsOn: &[]string{i2}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}

	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	a := fo.startedFor(f, i1)
	if a != nil && flag(a, "--name") != strings.SplitN(f.ID, "-", 3)[0]+"-"+strings.SplitN(f.ID, "-", 3)[1]+"-"+i1 {
		t.Errorf("the worktree is named f-NNN-<item>, got %q", flag(a, "--name"))
	}
	if len(fo.starts) != 1 || a == nil || flag(a, "--base-branch") != "main" || flag(a, "--worktree") != "new-child" ||
		flag(a, "--agent") != "claude" || flag(a, "--run") != "" || fo.dirs[0] != "/coord" {
		t.Fatalf("one worker for i1 on main, from the coordinator's directory: %q", fo.starts)
	}
	if f.Orca == nil || f.Orca.Run != "run_1" || f.Orca.Items[i1].Dispatch != "ctx_1" || f.Orca.Items[i1].Workspace != "ws_1" {
		t.Fatalf("the Run and i1's worker must be recorded: %+v", f.Orca)
	}
	brief, err := os.ReadFile(flag(a, "--spec-file"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bts recipe create --feature " + f.ID + " --item " + i1, "made from `main`", "bts feature pr " + f.ID + " " + i1,
		"bts recipe finish", "subagents are part of this task"} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("the brief must contain %q:\n%s", want, brief)
		}
	}

	if _, err := DispatchOrca(dir, opts); err != nil || len(fo.starts) != 1 {
		t.Fatalf("a started item is not started again: %d starts, %v", len(fo.starts), err)
	}

	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if a := fo.startedFor(f, i2); a == nil || flag(a, "--base-branch") != "b1" || flag(a, "--run") != "run_1" {
		t.Fatalf("i2 stacks on i1's branch and joins the Run: %q", fo.starts)
	}
	if b := f.Orca.Items[i2]; b.BaseItem != i1 || b.Base != "b1" {
		t.Fatalf("i2's base must be recorded: %+v", b)
	}

	writeAttempt(t, dir, i2, 1, "complete", "done", "gate")
	writePR(t, dir, i2, 1, "b2", "b1")
	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if fo.startedFor(f, i3) != nil || !strings.Contains(actionText(acts), i3+": waits: stacking on "+i2+" would make 3") {
		t.Fatalf("i3 waits for a merge (stack limit):\n%s", actionText(acts))
	}

	fm.prStates[u1] = "MERGED"
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if m := f.Orca.Items[i1].Merged; m == nil || m.SHA != "abc123merge" {
		t.Fatalf("i1's merge must be recorded: %+v", f.Orca.Items[i1])
	}
	if len(fo.sends) != 1 || flag(fo.sends[0], "--to") != "dispatch:"+f.Orca.Items[i2].Dispatch ||
		!strings.Contains(flag(fo.sends[0], "--body"), "bts feature restack "+f.ID+" "+i2) {
		t.Fatalf("i2's worker must be asked to restack: %q", fo.sends)
	}
	if a := fo.startedFor(f, i3); a == nil || flag(a, "--base-branch") != "b2" {
		t.Fatalf("i3 now stacks on i2: %q", fo.starts)
	}
	if _, err := DispatchOrca(dir, opts); err != nil || len(fo.sends) != 1 {
		t.Fatalf("the restack request is made once: %q, %v", fo.sends, err)
	}
}

func actionText(acts []Action) string {
	var lines []string
	for _, a := range acts {
		lines = append(lines, a.Item+": "+a.What)
	}
	return strings.Join(lines, "\n")
}

// A dry run reports what would start and changes nothing; an item whose
// attempt was cancelled gets a new worker on the base it was given; and a
// feature dispatched to Multica is refused.
func TestDispatchOrca_DryRunRestartAndOneBackend(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}

	acts, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 0 || f.Orca != nil || !strings.Contains(actionText(acts), i1+": would be started on main") {
		t.Fatalf("a dry run starts and saves nothing: %d starts, %+v\n%s", len(fo.starts), f.Orca, actionText(acts))
	}

	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "cancelled", "cancelled", "gate")
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if oi := f.Orca.Items[i1]; len(fo.starts) != 2 || oi.Starts != 2 || oi.Dispatch != "ctx_2" || oi.Base != "main" {
		t.Fatalf("a cancelled attempt gets a new worker on its base: %d starts, %+v", len(fo.starts), oi)
	}

	other, _ := newFeature(t)
	j1, _ := AddItem(other, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	_, _ = Confirm(other, "go")
	if _, err := Mutate(other, "test", func(f *Feature) (string, error) {
		f.Multica = &MulticaLink{Parent: "p", Items: map[string]*MulticaItem{j1: {Issue: "x"}}}
		return "published", nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := DispatchOrca(other, OrcaDispatchOptions{Dir: "/coord"}); err == nil || !strings.Contains(err.Error(), "runs on Multica") {
		t.Fatalf("a Multica feature must be refused, got %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ItemsDir, i1, OrcaBriefFile)); err != nil || !strings.Contains(string(b), "item "+i1) {
		t.Fatalf("the brief is kept beside the item's attempts: %v", err)
	}
}

// gitCheckout makes a Git checkout whose origin is the feature's repository
// (github.com/org/app) and returns its path.
func gitCheckout(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", "https://github.com/org/app.git"}} {
		cmd := exec.Command("git", append([]string{"-C", d}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	return d
}

// From a bot's chat (a folder workspace) Orca refuses new-child without
// --repo: the dispatch names the checkout it runs in, the feature's
// repository, and the worker starts.  From elsewhere there is no checkout
// to name, and the refusal says where to run the dispatch.
func TestDispatchOrca_FromAFolderWorkspace(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	fo.folder = true
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}

	_, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "inside a checkout of github.com/org/app") || len(fo.starts) != 0 {
		t.Fatalf("outside the repository the refusal must say where to run: %v", err)
	}

	co := gitCheckout(t)
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: co}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	a := fo.startedFor(f, i1)
	if a == nil || flag(a, "--repo") != "path:"+co || flag(a, "--worktree") != "new-child" || f.Orca.Items[i1].Dispatch != "ctx_1" {
		t.Fatalf("i1 starts with --repo path:%s: %q, %+v", co, fo.starts, f.Orca)
	}
}

// An item whose worker was started by hand has a pull request but no Orca
// link.  The dispatch adopts it: its merge is recorded, so its dependent
// starts on the base instead of its merged branch; an item stacked on it
// is linked with that base item; and with no worker to message, the
// restack is left to the user.
func TestDispatchOrca_AdoptsAHandStartedItem(t *testing.T) {
	fm := newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	i3, _ := AddItem(dir, ItemSpec{Title: ptr("three"), Type: ptr("build"), DependsOn: &[]string{i1}})
	i4, _ := AddItem(dir, ItemSpec{Title: ptr("four"), Type: ptr("build"), DependsOn: &[]string{i3}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}

	// i1 and i3 were started by hand; i3 stacked on i1's branch.
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	writeAttempt(t, dir, i3, 1, "complete", "done", "gate")
	writePR(t, dir, i3, 1, "b3", "b1")
	fm.prStates[u1] = "MERGED"

	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	o1, o3 := f.Orca.Items[i1], f.Orca.Items[i3]
	if o1 == nil || o1.Dispatch != "" || o1.Base != "main" || o1.Merged == nil || o1.Merged.SHA != "abc123merge" {
		t.Fatalf("i1 is adopted with its merge recorded: %+v\n%s", o1, actionText(acts))
	}
	if o3 == nil || o3.Base != "b1" || o3.BaseItem != i1 {
		t.Fatalf("i3 is adopted stacked on i1: %+v", o3)
	}
	if a := fo.startedFor(f, i2); a == nil || flag(a, "--base-branch") != "main" {
		t.Fatalf("i2 starts on main once i1 merged: %q\n%s", fo.starts, actionText(acts))
	}
	if fo.startedFor(f, i1) != nil || fo.startedFor(f, i3) != nil {
		t.Fatalf("an adopted item is not started again: %q", fo.starts)
	}
	text := actionText(acts)
	if !strings.Contains(text, i1+": adopted") || !strings.Contains(text, i3+": "+i1+" merged: restack this item onto main") || len(fo.sends) != 0 {
		t.Fatalf("the adoption and the restack left to the user are reported, nothing sent: %q\n%s", fo.sends, text)
	}

	if acts, err := DispatchOrca(dir, opts); err != nil || strings.Contains(actionText(acts), "adopted") {
		t.Fatalf("an item is adopted once: %v\n%s", err, actionText(acts))
	}
	if a := fo.startedFor(f, i4); a == nil || flag(a, "--base-branch") != "b3" || f.Orca.Items[i4].BaseItem != i3 {
		t.Fatalf("i4 stacks on the adopted i3: %q", fo.starts)
	}
}

// #75: a feature created before its repository had an origin is stored
// under a local key.  A dispatch from a checkout of that repository, origin
// added since, still names it to Orca, and the store path is unchanged.
func TestDispatchOrca_LocalKeyAfterOriginWasAdded(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	fo.folder = true
	t.Setenv(StoreEnv, t.TempDir())
	co := gitCheckout(t)
	gitIn(t, co, "remote", "remove", "origin")
	repo, err := RepoAt(co)
	if err != nil || !strings.HasPrefix(repo.Key, "local/") {
		t.Fatalf("no origin: %+v, %v", repo, err)
	}
	dir, _, _, err := Create(CreateOptions{Title: "local first", Repo: repo, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, IntentFile), []byte("# Intent\n\nOne.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, co, "remote", "add", "origin", "https://github.com/org/app.git")

	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: co}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if a := fo.startedFor(f, i1); a == nil || flag(a, "--repo") != "path:"+co {
		t.Fatalf("i1 starts with --repo path:%s: %q", co, fo.starts)
	}
	if f.Repo.Key != repo.Key {
		t.Fatalf("the feature keeps its key and store path: %q, want %q", f.Repo.Key, repo.Key)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v: %s", args, err, out)
	}
}
