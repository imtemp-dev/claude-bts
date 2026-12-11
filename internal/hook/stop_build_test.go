package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// setupBuildRoot is a build recipe ready to finalize except for what each
// test leaves out: domain.md with two invariants, a wireframe naming one
// code file, the skeleton file, and final.md.
func setupBuildRoot(t *testing.T) (root, id string) {
	t.Helper()
	root, id = setupStopRoot(t)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type = "build"
	recipe.Phase = "falsify"
	if err := state.SaveRecipeState(root, recipe); err != nil {
		t.Fatal(err)
	}
	dir := state.RecipeDir(root, id)
	write := func(p, s string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "domain.md"), "## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | one issue per PR | relay |\n| INV-002 | never post with the user token | relay |\n")
	write(filepath.Join(dir, "wireframe.md"), "## File Structure\n\n| # | File | Action | Depends On | Responsibility |\n"+
		"|---|---|---|---|---|\n| 1 | `src/relay.py` | create | — | the relay |\n")
	write(filepath.Join(root, "src", "relay.py"), "def handle(e): raise NotImplementedError\n")
	write(filepath.Join(dir, "final.md"), "# Build spec\n")
	return root, id
}

func recordEvidence(t *testing.T, root, id string, skeletonExit int, redInvs ...string) {
	t.Helper()
	hash, err := engine.CodeHash(root, id)
	if err != nil || hash == "" {
		t.Fatalf("code hash: %q, %v", hash, err)
	}
	ev := &state.BuildEvidence{
		Skeleton:   &state.CommandRun{Command: "mypy src", ExitCode: skeletonExit, CodeHash: hash},
		Falsifiers: map[string]*state.Falsifier{},
	}
	for _, inv := range redInvs {
		ev.Falsifiers[inv] = &state.Falsifier{Command: "pytest -k " + inv, Red: &state.CommandRun{Command: "pytest", ExitCode: 1, CodeHash: hash}}
	}
	if err := state.SaveBuildEvidence(root, id, ev); err != nil {
		t.Fatal(err)
	}
}

func buildDone(t *testing.T, root string) *HookOutput {
	t.Helper()
	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>DONE</bts>"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	return out
}

func TestBuildSpecDone_BlocksWithoutSkeletonBuild(t *testing.T) {
	root, _ := setupBuildRoot(t)
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "No skeleton build") {
		t.Fatalf("expected skeleton_builds block, got %q %q", out.Decision, out.Reason)
	}
}

func TestBuildSpecDone_BlocksAnInvariantWithoutARedFalsifier(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001")
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "INV-002") {
		t.Fatalf("expected falsifiers_red block naming INV-002, got %q %q", out.Decision, out.Reason)
	}
}

func TestBuildSpecDone_BlocksWhenTheSkeletonChangedAfterItsBuild(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte("def handle(e, extra): raise NotImplementedError\n"), 0644)
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "changed after its last build") {
		t.Fatalf("expected a stale skeleton build to block, got %q %q", out.Decision, out.Reason)
	}
}

func TestBuildSpecDone_NeedsOneCleanReviewOfFinal(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")

	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "No review of final.md") {
		t.Fatalf("expected build_review_clean to ask for a review, got %q %q", out.Decision, out.Reason)
	}

	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Critical: 0, Major: 1, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "1 major") {
		t.Fatalf("expected a major in the review to block, got %q %q", out.Decision, out.Reason)
	}

	// Minors do not hold the build recipe: they are fixed or declared, and
	// nothing waits for a replicated clean pass.
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 2, Doc: "final.md", FullPass: true, Critical: 0, Major: 0, MinorResolvable: 3, Status: "continue"},
	})
	out := buildDone(t, root)
	if out.Decision == "block" {
		t.Fatalf("one clean review with the evidence in place must finalize: %s", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
		t.Fatalf("phase must be finalize, got %q", r.Phase)
	}
}

// Trial problem #103: every In Scope item has a row in final.md's Scope
// coverage, or DONE is held with the format spelled out.
func TestBuildSpecDone_NeedsEveryScopeItemCovered(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Status: "continue"},
	})
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "scope.md"), []byte("## In Scope\n\n1. One issue per PR.\n2. Never post as the user.\n\n## Out of Scope\n"), 0644)

	out := buildDone(t, root)
	if out.Decision != "block" || !strings.Contains(out.Reason, "Scope coverage") || !strings.Contains(out.Reason, "| Scope item | Held by |") {
		t.Fatalf("no coverage section: want a block that spells out the table, got %q %q", out.Decision, out.Reason)
	}

	_ = os.WriteFile(filepath.Join(dir, "final.md"), []byte("# Build spec\n\n## 6. Scope coverage\n\n"+
		"| Scope item | Held by |\n| --- | --- |\n| 1 | INV-001 |\n| 2 | INV-002 |\n"), 0644)
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("every item covered: DONE must pass, got %q", out.Reason)
	}
}

func TestBuildSpecDone_DoesNotUseTheBlueprintLoop(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Dimensions: []string{"verify"}, Status: "continue"},
	})
	// No audit, no simulate, no replicated pass, no draft.md: the blueprint
	// gates would all block this; the build recipe does not ask for them.
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("a build recipe must not be held to the blueprint loop: %s", out.Reason)
	}
}

func TestImplementDone_BuildRecipeNeedsGreenFalsifiers(t *testing.T) {
	root, id := setupImplementRoot(t)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type = "build"
	_ = state.SaveRecipeState(root, recipe)
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "domain.md"), []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n| INV-001 | x | a |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0644)

	hash, _ := engine.CodeHash(root, id)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "go test -run Inv001", Red: &state.CommandRun{ExitCode: 1}, Green: &state.CommandRun{ExitCode: 1, CodeHash: hash}},
	}}
	_ = state.SaveBuildEvidence(root, id, ev)

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if out.Decision != "block" || !strings.Contains(out.Reason, "INV-001 not passing") {
		t.Fatalf("expected falsifiers_green block, got %q %q", out.Decision, out.Reason)
	}

	// A run the timeout killed blocks as a timeout, not as a test that is
	// not passing (bts #191).
	ev.Falsifiers["INV-001"].Green = &state.CommandRun{ExitCode: 137, TimedOut: true, CodeHash: hash}
	_ = state.SaveBuildEvidence(root, id, ev)
	out, _ = NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if out.Decision != "block" || !strings.Contains(out.Reason, "INV-001 timed out (killed while still running)") || strings.Contains(out.Reason, "not passing") {
		t.Fatalf("expected a falsifiers_green block naming the timeout, got %q %q", out.Decision, out.Reason)
	}

	ev.Falsifiers["INV-001"].Green = &state.CommandRun{ExitCode: 0, CodeHash: hash}
	ev.Falsifiers["INV-001"].Mutation = &state.MutationRun{ExitCode: 1, Matched: true, BaseHash: hash}
	_ = state.SaveBuildEvidence(root, id, ev)
	out, _ = NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if out.Decision == "block" {
		t.Fatalf("green falsifiers on the current code must pass: %s", out.Reason)
	}
}

func TestImplementDone_BuildRecipeNeedsFalsifiersAbleToFail(t *testing.T) {
	root, id := setupImplementRoot(t)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type = "build"
	_ = state.SaveRecipeState(root, recipe)
	dir := state.RecipeDir(root, id)
	_ = os.WriteFile(filepath.Join(dir, "domain.md"), []byte("## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
		"| INV-001 | x | a |\n| INV-002 | y | a |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0644)
	hash, _ := engine.CodeHash(root, id)
	green := func() *state.CommandRun { return &state.CommandRun{ExitCode: 0, CodeHash: hash} }
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t1", Green: green()},
		"INV-002": {Command: "t2", Green: green()},
	}}
	done := func() *HookOutput {
		t.Helper()
		_ = state.SaveBuildEvidence(root, id, ev)
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		return out
	}

	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "no mutation run for INV-001, INV-002") {
		t.Fatalf("green alone must not finish: %q %q", out.Decision, out.Reason)
	}

	// A mutation the falsifier survived, or one that failed somewhere other
	// than the expected test, shows nothing about the invariant.
	ev.Falsifiers["INV-001"].Mutation = &state.MutationRun{ExitCode: 0, BaseHash: hash}
	ev.Falsifiers["INV-002"].Mutation = &state.MutationRun{ExitCode: 2, Matched: false, BaseHash: hash}
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "with the guard broken for INV-001, INV-002") {
		t.Fatalf("survived and unmatched mutations must block: %q", out.Reason)
	}

	// A killed mutation run on older code is stale.
	ev.Falsifiers["INV-001"].Mutation = &state.MutationRun{ExitCode: 1, Matched: true, BaseHash: "sha256:older"}
	ev.Falsifiers["INV-002"].Mutation = nil
	ev.Falsifiers["INV-002"].NotMutable = "held by the type system"
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "code changed after the mutation runs for INV-001") {
		t.Fatalf("a mutation run on older code must block: %q", out.Reason)
	}

	ev.Falsifiers["INV-001"].Mutation.BaseHash = hash
	if out := done(); out.Decision == "block" {
		t.Fatalf("a killed mutation and a recorded not-mutable reason must pass: %s", out.Reason)
	}
}

// writeCarriedDomain gives a build fixture a change recipe's domain.md:
// INV-001 is introduced, INV-002 is carried from earlier work (trial #41).
func writeCarriedDomain(t *testing.T, root, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(state.RecipeDir(root, id), "domain.md"), []byte(
		"## 2. Invariants\n\n| ID | Statement | Owner |\n|---|---|---|\n"+
			"| INV-001 | one issue per PR | relay |\n| INV-002 [carried: r-002 INV-008] | an issued token still pages | cursor |\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

// Trial problem #41: falsifiers_red demanded a red test for an invariant
// the change keeps.  A carried row is not required red; it needs its
// existing test recorded passing on the skeleton as it is now.
func TestBuildSpecDone_CarriedInvariantIsGreenNotRed(t *testing.T) {
	root, id := setupBuildRoot(t)
	writeCarriedDomain(t, root, id)
	hash, _ := engine.CodeHash(root, id)
	ev := &state.BuildEvidence{
		Skeleton: &state.CommandRun{Command: "mypy src", ExitCode: 0, CodeHash: hash},
		Falsifiers: map[string]*state.Falsifier{
			"INV-001": {Command: "pytest -k inv_001", Red: &state.CommandRun{ExitCode: 1, CodeHash: hash}},
		},
	}
	done := func() *HookOutput {
		t.Helper()
		if err := state.SaveBuildEvidence(root, id, ev); err != nil {
			t.Fatal(err)
		}
		return buildDone(t, root)
	}

	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "INV-002") || !strings.Contains(out.Reason, "passing test") {
		t.Fatalf("a carried invariant with no recorded test must block: %q %q", out.Decision, out.Reason)
	}
	ev.Falsifiers["INV-002"] = &state.Falsifier{Command: "pytest -k old_token", Green: &state.CommandRun{ExitCode: 1, CodeHash: hash}}
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "INV-002") {
		t.Fatalf("a carried invariant failing on the skeleton must block: %q", out.Reason)
	}
	ev.Falsifiers["INV-002"].Green = &state.CommandRun{ExitCode: 0, CodeHash: "sha256:older"}
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "falsifier check "+id+" --red") {
		t.Fatalf("a carried pass on an older skeleton must block: %q", out.Reason)
	}
	ev.Falsifiers["INV-002"].Green = &state.CommandRun{ExitCode: 0, CodeHash: hash}
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "No review of final.md") {
		t.Fatalf("one red introduced invariant and one green carried one pass the falsifier gate: %q", out.Reason)
	}
}

// At IMPLEMENT DONE a carried invariant must still pass on the code as it
// is now (falsifiers_green), but it introduced no guard of this change's
// to break, so falsifiers_able_to_fail does not ask for a mutation.
func TestImplementDone_CarriedInvariantMustPassButNeedsNoMutation(t *testing.T) {
	root, id := setupImplementRoot(t)
	recipe, _ := state.LoadRecipeState(root, id)
	recipe.Type = "build"
	_ = state.SaveRecipeState(root, recipe)
	writeCarriedDomain(t, root, id)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0644)
	hash, _ := engine.CodeHash(root, id)
	ev := &state.BuildEvidence{Falsifiers: map[string]*state.Falsifier{
		"INV-001": {Command: "t1", Red: &state.CommandRun{ExitCode: 1}, Green: &state.CommandRun{ExitCode: 0, CodeHash: hash},
			Mutation: &state.MutationRun{ExitCode: 1, Matched: true, BaseHash: hash}},
		"INV-002": {Command: "t2", Green: &state.CommandRun{ExitCode: 1, CodeHash: hash}},
	}}
	done := func() *HookOutput {
		t.Helper()
		_ = state.SaveBuildEvidence(root, id, ev)
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		return out
	}

	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "INV-002 not passing") {
		t.Fatalf("a carried invariant that no longer passes must block: %q %q", out.Decision, out.Reason)
	}
	ev.Falsifiers["INV-002"].Green = &state.CommandRun{ExitCode: 0, CodeHash: hash}
	if out := done(); out.Decision == "block" {
		t.Fatalf("a carried invariant green on the current code needs no mutation: %s", out.Reason)
	}
}

// Trial problem #66: nothing recorded that generated files (an OpenAPI
// document, client types) must be regenerated after the code they come
// from changed.  When the wireframe has a `generate` row, IMPLEMENT DONE
// needs a generated check on the current code, for every recipe type.
func TestImplementDone_GenerateRowNeedsAGeneratedCheck(t *testing.T) {
	root, id := setupImplementRoot(t)
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(
		"## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n"+
			"| src/a.go | create | - | the code |\n"+
			"| gen/api.json | generate | src/a.go | the contract (generator: `mkdir -p gen && cp src/a.go gen/api.json`) |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0644)
	recordImplHash(t, root, id)

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if out.Decision != "block" || !strings.Contains(out.Reason, "bts check generated "+id) {
		t.Fatalf("a generate row with no generated check must block: %q %q", out.Decision, out.Reason)
	}
}

// The generated check counts only while the code and the generated files
// are as they were when the generators ran: a code change or a hand edit
// of a generated file makes it stale (trial problem #66).
func TestImplementDone_GeneratedCheckMustBeCurrent(t *testing.T) {
	root, id := setupImplementRoot(t)
	_ = os.WriteFile(filepath.Join(state.RecipeDir(root, id), "wireframe.md"), []byte(
		"## File Structure\n\n| File | Action | Depends On | Responsibility |\n|---|---|---|---|\n"+
			"| src/a.go | create | - | the code |\n"+
			"| gen/api.json | generate | src/a.go | the contract (generator: `make api`) |\n"), 0644)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0755)
	_ = os.MkdirAll(filepath.Join(root, "gen"), 0755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "gen", "api.json"), []byte("{}\n"), 0644)

	record := func() {
		t.Helper()
		recordImplHash(t, root, id)
		code, _ := engine.CodeHash(root, id)
		_, files, err := engine.GeneratedFiles(root, []string{"gen/api.json"})
		if err != nil {
			t.Fatal(err)
		}
		_ = state.SaveBuildEvidence(root, id, &state.BuildEvidence{Generated: &state.GeneratedRun{
			Runs:  []*state.CommandRun{{Command: "make api", ExitCode: 0, CodeHash: code}},
			Files: []string{"gen/api.json"}, FilesHash: files, CodeHash: code,
		}})
	}
	done := func() *HookOutput {
		t.Helper()
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "<bts>IMPLEMENT DONE</bts>"})
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		return out
	}

	// The passing case comes last: a passing IMPLEMENT DONE completes the
	// recipe, and the hook does not judge a completed one again.
	record()
	_ = os.WriteFile(filepath.Join(root, "gen", "api.json"), []byte("{\"edited\": true}\n"), 0644)
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "never edited by hand") {
		t.Fatalf("a hand edit after the check must block: %q", out.Reason)
	}

	record()
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n\nconst X = 1\n"), 0644)
	recordImplHash(t, root, id)
	if out := done(); out.Decision != "block" || !strings.Contains(out.Reason, "code changed after the generators") {
		t.Fatalf("a code change after the check must block: %q", out.Reason)
	}

	record()
	if out := done(); out.Decision == "block" {
		t.Fatalf("a current generated check must pass: %s", out.Reason)
	}
}

// writeFinal replaces final.md and returns the content hash that a verify
// round over it records.
func writeFinal(t *testing.T, root, id, body string) string {
	t.Helper()
	p := filepath.Join(state.RecipeDir(root, id), "final.md")
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	h, ok, err := state.FileContentHash(p)
	if err != nil || !ok {
		t.Fatalf("hash final.md: %v %v", ok, err)
	}
	return h
}

// Trial problem #45: the one review absorbs a fix. A full pass found a
// major; the fix edited final.md; a clean delta review of the change
// counts for build_review_clean, and the blind stop no longer calls the
// reviewed final.md dirty.
func TestBuildSpecDone_ACleanDeltaReviewAbsorbsAFix(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	v1 := writeFinal(t, root, id, "# Build spec\n\n## 3. Boundary contracts\nold\n")
	v2 := "# Build spec\n\n## 3. Boundary contracts\nfixed: the relay retries once\n"
	h2 := writeFinal(t, root, id, v2)
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Major: 1, DocHash: v1, Status: "continue"},
		{Iteration: 2, Doc: "final.md", FullPass: false, MinorResolvable: 1, DocHash: h2, Status: "continue"},
	})

	out, err := NewStopHandler().Handle(&HookInput{CWD: root, StopHookContent: "no marker"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Decision == "block" {
		t.Fatalf("a clean delta review covers the edited final.md; the blind stop must not call it dirty: %s", out.Reason)
	}
	if out := buildDone(t, root); out.Decision == "block" {
		t.Fatalf("a clean delta review after the full one must satisfy build_review_clean: %s", out.Reason)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Phase != "finalize" {
		t.Fatalf("phase must be finalize, got %q", r.Phase)
	}
}

// The delta path has limits: a full pass is required at least once, a
// delta that finds a critical or major sends final.md back to a full pass,
// and an edit after the delta needs another review.
func TestBuildSpecDone_TheDeltaPathHasLimits(t *testing.T) {
	root, id := setupBuildRoot(t)
	recordEvidence(t, root, id, 0, "INV-001", "INV-002")
	v1 := writeFinal(t, root, id, "# Build spec\nv1\n")

	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: false, DocHash: v1, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "only delta reviews") {
		t.Fatalf("delta reviews with no full pass must not count, got %q %q", out.Decision, out.Reason)
	}

	h2 := writeFinal(t, root, id, "# Build spec\nv2\n")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, MinorResolvable: 2, DocHash: v1, Status: "continue"},
		{Iteration: 2, Doc: "final.md", FullPass: false, Major: 1, DocHash: h2, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "found 0 critical and 1 major") {
		t.Fatalf("a delta that finds a major must block, got %q %q", out.Decision, out.Reason)
	}

	// Fixing that major and running another clean delta is not enough: the
	// fix already reached past its sections once.
	h3 := writeFinal(t, root, id, "# Build spec\nv3\n")
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, MinorResolvable: 2, DocHash: v1, Status: "continue"},
		{Iteration: 2, Doc: "final.md", FullPass: false, Major: 1, DocHash: h2, Status: "continue"},
		{Iteration: 3, Doc: "final.md", FullPass: false, DocHash: h3, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "at full scope") {
		t.Fatalf("after a delta found a major, only a full pass counts, got %q %q", out.Decision, out.Reason)
	}

	// A clean delta, then another edit with no review of it.
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Major: 1, DocHash: v1, Status: "continue"},
		{Iteration: 2, Doc: "final.md", FullPass: false, DocHash: h3, Status: "continue"},
	})
	writeFinal(t, root, id, "# Build spec\nv4\n")
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "changed after its review") {
		t.Fatalf("an edit after the delta review must block, got %q %q", out.Decision, out.Reason)
	}

	// A delta that recorded no revision cannot say what it read.
	writeVerifyLog(t, root, id, []state.VerifyLogEntry{
		{Iteration: 1, Doc: "final.md", FullPass: true, Major: 1, DocHash: v1, Status: "continue"},
		{Iteration: 2, Doc: "final.md", FullPass: false, Status: "continue"},
	})
	if out := buildDone(t, root); out.Decision != "block" || !strings.Contains(out.Reason, "recorded no revision") {
		t.Fatalf("a delta with no doc_hash must block, got %q %q", out.Decision, out.Reason)
	}
}
