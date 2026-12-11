package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// whyStale says why git refused, with exit 1, to apply a patch as written,
// hunk by hunk, from what it checks in dir.  A hunk whose old side (its
// context and removed lines) stands where git looks for it is not blamed.
// One whose old side stands only elsewhere is refused for the place git
// must find it: a hunk that starts at a file's first line is looked for
// only at the start, one with no line after its change only at the end.
// For the rest it says where text equal to the lines the hunk changes is
// now, beside the line the patch was written for, or that none is left.
// Text equal to a hunk's lines may be other code (bts #268), so it never
// calls it the same lines.  The patch is a mutation or an interrogate
// pin's revert, so the words name neither.
func whyStale(dir string, patch []byte) string {
	hunks, ok := readHunks(patch)
	if !ok {
		return "bts could not read the patch hunk by hunk to say which one git refused; write the patch again against the current code"
	}
	var why []string
	for _, h := range hunks {
		if r := h.whyRefused(dir); r != "" {
			why = append(why, r)
		}
	}
	if len(why) == 0 {
		return "bts finds each hunk's lines where git looks for them, read one hunk at a time, so it cannot say what git refused: " +
			"two hunks that claim the same lines, a line ending, or the newline at the end of a file; write the patch again against the current code"
	}
	return strings.Join(why, "; ")
}

// patchHunk is one hunk of a unified diff, read by the counts in its
// header.
type patchHunk struct {
	file     string   // the path git patches (gitPath)
	created  bool     // the old side is /dev/null
	deletes  bool     // the new side is /dev/null
	start    int      // the old side's first line, as the header has it
	old      []string // the old side, each line without a carriage return at its end
	removed  []bool   // which lines of old the hunk removes
	context  int      // how many context lines it has
	trailing bool     // a context line follows its last change
}

const writeAgain = "write the patch again against the current code"

// stat finds the file h changes in dir, not following a symbolic link.
func (h patchHunk) stat(dir string) (string, os.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(h.file)))
	return h.file, info, err
}

// gitPath is the file git apply patches for a diff whose "---" and "+++"
// lines name old and young: the "+++" path, unless the "---" path is the
// start of it (as f.py is of f.py.orig), as git's find_name_common takes
// it; the one that is not /dev/null for a new or a deleted file.
func gitPath(old, young string) string {
	switch {
	case old == "":
		return young
	case young == "":
		return old
	case len(old) < len(young) && strings.HasPrefix(young, old):
		return old
	}
	return young
}

// fits reports whether h's old side, standing at line p of lines, is where
// git may put it: at the start of the file for a hunk whose old side
// starts at line 0 or 1, at its end for one with no line after its change.
func (h patchHunk) fits(lines []string, p int) bool {
	return (h.start > 1 || p == 1) && (h.trailing || p-1+len(h.old) == len(lines))
}

// standsTwice is "" unless a hunk of patch, which git would apply now, has
// an old side that stands in more than one place in dir.  git takes the
// place nearest the line the hunk's header names, which can be other code
// than the patch was written for: once that block changed, or went, the
// other place is the one left, and the run breaks other code than the
// patch says (bts #284).  Every place counts, also one git may not use
// today: a hunk anchored at the end of a file lands on a twin once the
// block after it is gone.  More context tells the places apart.  A patch
// it cannot read, a new file, a file not in dir and one git would refuse
// now are left to git apply.
func standsTwice(dir string, patch []byte) string {
	hunks, ok := readHunks(patch)
	if !ok {
		return ""
	}
	for _, h := range hunks {
		if h.created || len(h.old) == 0 {
			continue
		}
		name, info, err := h.stat(dir)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		lines := fileLines(data)
		at := standAt(lines, h.old)
		applies := false
		for _, p := range at {
			applies = applies || h.fits(lines, p)
		}
		if len(at) > 1 && applies {
			return fmt.Sprintf("the old side of the hunk at %s:%d (its context and the lines it changes) stands in %d places, %s, and git takes the one nearest the line its header names, "+
				"which can be other code than the patch was written for (bts #284); bts cannot tell which of them, if any, is that code: "+
				"if one is, write the patch with more lines of context until it stands once (`diff -U6 --label %s --label %s ...`, "+
				"or `git diff -U6 -R ...` for a revert made with git, then -U9), else write a new patch",
				name, h.start, len(at), places(name, at), shellWord("a/"+name), shellWord("b/"+name))
		}
	}
	return ""
}

// whyRefused is "" when git finds h's old side where it looks for it, and
// otherwise says why it does not.
func (h patchHunk) whyRefused(dir string) string {
	name, info, err := h.stat(dir)
	switch {
	case h.created && err == nil:
		return fmt.Sprintf("the patch creates %s, which the project has already; %s", name, writeAgain)
	case h.created:
		return ""
	case err != nil:
		return fmt.Sprintf("%s is not in the project; %s", name, writeAgain)
	case !info.Mode().IsRegular():
		return fmt.Sprintf("%s is not a regular file in the project; %s", name, writeAgain)
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Sprintf("%s could not be read: %v", name, err)
	}
	lines := fileLines(data)
	atStart, atEnd := h.start <= 1, !h.trailing
	at := standAt(lines, h.old)
	for _, p := range at {
		if h.fits(lines, p) {
			return ""
		}
	}
	hunk := fmt.Sprintf("the hunk at %s:%d", name, h.start)
	if len(h.old) == 0 {
		return fmt.Sprintf("%s has no lines of the file to find it by, and git applies such a hunk only to an empty file; %s, with context lines as `git diff` writes them", hunk, writeAgain)
	}
	if len(at) > 0 {
		var must string
		switch {
		case atStart && atEnd:
			must = "starts at the file's first line and has no line after its change, and git applies such a hunk only to a file that is just its lines"
		case atStart:
			must = "starts at the file's first line, and git applies such a hunk only at the start of the file"
		default:
			must = "has no line after its change, and git applies such a hunk only at the end of the file"
		}
		if h.context == 0 && !h.deletes {
			must += " (it has no context lines: a diff made with -U0)"
		}
		// The text found may be other code: the hunk's own block may have
		// been rewritten beside a twin (bts #268).
		return fmt.Sprintf("%s %s; text equal to its lines is at %s (the patch was written for line %d), and bts cannot tell whether it is the code the patch was written for: "+
			"if it is, %s, else write a new patch", hunk, must, places(name, at), h.start, writeAgain)
	}
	var found []string
	for i := 0; i < len(h.old); i++ {
		if !h.removed[i] {
			continue
		}
		j := i
		for j < len(h.old) && h.removed[j] {
			j++
		}
		written := h.start + i
		run := standAt(lines, h.old[i:j])
		if len(run) == 0 {
			return fmt.Sprintf("the lines the patch changes at %s:%d are gone: %s has no text equal to them, so the patch no longer says what to change; write a new patch against the current code", name, written, name)
		}
		found = append(found, fmt.Sprintf("%s (the patch was written for line %d)", places(name, run), written))
		i = j
	}
	if len(found) == 0 {
		return fmt.Sprintf("%s only adds lines, and the lines it adds them between are not in %s as the patch has them; %s", hunk, name, writeAgain)
	}
	return fmt.Sprintf("text equal to the lines %s changes is at %s, but the lines around it are not what the patch has, and bts cannot tell whether it is the code the patch was written for: "+
		"if it is, %s, else write a new patch", hunk, strings.Join(found, "; "), writeAgain)
}

// shellWord quotes s for a shell when it holds a character the shell would
// read.
func shellWord(s string) string {
	if !strings.ContainsAny(s, " \t\n'\"$`\\*?[]{}()<>|&;!#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// places names the line numbers at in file, the first five of them.
func places(file string, at []int) string {
	const most = 5
	var s []string
	for i, n := range at {
		if i == most {
			s = append(s, fmt.Sprintf("and %d more", len(at)-most))
			break
		}
		s = append(s, fmt.Sprintf("%s:%d", file, n))
	}
	return strings.Join(s, ", ")
}

var hunkHeaderRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+\d+(?:,(\d+))? @@`)

// readHunks reads each hunk of a unified diff by the counts in its header;
// ok is false for a patch it cannot read that way, or one that names a
// file outside the project.
func readHunks(patch []byte) (hunks []patchHunk, ok bool) {
	var old, file string
	created, deletes := false, false
	var h patchHunk
	oldLeft, newLeft, sinceChange := 0, 0, 0
	for _, line := range strings.Split(string(patch), "\n") {
		if oldLeft > 0 || newLeft > 0 {
			text := ""
			if line != "" {
				text = strings.TrimSuffix(line[1:], "\r")
			}
			switch {
			case strings.HasPrefix(line, `\`): // "\ No newline at end of file"
				continue
			case line == "" || line[0] == ' ':
				oldLeft, newLeft = oldLeft-1, newLeft-1
				h.old, h.removed = append(h.old, text), append(h.removed, false)
				h.context++
				sinceChange++
			case line[0] == '-':
				oldLeft--
				h.old, h.removed = append(h.old, text), append(h.removed, true)
				sinceChange = 0
			case line[0] == '+':
				newLeft--
				sinceChange = 0
			default:
				return nil, false
			}
			if oldLeft <= 0 && newLeft <= 0 {
				h.trailing = sinceChange > 0
				hunks = append(hunks, h)
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "--- "):
			old, created, deletes = "", false, false
			if p := diffLabel(line); p == "/dev/null" {
				created = true
			} else if old, ok = projectPath(p); !ok {
				return nil, false
			}
			file = old
		case strings.HasPrefix(line, "+++ "):
			young := ""
			if p := diffLabel(line); p == "/dev/null" {
				deletes = true
			} else if young, ok = projectPath(p); !ok {
				return nil, false
			}
			file = gitPath(old, young)
		case strings.HasPrefix(line, "@@ "):
			m := hunkHeaderRe.FindStringSubmatch(line)
			if m == nil || file == "" {
				return nil, false
			}
			start, _ := strconv.Atoi(m[1])
			h = patchHunk{file: file, created: created, deletes: deletes, start: start}
			oldLeft, newLeft, sinceChange = hunkCount(m[2]), hunkCount(m[3]), 0
		}
	}
	return hunks, len(hunks) > 0 && oldLeft <= 0 && newLeft <= 0
}

// diffLabel is the path a "--- " or "+++ " line names, a time after a tab
// left out.
func diffLabel(line string) string {
	return strings.TrimSpace(strings.SplitN(line[4:], "\t", 2)[0])
}

// projectPath is a diff label's path in the project: its a/ or b/ label
// cut, as patchFiles reads it; ok is false for one with neither, or one
// outside the project.
func projectPath(label string) (string, bool) {
	rest, cut := strings.CutPrefix(label, "a/")
	if !cut {
		rest, cut = strings.CutPrefix(label, "b/")
	}
	p := filepath.ToSlash(filepath.Clean(rest))
	return p, cut && filepath.IsLocal(p)
}

// hunkCount reads a hunk header's line count, which is 1 when left out.
func hunkCount(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

// fileLines is a file's lines, the newline at its end aside.
func fileLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// standAt is the line numbers where old stands in lines, a carriage return
// at the end of a line aside.
func standAt(lines, old []string) []int {
	var at []int
	for p := 0; p+len(old) <= len(lines); p++ {
		i := 0
		for i < len(old) && strings.TrimSuffix(lines[p+i], "\r") == old[i] {
			i++
		}
		if i == len(old) {
			at = append(at, p+1)
		}
	}
	return at
}
