package hook

import (
	"bufio"
	"io"
	"os"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// The completion markers as a session prints them to complete a stage.
// This file is the only Go source that holds the tagged form, and the
// only one that reads it: every message bts writes names a marker without
// its tags (engine.MarkerLabel), because the stop hook matches a tagged
// marker anywhere in the last message, so a session that pastes a status
// or doctor line back would emit a marker it did not mean (issue #204).
// TestTaggedMarkersOnlyInTheMatcher holds it.  Text bts did not write (a
// topic, a reason, a finding's title) can hold a tag too: what the hooks
// hand the session goes through Untag (WriteOutput, errW, issue #226);
// the commands' own output does not yet (issue #236).
const (
	tagDone          = "<bts>DONE</bts>"
	tagImplementDone = "<bts>IMPLEMENT DONE</bts>"
	tagFixDone       = "<bts>FIX DONE</bts>"
)

// completionMarker pairs a tagged marker with the engine's name for it.
type completionMarker struct {
	tag, name string
}

// completionMarkers are the tagged markers that end a recipe stage, in
// the order the stop hook decides on them: a message that carries two
// completes the first one listed.
var completionMarkers = []completionMarker{
	{tagFixDone, engine.MarkerFixDone},
	{tagImplementDone, engine.MarkerImplementDone},
	{tagDone, engine.MarkerDone},
}

// firstCompletionMarker is the engine name of the completion marker text
// completes, or "": the one stop hook decision on a marker.
func firstCompletionMarker(text string) string {
	for _, m := range completionMarkers {
		if strings.Contains(text, m.tag) {
			return m.name
		}
	}
	return ""
}

// Untag is s as a session may read it back without completing anything:
// each completion tag the stop hook would count (outside code, as
// HookInput.MarkerText reads a message) becomes the marker's bare name
// (engine.MarkerLabel), until none is left, since "<bts>IMPLEMENT
// <bts>DONE</bts></bts>" is a tag again after one pass.  A line that
// still reads as a marker, a tag assembled across a code span, has its
// angle brackets outside code replaced by ‹ and ›.  Everything else is
// left as it is: a tag in backticks or a fence, which the matcher skips
// and people copy, and the protocol's other tags, which it never reads.
// Text bts did not write reaches the session through the hooks' output,
// and a tag typed into it would complete a stage when pasted back
// (issue #226).
func Untag(s string) string {
	if firstCompletionMarker(stripCode(s)) == "" {
		return s
	}
	// The fence walk is stripCode's, so a line is changed only where the
	// matcher reads it.
	return mapLines(s, func(line string, fenced bool) string {
		if fenced {
			return line
		}
		return untagLine(line)
	})
}

// untagLine is Untag for one line outside a fence.
func untagLine(line string) string {
	for firstCompletionMarker(stripInlineCode(line)) != "" {
		next := outsideCode(line, func(text string) string {
			for _, m := range completionMarkers {
				text = strings.ReplaceAll(text, m.tag, engine.MarkerLabel(m.name))
			}
			return text
		})
		if next == line {
			// No whole tag outside code: one assembled across a span.
			return outsideCode(line, strings.NewReplacer("<", "‹", ">", "›").Replace)
		}
		line = next
	}
	return line
}

// outsideCode is line with f applied to the text outside its inline code
// spans, which are kept as they are.  The spans are stripInlineCode's: an
// unmatched backtick run is text.
func outsideCode(line string, f func(string) string) string {
	var b strings.Builder
	text := 0
	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		end := strings.Index(line[j:], line[i:j])
		if end < 0 {
			break
		}
		b.WriteString(f(line[text:i]))
		next := j + end + (j - i)
		b.WriteString(line[i:next])
		i, text = next, next
	}
	b.WriteString(f(line[text:]))
	return b.String()
}

// untagWriter writes what it is given through Untag.  fmt writes one call
// in one Write, so a tag in one print arrives whole.
type untagWriter struct{ w io.Writer }

func (u untagWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(u.w, Untag(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// errW is where package hook writes its stderr lines.  A blocking hook
// exits 2, and the session reads its stderr, so they go through Untag.
func errW() io.Writer { return untagWriter{os.Stderr} }

// UntagStderr routes the process's stderr through Untag, a line at a
// time, until the returned flush is called; flush writes what is left and
// puts stderr back, and must run before the process exits.  `bts hook`
// calls it first: errW covers package hook, but the packages it calls
// (engine's settings, the Multica and feature observers) warn on stderr
// with values a user or a session wrote, and a blocking hook's stderr
// reaches the session (issue #226's review).  A line is untagged whole,
// so a tag split across two prints on one line is caught too.
func UntagStderr() (flush func()) {
	r, w, err := os.Pipe()
	if err != nil {
		return func() {}
	}
	real := os.Stderr
	os.Stderr = w
	done := make(chan struct{})
	go func() {
		defer close(done)
		br := bufio.NewReader(r)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				_, _ = io.WriteString(real, Untag(line))
			}
			if err != nil {
				return
			}
		}
	}()
	return func() {
		os.Stderr = real
		_ = w.Close()
		<-done
		_ = r.Close()
	}
}

// markerTag is the text a session prints for an engine marker; a build
// recipe's DONE is the same DONE.  Only Finish sends it, as the message
// that completes the stage.
func markerTag(marker string) string {
	for _, m := range completionMarkers {
		if m.name == strings.TrimSuffix(marker, " build") {
			return m.tag
		}
	}
	return ""
}
