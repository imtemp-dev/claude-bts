package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// CheckFinalIsVerifiedDraft is gate final_is_verified_draft at a spec
// recipe's DONE: final.md is the text the spec's last verify round read,
// differing from it at most under '## Known Uncertainties', where the
// deferred findings and a stopped loop's open ones go (issue #194).  DONE
// certifies final.md, the document /bts-implement builds from and the
// user confirms, and no gate read it: DONE passed with a final.md written
// from other text, or with none.  round is the spec's last verify round.
//
// It returns "" when the gate is met, and for a round that names no
// document: an unscoped legacy log.  A round that names its document but
// recorded no revision is held too, compared with the document where it
// is now: revision_recorded_before_final takes an override, and that
// grant must not switch this gate off.  The document read where the round
// read it is rule 3's to report when it is gone (issue #199), and rule 3
// runs first.
func CheckFinalIsVerifiedDraft(root, recipeID string, round *state.VerifyLogEntry) string {
	if round == nil || round.Doc == "" {
		return ""
	}
	s := RoundSubject(root, recipeID, round)
	from := s.Path
	if from == "" {
		from = filepath.ToSlash(filepath.Join(".bts", "specs", "recipes", recipeID, round.Doc))
	}
	to := filepath.ToSlash(filepath.Join(".bts", "specs", "recipes", recipeID, "final.md"))
	cp := fmt.Sprintf("`cp %s %s`, from the project root", shellWord(from), shellWord(to))
	draft, err := readRegular(filepath.Join(root, from))
	if err != nil {
		return fmt.Sprintf("%s is missing from %s, so nothing shows final.md is the text verify round %d read, which DONE certifies.  "+
			"Put %s back, copy it to final.md with %s, then output the DONE marker.", round.Doc, from, round.Iteration, round.Doc, cp)
	}
	final, err := readRegular(filepath.Join(root, to))
	if err != nil {
		return fmt.Sprintf("final.md is missing.  DONE certifies final.md as the text verify round %d read in %s: "+
			"copy it with %s, as the Finalize step's first step says, then output the DONE marker.", round.Iteration, round.Doc, cp)
	}
	if where := firstDifference(withoutKnownUncertainties(string(final)), withoutKnownUncertainties(string(draft)), round.Doc); where != "" {
		return fmt.Sprintf("final.md differs from %s outside its '## Known Uncertainties' (%s), so it is not the text verify round %d read, "+
			"which DONE certifies.  Copy it again with %s, add back final.md's own '## Known Uncertainties' section if it had one, "+
			"then output the DONE marker.  A change final.md needs goes into %s first, and a verify round reads it.",
			round.Doc, where, round.Iteration, cp, round.Doc)
	}
	return ""
}

// readRegular reads a regular file; anything else at path is an error.
func readRegular(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path)
}

// firstDifference names the first line where final and draft, each
// without its Known Uncertainties, differ; "" when they do not.  A model
// told only "differs" cannot find a blank line or a realigned table.
func firstDifference(final, draft, doc string) string {
	if final == draft {
		return ""
	}
	f, d := strings.Split(final, "\n"), strings.Split(draft, "\n")
	for i := 0; ; i++ {
		fl, fok := lineAt(f, i)
		dl, dok := lineAt(d, i)
		if fok && dok && f[i] == d[i] {
			continue
		}
		return fmt.Sprintf("the first line that differs: final.md has %s, %s has %s", fl, doc, dl)
	}
}

// lineAt is line i of lines, quoted and cut to 80 runes, or "nothing"
// past the end.
func lineAt(lines []string, i int) (string, bool) {
	if i >= len(lines) {
		return "nothing", false
	}
	l := lines[i]
	if r := []rune(l); len(r) > 80 {
		l = string(r[:80]) + "…"
	}
	return fmt.Sprintf("%q", l), true
}
