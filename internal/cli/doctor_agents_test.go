package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

// bts #38: doctor warns when a project agent declares a name a bts agent
// uses, in a project with no recipe yet too.
func TestDoctor_WarnsOfAnAgentNameClashWithoutRecipes(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, ".bts/specs/recipes/.keep", "")
	writeProjectFile(t, root, ".claude/agents/bts-verifier.md", "---\nname: bts-verifier\n---\n")
	writeProjectFile(t, root, ".claude/agents/checker.md", "---\nname: bts-verifier\n---\n")
	t.Chdir(root)

	saved := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	done := make(chan string)
	go func() {
		var b bytes.Buffer
		_, _ = io.Copy(&b, r)
		done <- b.String()
	}()
	rootCmd.SetArgs([]string{"doctor"})
	err := rootCmd.Execute()
	_ = w.Close()
	os.Stdout = saved
	out := <-done
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	if !strings.Contains(out, ".claude/agents/checker.md") || !strings.Contains(out, "bts-verifier") {
		t.Fatalf("doctor must name the clashing agent file:\n%s", out)
	}
}
