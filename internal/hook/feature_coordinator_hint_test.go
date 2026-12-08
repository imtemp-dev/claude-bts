package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/orca"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// A session that starts or resumes in Orca, in the worktree a feature's
// Orca run is coordinated from, is told how to take the run back.  Not
// after a compaction or a clear (the session keeps its binding), not
// outside Orca, not in a worker's worktree (it has a feature-bound recipe),
// not for a feature coordinated elsewhere, and not once every item is
// settled.  The hint asks Orca nothing.
func TestSessionStart_HintsTheFeatureCoordinator(t *testing.T) {
	root := setupSessionStartRoot(t)
	t.Setenv(ProjectEnv, root)
	t.Setenv(feature.StoreEnv, t.TempDir())
	in := true
	prev := inOrca
	inOrca = func() bool { return in }
	t.Cleanup(func() { inOrca = prev })
	calls := 0
	t.Cleanup(orca.SetRunner(func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return []byte(`{"ok":true,"result":{}}`), nil
	}))

	// The home is recorded as the dispatch found it, which may be the
	// same directory by another path (macOS's /private/var).
	home := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		home = r
	}
	onOrca := func(title, home string) (dir, id, item string) {
		t.Helper()
		dir, f, _, err := feature.Create(feature.CreateOptions{Title: title, Repo: &feature.Repo{Key: "local/x-1"}, Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, feature.IntentFile), []byte("# Intent\n\nx\n"), 0644)
		name, typ := "one", "build"
		item, _ = feature.AddItem(dir, feature.ItemSpec{Title: &name, Type: &typ})
		if _, err := feature.Confirm(dir, "go"); err != nil {
			t.Fatal(err)
		}
		if _, err := feature.Mutate(dir, "test", func(g *feature.Feature) (string, error) {
			g.Orca = &feature.OrcaLink{Run: "run_" + title, Home: home}
			return "dispatched", nil
		}); err != nil {
			t.Fatal(err)
		}
		return dir, f.ID, item
	}
	dir, fid, item := onOrca("here", home)
	_, other, _ := onOrca("there", "/work/elsewhere")

	context := func(source string) string {
		t.Helper()
		out, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: "s", Source: source})
		if err != nil {
			t.Fatal(err)
		}
		if out.HookSpecificOutput == nil {
			return ""
		}
		return out.HookSpecificOutput.AdditionalContext
	}
	want := "Feature " + fid + " runs its items on Orca from this worktree (run run_here). If this session coordinates it, run /bts-feature-orca " + fid
	for _, source := range []string{"startup", "resume"} {
		if got := context(source); !strings.Contains(got, want) || strings.Contains(got, other) {
			t.Errorf("%s: the hint names this worktree's feature, and no other:\n%s", source, got)
		}
	}
	for _, source := range []string{"compact", "clear"} {
		if got := context(source); strings.Contains(got, fid) {
			t.Errorf("%s keeps the binding, so no hint:\n%s", source, got)
		}
	}
	in = false
	if got := context("startup"); strings.Contains(got, fid) {
		t.Errorf("outside Orca, no hint:\n%s", got)
	}
	in = true

	if err := feature.DecideItem(dir, item, "skip", "not needed"); err != nil {
		t.Fatal(err)
	}
	if got := context("startup"); strings.Contains(got, fid) {
		t.Errorf("every item settled, no hint:\n%s", got)
	}
	if err := feature.RestoreItem(dir, item, "needed after all"); err != nil {
		t.Fatal(err)
	}
	if got := context("startup"); !strings.Contains(got, want) {
		t.Fatalf("restored, the hint is back:\n%s", got)
	}

	seedRecipe(t, root, "r-001-x", "draft")
	r, _ := state.LoadRecipeState(root, "r-001-x")
	r.Feature, r.FeatureItem = fid, item
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if got := context("startup"); strings.Contains(got, "runs its items on Orca") {
		t.Errorf("a worker's worktree gets no hint:\n%s", got)
	}
	if calls != 0 {
		t.Errorf("the hint asks Orca nothing: %d calls", calls)
	}
}
