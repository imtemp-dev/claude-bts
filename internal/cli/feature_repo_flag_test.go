package cli

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #137: feature create --repo, run from a checkout of that repository,
// carries the checkout's git common dir, so the ticket lookup also finds
// a feature made there before the repository had an origin.
func TestFeatureCreate_RepoFlagInItsCheckoutFindsTheOlderFeature(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	repo := filepath.Join(t.TempDir(), "app")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Chdir(repo)
	local, err := feature.RepoAt(repo)
	if err != nil {
		t.Fatal(err)
	}
	oldDir, _, _, err := feature.Create(feature.CreateOptions{Title: "Old", Ticket: "APP-1", Repo: local, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", "git@github.com:org/app.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r, err := repoForCreate("git@github.com:org/app.git")
	if err != nil {
		t.Fatal(err)
	}
	dir, _, existed, err := feature.Create(feature.CreateOptions{Title: "Old again", Ticket: "APP-1", Repo: r, Base: "main"})
	if err != nil || !existed || dir != oldDir {
		t.Fatalf("--repo from the checkout must find the ticket's feature: %s existed=%v %v", dir, existed, err)
	}
}
