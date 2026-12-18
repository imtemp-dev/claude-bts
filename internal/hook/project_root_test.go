package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// testStoreSet marks a process whose feature store a TestMain already set.
const testStoreSet = "BTS_TEST_FEATURE_STORE_SET"

// TestMain clears CLAUDE_PROJECT_DIR, so no test resolves a real project
// from the environment it happens to run in; the tests that need it set
// it themselves.  It also gives the package a feature store of its own:
// a recipe bound to a feature id is looked up by id in the store when its
// recorded directory is gone (feature.Find, behind attemptDir and
// state.FeatureClaimPath), and a test's made-up "f-001" must never find
// the user's.  A test that runs the binary again (a re-exec'd child)
// inherits the store, or the one the test set, and keeps it.
func TestMain(m *testing.M) {
	os.Unsetenv(ProjectEnv)
	if os.Getenv(testStoreSet) != "" && strings.TrimSpace(os.Getenv(feature.StoreEnv)) != "" {
		os.Exit(m.Run())
	}
	store, err := os.MkdirTemp("", "bts-hook-test-store-")
	if err != nil {
		panic(err)
	}
	os.Setenv(feature.StoreEnv, store)
	os.Setenv(testStoreSet, "1")
	code := m.Run()
	os.RemoveAll(store)
	os.Exit(code)
}

// Every hook found its project from the payload's cwd, which follows the
// session's `cd`.  On true-shark the session worked in its scratchpad, so
// 63 hook runs resolved no project and did nothing, among them the Stop
// that carried <bts>IMPLEMENT DONE</bts> (trial problem #85, Multica
// AGEN-69).  Claude Code sets CLAUDE_PROJECT_DIR in every hook's
// environment to the project the session started in; the hooks act on it.
func TestStop_ACwdOutsideTheProjectStillCompletes(t *testing.T) {
	root, id := setupImplementRoot(t)
	setOwner(t, root, id, ownerSID)
	t.Setenv(ProjectEnv, root)
	scratch := t.TempDir() // the session's cwd, outside the project

	out, err := NewStopHandler().Handle(&HookInput{CWD: scratch, SessionID: ownerSID, LastAssistantMessage: "All green.\n<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("the marker must complete, not block: %s", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase == "implement" {
		t.Fatal("the hook must act on the session's project although the cwd is outside it")
	}
}

func TestProjectRoot_TheSessionsProjectBeforeTheCwd(t *testing.T) {
	mk := func() string {
		d := t.TempDir()
		if err := os.MkdirAll(filepath.Join(d, ".bts"), 0755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	project, other, plain := mk(), mk(), t.TempDir()
	sub := filepath.Join(project, "agent_server")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name, env, cwd, want string
	}{
		{"cwd outside every project", project, plain, project},
		{"cwd in another bts project", project, other, project},
		{"cwd below the project", project, sub, project},
		{"no CLAUDE_PROJECT_DIR (a payload piped by hand)", "", sub, project},
		{"CLAUDE_PROJECT_DIR without bts", plain, sub, project},
	} {
		t.Setenv(ProjectEnv, c.env)
		got, err := (&HookInput{CWD: c.cwd}).ProjectRoot()
		if err != nil || got != c.want {
			t.Errorf("%s: root = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	t.Setenv(ProjectEnv, "")
	if _, err := (&HookInput{CWD: plain}).ProjectRoot(); err == nil {
		t.Error("no project anywhere must be an error, as before")
	}
}

// A Multica run starts Claude in the task's workdir; the repository worktree
// holding .bts/ is below it, and the workdir's .bts-root pointer names it.
// The hooks' CLAUDE_PROJECT_DIR is the workdir, so they must follow the
// pointer, whether the session has cd'd into the worktree or not.
func TestProjectRoot_FollowsTheSessionRootPointer(t *testing.T) {
	workdir := t.TempDir()
	repo := filepath.Join(workdir, "Repo")
	if err := os.MkdirAll(filepath.Join(repo, ".bts"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workdir, state.PointerFile), []byte("Repo\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ProjectEnv, workdir)
	for _, cwd := range []string{workdir, repo} {
		got, err := (&HookInput{CWD: cwd}).ProjectRoot()
		if err != nil || got != repo {
			t.Errorf("cwd %s: root = %q, %v; want %q", cwd, got, err, repo)
		}
	}
}
