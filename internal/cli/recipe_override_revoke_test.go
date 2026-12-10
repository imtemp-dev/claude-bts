package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Issue #181: revoke said "The gate is enforced again." whenever it took
// back a standing grant, whether or not any gate would have applied it.
// It reads the same rule the stop hook does, and says what the revocation
// changes.

// An override in force held a gate back, so taking it back enforces the
// gate again.
func TestOverrideRevoke_InForceSaysTheGateIsEnforcedAgain(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "review")
	grantOnCode(t, root, id, "review_before_done")
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "review_before_done", "--reason", "the review will run after all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "enforced again") {
		t.Errorf("the grant was in force, so revoking it enforces the gate again; got %q", out)
	}
}

// A grant the code has moved past is stale: the gate was enforced
// already, and revoking it changes nothing.
func TestOverrideRevoke_StaleSaysTheGateWasAlreadyEnforced(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "review")
	grantOnCode(t, root, id, "review_before_done")
	if err := os.WriteFile(filepath.Join(root, "src", "login.py"), []byte("ok = changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "review_before_done", "--reason", "no longer needed")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "enforced again") || !strings.Contains(out, "already enforced") {
		t.Errorf("the grant was stale (the code changed), so the gate was already enforced; got %q", out)
	}
}

// A revocation naming a document takes back only that document's grants.
// A grant written by hand with no document stands, and the gate still
// applies it, so nothing is enforced again.
func TestOverrideRevoke_ADocumentRevocationLeavesADoclessGrant(t *testing.T) {
	root, id := overrideRecipe(t, "blueprint", "verify")
	if err := state.AppendOverride(root, id, &state.OverrideRecord{
		Gate: "falsifier_assigned", Reason: "written by hand, with no document",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "falsifier_assigned", "--doc", "draft.md", "--reason", "taken back on draft.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "enforced again") || !strings.Contains(out, "nothing changed") {
		t.Errorf("the grant with no document still stands and applies, so nothing changed; got %q", out)
	}
}

// A recipe that passed FIX DONE under the grant is complete: no gate reads
// it again, and the record keeps that it passed under it.
func TestOverrideRevoke_PassedSaysTheRecordKeepsIt(t *testing.T) {
	_, id := completeFixUnderOverrides(t)
	out, err := runOutput(t, recipeOverrideRevokeCmd, "recipe", "override", "revoke", id,
		"--gate", "app_proven", "--reason", "taken back after the fix")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "enforced again") || !strings.Contains(out, "passed <bts>FIX DONE</bts> under it") {
		t.Errorf("the recipe passed FIX DONE under the grant and is complete; got %q", out)
	}
	if !strings.Contains(listRows(t, id, true)["app_proven"][0], "passed FIX DONE") {
		t.Errorf("the record must keep that FIX DONE passed under the grant after the revocation: %v", listRows(t, id, true))
	}
}
