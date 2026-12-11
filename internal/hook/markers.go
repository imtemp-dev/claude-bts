package hook

import (
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// The completion markers as a session prints them to complete a stage.
// This file is the only Go source that holds the tagged form, and the
// only one that reads it: every message bts writes names a marker without
// its tags (engine.MarkerLabel), because the stop hook matches a tagged
// marker anywhere in the last message, so a session that pastes a status
// or doctor line back would emit a marker it did not mean (issue #204).
// Text a user typed (a topic, a reason) is printed as it was typed.
// TestTaggedMarkersOnlyInTheMatcher holds it.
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
