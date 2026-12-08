package feature

import (
	"bytes"
	"os"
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

// The coordinator's side (bts #36, spike S1 on Orca 1.4.297).  A waiting
// worker gets the late reply, and Orca may mail the coordinator a "Worker
// stopped without reporting" escalation meanwhile, which is expected.  Once
// a worker has reported, its question is closed: a reply is refused
// (dispatch_inactive) or never delivered, and a `send --to dispatch:<id>`
// starts a follow-up that carries no earlier mail.  So the answer goes in
// the send's own body.
func TestOrcaSkill_SendsTheAnswerToAWorkerThatReported(t *testing.T) {
	data, err := os.ReadFile("../template/templates/.claude/skills/bts-feature-orca/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skill := string(data)
	for _, want := range []string{
		"Worker stopped without reporting",            // the escalation a waiting worker causes
		"that is expected too",                        // and what to do with it
		"Put the user's answer itself in the body of", // the answer travels in the send
		"carries only what its body says",
		"dispatch_inactive",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("the coordinator skill must contain %q", want)
		}
	}
	for _, gone := range []string{"is in its mail", "Orca keeps that mail"} {
		if strings.Contains(skill, gone) {
			t.Errorf("the coordinator skill must not point a reported worker at kept mail (%q): the follow-up carries none", gone)
		}
	}
}

// #36 part 2: a session that did not start the workers holds no run, so
// the coordinator skill has it attach before anything else, and leaves
// --switch to the user's word.
func TestOrcaSkill_AttachesBeforeAnythingElse(t *testing.T) {
	data, err := os.ReadFile("../template/templates/.claude/skills/bts-feature-orca/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skill := string(data)
	for _, want := range []string{
		"## Coming back to a feature",
		"`bts feature attach <feature>` before anything else",
		"only the session bound to the feature's run",
		"put the question to them again", // an earlier session's decision is not in this one
		"run it again with `--switch`",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("the coordinator skill must contain %q", want)
		}
	}
	if strings.Contains(skill, "Orca wakes\n   only the session that started the workers.") {
		t.Error("Orca wakes the session bound to the run, not only the one that started the workers")
	}
}
