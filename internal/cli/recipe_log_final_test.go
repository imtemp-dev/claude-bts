package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #43 (trial problem #184): a build recipe wrote final.md and never
// registered it.  `bts doctor` said `--action [type]`, the session chose
// `--action sync --output final.md`, final.md went into the manifest as a
// deviation, and the session hand-edited manifest.json twice: to retype
// final.md and, as /bts-sync said, to add final.pre-sync.md.

func manifestTypes(t *testing.T, root, id string) map[string]string {
	t.Helper()
	m, err := state.LoadManifest(root, id)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for p, e := range m.Documents {
		out[p] = e.Type
	}
	return out
}

func writeRecipeFiles(t *testing.T, root, id string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), n), []byte("# "+n+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// final.md is the recipe's final document whichever action registers it.
func TestRecipeLog_FinalMdIsTypeFinalWhateverTheAction(t *testing.T) {
	root := newRecipeFixture(t, "r-043a", "sync", 3, 0, nil)
	writeRecipeFiles(t, root, "r-043a", "final.md", "final.pre-sync.md")

	out := runRecipeLog(t, root, "r-043a", "--action", "sync", "--output", "final.md", "--based-on", "final.pre-sync.md")
	if got := manifestTypes(t, root, "r-043a")["final.md"]; got != "final" {
		t.Fatalf("final.md registered as %q, want final (output: %s)", got, out)
	}
}

// The sync log registers the backup /bts-sync made and the final.md it
// synced, so no session edits manifest.json for them.
func TestRecipeLogSync_RegistersFinalAndItsPreSyncBackup(t *testing.T) {
	root := newRecipeFixture(t, "r-043b", "sync", 3, 0, nil)
	writeRecipeFiles(t, root, "r-043b", "final.md", "final.pre-sync.md", "deviation.md")

	out := runRecipeLog(t, root, "r-043b", "--action", "sync", "--output", "deviation.md", "--based-on", "final.md", "--result", "3 matches, 1 deviation")
	got := manifestTypes(t, root, "r-043b")
	want := map[string]string{"deviation.md": "deviation", "final.md": "final", "final.pre-sync.md": "draft"}
	for p, typ := range want {
		if got[p] != typ {
			t.Errorf("%s: type %q, want %q (manifest %v, output: %s)", p, got[p], typ, got, out)
		}
	}
}

// A file the recipe has not made is not registered by a sync.
func TestRecipeLogSync_RegistersOnlyFilesOnDisk(t *testing.T) {
	root := newRecipeFixture(t, "r-043c", "sync", 3, 0, nil)
	writeRecipeFiles(t, root, "r-043c", "final.md", "deviation.md")

	runRecipeLog(t, root, "r-043c", "--action", "sync", "--output", "deviation.md", "--based-on", "final.md")
	if typ, ok := manifestTypes(t, root, "r-043c")["final.pre-sync.md"]; ok {
		t.Errorf("no backup on disk, yet final.pre-sync.md is registered as %q", typ)
	}
}

var hintActionRe = regexp.MustCompile(`^bts recipe log (\S+) --action (\S+) --output (\S+)$`)

// The doctor's hint is the exact command, and that command records the
// file under the type it should have.
func TestDoctorManifestHint_IsTheExactCommand(t *testing.T) {
	root := newRecipeFixture(t, "r-043d", "complete", 3, 0, nil)
	dir := state.RecipeDir(root, "r-043d")
	known := []string{"scope.md", "final.md", "tasks.json", "test-results.json", "deviation.md", "diagnosis.md",
		"fix-spec.md", "perspectives.md", "review.md", "draft.md", "verification.md"}
	writeRecipeFiles(t, root, "r-043d", known...)

	issues := checkManifestConsistency(dir, "r-043d", &state.Manifest{Documents: map[string]state.DocumentEntry{}})
	if len(issues) != len(known) {
		t.Fatalf("each unregistered file is flagged once: %d issues for %d files", len(issues), len(known))
	}
	for _, is := range issues {
		m := hintActionRe.FindStringSubmatch(is.fix)
		if m == nil {
			t.Errorf("%s: the hint is not an exact command: %q", is.message, is.fix)
			continue
		}
		name := m[3]
		if !strings.HasPrefix(is.message, name+" ") {
			t.Errorf("the hint for %q registers %s", is.message, name)
		}
		typ, err := outputDocType(m[2], recipeFileDocType(name))
		if err != nil || !engine.ManifestDocTypes[typ] {
			t.Errorf("%s: the hint's action %q records type %q (%v)", name, m[2], typ, err)
		}
		if name == "final.md" && (m[2] != "finalize" || typ != "final") {
			t.Errorf("final.md: want --action finalize recording type final, got %q recording %q", m[2], typ)
		}
	}
}
