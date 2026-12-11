package hook

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// The stop hook matches a tagged completion marker anywhere in the last
// message, outside code.  So bts must never print one: a session that
// pastes a status, doctor or finish line back would emit a marker it did
// not mean (issue #204).  Every string literal in the Go source that
// carries a tag, alone or joined with others by +, is in markers.go, the
// matcher's own file, and no other file of package hook reads its tags:
// only Finish sends one (markerTag), as the message that completes the
// stage.  Output names a marker without its tags (engine.MarkerLabel).
// Comments may quote them.
func TestTaggedMarkersOnlyInTheMatcher(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "go.mod")); err != nil {
		t.Fatalf("the guard walks the module from %s, which holds no go.mod: %v", repo, err)
	}
	hookDir := filepath.Join(repo, "internal", "hook")
	matcher := filepath.Join(hookDir, "markers.go")
	// The matcher's names, and the files of package hook that may use each.
	tagNames := map[string][]string{
		"tagDone":           {matcher},
		"tagImplementDone":  {matcher},
		"tagFixDone":        {matcher},
		"completionMarkers": {matcher},
		"markerTag":         {matcher, filepath.Join(hookDir, "finish.go")},
	}
	found := map[string]bool{}
	sawMatcher := false
	for _, top := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(repo, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if path == matcher {
				sawMatcher = true
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			at := func(n ast.Node, what string) {
				found[rel+":"+strconv.Itoa(fset.Position(n.Pos()).Line)+" "+what] = true
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind == token.STRING && strings.Contains(literalText(n), "bts>") {
						at(n, "a tagged literal")
					}
				case *ast.BinaryExpr:
					if n.Op == token.ADD && strings.Contains(literalText(n), "<bts>") {
						at(n, "literals joined into a tag")
					}
				case *ast.Ident:
					if may, ok := tagNames[n.Name]; ok && filepath.Dir(path) == hookDir && !slices.Contains(may, path) {
						at(n, "reads "+n.Name)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !sawMatcher {
		t.Fatalf("the walk never reached %s, so it checked nothing", matcher)
	}
	if len(found) > 0 {
		var lines []string
		for l := range found {
			lines = append(lines, l)
		}
		slices.Sort(lines)
		t.Errorf("a tagged marker outside internal/hook/markers.go; name the marker with engine.MarkerLabel or as \"the DONE marker\":\n  %s",
			strings.Join(lines, "\n  "))
	}
}

// literalText is the text the string literals of e make, each operand
// that is not one standing as "\x00": "<bts"+">DONE</bts"+">" is a tag
// as "<bts>DONE</bts>" is, and "<bts>"+x is not one.
func literalText(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if s, err := strconv.Unquote(e.Value); err == nil {
				return s
			}
			return e.Value
		}
	case *ast.ParenExpr:
		return literalText(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return literalText(e.X) + literalText(e.Y)
		}
	}
	return "\x00"
}

// A message that carries two markers completes the one the stop hook
// decides on, and every reader of a marker in a message agrees on which.
func TestFirstCompletionMarkerIsTheOneDecided(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{markerTag(engine.MarkerDone) + " " + markerTag(engine.MarkerFixDone), engine.MarkerFixDone},
		{markerTag(engine.MarkerDone) + "\n" + markerTag(engine.MarkerImplementDone), engine.MarkerImplementDone},
		{markerTag(engine.MarkerImplementDone) + " " + markerTag(engine.MarkerFixDone), engine.MarkerFixDone},
	} {
		if got := firstCompletionMarker(c.text); got != c.want {
			t.Errorf("%q completes %q, want %q", c.text, got, c.want)
		}
	}
}

// The lines bts prints name a marker bare, so the stop hook must match
// only the tagged form: pasted back as a session's last message, a status,
// doctor or finish line reaches no completion gate, where the tag does.
func TestStop_APrintedLineReachesNoCompletionGate(t *testing.T) {
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T) (string, string)
		marker string
	}{
		{"DONE", setupStopRoot, engine.MarkerDone},
		{"IMPLEMENT DONE", setupImplementRoot, engine.MarkerImplementDone},
		{"FIX DONE", func(t *testing.T) (string, string) {
			root, id := setupStopRoot(t)
			r, _ := state.LoadRecipeState(root, id)
			r.Type = "fix"
			_ = state.SaveRecipeState(root, r)
			return root, id
		}, engine.MarkerFixDone},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Each message ends a turn on a fresh fixture: what it decides,
			// and the phase it leaves.
			stop := func(msg string) string {
				root, id := c.setup(t)
				out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: msg})
				if err != nil {
					t.Fatal(err)
				}
				r, _ := state.LoadRecipeState(root, id)
				return out.Decision + "|" + out.Reason + "|" + r.Phase
			}
			none := stop("Done for now.")
			if stop(markerTag(c.marker)) == none {
				t.Fatalf("the tagged marker must reach its gate on this fixture; it decided as no marker: %s", none)
			}
			for _, line := range []string{
				"[bts] " + engine.MarkerLabel(c.marker) + " passed for r-001-test: phase verify → finalize",
				"Passed under:\n  verification_not_passed: " + engine.PassedOverride{Marker: c.marker, Recorded: true}.How(),
				engine.MarkerLabel(c.marker),
			} {
				if got := stop(line); got != none {
					t.Errorf("%q did not end the turn as a message with no marker:\n got  %s\n want %s", line, got, none)
				}
			}
		})
	}
}

// What bts prints about a marker, pasted back as a session's last
// message, completes nothing; the tag it names still does.
func TestPrintedMarkerNamesCompleteNothing(t *testing.T) {
	for _, m := range []string{engine.MarkerDone, engine.MarkerBuildDone, engine.MarkerImplementDone, engine.MarkerFixDone} {
		printed := []string{
			engine.MarkerLabel(m),
			engine.PassedOverride{Marker: m, Recorded: true}.How(),
			engine.PassedOverride{Marker: m, Forced: true}.How(),
			engine.PassedOverride{Marker: m}.How(),
			unresolvedRecipeReason(m, nil, []state.UnreadableRecipe{{Path: "x/recipe.json"}}),
		}
		for _, p := range printed {
			if got := firstCompletionMarker(p); got != "" || strings.Contains(p, "bts>") {
				t.Errorf("%s: %q reads as the %q marker", m, p, got)
			}
		}
		if got := firstCompletionMarker(markerTag(m)); got != strings.TrimSuffix(m, " build") {
			t.Errorf("%s: its tag %q reads as %q", m, markerTag(m), got)
		}
	}
}
