package feature

import (
	"bytes"
	"strings"
	"testing"
)

// bts #36: when the coordinator ends or pauses its turn to ask the user,
// Orca mails the worker "Your coordinator stopped without answering your
// question ... Decide it yourself" (and, for a Run no one coordinates, "No
// one coordinates Run R now").  A worker that took that as its answer
// decided a confirmation or a decision that needs the user's words, or
// reported, and a reported worker never gets the late answer.  The brief
// tells the worker to wait instead.
func TestOrcaBrief_WaitsOnAnUnansweredConfirmation(t *testing.T) {
	var b bytes.Buffer
	if err := orcaBriefTmpl.Execute(&b, map[string]any{
		"Feature": "f-001-x", "Item": "i1", "Title": "one", "Type": "build", "Base": "main",
	}); err != nil {
		t.Fatal(err)
	}
	brief := b.String()
	for _, want := range []string{
		"stopped without answering",   // Orca's notice, by its words
		"no one coordinates",          // and its variant for a Run with no coordinator
		"not the answer",              // it is not an answer to record
		"Never decide a confirmation", // a confirmation or a decision waits
		"Never report `worker_done` while a confirmation or a decision waits", // a reported worker loses the answer
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief must contain %q:\n%s", want, brief)
		}
	}
}
