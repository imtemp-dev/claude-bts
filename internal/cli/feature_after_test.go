package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #158: `item edit --depends-on <feature>/<item>` takes another
// feature's item, and next and status say what the item waits for.
func TestFeatureAfter_NextAndStatusSayWhatItWaitsFor(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, fa, _ := chainedFeature(t, "local/after")
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "builds on it", Repo: &feature.Repo{Key: "local/after"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, feature.IntentFile), []byte("# Intent\n\nMore.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	title, typ := "uses the screens", "build"
	if _, err := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &typ}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if out := runFeature(t, "item", "edit", f.ID, "i1", "--depends-on", "f-001/i2"); strings.Contains(out, "Error") {
		t.Fatalf("item edit --depends-on f-001/i2: %s", out)
	}
	if _, err := feature.Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	ref := fa + "/i2"
	if out := runFeature(t, "next", f.ID); !strings.Contains(out, "i1  waits: "+ref+" has not merged into main") {
		t.Errorf("next must say what i1 waits for:\n%s", out)
	}
	if out := runFeature(t, "status", f.ID); !strings.Contains(out, "after "+ref+": waits: "+ref+" has not merged into main") {
		t.Errorf("status must name the other feature's item and its state:\n%s", out)
	}
}
