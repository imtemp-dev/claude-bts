package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// UncertaintyEntry is one entry parsed from final.md's
// "## Known Uncertainties" section. Entries are the `### U-NNN` blocks;
// Status tells whether one of the three resolution prefixes is present.
type UncertaintyEntry struct {
	Heading    string // raw heading line without the leading "### "
	ID         string // "U-001" etc. — extracted from the heading
	LineNumber int    // 1-based line number of the heading in final.md
	Status     string // "resolved" | "diverged" | "still-unknown" | ""
}

var (
	// Section start: tolerant of capitalization and trailing colons/spaces.
	uncertaintySectionRe = regexp.MustCompile(`(?mi)^##\s+Known\s+Uncertainties\s*:?\s*$`)
	// Entry heading: "### U-001: ..." (id prefix required to avoid matching
	// other ### subsections inside the Known Uncertainties section).
	uncertaintyHeadingRe = regexp.MustCompile(`(?mi)^###\s+(U-\d+)\b[^\n]*`)
	// Resolution marker: Resolved / Diverged / Still-unknown at line start
	// of the entry body, then a colon. A qualifier for the part it covers
	// may sit before the colon, in parentheses ("Resolved (reads):") or
	// after "for" ("Resolved for reads (§ 3):"), and then a confidence
	// level ("Resolved [L4]:"), which Resolved needs (prove stage P4).
	uncertaintyResolRe = regexp.MustCompile(`(?mi)^(Resolved|Diverged|Still-unknown)(?:[ \t]*\([^)\n]{1,80}\)|[ \t]+for[ \t][^:\n\[]{1,80})?(?:[ \t]*\[L([1-5])\])?:\s*\S`)
)

// CheckKnownUncertainties reads final.md and returns all Known
// Uncertainty entries plus the subset that lack a resolution marker.
//
// Semantics — the implement hook (Phase 8 Drift #2) blocks completion
// only when len(unresolved) > 0. Missing file or missing section both
// return (nil, nil, nil): uncertainty tracking is optional, not
// universal, and recipes without the section are unaffected.
func CheckKnownUncertainties(finalPath string) (all []UncertaintyEntry, unresolved []UncertaintyEntry, err error) {
	data, err := os.ReadFile(finalPath)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, b := range uncertaintyBlocks(string(data)) {
		headingLine := strings.SplitN(b.text, "\n", 2)[0]
		entry := UncertaintyEntry{
			Heading:    strings.TrimSpace(strings.TrimPrefix(headingLine, "###")),
			ID:         b.id,
			LineNumber: b.line,
			Status:     classifyResolution(b.text),
		}
		all = append(all, entry)
		if entry.Status == "" {
			unresolved = append(unresolved, entry)
		}
	}
	return all, unresolved, nil
}

// uncertaintyBlock is one `### U-NNN` entry: its id, the 1-based line of
// its heading in the document, and its text from the heading to the next
// entry or the end of the section.
type uncertaintyBlock struct {
	id   string
	line int
	text string
}

// uncertaintyBlocks splits the "## Known Uncertainties" section of a
// document into its entries, or returns nil when there is no section.
func uncertaintyBlocks(content string) []uncertaintyBlock {
	// Locate the section. Without a header, there are no entries to check.
	loc := uncertaintySectionRe.FindStringIndex(content)
	if loc == nil {
		return nil
	}

	// Scope the parse to the section body: from the end of the header
	// line to the next `## ` heading (or EOF).
	bodyStart := loc[1]
	bodyEnd := len(content)
	// next H2 after section start
	for m := range nextH2Indices(content[bodyStart:]) {
		bodyEnd = bodyStart + m
		break
	}
	body := content[bodyStart:bodyEnd]

	// Count lines up to bodyStart so we can produce accurate line numbers.
	bodyStartLine := strings.Count(content[:bodyStart], "\n") + 1

	// Walk entries: split the body at each ### U-NNN heading.
	var blocks []uncertaintyBlock
	headings := uncertaintyHeadingRe.FindAllStringSubmatchIndex(body, -1)
	for i, m := range headings {
		// m = [full-start, full-end, id-start, id-end]
		entryStart := m[0]
		entryEnd := len(body)
		if i+1 < len(headings) {
			entryEnd = headings[i+1][0]
		}
		blocks = append(blocks, uncertaintyBlock{
			id:   strings.TrimSpace(body[m[2]:m[3]]),
			line: bodyStartLine + strings.Count(body[:entryStart], "\n"),
			text: body[entryStart:entryEnd],
		})
	}
	return blocks
}

// UncertaintyResolutionFormat is the resolution line the IMPLEMENT DONE
// gate counts, as a message states it.
const UncertaintyResolutionFormat = "`Resolved [L4]: <observation>` (a test or command confirmed it; `[L5]` when the app was driven), `Diverged: <observation>` or `Still-unknown: <reason>`, at the start of its own line; a part goes in parentheses or after `for` before the level (`Resolved (reads) [L4]: …`)"

// resolutionLikeRe finds a line in an entry that reads as an attempt at a
// resolution: after any indentation, list marker or emphasis, one of the
// three markers (or `still unknown`, or `Resolution:`) starts it.
var resolutionLikeRe = regexp.MustCompile(`(?i)^([ \t]*(?:[-*+>][ \t]+|\d+[.)][ \t]+)?(?:\*\*|__|\*|_)?)(resolved\b|diverged\b|still[- ]unknown\b|resolution[ \t]*(?:\*\*|__)?[ \t]*:)`)

// CheckUncertaintyResolutions reports each line of a "## Known
// Uncertainties" entry that starts like a resolution but that the
// IMPLEMENT DONE gate will not count (bts #85), so it is named when it
// is written rather than at the end of the recipe.  An entry with no
// resolution line is still open, which is not a format error: entries are
// classified at /bts-implement Step 5.7.  A missing file is no issue.
func CheckUncertaintyResolutions(path string) []Issue {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var issues []Issue
	for _, b := range uncertaintyBlocks(string(data)) {
		for i, line := range strings.Split(b.text, "\n") {
			reason := resolutionProblem(line)
			if reason == "" {
				continue
			}
			lineNo := b.line + i
			issues = append(issues, Issue{
				Category: "known_uncertainties",
				Claim:    "resolution_malformed: " + b.id + " (line " + itoa(lineNo) + ")",
				Severity: "major",
				Detail: filepath.Base(path) + " line " + itoa(lineNo) + ": " + b.id + " `" + strings.TrimSpace(line) + "` will not count at IMPLEMENT DONE: " +
					reason + ". Write " + UncertaintyResolutionFormat + ".",
			})
		}
	}
	return issues
}

// resolutionProblem says why a line that starts like a resolution will
// not count, or returns "" when the line counts or is no resolution.
func resolutionProblem(line string) string {
	m := resolutionLikeRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	if r := uncertaintyResolRe.FindStringSubmatch(line); r != nil {
		if !strings.EqualFold(r[1], "resolved") {
			return ""
		}
		switch {
		case r[2] == "":
			return "Resolved needs a level, [L4] or [L5]"
		case r[2] < "4":
			return "[L" + r[2] + "] is a reasoned resolution, and Resolved counts only with [L4] or [L5]"
		}
		return ""
	}
	word := strings.ToLower(m[2])
	switch {
	case m[1] != "":
		return "a marker starts its line bare, with no indentation, list marker or emphasis"
	case strings.HasPrefix(word, "resolution"):
		return "Resolution: is not a marker"
	case strings.HasPrefix(word, "still unknown"):
		return "the marker is Still-unknown, with a hyphen"
	}
	return "after the marker comes only a part in parentheses or after `for`, then a level, then a colon and the text"
}

// classifyResolution returns the lower-cased marker ("resolved" |
// "diverged" | "still-unknown") or "" if none of the three keywords
// appears at the start of a line inside the entry block. A mixed outcome
// (one line per part) takes the least settled part: still-unknown, then
// diverged, then resolved.
func classifyResolution(block string) string {
	rank := map[string]int{"resolved": 1, "diverged": 2, "still-unknown": 3}
	status := ""
	for _, m := range uncertaintyResolRe.FindAllStringSubmatch(block, -1) {
		s := strings.ToLower(m[1])
		// Resolved means a run confirmed it: [L4] a test or a command, [L5]
		// the app driven. A reasoned or unlevelled "Resolved" is no outcome.
		if s == "resolved" && (m[2] == "" || m[2] < "4") {
			continue
		}
		if rank[s] > rank[status] {
			status = s
		}
	}
	return status
}

// nextH2Indices yields the byte offsets (within the input) of every
// line that begins a fresh `## ` heading. Emitted lazily via a channel
// so the caller can break early after finding the first one.
func nextH2Indices(body string) <-chan int {
	ch := make(chan int)
	go func() {
		defer close(ch)
		pos := 0
		for {
			idx := strings.Index(body[pos:], "\n## ")
			if idx < 0 {
				return
			}
			ch <- pos + idx + 1 // +1 to skip the newline
			pos = pos + idx + 1
		}
	}()
	return ch
}
