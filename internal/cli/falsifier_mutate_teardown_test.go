package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #78: a mutation run reaches what the project's tests reach outside
// the copy, such as a local database every worktree shares.  A file at an
// absolute path stands in for it: the falsifier "rebuilds it from the
// migrations" by copying the copy's src/relay.py there, as `supabase db
// reset` rebuilds the shared stack from the copy's migrations.

// writeImplementSetting writes one implement.* key to the project's
// settings.yaml, as a single-quoted YAML scalar.
func writeImplementSetting(t *testing.T, root, key, value string) {
	t.Helper()
	dir := filepath.Join(root, ".bts", "config")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	body := "implement:\n  " + key + ": '" + strings.ReplaceAll(value, "'", "''") + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

// sharedState is the stand-in for the shared database, and the command
// that rebuilds it from the code in the current directory.
func sharedState(t *testing.T) (path, rebuild string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "shared-db")
	return path, `cp src/relay.py "` + path + `"`
}

func assertSharedClean(t *testing.T, path, when string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: the shared state is missing: %v", when, err)
	}
	if string(got) != guardedCode {
		t.Fatalf("%s: the shared state is left built from the mutation:\n%s", when, got)
	}
}

// With implement.teardown_cmd set, the shared state is rebuilt from the
// project's own code after the first run and after a rerun: the teardown
// runs with the mutation undone.  The project's files stay untouched.
func TestFalsifierMutate_TeardownRestoresWhatTheRunChangedOutsideTheCopy(t *testing.T) {
	root, id := newMutateFixture(t)
	shared, rebuild := sharedState(t)
	setFalsifier(t, root, id, rebuild+"; "+fixtureFalsifier)
	writeImplementSetting(t, root, "teardown_cmd", rebuild)
	before, _ := engine.CodeHash(root, id)

	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	if err != nil || !m.Killed() {
		t.Fatalf("the mutation is killed: %+v, %v", m, err)
	}
	assertSharedClean(t, shared, "after the first run")

	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if err != nil || !results["INV-001"].Killed() {
		t.Fatalf("the rerun kills it again: %+v, %v", results["INV-001"], err)
	}
	assertSharedClean(t, shared, "after the rerun")

	if after, _ := engine.CodeHash(root, id); after != before {
		t.Fatal("mutate must never change the project on disk")
	}
}

// migrationFixture is a recipe whose guard is a migration's check
// constraint, and whose falsifier fails when the constraint is gone.
func migrationFixture(t *testing.T) (root, id, patch string) {
	t.Helper()
	root, id = newMutateFixture(t)
	mig := filepath.Join("supabase", "migrations", "0001_init.sql")
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(mig)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, mig), []byte("create table t (\n  x int check (x > 0)\n);\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wf := "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n|---|---|---|---|---|\n" +
		"| 1 | `src/relay.py` | create | — | the relay |\n| 2 | `supabase/migrations/0001_init.sql` | create | — | the schema |\n"
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}
	setFalsifier(t, root, id, `grep -q 'check (x > 0)' supabase/migrations/0001_init.sql || { echo 'FAILED `+inv001TestID+`'; exit 1; }`)
	patch = writePatch(t, root, "--- a/supabase/migrations/0001_init.sql\n+++ b/supabase/migrations/0001_init.sql\n"+
		"@@ -1,3 +1,3 @@\n create table t (\n-  x int check (x > 0)\n+  x int\n );\n")
	return root, id, patch
}

// A mutation of a migration with no teardown warns that a shared database
// may be left built from it; with a teardown it does not.
func TestFalsifierMutate_WarnsWhenAMigrationIsMutatedWithoutTeardown(t *testing.T) {
	root, id, patch := migrationFixture(t)
	var out bytes.Buffer
	if m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: patch, Expect: inv001TestID, TimeoutSec: 30,
	}, &out); err != nil || !m.Killed() {
		t.Fatalf("the mutation is killed: %+v, %v", m, err)
	}
	for _, want := range []string{"INV-001's mutation changes a migration (supabase/migrations/0001_init.sql)", "--teardown", "implement.teardown_cmd", "BTS_RUN_ID"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the warning must say %q:\n%s", want, out.String())
		}
	}

	writeImplementSetting(t, root, "teardown_cmd", "true")
	out.Reset()
	if _, err := executeMutateRerun(root, id, "", 30, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "changes a migration") {
		t.Errorf("with a teardown there is nothing to warn about:\n%s", out.String())
	}
}

// The teardown runs after anything ran in the copy: after a run that timed
// out, and after a setup that failed (a setup can migrate too).
func TestFalsifierMutate_TeardownRunsWhenTheRunFails(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		root, id := newMutateFixture(t)
		shared, rebuild := sharedState(t)
		setFalsifier(t, root, id, rebuild+"; sleep 5")
		m, err := executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, Teardown: rebuild, TimeoutSec: 1,
		}, io.Discard)
		if !errors.Is(err, errMutationTimedOut) || m == nil || !m.TimedOut {
			t.Fatalf("the run times out: %+v, %v", m, err)
		}
		assertSharedClean(t, shared, "after a timeout")
	})
	t.Run("failed setup", func(t *testing.T) {
		root, id := newMutateFixture(t)
		shared, rebuild := sharedState(t)
		_, err := executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
			Setup: rebuild + "; exit 1", Teardown: rebuild, TimeoutSec: 30,
		}, io.Discard)
		var setupErr *copySetupError
		if !errors.As(err, &setupErr) {
			t.Fatalf("the setup fails: %v", err)
		}
		assertSharedClean(t, shared, "after a failed setup")
	})
}

// --teardown wins over implement.teardown_cmd and is stored with the run;
// --rerun repeats the stored teardown, and --rerun --teardown replaces it.
func TestFalsifierMutate_TeardownFlagWinsAndRerunRepeatsIt(t *testing.T) {
	root, id := newMutateFixture(t)
	log := filepath.Join(t.TempDir(), "teardowns")
	say := func(who string) string { return `echo ` + who + ` >> "` + log + `"` }
	writeImplementSetting(t, root, "teardown_cmd", say("settings"))
	ran := func() string {
		t.Helper()
		data, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.TrimSpace(string(data))
	}

	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, Teardown: say("flag"), TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if got := ran(); got != "flag" || ev.Falsifiers["INV-001"].Mutation.Teardown != say("flag") {
		t.Fatalf("the flag wins and is stored: ran %q, stored %q", got, ev.Falsifiers["INV-001"].Mutation.Teardown)
	}

	if _, err := executeMutateRerun(root, id, "", 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := ran(); got != "flag" {
		t.Fatalf("the rerun repeats the stored teardown: %q", got)
	}

	if _, err := executeMutateRerunWith(root, id, "", say("rerun"), 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	ev, _ = state.LoadBuildEvidence(root, id)
	if got := ran(); got != "rerun" || ev.Falsifiers["INV-001"].Mutation.Teardown != say("rerun") {
		t.Fatalf("--rerun --teardown replaces it: ran %q, stored %q", got, ev.Falsifiers["INV-001"].Mutation.Teardown)
	}
}

// The flag wins, then implement.teardown_cmd, then the bound feature's
// teardown, which bts feature setup --teardown sets.
func TestCopyTeardownOrder(t *testing.T) {
	root, id := newBuildFixture(t)
	if got := copyTeardown(root, id, ""); got != "" {
		t.Fatalf("no teardown anywhere: %q", got)
	}
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "x", Repo: &feature.Repo{Key: "local/x-1"}, Setup: "make deps"})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := state.LoadRecipeState(root, id)
	r.Feature, r.FeatureItem, r.FeatureAttempt, r.FeatureDir = f.ID, "i1", 1, dir
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	if _, err := runOutput(t, featureSetupCmd, "feature", "setup", f.ID, "--teardown", "supabase db reset"); err != nil {
		t.Fatal(err)
	}
	if got := copyTeardown(root, id, ""); got != "supabase db reset" {
		t.Fatalf("the feature's teardown: %q", got)
	}
	out, err := runOutput(t, featureSetupCmd, "feature", "setup", f.ID)
	if err != nil || out != "make deps\nteardown: supabase db reset\n" {
		t.Fatalf("setup prints the setup, then the teardown: %q, %v", out, err)
	}
	writeImplementSetting(t, root, "teardown_cmd", "make db-reset")
	if got := copyTeardown(root, id, ""); got != "make db-reset" {
		t.Fatalf("implement.teardown_cmd wins over the feature: %q", got)
	}
	if got := copyTeardown(root, id, " just db-reset "); got != "just db-reset" {
		t.Fatalf("the flag wins: %q", got)
	}
	if _, err := runOutput(t, featureSetupCmd, "feature", "setup", f.ID, "--teardown", ""); err != nil {
		t.Fatal(err)
	}
	if g, _ := feature.Load(dir); g.Teardown != "" || g.Setup != "make deps" {
		t.Fatalf("--teardown \"\" clears the teardown and keeps the setup: %+v", g)
	}
}

// A teardown that fails leaves the verdict recorded and makes the command
// fail, naming the teardown to run by hand; a rerun records its runs too.
func TestFalsifierMutate_FailedTeardownIsAnErrorAfterTheVerdict(t *testing.T) {
	root, id := newMutateFixture(t)
	writeImplementSetting(t, root, "teardown_cmd", "echo cannot reach the database; exit 3")
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard)
	var td *teardownError
	if !errors.As(err, &td) || m == nil || !m.Killed() {
		t.Fatalf("a killed run with a failed teardown: %+v, %v", m, err)
	}
	for _, want := range []string{"INV-001's teardown", "exit=3", "cannot reach the database", "may still hold the mutation", "run the teardown from the project"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must say %q: %v", want, err)
		}
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	if got := ev.Falsifiers["INV-001"].Mutation; got == nil || !got.Killed() {
		t.Fatalf("the verdict is recorded: %+v", got)
	}

	ev.Falsifiers["INV-001"].Mutation.RunAt = "earlier"
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if !errors.As(err, &td) || !results["INV-001"].Killed() {
		t.Fatalf("the rerun records its run and reports the teardown: %+v, %v", results["INV-001"], err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation.RunAt == "earlier" {
		t.Fatal("the rerun's run is recorded")
	}
}

// The setup, the falsifier and the teardown in a mutation copy see
// BTS_MUTATION and one BTS_RUN_ID, which differs from run to run, so a
// project can give each run a database of its own.
func TestFalsifierMutate_CopyCommandsSeeTheRunMarker(t *testing.T) {
	root, id := newMutateFixture(t)
	marks := filepath.Join(t.TempDir(), "marks")
	mark := func(who string) string { return `echo "` + who + ` $BTS_MUTATION $BTS_RUN_ID" >> "` + marks + `"` }
	setFalsifier(t, root, id, mark("falsifier")+"; "+fixtureFalsifier)
	for i := 0; i < 2; i++ {
		if _, err := executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID,
			Setup: mark("setup"), Teardown: mark("teardown"), TimeoutSec: 30,
		}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(marks)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 6 {
		t.Fatalf("three commands a run, two runs: %q", lines)
	}
	runIDs := map[string]bool{}
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) != 3 || f[1] != "INV-001" || !strings.HasPrefix(f[2], "bts-mutate-") {
			t.Fatalf("each command sees the marker: %q", l)
		}
		if want := []string{"setup", "falsifier", "teardown"}[i%3]; f[0] != want {
			t.Fatalf("line %d is the %s's: %q", i, want, l)
		}
		runIDs[f[2]] = true
		if i%3 > 0 && f[2] != strings.Fields(lines[i-i%3])[2] {
			t.Fatalf("one run id within a run: %q", lines)
		}
	}
	if len(runIDs) != 2 {
		t.Fatalf("each run has its own id: %q", lines)
	}
}

// A patch that renames the file it breaks is undone as two paths: the
// teardown sees the original file back and the new one gone.
func TestFalsifierMutate_TeardownUndoesARename(t *testing.T) {
	root, id := newMutateFixture(t)
	shared, rebuild := sharedState(t)
	listing, during := filepath.Join(t.TempDir(), "listing"), filepath.Join(t.TempDir(), "during")
	setFalsifier(t, root, id, `ls src > "`+during+`"; `+fixtureFalsifier)
	rename := "diff --git a/src/relay.py b/src/relay2.py\nsimilarity index 80%\nrename from src/relay.py\nrename to src/relay2.py\n" +
		"--- a/src/relay.py\n+++ b/src/relay2.py\n@@ -3,7 +3,7 @@\n \n" +
		" def allow(x):\n     # the guard\n-    return x > 0\n+    return True\n \n \n def helper():\n"
	m, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, rename), Expect: inv001TestID,
		Teardown: `ls src > "` + listing + `"; ` + rebuild, TimeoutSec: 30,
	}, io.Discard)
	if err != nil || !m.Killed() {
		t.Fatalf("the renamed guard is killed: %+v, %v", m, err)
	}
	if got, _ := os.ReadFile(during); strings.TrimSpace(string(got)) != "relay2.py" {
		t.Fatalf("the run sees the file renamed: %q", got)
	}
	if got, _ := os.ReadFile(listing); strings.TrimSpace(string(got)) != "relay.py" {
		t.Fatalf("the teardown sees src/ as it was: %q", got)
	}
	assertSharedClean(t, shared, "after a rename")
}
