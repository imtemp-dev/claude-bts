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

// bts #22, then #268: a stored mutation stops applying after an edit near
// it, a comment included, though the guard line is the same.  For a while
// a rerun placed it with less context (git apply -C1, then -C0), wherever
// git first matched, and with the guard rewritten and the same line in
// another function it broke that function and recorded a kill of a guard
// it never broke.  A stored patch now applies only as written; one that
// does not is refused, the earlier run is kept, and the refusal says where
// text equal to the lines it changes is now, beside the line the patch was
// written for, or that none is left.
func TestMutateRerun_AStoredPatchAppliesOnlyAsWritten(t *testing.T) {
	root, id := newMutateFixture(t)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, breakGuardPatch), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	relay := filepath.Join(root, "src", "relay.py")
	write := func(code string) {
		t.Helper()
		if err := os.WriteFile(relay, []byte(code), 0644); err != nil {
			t.Fatal(err)
		}
	}
	record := func() state.MutationRun {
		t.Helper()
		ev, err := state.LoadBuildEvidence(root, id)
		if err != nil || ev.Falsifiers["INV-001"] == nil || ev.Falsifiers["INV-001"].Mutation == nil {
			t.Fatalf("no mutation recorded for INV-001: %v", err)
		}
		return *ev.Falsifiers["INV-001"].Mutation
	}

	results, err := executeMutateRerun(root, id, "", 30, io.Discard)
	if err != nil || results["INV-001"] == nil || !results["INV-001"].Killed() || results["INV-001"].AppliedWith != "" {
		t.Fatalf("on the code it was written for the patch applies as is and kills the mutant: %+v %v", results["INV-001"], err)
	}
	kept := record()

	for _, c := range []struct{ name, code, why string }{
		// A comment three lines below the guard: outside one line of
		// context, where -C1 once placed it.
		{"a comment below", strings.Replace(guardedCode, "def helper():", "# helpers below\ndef helper():", 1),
			"text equal to the lines the hunk at src/relay.py:3 changes is at src/relay.py:6 (the patch was written for line 6), " +
				"but the lines around it are not what the patch has, and bts cannot tell whether it is the code the patch was written for"},
		// The comment right above the guard reworded, where -C0 once
		// placed it by the guard alone.
		{"the comment above reworded", strings.Replace(guardedCode, "# the guard", "# the guard: only positive x", 1),
			"is at src/relay.py:6 (the patch was written for line 6), but"},
		// bts #268: the guard rewritten, and the same line in another
		// function, where -C0 once placed it.  The refusal names the
		// twin's line beside the guard's, and never as the same lines.
		{"the guard rewritten beside a twin", strings.Replace(guardedCode, "    return x > 0\n", "    return x > 0 and x != 3\n", 1) +
			"\n\ndef other(x):\n    return x > 0\n", "is at src/relay.py:14 (the patch was written for line 6), but"},
		// The guard itself changed and stands nowhere else.
		{"the guard changed", strings.Replace(guardedCode, "return x > 0", "return x > 0 and x < 10", 1),
			"the lines the patch changes at src/relay.py:6 are gone: src/relay.py has no text equal to them"},
	} {
		write(c.code)
		_, err := executeMutateRerun(root, id, "", 30, io.Discard)
		var nr *notRerunError
		if !errors.As(err, &nr) || !strings.Contains(nr.reasons["INV-001"], c.why) {
			t.Errorf("%s: the rerun must refuse the patch, saying %q: %v", c.name, c.why, err)
			continue
		}
		if !strings.Contains(nr.reasons["INV-001"], "does not apply to the current code") {
			t.Errorf("%s: the refusal does not say the patch does not apply: %s", c.name, nr.reasons["INV-001"])
		}
		if !strings.Contains(err.Error(), "A patch applies only as written, and only where it stands once (bts #268, #284): where a reason names places that hold a patch's lines, "+
			"check that the one you aim at is still the invariant's guard before breaking it there") {
			t.Errorf("%s: the rerun's error does not say to check the place it names: %v", c.name, err)
		}
		if got, _ := os.ReadFile(relay); string(got) != c.code {
			t.Errorf("%s: the project's code changed", c.name)
		}
		if got := record(); !reflect.DeepEqual(got, kept) {
			t.Errorf("%s: a refused rerun replaced the earlier run: %+v, was %+v", c.name, got, kept)
		}
	}

	// A first run whose patch is refused keeps the earlier run's stored
	// patch, which a rerun still applies.
	write(guardedCode)
	stale := strings.Replace(breakGuardPatch, "# the guard", "# a guard written elsewhere", 1)
	if _, err := executeFalsifierMutate(root, id, mutateOptions{
		Inv: "INV-001", PatchFile: writePatch(t, root, stale), Expect: inv001TestID, TimeoutSec: 30,
	}, io.Discard); err == nil || !strings.Contains(err.Error(), "does not apply to the current code") {
		t.Fatalf("a patch written against other code is refused: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(state.RecipeDir(root, id), filepath.FromSlash(kept.Patch))); string(got) != breakGuardPatch {
		t.Errorf("a refused first run replaced the stored patch: %q", got)
	}
	if got := record(); !reflect.DeepEqual(got, kept) {
		t.Errorf("a refused first run replaced the earlier run: %+v", got)
	}
	if results, err := executeMutateRerun(root, id, "", 30, io.Discard); err != nil || !results["INV-001"].Killed() {
		t.Errorf("the stored patch still applies after a refused first run: %v", err)
	}
}

// Why a patch does not apply as written, hunk by hunk, from the patch and
// the files it names in the copy (bts #268).
func TestWhyStale(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"relay.py": "a\nb\r\nc\nb\r\nd\n",
		"util.py":  "u\nv\n",
		"many.py":  strings.Repeat("}\n", 7),
		"empty.py": "",
		"twin.py": "def other(x):\n    if x is None:\n        return False\n    return x > 0\n\n\n" +
			"def allow(x):\n    if x is None:\n        return False\n    return x > 0 and x != 3\n",
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, s := range files {
		if err := os.WriteFile(filepath.Join(dir, "src", name), []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("relay.py", filepath.Join(dir, "src", "link.py")); err != nil {
		t.Fatal(err)
	}
	const head = "--- a/src/relay.py\n+++ b/src/relay.py\n"
	const unread = "bts could not read the patch hunk by hunk"
	for _, c := range []struct{ name, patch, want, never string }{
		{"at two places, a carriage return aside",
			head + "@@ -1,3 +1,3 @@\n x\n-b\n+B\n y\n",
			"text equal to the lines the hunk at src/relay.py:1 changes is at src/relay.py:2, src/relay.py:4 (the patch was written for line 2), but", ""},
		{"two changed lines with other context between them stand each",
			head + "@@ -1,5 +1,5 @@\n a\n-b\n+B\n Q\n-b\n+B\n d\n",
			"(the patch was written for line 2); src/relay.py:2, src/relay.py:4 (the patch was written for line 4), but", "gone"},
		{"an added line before the removed one",
			head + "@@ -1,3 +1,4 @@\n x\n+n\n c\n-b\n+B\n",
			"is at src/relay.py:2, src/relay.py:4 (the patch was written for line 3)", ""},
		{"gone",
			head + "@@ -1,3 +1,3 @@\n a\n-q\n+Q\n c\n",
			"the lines the patch changes at src/relay.py:2 are gone: src/relay.py has no text equal to them", ""},
		{"no blank line after the last",
			head + "@@ -5,2 +5,1 @@\n-d\n-\n+D\n",
			"the lines the patch changes at src/relay.py:5 are gone", ""},
		{"a file the project does not have",
			"--- a/src/gone.py\n+++ b/src/gone.py\n@@ -1 +1 @@\n-a\n+b\n",
			"src/gone.py is not in the project", ""},
		{"an old label that is not the file git patches",
			"--- a/src/relay.py.orig\n+++ b/src/relay.py\n@@ -1,3 +1,3 @@\n x\n-c\n+C\n y\n",
			"is at src/relay.py:3 (the patch was written for line 2)", ".orig"},
		{"a symbolic link",
			"--- a/src/link.py\n+++ b/src/link.py\n@@ -1,3 +1,3 @@\n x\n-c\n+C\n y\n",
			"src/link.py is not a regular file in the project", ""},
		{"a hunk that only adds",
			head + "@@ -1,2 +1,3 @@\n z\n+new\n y\n",
			"the hunk at src/relay.py:1 only adds lines, and the lines it adds them between are not in src/relay.py as the patch has them", ""},
		{"a new file the project does not have",
			"--- /dev/null\n+++ b/src/new.py\n@@ -0,0 +1 @@\n+a\n",
			"bts finds each hunk's lines where git looks for them", ""},
		{"a hunk with no lines of the file, on a file that has lines",
			"--- a/src/util.py\n+++ b/src/util.py\n@@ -0,0 +1 @@\n+top\n",
			"the hunk at src/util.py:0 has no lines of the file to find it by, and git applies such a hunk only to an empty file", "src/util.py:1"},
		{"a file deleted, with a line more now",
			"--- a/src/util.py\n+++ /dev/null\n@@ -1 +0,0 @@\n-u\n",
			"the hunk at src/util.py:1 starts at the file's first line and has no line after its change", "-U0"},
		{"a new file the project has",
			"--- /dev/null\n+++ b/src/util.py\n@@ -0,0 +1 @@\n+a\n",
			"the patch creates src/util.py, which the project has already", ""},
		{"a new file beside a stale one",
			"--- /dev/null\n+++ b/src/new.py\n@@ -0,0 +1 @@\n+a\n" + head + "@@ -1,3 +1,3 @@\n a\n-q\n+Q\n c\n",
			"the lines the patch changes at src/relay.py:2 are gone", "new.py"},
		{"a hunk that applies, in another file",
			"--- a/src/util.py\n+++ b/src/util.py\n@@ -1,2 +1,3 @@\n u\n+w\n v\n" + head + "@@ -1,3 +1,3 @@\n a\n-q\n+Q\n c\n",
			"the lines the patch changes at src/relay.py:2 are gone", "util.py"},
		{"two hunks refused, each told",
			head + "@@ -1,3 +1,3 @@\n a\n-q\n+Q\n c\n@@ -5 +5 @@\n-zz\n+ZZ\n",
			"the lines the patch changes at src/relay.py:2 are gone: src/relay.py has no text equal to them, so the patch no longer says what to change; " +
				"write a new patch against the current code; the lines the patch changes at src/relay.py:5 are gone", ""},
		{"a hunk that applies, in the same file",
			head + "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n@@ -5 +5 @@\n-zz\n+ZZ\n",
			"the lines the patch changes at src/relay.py:5 are gone", "hunk at src/relay.py:1"},
		{"a hunk at the first line, with a line above it now",
			head + "@@ -1,3 +1,3 @@\n b\n-c\n+C\n b\n",
			"the hunk at src/relay.py:1 starts at the file's first line, and git applies such a hunk only at the start of the file; " +
				"text equal to its lines is at src/relay.py:2 (the patch was written for line 1), and bts cannot tell whether it is the code the patch was written for: " +
				"if it is, write the patch again against the current code, else write a new patch", ""},
		{"a hunk with no line after its change, with a line after it now",
			head + "@@ -2,2 +2,2 @@\n c\n-b\n+B\n",
			"the hunk at src/relay.py:2 has no line after its change, and git applies such a hunk only at the end of the file; text equal to its lines is at src/relay.py:3 (the patch was written for line 2)", ""},
		// bts #268 at an anchor: the guard at the end of the file rewritten,
		// and its whole old side standing in another function.
		{"an anchored hunk whose block was rewritten beside a twin",
			"--- a/src/twin.py\n+++ b/src/twin.py\n@@ -8,3 +8,3 @@\n     if x is None:\n         return False\n-    return x > 0\n+    return True\n",
			"the hunk at src/twin.py:8 has no line after its change, and git applies such a hunk only at the end of the file; " +
				"text equal to its lines is at src/twin.py:2 (the patch was written for line 8), and bts cannot tell whether it is the code the patch was written for", "its lines are"},
		{"a hunk at the first line with no line after its change",
			head + "@@ -1,2 +1,2 @@\n a\n-b\n+B\n",
			"starts at the file's first line and has no line after its change, and git applies such a hunk only to a file that is just its lines", ""},
		{"a hunk that ends with a removed line",
			head + "@@ -2,2 +2,1 @@\n b\n-c\n",
			"the hunk at src/relay.py:2 has no line after its change", ""},
		{"an empty file",
			"--- a/src/empty.py\n+++ b/src/empty.py\n@@ -1 +1 @@\n-\n+x\n",
			"the lines the patch changes at src/empty.py:1 are gone", ""},
		{"a diff made with -U0",
			head + "@@ -3 +3 @@\n-c\n+C\n",
			"has no line after its change, and git applies such a hunk only at the end of the file (it has no context lines: a diff made with -U0)", ""},
		{"a diff made with -U0 after a file it deletes",
			"--- a/src/util.py\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-u\n-v\n" + head + "@@ -3 +3 @@\n-c\n+C\n",
			"the hunk at src/relay.py:3 has no line after its change, and git applies such a hunk only at the end of the file (it has no context lines: a diff made with -U0)", "util.py"},
		{"a common line, its places capped",
			"--- a/src/many.py\n+++ b/src/many.py\n@@ -1,3 +1,3 @@\n x\n-}\n+]\n y\n",
			"is at src/many.py:1, src/many.py:2, src/many.py:3, src/many.py:4, src/many.py:5, and 2 more (the patch was written for line 2)", "many.py:6"},
		{"every hunk's lines where git looks",
			head + "@@ -2,3 +2,3 @@\n b\n-c\n+C\n b\n",
			"bts finds each hunk's lines where git looks for them, read one hunk at a time, so it cannot say what git refused: " +
				"two hunks that claim the same lines, a line ending, or the newline at the end of a file", ""},
		{"two hunks that claim the same lines",
			head + "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n@@ -2,3 +2,3 @@\n b\n-c\n+C\n b\n",
			"two hunks that claim the same lines", "white space"},
		{"a carriage return in the patch",
			head + "@@ -1,3 +1,3 @@\n x\r\n-c\r\n+C\r\n y\r\n",
			"is at src/relay.py:3 (the patch was written for line 2)", ""},
		{"a blank context line with its space stripped",
			head + "@@ -1,3 +1,3 @@\n\n-c\n+C\n y\n",
			"is at src/relay.py:3 (the patch was written for line 2)", ""},
		{"no newline at the end of the file",
			head + "@@ -4,2 +4,2 @@\n x\n-d\n\\ No newline at end of file\n+D\n\\ No newline at end of file\n",
			"is at src/relay.py:5 (the patch was written for line 5)", ""},
		{"a diff -u header with a time",
			"--- a/src/relay.py\t2026-12-01 10:00:00\n+++ b/src/relay.py\t2026-12-02 10:00:00\n@@ -1,3 +1,3 @@\n x\n-c\n+C\n y\n",
			"is at src/relay.py:3 (the patch was written for line 2)", ""},
		{"the labels swapped, as git diff -R writes them",
			"--- b/src/relay.py\n+++ a/src/relay.py\n@@ -1,3 +1,3 @@\n x\n-c\n+C\n y\n",
			"is at src/relay.py:3 (the patch was written for line 2)", ""},
		{"a path out of the project", "--- a/../outside.py\n+++ b/../outside.py\n@@ -1 +1 @@\n-a\n+b\n", unread, ""},
		{"a path with no a/ or b/", "--- src/relay.py\n+++ src/relay.py\n@@ -1,3 +1,3 @@\n x\n-c\n+C\n y\n", unread, ""},
		{"a hunk before any file", "@@ -1 +1 @@\n-a\n+b\n", unread, ""},
		{"a hunk shorter than its header", head + "@@ -1,5 +1,5 @@\n a\n-b\n+B\n", unread, ""},
		{"a second hunk shorter than its header", head + "@@ -1,2 +1,2 @@\n a\n-b\n+B\n@@ -5,3 +5,3 @@\n-d\n+D\n", unread, ""},
		{"a line no hunk can have", head + "@@ -1,3 +1,3 @@\n a\n-b\n?\n+B\n c\n", unread, ""},
	} {
		got := whyStale(dir, []byte(c.patch))
		if !strings.Contains(got, c.want) || (c.never != "" && strings.Contains(got, c.never)) {
			t.Errorf("%s:\n got %q\nwant %q, never %q", c.name, got, c.want, c.never)
		}
	}
}

// A user's apply.ignoreWhitespace would let git match the patch's lines
// with other spacing; a patch applies only as written.
func TestApplyMutation_IgnoresTheUsersWhitespaceSetting(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "apply.ignoreWhitespace")
	t.Setenv("GIT_CONFIG_VALUE_0", "change")
	dir := t.TempDir()
	code := "a\nb = 1\nc  d\n"
	if err := os.WriteFile(filepath.Join(dir, "f.py"), []byte(code), 0644); err != nil {
		t.Fatal(err)
	}
	err := applyMutation(dir, []byte("--- a/f.py\n+++ b/f.py\n@@ -1,3 +1,3 @@\n a\n-b = 1\n+b = 2\n c d\n"))
	if err == nil || !strings.Contains(err.Error(), "is at f.py:2 (the patch was written for line 2)") {
		t.Errorf("a patch whose context differs only in spacing must be refused: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "f.py")); string(got) != code {
		t.Errorf("the refused patch changed the file: %q", got)
	}
}

// A filter in the user's attributes file would rewrite the file before git
// matches the patch's lines; a patch applies to the lines as they are.
func TestApplyMutation_IgnoresTheUsersAttributesFile(t *testing.T) {
	attrs := filepath.Join(t.TempDir(), "attributes")
	if err := os.WriteFile(attrs, []byte("* filter=up\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "core.attributesFile")
	t.Setenv("GIT_CONFIG_VALUE_0", attrs)
	t.Setenv("GIT_CONFIG_KEY_1", "filter.up.clean")
	t.Setenv("GIT_CONFIG_VALUE_1", "tr a-z A-Z")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.py"), []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := applyMutation(dir, []byte("--- a/f.py\n+++ b/f.py\n@@ -1,3 +1,3 @@\n a\n-b\n+x\n c\n")); err != nil {
		t.Fatalf("a patch written for the file applies whatever the user's attributes say: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "f.py")); string(got) != "a\nx\nc\n" {
		t.Errorf("the patch was not applied as written: %q", got)
	}
}

// git exits 128 on a patch it cannot read, and staleness says nothing of
// that; nor of a git that did not run.
func TestApplyMutation_AnUnreadablePatchIsNotStale(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.py"), []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// One line more in the header than the hunk has, on the code it was
	// written for.
	err := applyMutation(dir, []byte("--- a/f.py\n+++ b/f.py\n@@ -1,4 +1,4 @@\n a\n-b\n+B\n c\n"))
	if err == nil || !strings.Contains(err.Error(), "git apply could not read the patch or write its files (exit 128") || strings.Contains(err.Error(), "does not apply") {
		t.Errorf("a malformed patch must be told as unreadable, not stale: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	err = applyMutation(dir, []byte("--- a/f.py\n+++ b/f.py\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"))
	if err == nil || !strings.Contains(err.Error(), "git apply did not run") {
		t.Errorf("a git that did not run must say so: %v", err)
	}
}
