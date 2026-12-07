package feature

import (
	"os"
	"strings"
	"testing"
)

// bts #46: the worker brief said to ask with `orca orchestration ask
// --question "..."`.  A question quoting a command in Markdown backticks
// ran it, since the shell runs backticks and $(...) inside double quotes:
// an f-007 worker asking leave to run `bts feature pr` pushed its branch and
// opened the draft pull request in the asking.  Text passed between the
// coordinator and a worker is written by a quoted heredoc and read back
// from a file or stdin, never typed inside double quotes, in the brief and
// in the coordinator's skill alike.  A heredoc inside $(...) is not used
// either: macOS's bash 3.2 cannot parse one whose text holds an apostrophe.
func TestOrcaMessageTextIsNeverDoubleQuoted(t *testing.T) {
	skill, err := os.ReadFile("../template/templates/.claude/skills/bts-feature-orca/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"orca_worker.md":            orcaWorkerBrief,
		"bts-feature-orca/SKILL.md": string(skill),
	} {
		for _, flag := range []string{"--question", "--body", "--answer", "--subject"} {
			rest := text
			for {
				i := strings.Index(rest, flag+` "`)
				if i < 0 {
					break
				}
				rest = rest[i+len(flag)+1:]
				if !strings.HasPrefix(rest, `"$(cat "$f")"`) {
					line, _, _ := strings.Cut(rest, "\n")
					t.Errorf("%s passes %s in double quotes, where backticks and $(...) run: %s %s", name, flag, flag, line)
				}
			}
		}
		// The warning against the form names it once; any other use is one.
		used := strings.ReplaceAll(text, "`\"$(cat <<'MSG' ...)\"`", "")
		for _, line := range strings.Split(used, "\n") {
			if strings.Contains(line, "$(cat <<") {
				t.Errorf("%s puts a heredoc inside $(...), which bash 3.2 cannot parse with an apostrophe in it: %s", name, line)
			}
		}
	}
	for _, want := range []string{`--question "$(cat "$f")"`, "--body-file - <<'MSG'", "cat > \"$f\" <<'MSG'"} {
		if !strings.Contains(orcaWorkerBrief, want) {
			t.Errorf("the worker brief shows %s", want)
		}
	}
}
