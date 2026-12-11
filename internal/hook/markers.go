package hook

import (
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// The completion markers as a session prints them to complete a stage.
// This file is the only place bts writes the tagged form: everything bts
// prints names a marker without its tags (engine.MarkerLabel), because the
// stop hook matches a tagged marker anywhere in the last message, so a
// session that pastes a status or doctor line back would emit a marker it
// did not mean (issue #204).  TestTaggedMarkersOnlyInTheMatcher holds it.
const (
	tagDone          = "<bts>DONE</bts>"
	tagImplementDone = "<bts>IMPLEMENT DONE</bts>"
	tagFixDone       = "<bts>FIX DONE</bts>"
)

// completionMarker pairs a tagged marker with the engine's name for it.
type completionMarker struct {
	tag, name string
}

// completionMarkers are the tagged markers that end a recipe stage.
var completionMarkers = []completionMarker{
	{tagDone, engine.MarkerDone},
	{tagImplementDone, engine.MarkerImplementDone},
	{tagFixDone, engine.MarkerFixDone},
}

// firstCompletionMarker is the engine name of the first completion marker
// text carries, or "".
func firstCompletionMarker(text string) string {
	for _, m := range completionMarkers {
		if strings.Contains(text, m.tag) {
			return m.name
		}
	}
	return ""
}

// markerTag is the text a session prints for an engine marker; a build
// recipe's DONE is the same DONE.
func markerTag(marker string) string {
	for _, m := range completionMarkers {
		if m.name == strings.TrimSuffix(marker, " build") {
			return m.tag
		}
	}
	return ""
}
