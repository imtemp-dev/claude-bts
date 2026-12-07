package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #55: a File Structure `delete` row names a file the change removes.
// Once implementation has deleted it, `bts verify wireframe.md` (or a spec
// that mentions it) must not report the row's own path as a missing file.
// A row of any other action whose file is missing still is one.
func TestVerifyDocument_DeleteRowOfADeletedFileIsNotMissing(t *testing.T) {
	for _, phase := range []string{"implement", "complete"} {
		root := t.TempDir()
		dir := filepath.Join(root, ".bts", "specs", "recipes", "r-055")
		_ = os.MkdirAll(dir, 0755)
		_ = os.WriteFile(filepath.Join(dir, "recipe.json"), []byte(`{"id":"r-055","type":"build","phase":"`+phase+`"}`), 0644)
		_ = os.MkdirAll(filepath.Join(root, "server", "config"), 0755)
		_ = os.WriteFile(filepath.Join(root, "server", "config", "settings.py"), []byte("AUTH = None\n"), 0644)
		_ = os.WriteFile(filepath.Join(dir, "wireframe.md"), []byte("## File Structure\n\n"+
			"| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n"+
			"| `server/config/settings.py` | modify | — | drops the auth import |\n"+
			"| `server/config/auth.py` | delete | — | the dead auth config |\n"+
			"| `server/config/gone.py` | modify | — | a row whose file is missing |\n"), 0644)
		_ = os.WriteFile(filepath.Join(dir, "final.md"), []byte("# Final\n\n`server/config/auth.py` is removed; nothing imports it.\n"), 0644)

		for _, doc := range []string{"wireframe.md", "final.md"} {
			result, err := VerifyDocument(filepath.Join(dir, doc), root, true)
			if err != nil {
				t.Fatal(err)
			}
			var auth, gone []string
			for _, is := range result.Issues {
				if is.Category != "file_ref" {
					continue
				}
				switch is.Claim {
				case "server/config/auth.py":
					auth = append(auth, is.Severity+": "+is.Detail)
				case "server/config/gone.py":
					gone = append(gone, is.Severity+": "+is.Detail)
				}
			}
			if len(auth) != 1 || !strings.HasPrefix(auth[0], SeverityInfo) || !strings.Contains(auth[0], "delete") {
				t.Errorf("%s, phase %s: the deleted file of a delete row is one info naming the row, got %v", doc, phase, auth)
			}
			if doc == "wireframe.md" && (len(gone) != 1 || !strings.HasPrefix(gone[0], SeverityCritical)) {
				t.Errorf("phase %s: a modify row whose file is missing stays critical, got %v", phase, gone)
			}
		}
	}
}
