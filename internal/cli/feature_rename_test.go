package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #135: `bts feature create --slug` names the id, and `bts feature
// rename <f> --slug` renames a draft, through cobra.
func TestFeatureCreateSlugAndRenameCommands(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	t.Chdir(t.TempDir())
	t.Cleanup(func() {
		resetFlags(featureCreateCmd)
		resetFlags(featureRenameCmd)
		rootCmd.SetArgs(nil)
	})
	run := func(cmd string, args ...string) (string, error) {
		resetFlags(featureCreateCmd)
		resetFlags(featureRenameCmd)
		rootCmd.SetArgs(append([]string{"feature", cmd}, args...))
		var err error
		out := captureStdout(t, func() { err = rootCmd.Execute() })
		return strings.TrimSpace(out), err
	}

	out, err := run("create", "--title", "Global ask", "--slug", "ask-all", "--repo", "https://github.com/org/app", "--base", "main")
	if err != nil || out != "f-001-ask-all" {
		t.Fatalf("create --slug printed %q, %v; want f-001-ask-all", out, err)
	}
	if _, err := run("create", "--title", "x", "--slug", "Not A Slug", "--repo", "https://github.com/org/app", "--base", "main"); err == nil {
		t.Error("create with a bad --slug must be refused")
	}
	if _, err := run("rename", "f-001"); err == nil {
		t.Error("rename without --slug must be refused")
	}
	if _, err := run("rename", "f-001", "--slug", ""); err == nil {
		t.Error("rename with an empty --slug must be refused")
	}
	out, err = run("rename", "f-001-ask-all", "--slug", "ask")
	if err != nil || out != "f-001-ask" {
		t.Fatalf("rename printed %q, %v; want f-001-ask", out, err)
	}
	dir, err := feature.Find("f-001")
	if err != nil {
		t.Fatal(err)
	}
	if g, err := feature.Load(dir); err != nil || g.ID != "f-001-ask" {
		t.Fatalf("after rename: %+v %v", g, err)
	}
}
