package hook

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// One liveness rule: the stop hook and every report of an override
// (engine.RecipeOverrides, which status, doctor, stats, the feature
// store, `override list` and the next-step hint read) must agree about
// whether a grant applies.  The hook compared a DONE gate's grant with
// the revision the verify round recorded, and the reports with the file
// as it is (issue #182); falsifier_assigned reads final.md once it exists,
// and the reports matched a grant on draft.md against draft.md (#179).

// livenessGrant records a grant of gate on doc pinned to hash.
func livenessGrant(t *testing.T, root, id, gate, doc, hash string) {
	t.Helper()
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: gate, Doc: doc, DocHash: hash, Findings: []string{"F-00000001"}, Reason: "the owner decided",
	}); err != nil {
		t.Fatal(err)
	}
}

// livenessView is the recipe's override view, as the reports read it.
func livenessView(t *testing.T, root, id string) engine.OverrideView {
	t.Helper()
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := engine.RecipeOverrides(root, r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// gateNamed reports whether recs hold a grant of gate.
func gateNamed(recs []state.OverrideRecord, gate string) bool {
	for _, r := range recs {
		if r.Gate == gate {
			return true
		}
	}
	return false
}

// staleNamed reports whether stale holds a grant of gate whose reason
// names want.
func staleNamed(stale []engine.StaleOverride, gate, want string) bool {
	for _, s := range stale {
		if s.Gate == gate && strings.Contains(s.Why, want) {
			return true
		}
	}
	return false
}

var livenessGateRe = regexp.MustCompile(`--gate (\S+)`)

// livenessGateBody is a phrase of the block each gate these tests grant
// writes, for a block whose footer names no grant command because grant
// would refuse one.
var livenessGateBody = map[string]string{
	"verification_not_passed": "Verification not passed for",
	"falsifier_assigned":      "with no falsifier",
}

// doneBlockedBy ends a turn with DONE and returns the gate that blocked
// it, or "" when DONE passed or the block is no overridable gate's.
func doneBlockedBy(t *testing.T, root string) string {
	t.Helper()
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Decision != "block" {
		return ""
	}
	for gate, phrase := range livenessGateBody {
		if strings.Contains(out.Reason, phrase) {
			return gate
		}
	}
	if m := livenessGateRe.FindStringSubmatch(out.Reason); m != nil {
		return m[1]
	}
	return ""
}

// Issue #182: draft.md edited after its last verify round.  Whichever
// text the grant is pinned to, the reports must say what the hook does
// with it.  And since DONE would certify the edited text, which no round
// read, neither grant applies (#193).
func TestOverrideLiveness_HookAndReportsAgreeOnADoneGrantAfterAnEdit(t *testing.T) {
	for _, pinned := range []string{"the text the round read", "the edited text"} {
		t.Run(pinned, func(t *testing.T) {
			root, id := setupStopRoot(t)
			draft := filepath.Join(state.RecipeDir(root, id), "draft.md")
			hRound := writeAndHash(t, draft, "# draft, as round 1 read it\n")
			writeVerifyLog(t, root, id, []state.VerifyLogEntry{{
				Iteration: 1, Doc: "draft.md", Major: 2, FullPass: true,
				Dimensions: []string{"audit", "simulate", "verify"},
				DocHash:    hRound, VerificationHash: "sha256:v1", Status: "continue",
			}})
			hEdited := writeAndHash(t, draft, "# draft, edited after round 1\n")
			pin := hRound
			if pinned == "the edited text" {
				pin = hEdited
			}
			livenessGrant(t, root, id, "verification_not_passed", "draft.md", pin)

			v := livenessView(t, root, id)
			reported := gateNamed(v.InForce, "verification_not_passed")
			applied := doneBlockedBy(t, root) != "verification_not_passed"
			if reported != applied {
				t.Errorf("grant pinned to %s: the stop hook applies it: %v; status, doctor and stats count it in force: %v",
					pinned, applied, reported)
			}
			if applied {
				t.Errorf("grant pinned to %s: draft.md is not the text its round read, so DONE must not pass under it", pinned)
			}
			// The reason is the grant's own (issue #200): the change for the
			// grant the round's text would revive, the revision for the one
			// it would not.
			why := "changed since"
			if pinned == "the edited text" {
				why = "granted on a revision of draft.md other than the one the gate judges"
			}
			if !staleNamed(v.Stale, "verification_not_passed", why) {
				t.Errorf("grant pinned to %s: the reports must say %q, got %+v", pinned, why, v.Stale)
			}

			// With the text the round read restored, a grant on it applies
			// again, and the reports say so.
			writeAndHash(t, draft, "# draft, as round 1 read it\n")
			reported = gateNamed(livenessView(t, root, id).InForce, "verification_not_passed")
			applied = doneBlockedBy(t, root) != "verification_not_passed"
			if want := pinned == "the text the round read"; applied != want || reported != want {
				t.Errorf("grant pinned to %s, the round's text restored: want applied and reported %v, got applied %v, reported %v",
					pinned, want, applied, reported)
			}
		})
	}
}

// Issue #193: a grant pinned to a delta round's text passed DONE on text
// reverted to the full pass before it, whose two criticals no grant
// weighed.  Rule 3 does not see the revert: it compares the file with the
// last full pass, which is the reverted text.  A grant on a verify round
// applies only while the document is the text that round read, in the
// hook and in the reports alike.
func TestOverrideLiveness_ADoneGrantOnADeltaRoundDoesNotPassRevertedText(t *testing.T) {
	root, id := setupStopRoot(t)
	r, err := state.LoadRecipeState(root, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Type = "design"
	if err := state.SaveRecipeState(root, r); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(state.RecipeDir(root, id), "draft.md")
	textA := "# draft A, two criticals at its full pass\n"
	hA := writeAndHash(t, draft, textA)
	hB := writeAndHash(t, draft, "# draft B, the fix\n")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "draft.md", Critical: 2, FullPass: true, Dimensions: []string{"audit", "simulate", "verify"},
			DocHash: hA, VerificationHash: "sha256:v1", Status: "continue"},
		{Iteration: 2, Doc: "draft.md", Dimensions: []string{"audit", "simulate", "verify"},
			DocHash: hB, VerificationHash: "sha256:v2", Status: "continue"},
	})
	gates := []string{"full_pass_before_final", "replicated_clean_pass"}
	for _, g := range gates {
		livenessGrant(t, root, id, g, "draft.md", hB)
	}
	// On B, the text the delta round read, the grants apply; rule 3 then
	// blocks DONE, since the full pass read A.
	v := livenessView(t, root, id)
	for _, g := range gates {
		if !gateNamed(v.InForce, g) {
			t.Fatalf("on the text its round read, the %s grant applies; the reports say %+v", g, v)
		}
	}

	writeAndHash(t, draft, textA)
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatal(err)
	}
	if out == nil || out.Decision != "block" {
		t.Fatalf("draft.md is back to the text whose full pass found two criticals, which no grant weighed: DONE must block")
	}
	// Putting back B, the text the delta round read, is no way out: rule 3
	// then blocks, since the last full pass read A.  So the block names the
	// full round alone (PR-C, the Fable review's finding 4).
	if !strings.Contains(out.Reason, "No override granted now can get DONE through") ||
		!strings.Contains(out.Reason, "Run a full verify round on the current text") || strings.Contains(out.Reason, "Restore") {
		t.Errorf("the block must say why no grant helps and name the full round as the way out, not a restore, got %q", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "verify" {
		t.Errorf("a blocked DONE leaves the recipe in verify, got %q", r.Phase)
	}
	v = livenessView(t, root, id)
	for _, g := range gates {
		if gateNamed(v.InForce, g) {
			t.Errorf("the hook does not apply the %s grant, so status, doctor and stats must not count it in force", g)
		}
		if !staleNamed(v.Stale, g, "changed since") {
			t.Errorf("the reports must say the %s grant does not apply because draft.md changed since its round, got %+v", g, v.Stale)
		}
	}
}

// Issue #179: falsifier_assigned reads final.md once it exists, so a grant
// on draft.md passes nothing and must not be reported in force; a grant on
// final.md passes the gate and is.
func TestOverrideLiveness_FalsifierGrantFollowsTheDocumentTheGateReads(t *testing.T) {
	for _, doc := range []string{"draft.md", "final.md"} {
		t.Run(doc, func(t *testing.T) {
			root, id := falsifierGateFixture(t)
			h, ok, err := state.FileContentHash(filepath.Join(state.RecipeDir(root, id), doc))
			if err != nil || !ok {
				t.Fatalf("hash %s: %v %v", doc, ok, err)
			}
			livenessGrant(t, root, id, "falsifier_assigned", doc, h)

			v := livenessView(t, root, id)
			reported := gateNamed(v.InForce, "falsifier_assigned")
			applied := doneBlockedBy(t, root) != "falsifier_assigned"
			if want := doc == "final.md"; applied != want {
				t.Fatalf("the gate reads final.md: a grant on %s must pass it: %v, got %v", doc, want, applied)
			}
			if reported != applied {
				t.Errorf("grant on %s: the stop hook applies it: %v; status, doctor and stats count it in force: %v",
					doc, applied, reported)
			}
			if !applied && !staleNamed(v.Stale, "falsifier_assigned", "final.md") {
				t.Errorf("a grant no gate applies must be reported stale, got %+v", v)
			}
		})
	}
}

// A falsifier_assigned grant that DONE passed under stays on the record
// when final.md changes after DONE: the grant no longer matches the text
// the gate reads, but the marker is behind the recipe, so the grant is
// history, not a stale grant.  This pins a note of the plan (D3) on the
// record #174 added.  The change was once the Finalize copy after DONE,
// with the grant on draft.md; since #194 DONE needs final.md copied first,
// so the grant is on final.md, and the change is a later edit of it, such
// as /bts-sync after implementation.
func TestOverrideLiveness_AFalsifierGrantDonePassedUnderSurvivesALaterFinalEdit(t *testing.T) {
	root, id := falsifierGateFixture(t)
	final := filepath.Join(state.RecipeDir(root, id), "final.md")
	h, ok, err := state.FileContentHash(final)
	if err != nil || !ok {
		t.Fatalf("hash final.md: %v %v", ok, err)
	}
	livenessGrant(t, root, id, "falsifier_assigned", "final.md", h)
	if gate := doneBlockedBy(t, root); gate != "" {
		t.Fatalf("DONE must pass under the grant on final.md, blocked by %q", gate)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
		t.Fatalf("DONE must move the recipe to finalize, got %q", r.Phase)
	}
	writeAndHash(t, final, "## Invariants\n\n| INV-001 | a stored cover is https, synced | `src/cover.ts` |\n")
	v := livenessView(t, root, id)
	if len(v.Stale) != 0 || len(v.InForce) != 0 {
		t.Errorf("the grant DONE passed under is history, neither stale nor in force: %+v", v)
	}
	if len(v.Passed) != 1 || v.Passed[0].Gate != "falsifier_assigned" || !v.Passed[0].Recorded {
		t.Errorf("the record must keep that DONE passed under the grant, got %+v", v.Passed)
	}
}

// writeAndHash writes body to path and returns its content hash.
func writeAndHash(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	h, ok, err := state.FileContentHash(path)
	if err != nil || !ok {
		t.Fatalf("hash %s: %v %v", path, ok, err)
	}
	return h
}
