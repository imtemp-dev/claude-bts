---
paths:
  - ".bts/**"
authoritative_for:
  - phase_lifecycle
  - completion_markers
  - mandatory_rules
---

# BTS Recipe Protocol

## Development Lifecycle

bts maps to a standard development process:

```
Requirements → Planning → Design → Implementation → Verification → Release
     ↓            ↓         ↓           ↓                ↓           ↓
  discover     vision    blueprint   implement        test+review   sync+status
  (intent)    roadmap    (spec)      (code)          prove         (complete)
               scope
```

### Phase Flow

```
discovery → scoping → research → domain-model → architect → wireframe → draft ←→ adaptive loop → finalize
                                                                             ↓
                                              implement → test → prove (able to fail, interrogate, drive the app) → review → sync → status → complete
```

domain-model and architect run in blueprint and build recipes.  A build recipe replaces the draft loop with skeleton → falsify → one review.

### Recipe Types and Their Lifecycle

| Recipe | Phases Used | Output |
|--------|-------------|--------|
| build | scoping → research → domain → architect → wireframe → skeleton → falsify → one review → finalize → implement → test → prove → review → sync → complete | build spec (final.md) + skeleton + falsifiers + code |
| blueprint | discovery → scoping → research → domain → architect → wireframe → adaptive loop → finalize → implement → test → prove → review → sync → complete | Level 3 spec + code |
| design | research → adaptive loop → finalize (→ implement → test → prove → review → sync → complete, via /bts-implement when the design is to be built here) | Level 2 design doc (+ code) |
| analyze | research → adaptive loop → finalize | Level 1 analysis doc |
| fix | diagnose → fix-spec → reproduce → expert review → verify → confirm → implement → test → prove → review → complete | fix-spec.md + code |
| debug | perspectives → cross-reference → hypothesis → draft → verify → finalize → implement → test → prove → review → sync → complete (via /bts-implement) | debug spec + code |

### Choosing a recipe type

Pick by what the work must deliver, top row first; the first that fits wins.

| The work is | Type |
|---|---|
| behaviour that is wrong against what was intended, with a symptom you can reproduce | fix |
| a bug whose cause one reading of the code does not show (intermittent, spread across modules) | debug |
| a feature or a behaviour change built here, where the code can be compiled and tested: new code, or a change to committed code | build |
| a prose spec someone else builds from, or a subject nothing here can compile or run yet (a protocol between teams, a schema another service owns) | blueprint |
| a design document, with no implementation planned (one can follow here through `/bts-implement`) | design |
| understanding an existing system, with no change | analyze |

A change that adds or alters intended behaviour is build, not fix, even when it touches only committed code.  Say the type you picked and the row that decided it.

### Project-Level Documents

These persist across recipes and provide continuity:

| Document | Created | Updated | Purpose |
|----------|---------|---------|---------|
| intent.md | /bts-discover | per-recipe | Why this feature exists |
| vision.md | blueprint scoping | direction changes | Final product vision |
| roadmap.md | blueprint scoping | recipe completion | Ordered recipe sequence |
| project-map.md | /bts-status | recipe completion | Layer overview |
| project-status.md | /bts-status | recipe completion | All recipes status |

## Adaptive Loop

Recipes use an adaptive loop, NOT a fixed sequence:

```
ASSESS → decide action → execute → VERIFY (mandatory) → ASSESS → ...
```

/assess determines what to do next based on the document's current state and level.

## Mandatory Rules

Each rule below carries a `{gate: ...}` tag indicating how it is enforced.
- `hard` — a deterministic mechanism (stop hook, validator, CLI gate) blocks
  progress when violated. Listed in `engine/gate_registry.go`.
- `invariant` — a domain-level check fails and surfaces as a critical
  finding in `bts verify`.
- `practice` — a heuristic. Not machine-enforced; violations are surfaced
  as major/minor findings but do not block completion.

When context or time is tight, `hard` gates MUST be upheld first;
`practice` items are negotiable.

1. **Check for resume first**: `bts recipe status` before starting any recipe. {gate: practice}
2. **Edit draft.md in place**: Use Edit tool for incremental modifications, not full rewrites. {gate: practice}
3. **VERIFY after every modification** of a spec document during the spec phases: no exceptions there.  This includes post-debate fixes.  After implementation starts, sync's edits to final.md record what the tested code does and get `bts validate`, not another review round. {gate: hard}
4. **Log every action**: `bts recipe log {id}` after every step. {gate: hard}
5. **Prove by runs, not by simulation**: simulation was removed.  Behaviour is shown after implementation by the prove stage: every falsifier fails with its guard broken (`falsifiers_able_to_fail`), adversaries must reproduce what they find (`interrogate_clean`), and user journeys are driven through the real app (`app_proven`). {gate: hard}
6. **Debate uncertain choices**: Don't guess. Use /debate for technology decisions. {gate: practice}
7. **Adjudicate every debate**: After /debate, ALWAYS run /adjudicate to evaluate the conclusion. Never accept a debate result without adjudication. {gate: hard}
8. **Sync-check before finalizing**: All debates reflected, all gaps resolved, all drafts verified. {gate: hard}
9. **Run /bts-status at finalization**: Every recipe calls bts-status before completion to update roadmap, project-status, and project-map; a feature item's recipe reports in chat and leaves those project-wide files to the base branch (the PreToolUse hook refuses its writes to them, bts #173). {gate: hard}
10. **Domain model precedes wireframe** (blueprint/design types): `domain.md` must exist and pass the invariant-owner check before `/bts-wireframe` runs. {gate: invariant}
11. **One batch, one round**: verify and audit run in one concurrent batch and are recorded as ONE verify-log entry with `bts recipe log --merge`. {gate: practice — `bts recipe log` notes a partial-dimension round, and completion refuses it}
12. **Defend before IMPROVE** (blueprint type): when a round records critical or major findings, run `/bts-defend` on the ledger and dismiss only on its cited evidence before improving. {gate: practice}

## Human Intervention

The loop runs automatically. It pauses ONLY for:
- **[DECISION REQUIRED]**: Human must choose between alternatives
- **[CONVERGENCE FAILED]**: Same issues after N iterations
- **[DEBATE DEADLOCK]**: Experts can't agree after 3 rounds

**[ROUND CAP]** does not pause it: tell the user, then follow the order
`bts recipe log` printed (`bts-verification-protocol.md § Convergence`).
If the order had you grant overrides, say plainly to the user that you
granted them yourself because the round cap was reached, that nobody
approved them, and that the open findings are in final.md's Known
Uncertainties; do not call them approved.

## Completion

The stop hook decides each completion marker and refuses it while any gate
listed under it fails.  This section is authoritative for which gates each
marker has; the owning skill says how to meet each one.  The IDs are the
gate registry's, and `bts recipe override list --gates` shows the ones a
recorded override can pass.  `bts recipe override grant` refuses one for a
gate no marker of the recipe's type lists, or whose markers the recipe is
already past: its completion gates would never read it.  A marker the
recipe's type does not complete with, DONE once the recipe is past
finalize, and IMPLEMENT DONE while the recipe is still in its spec loop
are refused with nothing checked or completed.  A recipe `bts recipe
status {id}` shows as `DONE: moved past without its gate` is the
exception: DONE's gate still runs on it in an implement phase, and in
finalize, which no marker reaches, it takes the command status prints to
put the recipe back in its spec loop first.

### Spec Completion
`<bts>DONE</bts>` on a blueprint, design, analyze or debug recipe.  First,
no decision waits on the user, verification.md and the verify log exist,
and no `[!BTS-BLOCK]` comment is open.  Then:
- `verification_not_passed`: the spec's last verify round left critical=0, major=0, minor_resolvable=0
- `convergence_budget`: that round is not marked failed
- `full_pass_before_final`: it was a full-document pass, not a scoped delta
- `all_dimensions_before_final`: it ran both verify and audit
- `revision_recorded_before_final`: it recorded the document's revision (doc_hash)
- `replicated_clean_pass`: `verify.confirm_passes` clean rounds on that same revision
- `absence_is_not_closure`: no finding in the ledger is still owed
- `verify_after_modification`: no verified document changed or was deleted since its last round (rule 3)
- `final_is_verified_draft`: final.md is the text the last round read, differing only under `## Known Uncertainties`
- `deferred_minors_declared`: every deferred minor is a Known Uncertainties entry
- `falsifier_assigned`: blueprint only; every invariant names its falsifier
- `sync_check_before_final`: blueprint only; a sync-check passed after the last draft edit (rule 8)

The hook then sets phase=finalize and level=3.0 itself.

### Build Spec Completion
`<bts>DONE</bts>` on a build recipe.  First, no decision waits on the
user, final.md exists, and build-evidence.json and domain.md are readable.
Then, in this order:
- `skeleton_builds`: the last `bts check build` passed on the code as it is now
- `falsifiers_red`: every invariant domain.md introduces has a falsifier recorded failing on the skeleton
- `carried_green`: every `[carried]` invariant's existing test is recorded passing there
- `scope_coverage`: every In Scope item has its row in final.md's Scope coverage
- `build_review_clean`: one full review of final.md left no critical or major, and final.md is unchanged since or covered by a clean delta review; at the round cap, the stop's order grants it on the text the last round read
- `build_verify_clean`: express recipes, in place of `build_review_clean`; `bts verify` of final.md as it is now finds no critical or major

### Implementation Completion
`<bts>IMPLEMENT DONE</bts>` on a blueprint, build, design or debug recipe:
- `spec_before_code`: tasks.json exists, and every task is `done` or `skipped` (none `blocked` or `pending`)
- `test_after_implement`: test-results.json shows status=pass
- `tests_cover_current_code`: those tests ran on the code as it is now
- `falsifiers_green`: build only; every invariant's falsifier passes on the current code
- `falsifiers_able_to_fail`: build only; every introduced invariant's falsifier failed with its guard broken
- `generated_current`: the wireframe's generate rows were regenerated on the current code
- `interrogate_clean`: a verified interrogate run, with every reproduced finding fixed or waived
- `app_proven`: every planned user journey driven through the real app or deferred with an owner, or the change has no user-facing surface
- `review_before_done`: review.md exists
- `review_criticals_proven`: every critical in review.md carries the run that shows it
- `sync_after_test`: deviation.md exists
- `uncertainties_resolved`: every Known Uncertainties entry says Resolved [L4|L5]:, Diverged: or Still-unknown:
- `deviation_driver_required`: every deviation.md row has an ID, a Driver and a Severity
- `modify_scope_respected`: every declared modify scope names symbols that exist in its file

deviation.md's content is a **report**: deviations and not-implemented items
are recorded for follow-up and do not block completion.  Its existence is
`sync_after_test`, and its rows' shape is `deviation_driver_required`.

### Fix Completion
`<bts>FIX DONE</bts>` on a fix recipe, once fix-spec.md exists:
- `verify_after_modification`: the verified fix-spec.md is there and unchanged since its last round
- `test_after_implement`: test-results.json shows status=pass
- `tests_cover_current_code`: those tests ran on the code as it is now
- `interrogate_clean`: as for implementation
- `app_proven`: as for implementation

As at IMPLEMENT DONE, `interrogate_clean` and `app_proven` take a recorded
override when the user decides to finish without the interrogate round or
the drive; the other three do not.

The hook does not check review.md for a fix: the fix skill's Step 10 review
is a practice step.  Fix recipes implement code directly (not via
/bts-implement), so the implementation gates on tasks, review, sync,
uncertainties and deviations do not apply.  fix-spec.md is the
authoritative document, not final.md.

### Follow-up After Completion
After a recipe reaches `complete`, its deviation.md feeds the next cycle:
- Not-implemented items → new recipe or manual fix
- Deviations → bug fix or spec update
- The spec (final.md) stays alive — it evolves through follow-up work

### Roadmap Progression
If `.bts/specs/roadmap.md` exists:
- The recipe's roadmap item is marked done (stop hook + /bts-status)
- Session-start hint shows the next pending item
- The next /bts-recipe-blueprint scoping reads roadmap context automatically
