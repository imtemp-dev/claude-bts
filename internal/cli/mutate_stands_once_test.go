package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Two classes whose guard and the three lines each side of it are the
// same: a patch with three lines of context stands at both.
const (
	classA      = "class A:\n    def check(self, x):\n        if x is None:\n            return False\n        return x > 0\n\n    def size(self):\n        return 1\n"
	classB      = "\n\nclass B:\n    def check(self, x):\n        if x is None:\n            return False\n        return x > 0\n\n    def size(self):\n        return 1\n"
	breakAGuard = "--- a/src/relay.py\n+++ b/src/relay.py\n@@ -2,7 +2,7 @@\n     def check(self, x):\n         if x is None:\n             return False\n" +
		"-        return x > 0\n+        return True\n \n     def size(self):\n         return 1\n"
	// The same break with class A's line in its context.
	breakAGuardU4 = "--- a/src/relay.py\n+++ b/src/relay.py\n@@ -1,8 +1,8 @@\n class A:\n     def check(self, x):\n         if x is None:\n             return False\n" +
		"-        return x > 0\n+        return True\n \n     def size(self):\n         return 1\n"
)

// bts #284: git applies a hunk as written at the place nearest its header
// where its old side stands, so a hunk whose old side stands twice could
// land on the other block once its own changed, and record a kill of a
// guard it never broke.  A patch is applied only where each hunk's old
// side stands once: one that stands twice is refused when it is recorded,
// and on a rerun after a copy of the block was made.
func TestFalsifierMutate_AHunkThatStandsTwiceIsRefused(t *testing.T) {
	root, id := newMutateFixture(t)
	relay := filepath.Join(root, "src", "relay.py")
	write := func(code string) {
		t.Helper()
		if err := os.WriteFile(relay, []byte(code), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mutate := func(patch string) (*state.MutationRun, error) {
		t.Helper()
		return executeFalsifierMutate(root, id, mutateOptions{
			Inv: "INV-001", PatchFile: writePatch(t, root, patch), Expect: inv001TestID, TimeoutSec: 30,
		}, io.Discard)
	}

	// Recorded: refused, nothing recorded, nothing stored.
	write(classA + classB)
	_, err := mutate(breakAGuard)
	if err == nil || !strings.Contains(err.Error(), "the patch could change other code than it was written for: the old side of the hunk at src/relay.py:2 "+
		"(its context and the lines it changes) stands in 2 places, src/relay.py:2, src/relay.py:12, and git takes the one nearest the line its header names, "+
		"which can be other code than the patch was written for (bts #284); bts cannot tell which of them, if any, is that code: "+
		"if one is, write the patch with more lines of context until it stands once (`diff -U6 --label a/src/relay.py --label b/src/relay.py ...`, "+
		"or `git diff -U6 -R ...` for a revert made with git, then -U9), else write a new patch") {
		t.Fatalf("a hunk that stands twice must be refused when recorded: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); ev.Falsifiers["INV-001"].Mutation != nil {
		t.Fatalf("a refused patch must record nothing: %+v", ev.Falsifiers["INV-001"].Mutation)
	}
	if _, err := os.Stat(filepath.Join(state.RecipeDir(root, id), "mutations", "INV-001.patch")); err == nil {
		t.Fatal("a refused patch must not be stored")
	}

	// With one line more of context it stands once and is recorded, its
	// patch stored.  The falsifier still finds class B's guard, so the run
	// survives.
	m, _ := mutate(breakAGuardU4)
	if m == nil || m.Killed() {
		t.Fatalf("a hunk that stands once must be run and recorded: %+v", m)
	}
	if got, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), filepath.FromSlash(m.Patch))); string(got) != breakAGuardU4 {
		t.Fatalf("the patch that stands once must be stored with its run: %q", got)
	}

	// Recorded on code with one class, then a copy of it made: the rerun
	// refuses, and the earlier run is kept.
	write(classA)
	if m, err := mutate(breakAGuard); err != nil || !m.Killed() {
		t.Fatalf("on code with one class the patch stands once and kills the mutant: %+v %v", m, err)
	}
	ev, _ := state.LoadBuildEvidence(root, id)
	kept := *ev.Falsifiers["INV-001"].Mutation
	write(classA + classB)
	_, err = executeMutateRerun(root, id, "", 30, io.Discard)
	var nr *notRerunError
	if !errors.As(err, &nr) || !strings.Contains(nr.reasons["INV-001"], "stands in 2 places, src/relay.py:2, src/relay.py:12") {
		t.Fatalf("a rerun after the block was copied must be refused: %v", err)
	}
	if ev, _ := state.LoadBuildEvidence(root, id); !reflect.DeepEqual(*ev.Falsifiers["INV-001"].Mutation, kept) {
		t.Errorf("a refused rerun replaced the earlier run: %+v", ev.Falsifiers["INV-001"].Mutation)
	}
	if got, _ := os.ReadFile(relay); string(got) != classA+classB {
		t.Errorf("the project's code changed: %q", got)
	}
}

// Every place a hunk's old side stands counts, also one git may not use
// today: a hunk at a file's start or end lands on a twin once the block
// before or after it is gone.  A hunk git would refuse now, a patch it
// cannot read and a file that is a link are left to git apply.  The
// advice quotes a path the shell would split, and the file counted is
// the one git patches.
func TestApplyMutation_EveryPlaceAHunkStandsCounts(t *testing.T) {
	const fpy = "--- a/f.py\n+++ b/f.py\n"
	for _, c := range []struct {
		name  string
		files map[string]string // f.py when one string
		patch string
		want  string // f.py after the patch, when it applies
		err   string // in the refusal, when it does not
		never string // never in the refusal
	}{
		{"at the start, a twin below",
			map[string]string{"f.py": "a\nb\nc\na\nb\nc\n"}, fpy + "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n", "", "stands in 2 places, f.py:1, f.py:4", ""},
		{"at the end, a twin above",
			map[string]string{"f.py": "a\nb\na\nb\n"}, fpy + "@@ -3,2 +3,2 @@\n a\n-b\n+B\n", "", "stands in 2 places, f.py:1, f.py:3", ""},
		{"in the middle, a twin",
			map[string]string{"f.py": "x\na\nb\nc\ny\na\nb\nc\nz\n"}, fpy + "@@ -2,3 +2,3 @@\n a\n-b\n+B\n c\n", "", "stands in 2 places, f.py:2, f.py:6", ""},
		{"stands once",
			map[string]string{"f.py": "x\na\nb\nc\ny\n"}, fpy + "@@ -2,3 +2,3 @@\n a\n-b\n+B\n c\n", "x\na\nB\nc\ny\n", "", ""},
		{"a second hunk that stands twice",
			map[string]string{"f.py": "q\nr\ns\nx\na\nb\nc\ny\na\nb\nc\nz\n"}, fpy + "@@ -1,3 +1,3 @@\n q\n-r\n+R\n s\n@@ -5,3 +5,3 @@\n a\n-b\n+B\n c\n", "", "the hunk at f.py:5", ""},
		{"twice, where git would refuse it now",
			map[string]string{"f.py": "x\na\nb\ny\na\nb\nz\n"}, fpy + "@@ -5,2 +5,2 @@\n a\n-b\n+B\n", "", "has no line after its change", "stands in"},
		{"a patch git cannot read",
			map[string]string{"f.py": "a\nb\nc\na\nb\nc\n"}, fpy + "@@ -1,5 +1,5 @@\n a\n-b\n+B\n c\n", "", "git apply could not read the patch", "stands in"},
		{"a file that is a link",
			map[string]string{"t.py": "x\na\nb\nc\ny\na\nb\nc\nz\n", "f.py": "->t.py"}, fpy + "@@ -2,3 +2,3 @@\n a\n-b\n+B\n c\n", "", "f.py is not a regular file", "stands in"},
		{"a path the shell would split",
			map[string]string{"my f.py": "x\na\nb\nc\ny\na\nb\nc\nz\n"}, "--- a/my f.py\n+++ b/my f.py\n@@ -2,3 +2,3 @@\n a\n-b\n+B\n c\n", "",
			"(`diff -U6 --label 'a/my f.py' --label 'b/my f.py' ...`, or", ""},
		{"the file git patches, not the --- one",
			map[string]string{"f.py.orig": "x\na\nb\nc\ny\n", "f.py": "x\na\nb\nc\ny\na\nb\nc\nz\n"},
			"--- a/f.py.orig\n+++ b/f.py\n@@ -2,3 +2,3 @@\n a\n-b\n+B\n c\n", "", "stands in 2 places, f.py:2, f.py:6", "f.py.orig"},
	} {
		dir := t.TempDir()
		for name, s := range c.files {
			var err error
			if target, ok := strings.CutPrefix(s, "->"); ok {
				err = os.Symlink(target, filepath.Join(dir, name))
			} else {
				err = os.WriteFile(filepath.Join(dir, name), []byte(s), 0644)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		err := applyMutation(dir, []byte(c.patch))
		got, _ := os.ReadFile(filepath.Join(dir, "f.py"))
		switch {
		case c.err == "" && (err != nil || string(got) != c.want):
			t.Errorf("%s: want it applied, got %q, %v", c.name, got, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err) || (c.never != "" && strings.Contains(err.Error(), c.never))):
			t.Errorf("%s: want it refused naming %q, never %q, got %v", c.name, c.err, c.never, err)
		}
		for name, s := range c.files {
			if b, _ := os.ReadFile(filepath.Join(dir, name)); c.err != "" && !strings.HasPrefix(s, "->") && string(b) != s {
				t.Errorf("%s: a refused patch changed %s: %q", c.name, name, b)
			}
		}
	}
}

// An interrogate pin's revert goes through the same apply as a mutation:
// a revert whose hunk stands twice is refused, and the finding is left as
// it was, with no pin and no stored revert.
func TestInterrogatePin_ARevertThatStandsTwiceIsRefused(t *testing.T) {
	root, id, run := newInterrogateFixture(t)
	a1, a2 := run.Adversaries[0], run.Adversaries[1]
	_ = os.MkdirAll(filepath.Join(a1.Copy, "repro"), 0755)
	_ = os.WriteFile(filepath.Join(a1.Copy, "repro", "shape.sh"), []byte(shapeRepro), 0755)
	writeReport(t, root, id, a1, []map[string]any{
		{"title": "allow(0) is true", "command": "sh repro/shape.sh", "repro_files": []string{"repro/shape.sh"}},
	})
	writeReport(t, root, id, a2, []map[string]any{})
	if _, err := executeInterrogateVerify(root, id, 30, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The fix, then another function with the same guard and comment.
	const note = "# refused by returning False\n"
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode+note+"def other(x):\n    return x > 0\n"+note), 0644)
	revert := "--- a/src/relay.py\n+++ b/src/relay.py\n@@ -2,2 +2,2 @@\n-    return x > 0\n+    return x >= 0\n " + note
	_, err := executeInterrogatePin(root, id, pinOptions{Finding: "F-001", Command: pinTest, RevertFile: writePatch(t, root, revert), Expect: pinTestID, TimeoutSec: 30}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the patch could change other code than it was written for: the old side of the hunk at src/relay.py:2 "+
		"(its context and the lines it changes) stands in 2 places, src/relay.py:2, src/relay.py:5") {
		t.Fatalf("a revert that stands twice must be refused: %v", err)
	}
	if r, _ := state.LoadInterrogateRun(root, id); r.Findings[0].Pin != nil || r.Findings[0].Status == state.InterrogateFixed {
		t.Fatalf("a refused pin must change nothing: %+v", r.Findings[0])
	}
	if _, err := os.Stat(filepath.Join(state.RecipeDir(root, id), "interrogate", "pins", "F-001.patch")); err == nil {
		t.Fatal("a refused pin must store no patch")
	}
}

func TestGitPath(t *testing.T) {
	for _, c := range []struct{ old, young, want string }{
		{"f.py.orig", "f.py", "f.py"},
		{"f.py", "f.py.orig", "f.py"},
		{"src/f.py", "f.py", "f.py"},
		{"f.py", "src/f.py", "src/f.py"},
		{"", "new.py", "new.py"},
		{"gone.py", "", "gone.py"},
		{"f.py", "f.py", "f.py"},
	} {
		if got := gitPath(c.old, c.young); got != c.want {
			t.Errorf("gitPath(%q, %q) = %q, want %q", c.old, c.young, got, c.want)
		}
	}
}
