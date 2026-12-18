package cli

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// A falsifier, teardown or other command recorded to take run.wrap's lock
// itself, as commands had to before bts wrapped them, waits inside the
// wrapper for the lock the wrapper holds, or gives up on it (bts #83).
// bts reads the command for the wrapper to warn first.  It reads the
// command's own text only: a script, make target, alias or variable that
// runs the wrapper is not seen (bts #334), so projects drop the wrapper
// from recorded commands and the scripts they call.

// shWord is one word of a shell command: its text with quotes removed,
// and whether any of it was quoted.
type shWord struct {
	text   string
	quoted bool
}

// lexShell splits a shell command into simple commands, each a list of
// words.  A quoted string is part of one word and never split; the
// operators ; & | ( ) ` and newlines end a simple command.  It is a
// reader for spotting programs, not a shell: expansions are left as text.
func lexShell(s string) [][]shWord {
	var cmds [][]shWord
	var cur []shWord
	var word strings.Builder
	inWord, quoted := false, false
	endWord := func() {
		if inWord {
			cur = append(cur, shWord{text: word.String(), quoted: quoted})
		}
		word.Reset()
		inWord, quoted = false, false
	}
	endCmd := func() {
		endWord()
		if len(cur) > 0 {
			cmds = append(cmds, cur)
		}
		cur = nil
	}
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\' && i+1 < len(r):
			i++
			if r[i] != '\n' {
				word.WriteRune(r[i])
				inWord = true
			}
		case c == '\'':
			inWord, quoted = true, true
			for i++; i < len(r) && r[i] != '\''; i++ {
				word.WriteRune(r[i])
			}
		case c == '"':
			inWord, quoted = true, true
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("\"\\$`", r[i+1]) {
					i++
				}
				word.WriteRune(r[i])
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			// $( opens a command like ( does.
		case strings.ContainsRune(";&|()`\n", c):
			endCmd()
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	endCmd()
	return cmds
}

// shellLaunchers are words a command may open with that are not the
// program it is about: shells, launchers, and the interpreters and runners
// a script is run by.  The walk passes over them.
var shellLaunchers = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "env": true, "exec": true, "command": true,
	"nice": true, "nohup": true, "time": true, "timeout": true, "sudo": true, "xargs": true,
	"python": true, "python2": true, "python3": true, "node": true, "npx": true, "uv": true, "uvx": true,
	"run": true, "poetry": true, "pipenv": true, "bundle": true, "ruby": true, "perl": true, "php": true,
	"go": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "bunx": true, "deno": true,
	"just": true, "make": true, "docker": true, "compose": true, "eval": true,
}

// shellNames are the launchers whose -c takes a command as text.
var shellNames = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true}

// shellKeywords open or close a compound command around the program; the
// walk passes over them.  shellStopKeywords start a word list that names
// no program (for x in ...), so the rest of that simple command is not
// read.
var (
	shellKeywords     = map[string]bool{"if": true, "then": true, "elif": true, "else": true, "while": true, "until": true, "do": true, "!": true, "{": true, "}": true, "fi": true, "done": true, "esac": true}
	shellStopKeywords = map[string]bool{"for": true, "case": true, "select": true, "function": true, "in": true}
	shellAssignment   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// wrapNumber is a bare number or a duration such as 600, 1.5 or 10m.
var wrapNumber = regexp.MustCompile(`^[0-9.]+[smhd]?$`)

// shProgram is what one simple command runs: certain, its program when
// the walk is sure of it; maybes, words that follow a flag, which are its
// value or the program; inner, the command text a shell's -c or eval
// runs; placeholder, whether {cmd} came before the program was found;
// launched, whether it opens with a launcher or a path-like script.
type shProgram struct {
	certain     string
	maybes      []string
	inner       string
	placeholder bool
	launched    bool
	words       []shWord
}

// walkProgram finds the program of one simple command.  A flag without
// "=" may take the next word as its value, so that word is only a maybe;
// a number after a flag is its value.  maxMaybes bounds the maybes before
// the walk gives up: on a command one, so that `python -m pytest -k flock`
// does not read flock as a program; on a wrap any number.
func walkProgram(words []shWord, maxMaybes int) shProgram {
	p := shProgram{words: words}
	pending, shell, sure := false, false, false
	lead := true
	for i := 0; i < len(words); i++ {
		w := words[i]
		t := w.text
		base := filepath.Base(t)
		switch {
		case t == engine.WrapPlaceholder:
			p.placeholder = true
			return p
		case !w.quoted && lead && shellKeywords[t]:
			continue
		case !w.quoted && lead && shellStopKeywords[t]:
			return p
		case !w.quoted && shellAssignment.MatchString(t):
			// VAR=1 before the program, or after env, or a flag's value.
			pending = false
			continue
		}
		if lead {
			p.launched = shellLaunchers[base] || strings.Contains(t, "/")
		}
		lead = false
		switch {
		case sure:
			p.certain = t
			return p
		case t == "--":
			sure, pending = true, false
		case !w.quoted && t == "eval":
			var rest []string
			for _, x := range words[i+1:] {
				rest = append(rest, x.text)
			}
			p.inner = strings.Join(rest, " ")
			return p
		case !w.quoted && shellLaunchers[base]:
			pending = false
			if shellNames[base] {
				shell = true
			}
		case !w.quoted && strings.HasPrefix(t, "-") && t != "-":
			if shell && !strings.HasPrefix(t, "--") && strings.Contains(t, "c") {
				// sh -c '<command>': the text is the command it runs, and
				// the words after it are its arguments.
				if i+1 < len(words) {
					if words[i+1].text == engine.WrapPlaceholder {
						p.placeholder = true
					} else {
						p.inner = words[i+1].text
					}
				}
				return p
			}
			pending = !strings.Contains(t, "=")
		case !w.quoted && wrapNumber.MatchString(t):
			pending = false
		case pending:
			pending = false
			p.maybes = append(p.maybes, t)
			if len(p.maybes) > maxMaybes {
				return p
			}
		default:
			p.certain = t
			return p
		}
	}
	return p
}

// pathLike says whether a program word names a file by its path.
func pathLike(w string) bool { return strings.Contains(w, "/") }

// wrapperWord is the wrapper run.wrap runs commands in: the program of the
// simple command that holds {cmd}, when the walk is sure of it before
// {cmd}; else the last path-like word that follows a flag (sudo -E
// ./w.sh {cmd}); else the program of the command a shell's -c runs.  A
// bare word after a flag is never the wrapper: it is likely the flag's
// value (sudo -u app ...).  "" when there is none.
func wrapperWord(wrap string) string {
	for _, words := range lexShell(wrap) {
		holds := false
		for _, w := range words {
			if w.text == engine.WrapPlaceholder {
				holds = true
			}
		}
		if !holds {
			continue
		}
		p := walkProgram(words, len(words))
		switch {
		case p.certain != "":
			return p.certain
		case p.inner != "":
			for _, inner := range lexShell(p.inner) {
				if q := walkProgram(inner, len(inner)); q.certain != "" && !q.placeholder {
					return q.certain
				}
			}
		}
		for i := len(p.maybes) - 1; i >= 0; i-- {
			if pathLike(p.maybes[i]) {
				return p.maybes[i]
			}
		}
		return ""
	}
	return ""
}

// commandPrograms walks every simple command cmd runs, the text a shell's
// -c or eval runs included, and calls visit with each and the directories
// a `cd` before it moved to.
func commandPrograms(cmd string, depth int, visit func(p shProgram, cds []string)) {
	var cds []string
	for _, words := range lexShell(cmd) {
		p := walkProgram(words, 1)
		visit(p, cds)
		if p.certain == "cd" {
			for _, w := range words[1:] {
				if !strings.HasPrefix(w.text, "-") {
					cds = append(cds, w.text)
					break
				}
			}
		}
		if p.inner != "" && depth < 3 {
			commandPrograms(p.inner, depth+1, visit)
		}
	}
}

// wrapperInCommand is run.wrap's wrapper when cmd runs it too, or "".  A
// wrapper named by a relative path is compared as a file: the same
// cleaned path, also from a directory a `cd` before it moved to, as a
// program, or as any unquoted word of a command run by a launcher or a
// script (sudo -u a -g b ./w.sh).  One named bare or by an absolute path
// is compared by its base name, as a program only.  The wrapper holds its
// lock while the command runs, so a command that takes the lock again
// waits on itself until its timeout, or gives up.
func wrapperInCommand(wrap, cmd string) string {
	w := wrapperWord(wrap)
	if w == "" {
		return ""
	}
	relative := pathLike(w) && !filepath.IsAbs(w)
	same := func(word string, cds []string) bool {
		if !relative {
			return filepath.Base(word) == filepath.Base(w)
		}
		if !pathLike(word) {
			return false
		}
		if filepath.Clean(word) == filepath.Clean(w) {
			return true
		}
		for _, d := range cds {
			if filepath.Clean(filepath.Join(d, word)) == filepath.Clean(w) {
				return true
			}
		}
		return false
	}
	found := false
	commandPrograms(cmd, 0, func(p shProgram, cds []string) {
		if found {
			return
		}
		cands := []string{}
		if p.certain != "" {
			cands = append(cands, p.certain)
		}
		if relative {
			cands = append(cands, p.maybes...)
			if p.launched {
				for _, x := range p.words {
					if !x.quoted {
						cands = append(cands, x.text)
					}
				}
			}
		}
		for _, c := range cands {
			if same(c, cds) {
				found = true
				return
			}
		}
	})
	if found {
		return w
	}
	return ""
}

// selfWrapNote is what a run that ran run.wrap's wrapper again and timed
// out says instead of its start note: it waited on its own wrapper's lock.
func selfWrapNote(run *shellRun) string {
	return fmt.Sprintf("the command runs %s, the wrapper run.wrap already runs it in, so it likely waited on the lock the wrapper held: %s",
		run.Wrapper, run.SelfWrapFix)
}

// commandRun is a run of word characters in a command.
var commandRun = regexp.MustCompile(`\w+`)

// withoutCommand is out with cmd taken out, however a wrapper quoted it
// when it printed it (bts #333): as given, as run.wrap quotes it, and
// otherwise as cmd's runs of word characters in order, each gap between
// them allowed up to six times its own length and four bytes more (shlex
// quoting, printf %q, an argv list, an escaped newline).  Taking out
// something that only looks like the command loses evidence, which
// refuses a run, never records one.
func withoutCommand(out []byte, cmd string) []byte {
	if strings.TrimSpace(cmd) == "" {
		return out
	}
	out = bytes.ReplaceAll(out, []byte(cmd), nil)
	if quoted := strings.ReplaceAll(cmd, "'", `'\''`); quoted != cmd {
		out = bytes.ReplaceAll(out, []byte(quoted), nil)
	}
	locs := commandRun.FindAllStringIndex(cmd, -1)
	if len(locs) == 0 || len(locs) > 64 {
		return out
	}
	var pat strings.Builder
	for i, l := range locs {
		if i > 0 {
			gap := 6*(l[0]-locs[i-1][1]) + 4
			if gap > 1000 {
				gap = 1000
			}
			fmt.Fprintf(&pat, `[\s\S]{0,%d}?`, gap)
		}
		pat.WriteString(regexp.QuoteMeta(cmd[l[0]:l[1]]))
	}
	re, err := regexp.Compile(pat.String())
	if err != nil {
		return out
	}
	return re.ReplaceAll(out, nil)
}
