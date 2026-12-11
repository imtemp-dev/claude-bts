package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #196: each reason the reports give a code gate's grant is its
// own: no fingerprint, or a fingerprint of code that changed since; and a
// document gate's unpinned record replaced by a later one is not called
// unpinned code.
func TestVerdict_ACodeGateGrantsReasons(t *testing.T) {
	judge := NewOverrideJudge(t.TempDir(), "r-none")
	judge.code = &GateSubject{Doc: state.CodeDoc, Rev: "sha256:now"}
	judge.round = &GateSubject{Doc: "draft.md", Rev: "sha256:round"}

	code := []state.OverrideRecord{
		{Gate: "app_proven", Doc: state.CodeDoc, DocHash: "sha256:then", Reason: "r"},
		{Gate: "interrogate_clean", Doc: state.CodeDoc, Reason: "by hand"},
	}
	if applies, why, _ := judge.Verdict(code, 0); applies || !strings.Contains(why, "the code has changed since") {
		t.Errorf("a grant on code that changed since: %v %q", applies, why)
	}
	if applies, why, _ := judge.Verdict(code, 1); applies || !strings.Contains(why, "carries no code fingerprint") {
		t.Errorf("a grant with no fingerprint: %v %q", applies, why)
	}

	doc := []state.OverrideRecord{
		{Gate: "verification_not_passed", Reason: "legacy, no document and no hash"},
		{Gate: "verification_not_passed", Doc: "draft.md", DocHash: "sha256:round", Reason: "r"},
	}
	if applies, why, _ := judge.Verdict(doc, 0); applies || why != "a later record of the gate takes its place" {
		t.Errorf("a document gate's record a later one replaced: %v %q", applies, why)
	}
	if applies, _, _ := judge.Verdict(doc, 1); !applies {
		t.Error("the later document grant on the round applies")
	}
}
