package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/orca"
	"github.com/spf13/pflag"
)

// runFeatureDispatch runs `bts feature dispatch` in root with fresh flags
// and returns what it printed, its error included.
func runFeatureDispatch(t *testing.T, root string, args ...string) string {
	t.Helper()
	t.Chdir(root)
	featureDispatchCmd.Flags().VisitAll(func(f *pflag.Flag) {
		_ = f.Value.Set(f.DefValue)
		f.Changed = false
	})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	rootCmd.SetArgs(append([]string{"feature", "dispatch"}, args...))
	runErr := rootCmd.Execute()
	_ = w.Close()
	os.Stdout = orig
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, rerr := r.Read(buf)
		sb.Write(buf[:n])
		if rerr != nil {
			break
		}
	}
	if runErr != nil {
		sb.WriteString(runErr.Error())
	}
	return sb.String()
}

func confirmedOrcaFeature(t *testing.T) (dir, id, item string) {
	t.Helper()
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "orca flow", Repo: &feature.Repo{Key: "local/orca-1"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, feature.IntentFile), []byte("# Intent\n\nOne thing.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	title, typ := "one", "build"
	item, err = feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &typ})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	return dir, f.ID, item
}

// orca.launch ask shows the workers that would start and the --yes
// command, starting nothing; off refuses; and a real start outside an Orca
// terminal is refused, because nothing would ever wake the session.
func TestFeatureDispatchViaOrca_Policy(t *testing.T) {
	calls := fakeOrca(t)
	_, fid, item := confirmedOrcaFeature(t)
	outsideOrca(t)

	ask := editGoFixture(t, "r-fd1", "build", "draft", "")
	out := runFeatureDispatch(t, ask, fid, "--via", "orca")
	if len(*calls) != 0 || !strings.Contains(out, item+": would be started on main") ||
		!strings.Contains(out, "bts feature dispatch "+fid+" --via orca --yes") {
		t.Fatalf("ask must show the plan and the --yes command and start nothing, got %q, calls %q", out, *calls)
	}

	if out := runFeatureDispatch(t, ask, fid, "--via", "orca", "--yes"); !strings.Contains(out, "outside Orca") || len(*calls) != 0 {
		t.Fatalf("outside Orca a real start must be refused, got %q, calls %q", out, *calls)
	}

	off := editGoFixture(t, "r-fd2", "build", "draft", "orca:\n  launch: off\n")
	if out := runFeatureDispatch(t, off, fid, "--via", "orca", "--yes"); !strings.Contains(out, "orca.launch is off") {
		t.Fatalf("off must refuse, got %q", out)
	}

	if out := runFeatureDispatch(t, ask, fid, "--via", "jira"); !strings.Contains(out, "--via takes multica or orca") {
		t.Fatalf("an unknown backend must be refused, got %q", out)
	}
}

// outsideOrca clears every variable that puts a session in Orca, so a test
// runs the same from a plain shell, an Orca terminal or an Orca chat.
func outsideOrca(t *testing.T) {
	t.Helper()
	for _, v := range append(orca.Vars(), "ORCA_STRUCTURED_SESSION") {
		t.Setenv(v, "")
	}
}

// A session Orca runs without a terminal pane, such as a bot's chat, can
// coordinate: Orca binds the workers to it by its session id and wakes it.
// Dispatch gets past the guard to worker-start (#59).
func TestFeatureDispatchViaOrca_FromABotSession(t *testing.T) {
	calls := fakeOrca(t)
	_, fid, item := confirmedOrcaFeature(t)
	outsideOrca(t)
	t.Setenv("ORCA_AGENT_SESSION_ID", "bot-session-1")
	t.Setenv("ORCA_STRUCTURED_SESSION", "1")

	root := editGoFixture(t, "r-fd3", "build", "draft", "")
	out := runFeatureDispatch(t, root, fid, "--via", "orca", "--yes")
	if strings.Contains(out, "Orca terminal") || strings.Contains(out, "outside Orca") {
		t.Fatalf("a bot session is in Orca, got %q", out)
	}
	var started []string
	for _, c := range *calls {
		if len(c) > 1 && c[0] == "orchestration" && c[1] == "worker-start" {
			started = c
		}
	}
	if started == nil {
		t.Fatalf("dispatch must start %s's worker from a bot session, got %q, calls %q", item, out, *calls)
	}

	// The marker alone names no caller Orca could wake.
	*calls = nil
	outsideOrca(t)
	t.Setenv("ORCA_STRUCTURED_SESSION", "1")
	if out := runFeatureDispatch(t, root, fid, "--via", "orca", "--yes"); !strings.Contains(out, "outside Orca") || len(*calls) != 0 {
		t.Fatalf("without a session id a real start must be refused, got %q, calls %q", out, *calls)
	}
}
