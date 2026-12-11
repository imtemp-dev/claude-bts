package engine

import (
	"slices"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// HardGate is a deterministic enforcement point for a mandatory rule.
// Each entry pairs a stable ID used in rule frontmatter (e.g., "{gate:
// hard}" inline tags) with the source location that actually enforces it.
//
// Tests hold the registry to the code and to the rules, so the three
// cannot drift apart again (issue #23):
//   - TestGateRegistry_EnforcementResolves: every file and function an
//     Enforcement names exists;
//   - TestGateRegistry_MarkersMatchHandlers (internal/hook): the gates the
//     stop hook's completion handlers check are exactly the entries that
//     carry their marker;
//   - TestRecipeProtocol_CompletionListsNameEveryGate: bts-recipe-protocol.md
//     § Completion lists each of those gates under its marker;
//   - TestGateRegistry_TypeGuardsMatchRegistry (internal/hook): a gate a
//     handler checks only inside `if recipe.Type == "..."` carries exactly
//     those types in Types.
type HardGate struct {
	ID      string   // stable identifier cited in rule docs
	Markers []string // completion markers the stop hook refuses while this gate fails; nil for a gate that guards a command or is advisory
	// Types are the recipe types whose handler checks the gate, when the
	// handler checks it for some types only; nil for every type that
	// reaches its markers.
	Types       []string
	Rule        string // rule source (file:rule-number)
	Enforcement string // code location that enforces it
	Summary     string // one-line explanation
}

// The completion markers a gate can block, for HardGate.Markers.  A build
// recipe's <bts>DONE</bts> goes to a handler of its own with gates of its
// own, so it is a marker of its own here.
const (
	MarkerDone          = "DONE"           // <bts>DONE</bts>: internal/hook/stop.go:handleSpecDone
	MarkerBuildDone     = "DONE build"     // <bts>DONE</bts> on a build recipe: internal/hook/stop_build.go:buildSpecGate
	MarkerImplementDone = "IMPLEMENT DONE" // <bts>IMPLEMENT DONE</bts>: internal/hook/stop.go:handleImplementDone
	MarkerFixDone       = "FIX DONE"       // <bts>FIX DONE</bts>: internal/hook/stop.go:handleFixDone
)

// HardGates is the authoritative registry of machine-enforced rules.
var HardGates = []HardGate{
	{
		ID:          "verify_after_modification",
		Markers:     []string{MarkerDone, MarkerFixDone},
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 3",
		Enforcement: "internal/hook/stop.go:handleSpecDone + internal/hook/stop.go:handleFixDone (via state.DirtyVerifiedDocs)",
		Summary:     "Block DONE and FIX DONE while a verified document has changed since the revision its last verify round recorded, or is missing",
	},
	{
		ID:          "final_is_verified_draft",
		Markers:     []string{MarkerDone},
		Rule:        "bts-recipe-protocol.md §Completion",
		Enforcement: "internal/hook/stop.go:handleSpecDone (via engine.CheckFinalIsVerifiedDraft)",
		Summary:     "Block DONE while final.md is missing or differs, outside its ## Known Uncertainties, from the document the spec's last verify round read",
	},
	{
		ID:          "log_every_action",
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 4",
		Enforcement: "internal/cli/recipe.go:recipeLogCmd",
		Summary:     "Validator flags changelog gaps; log subcommand is the only way to append canonical entries",
	},
	{
		ID:          "adjudicate_every_debate",
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 7",
		Enforcement: "internal/engine/validator.go:validateDebates + internal/cli/doctor_drift.go:checkOrphanedProjectDebates",
		Summary:     "Every debate must carry a state file (debate.json) with a decided boolean and, when decided, a string conclusion — validated per debate ID across the recipe and project trees, and by `bts doctor` for project-tree debates that belong to no recipe",
	},
	{
		ID:          "sync_check_before_final",
		Markers:     []string{MarkerDone},
		Types:       []string{"blueprint"},
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 8",
		Enforcement: "internal/cli/sync_check.go (changelog append) + internal/hook/stop.go:handleSpecDone (pass-after-last-modification ordering gate, blueprint)",
		Summary:     "Block DONE unless a passing sync-check changelog entry postdates the last draft/improve/comment-apply action",
	},
	{
		ID:          "deferred_minors_declared",
		Markers:     []string{MarkerDone},
		Rule:        "bts-recipe-blueprint SKILL.md §Quality Rules 3b",
		Enforcement: "internal/hook/stop.go:handleSpecDone (via engine.CheckKnownUncertainties)",
		Summary:     "Block DONE when the last verify entry has minor_deferred>0 but the spec carries no ## Known Uncertainties (### U-NNN) entries",
	},
	{
		ID:          "status_at_finalization",
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 9",
		Enforcement: "internal/hook/stop.go:handleSpecDone",
		Summary:     "Completion sets phase=finalize which triggers the status flow",
	},
	{
		ID:          "spec_before_code",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-implement-protocol.md §Execution Rules rule 1",
		Enforcement: "internal/cli/recipe.go:checkPhasePreConditions(implement)",
		Summary:     "Phase transition into an implement phase refuses a recipe that has not passed DONE (--force passes), and to implement warns if final.md missing; stop hook blocks IMPLEMENT DONE without tasks.json",
	},
	{
		ID:          "build_verification",
		Rule:        "bts-implement-protocol.md §Execution Rules rule 2",
		Enforcement: "bts-implement/SKILL.md Step 3 + stop hook via test-results.json",
		Summary:     "Implementation skill runs build per task; stop hook requires test-results.status=pass",
	},
	{
		ID:          "test_after_implement",
		Markers:     []string{MarkerImplementDone, MarkerFixDone},
		Rule:        "bts-implement-protocol.md §Execution Rules rule 4",
		Enforcement: "internal/hook/stop.go:handleImplementDone + internal/hook/stop.go:handleFixDone",
		Summary:     "IMPLEMENT and FIX DONE blocked unless test-results.json exists with status=pass",
	},
	{
		ID:          "skeleton_builds",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, Skeleton",
		Enforcement: "internal/hook/stop_build.go:handleBuildSpecDone via engine.CheckSkeletonBuilds",
		Summary:     "Build recipe DONE blocked unless the last `bts check build` passed on the current code hash",
	},
	{
		ID:          "falsifiers_red",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, Falsify",
		Enforcement: "internal/hook/stop_build.go:buildSpecGate via engine.CheckFalsifiersRed",
		Summary:     "Build recipe DONE blocked unless every invariant domain.md introduces has a falsifier recorded failing on the current skeleton",
	},
	{
		ID:          "carried_green",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, Falsify",
		Enforcement: "internal/hook/stop_build.go:buildSpecGate via engine.CheckCarriedGreen",
		Summary:     "Build recipe DONE blocked unless every [carried] invariant in domain.md has its existing test recorded passing on the current skeleton (trial problem #41)",
	},
	{
		ID:          "scope_coverage",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, Build spec § 6 Scope coverage",
		Enforcement: "internal/hook/stop_build.go:buildSpecGate via engine.CheckScopeCoverage",
		Summary:     "Build recipe DONE blocked unless every In Scope item of scope.md has a row in final.md saying what holds it, or which resolved decision changed it (trial problem #103)",
	},
	{
		ID:          "build_review_clean",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, One review",
		Enforcement: "internal/hook/stop_build.go:buildReviewGate",
		Summary:     "Build recipe DONE blocked unless final.md had a full verify pass, and either that pass has no critical or major and final.md is unchanged since, or every delta pass after it has no critical or major and the last one covers final.md as it is now",
	},
	{
		ID:          "build_verify_clean",
		Markers:     []string{MarkerBuildDone},
		Rule:        "bts-recipe-build SKILL.md, Express mode",
		Enforcement: "internal/hook/stop_build.go:buildVerifyClean (express build recipes, in place of build_review_clean)",
		Summary:     "Express build recipe DONE blocked unless the mechanical `bts verify` of final.md, which the gate runs on final.md as it is now, finds no critical or major",
	},
	{
		ID:          "falsifiers_green",
		Markers:     []string{MarkerImplementDone},
		Types:       []string{"build"},
		Rule:        "bts-recipe-build SKILL.md, Implement",
		Enforcement: "internal/hook/stop_build.go:buildFalsifiersGreen (handleImplementDone, build recipes)",
		Summary:     "IMPLEMENT DONE blocked for a build recipe unless every invariant's falsifier, [carried] ones included, passed on the current code hash",
	},
	{
		ID:          "falsifiers_able_to_fail",
		Markers:     []string{MarkerImplementDone},
		Types:       []string{"build"},
		Rule:        "bts-implement SKILL.md, Step 5.2 Able to fail",
		Enforcement: "internal/hook/stop_build.go:buildFalsifiersAbleToFail (handleImplementDone, build recipes)",
		Summary:     "IMPLEMENT DONE blocked for a build recipe unless every invariant it introduces (not a [carried] one) has a falsifier that failed in its own test on a copy of the current code with the invariant's guard broken (bts falsifier mutate), or is recorded as not mutable",
	},
	{
		ID:          "generated_current",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-wireframe SKILL.md, Step 4 (generate rows)",
		Enforcement: "internal/hook/stop_build.go:generatedCurrent (handleImplementDone) via engine.CheckGeneratedCurrent",
		Summary:     "IMPLEMENT DONE blocked, for any recipe whose wireframe has generate rows, unless the last `bts check generated` ran every row's generator with exit 0 on the current code hash and the generated files are unchanged since",
	},
	{
		ID:          "interrogate_clean",
		Markers:     []string{MarkerImplementDone, MarkerFixDone},
		Rule:        "bts-implement SKILL.md, Step 5.4 Interrogate",
		Enforcement: "internal/hook/stop_build.go:interrogateClean (handleImplementDone, handleFixDone)",
		Summary:     "IMPLEMENT and FIX DONE blocked unless a verified interrogate run exists, every finding that failed again on a fresh copy is fixed on the current code or waived with the user's reason, and the code has not changed past the rescope rule (a new code file, or more than interrogate.rescope_files code files, 2 by default, whose code changed; comment-only changes and what a rebase brought in from upstream do not count) since the adversaries' copies without a scoped round on the change, until the recipe has held interrogate.max_rescope_rounds scoped rounds",
	},
	{
		ID:          "app_proven",
		Markers:     []string{MarkerImplementDone, MarkerFixDone},
		Rule:        "bts-implement SKILL.md, Step 5.45 Drive the app",
		Enforcement: "internal/hook/stop_build.go:appProven (handleImplementDone, handleFixDone)",
		Summary:     "IMPLEMENT and FIX DONE blocked unless every planned user journey was driven through the real app on the current code with its evidence, or deferred with a reason and an owner, or the change is recorded as having no user-facing surface",
	},
	{
		ID:          "tests_cover_current_code",
		Markers:     []string{MarkerImplementDone, MarkerFixDone},
		Rule:        "bts-implement-protocol.md §Execution Rules rule 4",
		Enforcement: "internal/hook/stop.go:testsCoverCurrentCode (handleImplementDone, handleFixDone)",
		Summary:     "IMPLEMENT and FIX DONE blocked when test-results.json records an impl_hash that the task files no longer match",
	},
	{
		ID:          "sync_after_test",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-implement-protocol.md §Execution Rules rule 5",
		Enforcement: "internal/hook/stop.go:handleImplementDone",
		Summary:     "IMPLEMENT DONE blocked unless deviation.md exists",
	},
	{
		ID:          "review_before_done",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-implement-protocol.md (implied by handleImplementDone)",
		Enforcement: "internal/hook/stop.go:handleImplementDone",
		Summary:     "IMPLEMENT DONE blocked unless review.md exists",
	},
	{
		ID:          "review_criticals_proven",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-review SKILL.md Step 4.2",
		Enforcement: "internal/cli/recipe.go (log --action review) + internal/hook/stop.go:reviewCriticalsProven",
		Summary:     "Logging a review, and IMPLEMENT DONE, refused when a critical in review.md's <bts-review-findings> block lacks the run (or, for security, the scenario) that shows it",
	},
	{
		ID:          "phase_transitions_logged",
		Rule:        "bts-implement-protocol.md §Execution Rules rule 7",
		Enforcement: "internal/cli/recipe.go:recipeLogCmd phase flag",
		Summary:     "Phase updates flow through the log command; metrics append captures every change",
	},
	{
		ID:          "tracked_status_writes",
		Rule:        "bts-implement-protocol.md §Execution Rules rule 6",
		Enforcement: "internal/engine/validator.go:validateTasksJSON",
		Summary:     "tasks.json schema validated; status enum forces the state machine",
	},
	{
		ID:          "uncertainties_resolved",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-implement/SKILL.md §Step 5.7 + §Completion + bts-schema.md final.md: Known Uncertainties",
		Enforcement: "internal/hook/stop.go:uncertaintiesResolved (handleImplementDone); bts validate names a malformed line early (internal/engine/uncertainty_checker.go:CheckUncertaintyResolutions)",
		Summary:     "IMPLEMENT DONE blocked unless every `## Known Uncertainties` entry carries Resolved [L4|L5]:/Diverged:/Still-unknown:",
	},
	{
		ID:          "task_anchor_coverage",
		Rule:        "bts-implement/SKILL.md §Step 1 + bts-schema.md tasks.json",
		Enforcement: "internal/engine/task_anchor_checker.go:CheckTaskAnchors + internal/engine/wireframe_file_table.go:ParseWireframeFileTable",
		Summary:     "Every Task.anchor must match a wireframe.md File Structure row (or a legacy `<!-- task-anchor: path action -->` in final.md); the reverse — every declaration has a task — is enforced against final.md when it carries any anchor, and against the wireframe table when it is the only source",
	},
	{
		ID:          "modify_scope_declared",
		Rule:        "bts-implement/SKILL.md §Step 3 IMPLEMENT (Phase 14)",
		Enforcement: "internal/engine/task_anchor_checker.go:CheckModifyScope",
		Summary:     "Action=modify tasks must declare ModifyScope and the final.md anchor must carry a matching scope= suffix",
	},
	{
		ID:          "modify_scope_respected",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-implement/SKILL.md §Step 3 IMPLEMENT (Phase 14)",
		Enforcement: "internal/hook/stop.go:handleImplementDone (via CheckModifyScope with projectRoot)",
		Summary:     "IMPLEMENT DONE blocked when declared scope symbols do not exist in the target file",
	},
	{
		ID:          "deviation_driver_required",
		Markers:     []string{MarkerImplementDone},
		Rule:        "bts-sync/SKILL.md §Step 5 (Phase 16)",
		Enforcement: "internal/engine/deviation_checker.go:CheckDeviationSchema + internal/hook/stop.go:handleImplementDone",
		Summary:     "Every deviation.md row must carry a unique ID, at least one Driver from the vocabulary, and a Severity",
	},
	{
		ID:          "recipe_state_normalized",
		Rule:        "bts-recipe-protocol.md §Completion (Phase 21)",
		Enforcement: "internal/hook/stop.go:handleSpecDone + internal/cli/recipe.go:recipeReconcileCmd",
		Summary:     "On DONE recipe.json level→3.0 and iteration←max(curr, last_verify); `bts recipe reconcile` recovers missed DONE",
	},
	{
		ID:          "verification_log_consistency",
		Rule:        "bts-verify/SKILL.md §Output + Phase 22",
		Enforcement: "internal/engine/validator.go:validateVerificationLogConsistency",
		Summary:     "verification.md <bts-findings> counts must match the last verify-log.jsonl entry",
	},
	{
		ID:          "findings_array_consistency",
		Rule:        "bts-verification-protocol.md §Finding Identity",
		Enforcement: "internal/engine/validator.go:ParseFindingsBlock",
		Summary:     "A <bts-findings> findings array must match the block's counts per severity and carry non-empty titles; a mismatch fails `bts recipe log` so a round cannot be recorded with an unusable ledger",
	},
	{
		ID:          "verification_not_passed",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Completion Evidence",
		Enforcement: "internal/hook/stop.go:handleSpecDone",
		Summary:     "Block DONE while the spec document's last verify round still reports critical, major or resolvable-minor findings",
	},
	{
		ID:          "convergence_budget",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Convergence",
		Enforcement: "internal/engine/convergence.go:EvaluateConvergence + internal/cli/recipe.go:recipeLogCmd",
		Summary:     "verify.max_iterations consecutive rounds without progress on (critical, major, minor_resolvable) marks the entry failed and stops the loop",
	},
	{
		ID:          "full_pass_before_final",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Completion Evidence",
		Enforcement: "internal/engine/completion_evidence.go:EvaluateCompletionEvidence + internal/hook/stop.go:handleSpecDone",
		Summary:     "Block DONE when the spec's last verify entry is a scoped delta pass rather than a full-document pass",
	},
	{
		ID:          "measurement_class_comparability",
		Rule:        "bts-verification-protocol.md §Measurement Strength",
		Enforcement: "internal/engine/convergence.go:NoProgressStreak + internal/state/recipe.go:StrengthClass",
		Summary:     "A round's triple is only compared against rounds that ran the same dimensions over the same scope, so a weaker instrument's smaller number cannot become a target no honest round can beat",
	},
	{
		ID:          "all_dimensions_before_final",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Completion Evidence",
		Enforcement: "internal/engine/completion_evidence.go:qualifyFailures + internal/cli/recipe.go:recipeLogCmd",
		Summary:     "A clean triple counts toward completion only when the round ran verify and audit; a clean result from one instrument is not evidence the others agree",
	},
	{
		ID:          "replicated_clean_pass",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Completion Evidence",
		Enforcement: "internal/engine/completion_evidence.go:EvaluateCompletionEvidence + internal/hook/stop.go:handleSpecDone",
		Summary:     "verify.confirm_passes consecutive qualifying clean rounds on the SAME recorded doc_hash are required before DONE; a single clean round is a sample, not a measurement",
	},
	{
		ID:          "revision_recorded_before_final",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Completion Evidence",
		Enforcement: "internal/engine/completion_evidence.go:qualifyFailures + internal/cli/doctor.go",
		Summary:     "A verify round with no doc_hash cannot be replicated against, so completion blocks and `bts doctor` reports the gap instead of the gate falling open silently",
	},
	{
		ID:          "gate_override_recorded",
		Rule:        "bts-verification-protocol.md §Gate Overrides",
		Enforcement: "internal/state/override.go + internal/hook/stop.go:overrideAllows",
		Summary:     "Proceeding past a hard gate requires a recorded override naming that one gate, enumerating the findings it excuses, and pinned to the revision it was granted on; it surfaces in status, doctor and stats while it is in force, and stays on the record of a completion marker passed under it",
	},
	{
		ID:          "absence_is_not_closure",
		Markers:     []string{MarkerDone},
		Rule:        "bts-verification-protocol.md §Finding Identity",
		Enforcement: "internal/state/findings.go:SyncFindings + internal/hook/stop.go:handleSpecDone",
		Summary:     "A finding that stops being reported goes to `unreported`, blocks DONE while it stays there, and closes only after a second silent round on an anchor that has stopped producing findings — so a restated finding cannot fold into `fixed` and read as progress",
	},
	{
		ID:          "per_document_verify_state",
		Rule:        "bts-verification-protocol.md §Convergence",
		Enforcement: "internal/state/recipe.go:VerifyEntriesForDoc + internal/hook/stop.go:handleSpecDone",
		Summary:     "Convergence is evaluated per verified document; a wireframe round can no longer satisfy or reopen draft.md's completion gate",
	},
}

// InvariantGates lists domain-level checks enforced via `bts verify`.
// They surface as critical findings but operate through the standard
// verification pipeline rather than a dedicated hook.
var InvariantGates = []HardGate{
	{
		ID:          "domain_before_wireframe",
		Rule:        "bts-recipe-protocol.md §Mandatory Rules rule 10",
		Enforcement: "internal/cli/recipe.go:checkPhasePreConditions(wireframe)",
		Summary:     "domain.md must exist for blueprint/design recipes before phase=wireframe (strict)",
	},
	{
		ID:          "invariant_single_owner",
		Rule:        "bts-domain-model/SKILL.md §Quality Gate",
		Enforcement: "internal/engine/domain_checker.go:CheckInvariantOwnership",
		Summary:     "Every invariant in domain.md §2 must have exactly one owner; duplicates raise critical",
	},
	{
		ID:          "falsifier_assigned",
		Markers:     []string{MarkerDone},
		Types:       []string{"blueprint"},
		Rule:        "bts-level-criteria.md §Level 3 falsifiers_assigned",
		Enforcement: "internal/engine/falsifier_checker.go:CheckFalsifierCoverage + internal/hook/stop.go:handleSpecDone",
		Summary:     "Every invariant a spec declares must name the test, probe or observation that would prove it false; agreement about prose is not evidence that anything was executed",
	},
	{
		ID:          "midrun_review_scheduled",
		Rule:        "bts-implement/SKILL.md §Step 3 MID-RUN REVIEW + settings.implement.midrun_review_every",
		Enforcement: "bts-implement/SKILL.md orchestrator (advisory — not hook-blocked)",
		Summary:     "Implementations above the configured task threshold should produce at least one reviews/midrun-*.md; monitored in Phase 17",
	},
	{
		ID:          "retry_ladder_respected",
		Rule:        "bts-implement/SKILL.md §Step 3 VERIFY retry block (Phase 15)",
		Enforcement: "engine.NextRetryDecision + `bts retry next` CLI (advisory — monitored in Phase 17)",
		Summary:     "Blocked tasks should have escalated through the ladder; tasks ending at tier<5 are flagged in monitoring as skipped escalations",
	},
}

// overridableGates are the hard gates `bts recipe override grant` accepts.
//
// Not every entry in the registry is here. A gate is overridable when
// the thing it protects is a judgement the operator can legitimately
// make differently — "these seven majors are false claims in
// justification prose and none of them changes a line of code" is such a
// judgement. Gates that protect the integrity of the RECORD rather than
// the quality of the work are not overridable: an override cannot make
// bts lie about what was verified, only about whether that was enough.
var overridableGates = map[string]bool{
	"verification_not_passed":        true,
	"absence_is_not_closure":         true,
	"convergence_budget":             true,
	"full_pass_before_final":         true,
	"all_dimensions_before_final":    true,
	"replicated_clean_pass":          true,
	"revision_recorded_before_final": true,
	"deferred_minors_declared":       true,
	// falsifier_assigned is a judgement about the document, exactly like
	// its sibling at stop.go step 2c. Leaving it out made it the only
	// DONE-blocking gate with no escape hatch: overrideFooter returns ""
	// for a gate the CLI would refuse, so the block message named no way
	// forward, and `override grant --gate falsifier_assigned` answered
	// "unknown gate". An invariant whose falsifier genuinely cannot be
	// named yet belongs in Known Uncertainties — but that is the
	// operator's call to record, not a wall.
	"falsifier_assigned": true,
	// The implement gates a user may decide to finish without: on
	// cool-crow the user said to close a recipe whose implementation was
	// complete and tests green, without the interrogate round or the
	// drive, and with none of these overridable the session cancelled a
	// finished recipe (trial problem #125).  They are about the code, so
	// a grant is pinned to its fingerprint (codePinnedGates).  The tests,
	// generated files and the records' own consistency stay hard.
	// interrogate_clean and app_proven also gate FIX DONE, and take the
	// same override there (issue #165).
	"falsifiers_green":        true,
	"falsifiers_able_to_fail": true,
	"interrogate_clean":       true,
	"app_proven":              true,
	"review_before_done":      true,
	"sync_after_test":         true,
	// A build recipe's review of final.md, at the round cap: the owner's
	// call that a capped build recipe goes on to DONE with the review's
	// findings open, as a capped blueprint does, instead of having no exit
	// (issue #209).  Pinned to the text final.md's last review round read
	// (finalReviewGates); only the review's findings and text checks take
	// it, the record's own consistency stays hard (stop_build.go).
	"build_review_clean": true,
}

// codePinnedGates are the overridable gates whose subject is the recipe's
// code rather than a document: an override is pinned to the code's
// fingerprint and goes stale when the code changes.
var codePinnedGates = map[string]bool{
	"falsifiers_green":        true,
	"falsifiers_able_to_fail": true,
	"interrogate_clean":       true,
	"app_proven":              true,
	"review_before_done":      true,
	"sync_after_test":         true,
}

// GatePinsCode reports whether an override of gate is pinned to the code.
func GatePinsCode(gate string) bool { return codePinnedGates[gate] }

// specFileGates are the overridable document gates whose subject is the
// spec as it is (final.md once it exists, else draft.md) rather than the
// text a verify round read: they judge what the spec declares.  Every
// other document gate judges the round (GateSubject).
var specFileGates = map[string]bool{
	"falsifier_assigned": true,
	// It reads the spec file's Known Uncertainties entries, and pinned a
	// grant to the round's document instead, which excused the spec file
	// whatever it said (issue #195).
	"deferred_minors_declared": true,
}

// GateReadsSpecFile reports whether gate judges the spec file as it is,
// rather than the text a verify round read.
func GateReadsSpecFile(gate string) bool { return specFileGates[gate] }

// finalReviewGates are the overridable gates whose subject is a build
// recipe's review of final.md: the text final.md's last review round read,
// not draft.md's round, which a build recipe does not write.
var finalReviewGates = map[string]bool{
	"build_review_clean": true,
}

// GateReadsFinalReview reports whether gate judges final.md's last review
// round.
func GateReadsFinalReview(gate string) bool { return finalReviewGates[gate] }

// IsOverridableGate reports whether gate accepts an override record.
func IsOverridableGate(gate string) bool { return overridableGates[gate] }

// findingGates are the overridable gates whose subject is a set of
// findings, so `override grant` wants --finding for them and
// --no-findings for the rest.
//
// Without the distinction every block message printed the same
// `--finding <F-...>` footer, including on the structural gates — and
// those fire on rounds with ZERO findings (a clean round that was a
// delta pass, or that nobody replicated). The documented escape hatch
// asked for an ID that could not exist, so it failed on first use.
var findingGates = map[string]bool{
	"verification_not_passed":  true,
	"absence_is_not_closure":   true,
	"convergence_budget":       true,
	"deferred_minors_declared": true,
	"build_review_clean":       true,
}

// GateExcusesFindings reports whether an override of gate should
// enumerate finding IDs (--finding) rather than declare that the gate is
// not about findings (--no-findings).
func GateExcusesFindings(gate string) bool { return findingGates[gate] }

// recipeScopedGates are the overridable gates that are not about any one
// document, so `override grant` cannot ask for --doc.
// simulate_at_least_once was the only one; it went with simulation itself.
var recipeScopedGates = map[string]bool{}

// GateIsDocumentScoped reports whether an override of gate must name the
// document it applies to. Everything about a verify round is
// document-scoped; a grant without --doc records no doc and no doc_hash,
// which matches every document at every revision and never goes stale —
// a permanent project-wide bypass filed under the command whose whole
// purpose is to keep bypasses narrow.
func GateIsDocumentScoped(gate string) bool {
	return overridableGates[gate] && !recipeScopedGates[gate] && !codePinnedGates[gate]
}

// OverridableGates returns the registry entries an override may name.
//
// Both registries are scanned. `bts recipe override list --gates` is the
// command every block message points at, so a gate listed only in
// InvariantGates would be grantable and undiscoverable at the same time.
func OverridableGates() []HardGate {
	var out []HardGate
	for _, g := range HardGates {
		if overridableGates[g.ID] {
			out = append(out, g)
		}
	}
	for _, g := range InvariantGates {
		if overridableGates[g.ID] {
			out = append(out, g)
		}
	}
	return out
}

// recipeMarkers are the completion markers each recipe type reaches, as
// bts-recipe-protocol.md's lifecycle table and § Completion state them,
// held to the rule by TestRecipeProtocol_CompletionNamesEachMarkersTypes.
// The stop hook refuses a marker the recipe's type does not reach
// (hook.markerRefused, issue #180).  A design detailed enough is
// implemented in its own recipe, through /bts-implement, as its skill
// says (the owner's call on #180).
var recipeMarkers = map[string][]string{
	"blueprint": {MarkerDone, MarkerImplementDone},
	"debug":     {MarkerDone, MarkerImplementDone},
	"design":    {MarkerDone, MarkerImplementDone},
	"analyze":   {MarkerDone},
	"build":     {MarkerBuildDone, MarkerImplementDone},
	"fix":       {MarkerFixDone},
}

// RecipeMarkers returns the completion markers a recipe of the given type
// reaches.  A type bts does not know, or none (a recipe written before
// types were recorded), gets every marker the stop hook would decide for
// it: only a build recipe's DONE goes to the build handler.
func RecipeMarkers(recipeType string) []string {
	if m, ok := recipeMarkers[recipeType]; ok {
		return m
	}
	return []string{MarkerDone, MarkerImplementDone, MarkerFixDone}
}

// gateEntry finds a gate in either registry.
func gateEntry(id string) (HardGate, bool) {
	for _, g := range HardGates {
		if g.ID == id {
			return g, true
		}
	}
	for _, g := range InvariantGates {
		if g.ID == id {
			return g, true
		}
	}
	return HardGate{}, false
}

// GateMarkersFor returns the completion markers at which a recipe of the
// given type has gate checked: the gate's markers that the type reaches,
// or none when its handler checks it only for other types (Types).
func GateMarkersFor(gate, recipeType string) []string {
	g, ok := gateEntry(gate)
	if !ok || (len(g.Types) > 0 && !slices.Contains(g.Types, recipeType)) {
		return nil
	}
	var out []string
	for _, m := range g.Markers {
		if slices.Contains(RecipeMarkers(recipeType), m) {
			out = append(out, m)
		}
	}
	return out
}

// GateAppliesTo reports whether a completion marker a recipe of the given
// type reaches checks gate.  `bts recipe override grant` accepted a fix
// recipe's override of review_before_done, which FIX DONE never checks,
// and status, doctor and stats then reported it in force (issue #176).
func GateAppliesTo(gate, recipeType string) bool {
	return len(GateMarkersFor(gate, recipeType)) > 0
}

// GateUncheckedWhy says why no completion marker a recipe of the given
// type reaches checks gate, for a refusal or a warning, or returns "" when
// one does.
func GateUncheckedWhy(gate, recipeType string) string {
	g, ok := gateEntry(gate)
	switch {
	case !ok:
		return "it is not a completion gate"
	case GateAppliesTo(gate, recipeType):
		return ""
	case len(g.Types) > 0 && !slices.Contains(g.Types, recipeType):
		return "the stop hook checks it only for " + kindOf(g.Types)
	}
	return "none of the completion markers " + RecipeKind(recipeType) + " reaches checks it"
}

// RecipeKind names a recipe by its type for a message: "a fix recipe",
// "an analyze recipe", or "a recipe with no type".
func RecipeKind(recipeType string) string {
	if recipeType == "" {
		return "a recipe with no type"
	}
	return kindOf([]string{recipeType})
}

// kindOf names recipes of any of the given types: "a blueprint recipe",
// "a blueprint or build recipe".
func kindOf(types []string) string {
	article := "a "
	if strings.ContainsRune("aeiou", rune(types[0][0])) {
		article = "an "
	}
	return article + strings.Join(types, " or ") + " recipe"
}

// OverridableGatesFor returns the IDs of the overridable gates the stop
// hook checks for a recipe of the given type.
func OverridableGatesFor(recipeType string) []string {
	var out []string
	for _, g := range OverridableGates() {
		if GateAppliesTo(g.ID, recipeType) {
			out = append(out, g.ID)
		}
	}
	return out
}

// MarkerPassed reports whether a recipe in the given phase is past a
// completion marker in its lifecycle, so its protocol does not print that
// marker again: DONE moves a recipe to finalize, after which come the
// implement phases; IMPLEMENT DONE and FIX DONE move it to complete.  (The
// stop hook would still decide a DONE printed in an implement phase, since
// it picks a handler by the marker's text.)  A cancelled recipe has passed
// nothing, and reaches no marker again.
func MarkerPassed(marker, phase string) bool {
	switch marker {
	case MarkerDone, MarkerBuildDone:
		return phase == "finalize" || phase == "complete" || state.IsImplementPhase(phase)
	case MarkerImplementDone, MarkerFixDone:
		return phase == "complete"
	}
	return false
}

// GatePassed reports whether a recipe is past every marker at which it
// has gate checked, so its lifecycle does not reach that gate again.  It
// is false for a gate the recipe never has checked.
func GatePassed(gate string, r *state.RecipeState) bool {
	markers := GateMarkersFor(gate, r.Type)
	for _, m := range markers {
		if !MarkerPassed(m, r.Phase) {
			return false
		}
	}
	return len(markers) > 0
}

// MarkerLabel is the marker's name for messages: DONE, IMPLEMENT DONE or
// FIX DONE, without the tags a session prints.  The stop hook matches a
// tagged marker anywhere in the last message, so output that carried one
// completed a stage when a session pasted it back (issue #204).
func MarkerLabel(marker string) string {
	return strings.TrimSuffix(marker, " build")
}
