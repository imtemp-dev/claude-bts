package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// answerMark is the mark a feature's coordinator puts at the start of an
// answer it relays to a worker (bts #282): whose answer it is, what it
// answers, and for the coordinator's own, the feature confirmation it was
// given within.
type answerMark struct {
	who  string // "manager" or "user"
	kind string // "decided", "scope" or "spec"
	n    int    // the confirmation, for the manager's mark
	rest string // the words after the mark
}

// A mark may come after markup a chat adds (bold, a quote, backticks).
const markLead = `(?is)^[\s*_` + "`" + `"'>]*`

var (
	managerMarkRe = regexp.MustCompile(markLead + `(decided|scope\s+confirmed|spec\s+confirmed)[\s*_` + "`" + `]+within\s+confirmation\s+(\d+)[*_` + "`" + `]*\s*[:.][*_` + "`" + `]*\s*`)
	userMarkRe    = regexp.MustCompile(markLead + `(scope\s+confirmed|spec\s+confirmed)\s+by\s+the\s+user[*_` + "`" + `]*\s*[:.][*_` + "`" + `]*\s*`)
	userAnswerRe  = regexp.MustCompile(markLead + `the\s+user['’]s\s+answer[*_` + "`" + `]*\s*[:.][*_` + "`" + `]*\s*`)
	// nearMarkRe finds a confirmation number in an answer's first line,
	// which a mark that did not parse would carry.
	nearMarkRe = regexp.MustCompile(`(?i)within\s+confirmation\s+(\S+)`)
)

// parseMark reads the mark at the start of answer, or returns nil.
func parseMark(answer string) *answerMark {
	kindOf := func(s string) string {
		return strings.Fields(strings.ToLower(s))[0]
	}
	if m := managerMarkRe.FindStringSubmatchIndex(answer); m != nil {
		n, _ := strconv.Atoi(answer[m[4]:m[5]])
		return &answerMark{who: "manager", kind: kindOf(answer[m[2]:m[3]]), n: n, rest: strings.TrimSpace(answer[m[1]:])}
	}
	if m := userMarkRe.FindStringSubmatchIndex(answer); m != nil {
		return &answerMark{who: "user", kind: kindOf(answer[m[2]:m[3]]), rest: strings.TrimSpace(answer[m[1]:])}
	}
	if m := userAnswerRe.FindStringIndex(answer); m != nil {
		return &answerMark{who: "user", kind: "decided", rest: strings.TrimSpace(answer[m[1]:])}
	}
	return nil
}

// nearMiss is the confirmation a coordinator's answer names in its first
// line without a mark bts reads, or "": such an answer is refused rather
// than recorded unchecked.
func nearMiss(answer string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	if m := nearMarkRe.FindStringSubmatch(first); m != nil {
		return strings.Trim(m[1], ":.*_`")
	}
	return ""
}

// checkMark refuses an answer whose mark does not fit how it is recorded:
// by whom (by), what it answers (kind: "decided" for a decision, or the
// document a confirmation confirms), and for the coordinator's own, the
// feature's latest confirmation (latest: 0 on the user's path of a feature
// item's recipe, -1 on a recipe bound to no feature).  It returns the words to record:
// the coordinator's without its mark, which the record's own prefix says
// again; the user's whole, showing the relay.  Nothing is recorded when it
// refuses (bts #282).
func checkMark(answer, by, kind string, latest int) (string, error) {
	m := parseMark(answer)
	if m == nil {
		if by == "manager" {
			if n := nearMiss(answer); n != "" {
				return "", fmt.Errorf("the answer names confirmation %s, but bts cannot read its mark (it reads \"Decided within confirmation <n>:\", \"Scope confirmed within confirmation <n>:\" or \"Spec confirmed within confirmation <n>:\" at the start).  Nothing was recorded; pass the coordinator's reply as written, or ask it again", n)
			}
			// The coordinator confirms a scope or spec in so many words;
			// any other answer is a change to make (bts #282).
			if kind == "scope" || kind == "spec" {
				label := strings.ToUpper(kind[:1]) + kind[1:]
				return "", fmt.Errorf("the coordinator confirms a %s with \"%s confirmed within confirmation <n>: ...\", and this answer does not start so: it is a change to make.  Nothing was recorded; revise %s and ask again, or pass the coordinator's reply as written", kind, label, map[string]string{"scope": "scope.md", "spec": "the spec"}[kind])
			}
		}
		return answer, nil
	}
	if m.who == "user" && m.rest == "" {
		return "", fmt.Errorf("the answer is the user's mark %q with no words after it.  Nothing was recorded; the user's own words go after the mark", markText(m))
	}
	switch {
	case m.who == "manager" && by != "manager" && kind == "code-edit-go":
		return "", fmt.Errorf("the answer is marked as the coordinator's (%q), but the go-ahead to write code is the user's, which the coordinator cannot give: ask the user.  Nothing was recorded", markText(m))
	case m.who == "manager" && by != "manager" && latest < 0:
		// A standalone recipe: no feature confirmation for the mark to be
		// within, and no --by manager to record it with (bts #280).
		return "", fmt.Errorf("the answer is marked as the coordinator's (%q), but this recipe is bound to no feature, so the answer is the user's: ask the user, and record their own words.  Nothing was recorded", markText(m))
	case m.who == "manager" && by != "manager":
		return "", fmt.Errorf("the answer is marked as the coordinator's (%q): record it with --by manager.  Nothing was recorded", markText(m))
	case m.who == "user" && by == "manager":
		return "", fmt.Errorf("the answer is marked as the user's (%q): record it with --by user.  Nothing was recorded", markText(m))
	case m.kind != kind && (kind != "code-edit-go" || m.kind != "decided"):
		return "", fmt.Errorf("the answer is marked %q, which does not answer this %s.  Nothing was recorded; send it back to the coordinator", markText(m), whatFor(kind))
	case m.who == "manager" && m.n != latest:
		return "", fmt.Errorf("the answer was given within confirmation %d, but the feature's latest confirmation is %d.  Nothing was recorded; send this to the coordinator and ask again", m.n, latest)
	}
	if m.who == "manager" && m.rest != "" {
		return m.rest, nil
	}
	return answer, nil
}

func markText(m *answerMark) string {
	label := map[string]string{"decided": "Decided", "scope": "Scope confirmed", "spec": "Spec confirmed"}[m.kind]
	if m.who == "user" {
		if m.kind == "decided" {
			return "The user's answer:"
		}
		return label + " by the user:"
	}
	return fmt.Sprintf("%s within confirmation %d:", label, m.n)
}

func whatFor(kind string) string {
	if kind == "decided" || kind == "code-edit-go" {
		return "decision"
	}
	return kind + " confirmation"
}
