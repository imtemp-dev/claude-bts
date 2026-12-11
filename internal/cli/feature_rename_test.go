package cli

import (
	"os"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #135: `bts feature rename <f> --slug` renames a draft through cobra.
func TestFeatureRenameCommand(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, f, _, err := feature.Create(feature.CreateOptions{Title: "Global ask", Repo: &feature.Repo{Key: "github.com/org/app"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resetFlags(featureRenameCmd); rootCmd.SetArgs(nil) })
	devnull, _ := os.Open(os.DevNull)
	defer devnull.Close()
	stdout := os.Stdout
	os.Stdout = devnull
	resetFlags(featureRenameCmd)
	rootCmd.SetArgs([]string{"feature", "rename", "f-001"})
	noSlug := rootCmd.Execute()
	resetFlags(featureRenameCmd)
	rootCmd.SetArgs([]string{"feature", "rename", f.ID, "--slug", "ask"})
	err = rootCmd.Execute()
	os.Stdout = stdout
	if noSlug == nil {
		t.Error("rename without --slug must be refused")
	}
	if err != nil {
		t.Fatal(err)
	}
	dir, err := feature.Find("f-001")
	if err != nil {
		t.Fatal(err)
	}
	if g, err := feature.Load(dir); err != nil || g.ID != "f-001-ask" {
		t.Fatalf("after rename: %+v %v", g, err)
	}
}
