package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Trial problem #140: interrogate.rescope_files is how many code files the
// adversaries saw may change before a scoped round is needed.  Absent, 0
// or negative, it is 2; any positive value stands, and it leaves
// max_rescope_rounds alone.
func TestSettings_InterrogateRescopeFiles(t *testing.T) {
	load := func(yaml string) InterrogateSettings {
		t.Helper()
		root := t.TempDir()
		if yaml != "" {
			_ = os.MkdirAll(filepath.Join(root, ".bts", "config"), 0755)
			if err := os.WriteFile(filepath.Join(root, ".bts", "config", "settings.yaml"), []byte(yaml), 0644); err != nil {
				t.Fatal(err)
			}
		}
		s, err := LoadSettings(root)
		if err != nil {
			t.Fatal(err)
		}
		return s.Interrogate
	}
	for yaml, want := range map[string]int{
		"":                                    2,
		"interrogate:\n  rescope_files: 0\n":  2,
		"interrogate:\n  rescope_files: -1\n": 2,
		"interrogate:\n  rescope_files: 1\n":  1,
		"interrogate:\n  rescope_files: 3\n":  3,
	} {
		got := load(yaml)
		if got.RescopeFiles != want {
			t.Errorf("%q: rescope_files %d, want %d", yaml, got.RescopeFiles, want)
		}
		if got.MaxRescopeRounds != 4 {
			t.Errorf("%q: max_rescope_rounds %d, want the default 4", yaml, got.MaxRescopeRounds)
		}
	}
}

// The gate counts against the setting, and its message names the limit it
// applied.
func TestCheckInterrogateRescope_TheLimitIsTheSetting(t *testing.T) {
	first := &state.InterrogateRun{Round: 1}
	three := state.CodeChange{Changed: []string{"a.go", "b.go", "c.go"}}
	at := func(n int) InterrogateSettings { return InterrogateSettings{MaxRescopeRounds: 4, RescopeFiles: n} }
	if v := CheckInterrogateRescope(three, first, at(3), "r-1"); v != (RescopeVerdict{}) {
		t.Fatalf("three changed files at rescope_files 3 keep the cheap path, got %+v", v)
	}
	if v := CheckInterrogateRescope(three, first, at(2), "r-1"); !strings.Contains(v.Block, "3 changed code files (more than 2)") {
		t.Fatalf("three changed files at rescope_files 2 need a scoped round, got %+v", v)
	}
	one := state.CodeChange{Changed: []string{"a.go", "b.go"}}
	if v := CheckInterrogateRescope(one, first, at(1), "r-1"); !strings.Contains(v.Block, "2 changed code files (more than 1)") {
		t.Fatalf("two changed files at rescope_files 1 need a scoped round, got %+v", v)
	}
	added := state.CodeChange{Added: []string{"n.go"}}
	if v := CheckInterrogateRescope(added, first, at(5), "r-1"); !strings.Contains(v.Block, "n.go") {
		t.Fatalf("a new code file needs a scoped round whatever rescope_files says, got %+v", v)
	}
}
