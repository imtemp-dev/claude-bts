---
paths:
  - ".bts/**"
authoritative_for:
  - execution_rules
  - task_state_machine
  - retry_limits
---

# BTS Implementation Protocol

## Execution Rules

Each rule below carries a `{gate: ...}` tag indicating enforcement.
See `bts-recipe-protocol.md § Mandatory Rules` for the taxonomy
(`hard` / `invariant` / `practice`).

1. **Spec before code**: Never start implementing without a finalized `final.md`. Run `/recipe blueprint` first. {gate: hard}
2. **Build verification is mandatory**: After writing each file, run the build. Do not proceed to the next file if the build fails. {gate: hard}
3. **Fix code, not spec**: During implementation, fix the code to match the spec. Only update the spec during the `/sync` step. {gate: practice}
4. **Test after implement**: Always run `/test` after implementation completes, on the code being completed: `bts test run` records `impl_hash`, and the stop hook refuses a pass the task files no longer match. {gate: hard}
5. **Sync after test**: Always run `/sync` after tests pass to keep spec and code aligned, unless the user decided to finish without it: then IMPLEMENT DONE passes `sync_after_test` under the override recorded for that (bts-implement § When the user decides to finish early). {gate: hard}
6. **Status tracking**: Update `tasks.json` after every file completion. Run `/status` at the end. {gate: hard}
7. **Phase transitions**: Update recipe.json phase at each lifecycle step via `bts recipe log {id} --phase <phase>`. {gate: hard}

## Prerequisites

| Skill | Requires |
|-------|----------|
| `/implement` | final.md exists, phase is "finalize" or "implement"; entering implement needs the user's confirmation of final.md (`spec-confirm`, `bts recipe confirm {id} spec`) |
| `/test` | tasks.json exists, all tasks done or skipped |
| `/sync` | test-results.json exists, status=pass |
| `/status` | No prerequisites (reads whatever exists) |

## Phase Lifecycle and Resume

```
finalize → implement → test → prove (able to fail, interrogate, drive the app) → review → resolve uncertainties → sync → status → complete
```

Able to fail runs for build recipes only.  The prove steps run in phase
`test`; resolving Known Uncertainties runs in phase `review`.

On resume, check recipe phase and skip completed sub-steps.  A sub-step
whose gate `bts recipe status {id}` lists under `Overrides:` counts as
completed, wherever the steps reach it: the user decided to finish without
it, and the gate passes under the override (bts-implement § When the user
decides to finish early).  A stale override is not listed, so its sub-step
runs.
- phase=implement → resume task loop
- phase=test → check test-results.json, skip the run if it passed on the current code; then each prove step (bts-implement Steps 5.2-5.45), skipped when its record already holds for the current code or its gate (`falsifiers_able_to_fail`, `interrogate_clean`, `app_proven`) is listed
- phase=review → check review.md, skip if it exists or `review_before_done` is listed; then resolve Known Uncertainties (Step 5.7), which no override passes (`uncertainties_resolved`)
- phase=sync → run sync (bts-implement Step 6) even when deviation.md exists, since the code may have changed since it was written; skip it only when `sync_after_test` is listed
- phase=status → run status only

`bts-recipe-protocol.md § Completion` lists every gate `<bts>IMPLEMENT DONE</bts>` checks.

## Resilience Rules

### Task State Machine
```
pending → in_progress → done
                     → blocked → skipped (user decision)
                              → pending (user retry)
```

- Set `in_progress` BEFORE starting work on a task (crash safety)
- Set `done` AFTER build passes
- Persist `retry_count`, `attempts_in_tier`, `retry_tier`, and
  `last_error` in tasks.json (survives compaction)
- Two counters, two jobs: `retry_count` is the TOTAL budget checked
  against `implement.max_build_retries` and is never reset;
  `attempts_in_tier` is the per-tier ladder budget and MUST be reset
  to 0 on every tier transition (bts-implement Step 3.4)

### Stagnation Detection
If `last_error` is substantially the same across consecutive retries:
- Do NOT repeat the same fix
- Try a fundamentally different approach
- If stuck, mark as blocked early (don't waste all 5 retries on the same error)

### Environment Fail-Fast
Before the first task, run the build command on the existing codebase:
- "command not found" → stop immediately, report missing tool
- Build errors in existing code → note them, proceed (they're not from our changes)

### Oscillation Detection (Test Loop)
Track which tests fail per iteration. If a test that was passing starts failing again:
- The fix for one test is breaking another
- Stop the loop, report the conflict
- Human intervention required

### Dependency Cascade
When a task is blocked:
- All tasks with `depends_on` referencing it → auto-skip
- Transitive: if t-003 depends on t-002 which depends on blocked t-001 → skip both

### Blocked Task Recovery
Users can recover blocked tasks:
- **Skip**: mark as `skipped`, proceed without it
- **Retry**: reset `retry_count` to 0, set status to `pending`, re-enter loop
- **Manual fix**: user fixes the code, then marks task as `done` manually

## CLI Usage

```bash
# Set phase + log action
bts recipe log {id} --phase implement --action implement --output tasks.json --result "5 tasks"

# Log task progress
bts recipe log {id} --action implement --result "task t-001 done"

# Transition to next phase
bts recipe log {id} --phase test
```

## State Files

Implementation artifacts go to `.bts/specs/recipes/{id}/`:
- `tasks.json`: task decomposition, progress, retry counts, errors
- `test-results.json`: test execution results
- `deviation.md`: spec↔code differences

Project-level status:
- `.bts/specs/project-status.md`: all recipes overview

## Max Retry Limits

Concrete values live in `.bts/config/settings.yaml` (`implement.max_build_retries`,
`implement.max_test_iterations`). The engine reads them via
`engine.LoadSettings`; skills and this protocol reference the keys, never
a literal number.

| Operation | Max Retries | On Failure |
|-----------|-------------|------------|
| Build per file | `settings.implement.max_build_retries` (persisted) | Mark task `blocked` |
| Test suite | `settings.implement.max_test_iterations` iterations | Report failures |
| Sync validation | 1 | Report deviations |
