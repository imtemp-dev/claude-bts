package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// RecheckStale judges a recheck on another fingerprint by the files it
// recorded, read under root; with no files, or no root to read them
// under, the fingerprint rule holds (bts #162).
func TestRecheckStale(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	h, err := state.FileHashAt(root, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	run := &state.InterrogateRun{CodeFiles: map[string]map[string]string{"old": {"a.go": h, "gone.go": "absent"}}}
	rc := &state.CommandRun{CodeHash: "old"}
	for _, c := range []struct {
		name, root, now string
		rc              *state.CommandRun
		run             *state.InterrogateRun
		stale           bool
		files           []string
	}{
		{"no fingerprint now", root, "", rc, run, false, nil},
		{"no recheck", root, "new", nil, run, true, nil},
		{"the same fingerprint", root, "old", rc, run, false, nil},
		{"another fingerprint, its files unchanged", root, "new", rc, run, false, nil},
		{"another fingerprint, no files recorded", root, "new", rc, &state.InterrogateRun{}, true, nil},
		{"another fingerprint, no root to read under", "", "new", rc, run, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			stale, files := RecheckStale(c.root, c.run, c.rc, c.now)
			if stale != c.stale || !reflect.DeepEqual(files, c.files) {
				t.Errorf("RecheckStale = %v %v, want %v %v", stale, files, c.stale, c.files)
			}
		})
	}

	_ = os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // edited\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "gone.go"), []byte("package a\n"), 0644)
	if stale, files := RecheckStale(root, run, rc, "new"); !stale || !reflect.DeepEqual(files, []string{"a.go", "gone.go"}) {
		t.Errorf("an edited file and one created since are both changed, sorted: %v %v", stale, files)
	}
}
