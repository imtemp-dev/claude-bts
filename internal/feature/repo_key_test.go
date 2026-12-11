package feature

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bts #137: a feature created before the repository had an origin got a
// local/ key, and one created after it a github.com/ key, so the store read
// them as two repositories.  The older feature takes the checkout's key at
// its next change made from a checkout, a ticket's feature is found under
// either key, and a cross-feature dependency between them is accepted.
func TestRepoKey_AFeatureFromBeforeTheOriginJoinsIt(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	repo := gitRepo(t, "")
	t.Chdir(repo)
	local, err := RepoAt(repo)
	if err != nil || !strings.HasPrefix(local.Key, "local/") {
		t.Fatalf("no origin gives a local key: %+v %v", local, err)
	}
	oldDir, old, _, err := Create(CreateOptions{Title: "Old", Ticket: "APP-1", Repo: local, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	i1, err := AddItem(oldDir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	if err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", "git@github.com:org/app.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	remote, err := RepoAt(repo)
	if err != nil || remote.Key != "github.com/org/app" {
		t.Fatalf("the origin gives its key: %+v %v", remote, err)
	}

	// The ticket's feature is found, not made again under the new key.
	if dir, _, existed, err := Create(CreateOptions{Title: "Old again", Ticket: "APP-1", Repo: remote, Base: "main"}); err != nil || !existed || dir != oldDir {
		t.Fatalf("the ticket's feature must be found under its local key: %s existed=%v %v", dir, existed, err)
	}

	// A feature made under the new key can depend on the old one's item.
	newDir, _, _, err := Create(CreateOptions{Title: "New", Repo: remote, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddItem(newDir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{old.ID + "/" + i1}}); err != nil {
		t.Fatalf("a dependency on the same repository's older feature must be accepted: %v", err)
	}

	// The old feature's next change from the checkout moves it to the
	// checkout's key, and says so in its changelog; its directory stays.
	if _, err := AddItem(oldDir, ItemSpec{Title: ptr("three"), Type: ptr("build")}); err != nil {
		t.Fatal(err)
	}
	f, err := Load(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Repo.Key != remote.Key || f.Repo.URL != remote.URL {
		t.Fatalf("the old feature takes the checkout's key: %+v", f.Repo)
	}
	log, _ := os.ReadFile(filepath.Join(oldDir, ChangelogFile))
	if !strings.Contains(string(log), local.Key+" → "+remote.Key) {
		t.Errorf("the changelog must record the key change:\n%s", log)
	}
	if got, err := Find(old.ID); err != nil || got != oldDir {
		t.Errorf("the feature stays where it was: %s %v", got, err)
	}
}

// The change that moves the key sees the new key already, so what it
// writes elsewhere names the repository; a change that changes nothing
// else still saves the move.
func TestRepoKey_TheMovingChangeSeesTheNewKey(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	repo := gitRepo(t, "")
	t.Chdir(repo)
	local, _ := RepoAt(repo)
	dir, _, _, err := Create(CreateOptions{Title: "Old", Repo: local, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", "https://github.com/org/app").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var seen Repo
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		seen = f.Repo
		return "", ErrNoChange
	}); err != nil {
		t.Fatal(err)
	}
	if seen.Key != "github.com/org/app" || seen.URL == "" {
		t.Fatalf("the change must see the origin's key and URL, saw %+v", seen)
	}
	if f, _ := Load(dir); f.Repo.Key != "github.com/org/app" {
		t.Fatalf("the move is saved though the change made no other: %+v", f.Repo)
	}
	log, _ := os.ReadFile(filepath.Join(dir, ChangelogFile))
	if !strings.Contains(string(log), `"detail":"repo key `+local.Key) {
		t.Errorf("the changelog records the move alone, with no leading separator:\n%s", log)
	}
}

// Outside a checkout, a dependency between the two keys is refused, and
// the refusal says where to run it.
func TestRepoKey_OutsideACheckoutTheRefusalSaysWhere(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	repo := gitRepo(t, "")
	local, _ := RepoAt(repo)
	oldDir, old, _, err := Create(CreateOptions{Title: "Old", Repo: local, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	i1, _ := AddItem(oldDir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	newDir, _, _, err := Create(CreateOptions{Title: "New", Repo: &Repo{Key: "github.com/org/app"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // not a git repository
	_, err = AddItem(newDir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{old.ID + "/" + i1}})
	if err == nil || !strings.Contains(err.Error(), "run this from a checkout of the repository") {
		t.Fatalf("want the refusal to say where to run it, got %v", err)
	}
}

// A change made from another repository's checkout leaves the key alone.
func TestRepoKey_AnotherCheckoutDoesNotMoveIt(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	repo := gitRepo(t, "")
	local, _ := RepoAt(repo)
	dir, _, _, err := Create(CreateOptions{Title: "Old", Repo: local, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(gitRepo(t, "git@github.com:org/other.git"))
	if _, err := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")}); err != nil {
		t.Fatal(err)
	}
	if f, _ := Load(dir); f.Repo.Key != local.Key {
		t.Fatalf("another repository's checkout must not move the key: %+v", f.Repo)
	}
}
