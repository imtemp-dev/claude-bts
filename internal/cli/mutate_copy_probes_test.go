package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #32 (trial problem #174): r-001-global-ask-pane ran each falsifier
// through a runner in the recipe's probes/ directory, where verify and the
// domain-model guidance steer probes, and `bts falsifier run` and `check`
// accepted it.  The mutate copy never holds .bts, so every mutation failed
// with "--expect text was not in its output" on a missing runner.  The copy
// brings the recipe's probes/ and nothing else from .bts.
func TestFalsifierMutate_CopyBringsTheRecipeProbes(t *testing.T) {
	for _, mode := range []string{"walk", "git-ls-files"} {
		t.Run(mode, func(t *testing.T) {
			root, id := newMutateFixture(t)
			if mode == "git-ls-files" {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skip("git not installed")
				}
				if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
					t.Fatalf("git init: %v %s", err, out)
				}
				// The trial's repository excluded .bts, so git listed none of it.
				_ = os.MkdirAll(filepath.Join(root, ".git", "info"), 0755)
				_ = os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte(".bts/\n"), 0644)
			}
			probes := filepath.Join(state.RecipeDir(root, id), "probes")
			_ = os.MkdirAll(filepath.Join(probes, "cases"), 0755)
			_ = os.WriteFile(filepath.Join(probes, "cases", "hrefs.txt"), []byte("notes/b.md\n"), 0644)
			rel := ".bts/specs/recipes/" + id + "/probes"
			// The runner checks the copy holds the two probe files and no
			// other .bts file, then runs the test stand-in.
			runner := "test \"$(find .bts -type f | sort | tr '\\n' ' ')\" = '" + rel + "/cases/hrefs.txt " + rel + "/vt.sh ' || " +
				"{ echo \"copy .bts: $(find .bts -type f | sort | tr '\\n' ' ')\"; exit 2; }\n" + fixtureFalsifier + "\n"
			_ = os.WriteFile(filepath.Join(probes, "vt.sh"), []byte(runner), 0755)

			ev, _ := state.LoadBuildEvidence(root, id)
			ev.Falsifiers["INV-001"].Command = "bash " + rel + "/vt.sh"
			_ = state.SaveBuildEvidence(root, id, ev)

			m, err := executeFalsifierMutate(root, id, mutateOptions{
				Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
			}, io.Discard)
			if err != nil || !m.Killed() || m.Isolation != mode {
				log, _ := os.ReadFile(filepath.Join(state.LocalPath(root), "recipes", id, "mutation-INV-001.log"))
				t.Fatalf("a falsifier run through the recipe's probes/ must run in the copy: %+v, %v; output: %s", m, err, log)
			}
		})
	}
}
