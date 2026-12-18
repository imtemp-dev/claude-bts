---
name: bts-implement
description: >
  Implement code from a finalized Level 3 spec (final.md). Uses an adaptive loop
  with build verification — the same ASSESS→action→VERIFY pattern as spec creation.
user-invocable: true
allowed-tools: Read Write Edit Grep Glob Bash Agent AskUserQuestion mcp__context7__resolve-library-id mcp__context7__get-library-docs
argument-hint: "[recipe-id]"
---

# Implementation: final.md → Working Code

Implement the spec for recipe: $ARGUMENTS

## Settings

Read `.bts/config/settings.yaml` for project-specific limits.
Use settings values if present, otherwise use defaults noted in each step.

## Prerequisites

0. **Resolve recipe ID**: If `$ARGUMENTS` is empty or not a recipe ID,
   run `bts recipe status` to find the active recipe. Use its ID for
   all `{id}` references below. If no active recipe → "No active recipe. Run /recipe blueprint first."

1. Verify final.md exists:
   ```bash
   ls .bts/specs/recipes/{id}/final.md
   ```
   If not found → "Run /recipe blueprint first."

2. Verify spec quality gate. The bar is the one the stop hook applied at
   `<bts>DONE</bts>`, and it depends on the recipe type (`Type:` in
   `bts recipe status {id}`):
   - **blueprint** (and any type other than build): the round the stop
     hook judged is the spec document's own last round in
     `verify-log.jsonl`: the last entry whose `doc` is `draft.md`, else
     the log's last entry.  It has critical=0, major=0 and
     minor_resolvable=0 (minor_deferred may be > 0) and a status other
     than "failed": a clean "continue" round, such as a delta round,
     meets the bar as a "converged" one does, since DONE's other gates
     judged the evidence behind it.
     The bar is met too when the stop hook passed DONE under overrides
     recorded to finish with that round's findings open (at the round
     cap the session grants them itself, with the cap as the reason, and
     nobody approves them: `bts-verification-protocol.md` § Convergence):
     `bts recipe status {id}` lists, under `Passed under:`,
     `verification_not_passed` on that round's document (its `doc`) at
     DONE, and also `convergence_budget` on the same document when the
     round's status is "failed".  An item that ends "(not recorded
     whether applied)" counts: DONE passed before bts recorded which
     overrides it applied.  A move past DONE made by hand before bts
     recorded how each phase was set reads the same, and bts cannot tell
     the two apart, so this check counts it too.  One that ends "(moved
     past without its gate)" does not: the recipe was moved past DONE on
     the command line or by reconcile, and no gate read its spec.
   - **build**: the gate is `build_review_clean`: the last full review of
     `final.md` in `verify-log.jsonl` has critical=0 and major=0 and
     `final.md` is unchanged since, or the delta reviews after it found
     no critical or major and the last one read the current `final.md`.
     Minors do not hold a build recipe;
     they are fixed or carried to `/bts-sync`. Do not ask a build recipe
     for "converged".  The bar is met too when the review stopped (the
     round cap or the convergence budget) and the stop hook passed DONE
     under its override: `bts recipe status {id}` lists `build_review_clean`
     on `final.md` at DONE under `Passed under:`.  Its findings stay
     open in the findings ledger.
   - **build, express** (`Mode: express` in `bts recipe status {id}`): the gate
     is `build_verify_clean`: `bts verify .bts/specs/recipes/{id}/final.md`
     finds no critical or major.  An express recipe has no review of
     `final.md` in `verify-log.jsonl`; do not ask for one.
   - For every type, a move past DONE that no gate made does not meet the
     bar, whatever the round says: `bts recipe status {id}` shows it as
     `DONE: moved past without its gate`, with how the move was made.
     DONE's gate can still take the recipe and run its gates on the
     spec, and its pass is then the record.  Tell the user, then:
     - in an implement phase, end a turn with `<bts>DONE</bts>`;
     - in `finalize`, no marker reaches the recipe (the stop hook decides
       one only for an active recipe), so first put it back in its spec
       loop with the command status prints under that line
       (`bts recipe log {id} --phase <the phase it left>`), then end a
       turn with `<bts>DONE</bts>`.
     A verify loop that stopped itself has its order to DONE, which the
     gate's block prints.  Do not write tasks.json before DONE passes.
   - If the bar is not met (for any recipe but an express one, a missing
     verify-log means it is not) →
     "Spec not verified. Finish the recipe's review before implementing."
   - This prevents implementing from unverified or manually-created specs.

2a. **Spec confirmation.**  The move into implement (Step 1, item 6) is refused
   until the user has confirmed final.md: a resolved `spec-confirm`
   decision (`bts recipe decision list {id}`).  When the phase is
   `finalize` and there is none, put final.md in front of the user now,
   before any task is decomposed from it:
   - When `review.surface` in `.bts/config/settings.yaml` is `local` (the
     default), or `artifact` with the Artifact tool available, review it on
     the recipe's review page: `/bts-review-page {id} spec` adds the spec to
     the page (an express build's page is one drawing) and runs the
     rounds; its Confirm step records the confirmation.  Answer each
     round, and when an accepted proposal changes final.md, review the
     change as that skill says before the new version goes to the page.
   - Otherwise ask with AskUserQuestion: the parts and their files, each
     invariant with its owner and test, and the Known Uncertainties, in
     a few lines each, with "Confirm final.md as written" and "Change
     something" as options.  On a confirmation, `bts recipe confirm {id}
     spec --answer "<their words>"`; on a change, edit final.md, review
     the change as `/bts-review-page` § Update plan says for the spec,
     and ask again.
   - With no user to ask (a headless run), `bts recipe decision hold
     {id} --key spec-confirm --question "Confirm final.md as written?"`
     and stop; never write the user's words yourself.

3. Check recipe phase:
   ```bash
   bts recipe status {id}
   ```
   A step the user decided to finish without (§ When the user decides to
   finish early) counts as done when that output lists the step's gate
   under `Overrides:` (status lists an override only while it is in force
   on the code as it is now).  Read the rows
   below as if such a step's record were there, and skip the step
   wherever the steps reach it, on entry or after an earlier step ran.
   Check `bts recipe status {id}` again on reaching it: a step that changed
   the code makes the override stale, status no longer lists it, and the
   step runs.
   - `falsifiers_able_to_fail`: Step 5.2; treat every invariant as mutated
   - `interrogate_clean`: Step 5.4; read "interrogate.json verified" as true
   - `app_proven`: Step 5.45; read "prove.json" as there
   - `review_before_done`: Step 5.5; read "review.md exists" as true
   - `sync_after_test`: Step 6; read deviation.md as there

   A row that leads to a skipped step goes on to the next step in order.
   No override covers Step 5.7 (`uncertainties_resolved`): when the review
   is skipped this way, resolve each Known Uncertainty that lacks its line
   before Step 6 (before Step 7 when the sync is skipped too), whichever
   row sent you there.

   Then route by phase:
   - If phase is a spec-loop phase (any phase before "finalize" that is
     not one of the rows below, such as "verify", "improve" or
     "falsify") → the recipe has not passed DONE, and the move into
     implement is refused until it does.  Stop with "Recipe {id} is in
     phase {phase}, before DONE: finish its spec loop first."  Do not
     write tasks.json.
   - If phase is "finalize" → fresh start, go to Step 1
   - If phase is "implement" → resume from tasks.json (Step 3)
   - If phase is "test" → smart resume based on the prove stage's records:
     - test-results.json (pass) + interrogate.json verified + prove.json + review.md exists → Step 6 (sync)
     - test-results.json (pass) + interrogate.json verified + prove.json → Step 5.5 (review)
     - test-results.json (pass) + interrogate.json verified → Step 5.45 (drive the app)
     - build recipe, test-results.json (pass), and an invariant in
       build-evidence.json with neither `mutation` nor `not_mutable` → Step 5.2 (able to fail)
     - test-results.json (pass) → Step 5.4 (interrogate)
     - otherwise → Step 5 (test)
   - If phase is "review" → check review.md and Known Uncertainties:
     - review.md exists AND final.md has no "## Known Uncertainties" section
       OR every Uncertainty entry already carries a `Resolved [L4|L5]:` /
       `Diverged:` / `Still-unknown:` line → Step 6 (sync)
     - review.md exists AND at least one Uncertainty entry lacks a
       resolution line → Step 5.7 (resolve uncertainties)
     - review.md does not exist → Step 5.5 (review)
   - If phase is "sync" → Step 6
   - If phase is "status" → check completion requirements:
     - tasks done + test-results pass + review.md + deviation.md → skip to Completion
     - otherwise → Step 7

4. **Load design context**:
   - Read `domain.md` for the invariants and their owners, and
     `wireframe.md` for the decomposition, the flow and the recorded
     architect decision. The blueprint references these rather than
     restating them, so they are inputs here, not optional background.
   - Read scope.md for tech stack constraints and assumptions
   - Read project-map.md (at `.bts/specs/project-map.md`) for layer-specific
     build and test commands. When implementing files across multiple layers,
     use each layer's build command for verification (not a single global command).
   - Read the "## Known Uncertainties" section of final.md (if present).
     These are runtime-observable items deferred from spec verification — each
     entry has a finding description and a `Why-deferred:` observation that
     would confirm or deny it. Keep this list as an in-memory watch-list for
     Steps 5 (Test), 5.4 (Interrogate), 5.45 (Drive the app) and 5.5
     (Review). Do NOT treat them as implementation tasks; they are things to
     VALIDATE during the prove stage, not things to build.

## Resume Protocol

If tasks.json exists in the recipe directory:

1. **Anchor staleness** (Phase 9): run `bts validate`. If `task_anchor`
   errors (missing_anchor / orphan_anchor / duplicate_anchor /
   action_mismatch) appear, the final.md anchors have diverged from
   tasks.json either direction — re-decompose. This check runs first
   because mtime-based detection misses cases where both files were
   updated but drifted.
2. **Mtime staleness**: compare tasks.json `updated_at` with final.md
   modification time. If final.md is newer → use AskUserQuestion:
   - "Re-decompose tasks from updated spec" → go to Step 1 (fresh decomposition)
   - "Resume with existing tasks" → resume below

2. **Task status recovery**: Read tasks.json and find resume point:
   - `in_progress` tasks → the last session was interrupted mid-task. Read the actual file
     to assess how much was written. Complete or rewrite as needed.
   - `pending` tasks → start from the first pending task
   - All `done`/`skipped` → skip to Step 4

3. **Retry count preservation**: Each task's `retry_count` (total budget),
   `attempts_in_tier`, and `retry_tier` persist across sessions. Resume
   from the saved counts, not from 0. If a task has retry_count=7 and
   max is 8, it gets ONE more attempt before being blocked.

## Step 1: Task Decomposition

1. Read `.bts/specs/recipes/{id}/wireframe.md` — its **File Structure**
   table is the decomposition. Each row is `File | Action | Depends On |
   Responsibility`, which is exactly what a task needs.
2. Each row whose action is `create`, `modify` or `delete` becomes a
   task. Rows marked otherwise (`unchanged`) record a deliberate
   non-edit and are not tasks. A `generate` row is not a task either:
   never edit its file by hand. Its generator (the row's `generator:`
   command) rewrites it, through `bts check generated {id}` (Step 5 and
   Completion).
3. Take dependency order from the `Depends On` column. It was decided
   during /bts-architect against alternatives; do not re-derive it.
4. **Anchor every decomposition.** A File Structure row IS the anchor —
   its `File` and `Action` cells are the `{file} {action}` key. Every
   Task MUST carry `"anchor": "{file} {action}"` matching a row
   verbatim. `bts verify` enforces the mapping both ways: a task with no
   row, or a row with no task, is a critical finding.

   If a task genuinely has no row, the decomposition changed — add the
   row to `wireframe.md` (and re-run `bts verify wireframe.md`), rather
   than inventing a home for it in the spec.

   **Legacy recipes** anchored with `<!-- task-anchor: {file} {action} -->`
   comments in final.md keep working; the two sources are unioned. New
   work uses the table, because requiring a per-file section in the
   blueprint for every unit is what made blueprints transcriptions of
   the code.

   **Modify tasks declare scope at decomposition time (Phase 14).**
   When `{action}` is `modify`, the anchor MUST carry the authorized
   symbol list and the task mirrors it:
   ```
   <!-- task-anchor: src/auth/session.ts modify scope=validateToken,refreshSession -->
   ```
   plus `"modify_scope": ["validateToken", "refreshSession"]` on the
   task. Derive the list from the row's `Responsibility` cell and the
   contract the blueprint states for that unit — the symbols that must
   change for the invariant it owns to hold. A modify task without
   scope raises `modify_scope_required` (major) at `bts validate`,
   unless its file declares no symbols (config, docs, a dotfile);
   declared symbols absent from the target file raise
   `scope_symbol_missing` (critical) at IMPLEMENT DONE.

5. Save task list to `.bts/specs/recipes/{id}/tasks.json`:
   ```json
   {
     "recipe_id": "{id}",
     "started_at": "ISO8601",
     "updated_at": "ISO8601",
     "tasks": [
       {
         "id": "t-001",
         "file": "src/auth/types.ts",
         "action": "create",
         "status": "pending",
         "description": "Auth type definitions — see final.md Section 3.1",
         "anchor": "src/auth/types.ts create",
         "depends_on": [],
         "retry_count": 0,
         "last_error": ""
       },
       {
         "id": "t-002",
         "file": "src/auth/session.ts",
         "action": "modify",
         "status": "pending",
         "description": "Token refresh path — see final.md Section 3.2",
         "anchor": "src/auth/session.ts modify scope=validateToken,refreshSession",
         "modify_scope": ["validateToken", "refreshSession"],
         "depends_on": ["t-001"],
         "retry_count": 0,
         "last_error": ""
       }
     ]
   }
   ```

6. Update phase and log:
   ```bash
   bts recipe log {id} --phase implement --action implement --output tasks.json --based-on final.md --result "N tasks decomposed"
   ```
   It is refused while final.md is not confirmed (Prerequisites 2a).
   This is where a recipe other than build starts writing product code
   (a build recipe passed that point at its skeleton). When
   `.bts/config/settings.yaml` sets `implement.require_edit_go: true`,
   the command is refused until the user's go-ahead is recorded: ask the
   user, then `bts recipe decision hold {id} --key code-edit-go
   --question "Start writing product code for {id}?"` and, with their
   answer, `bts recipe decision resolve {id} code-edit-go --answer
   "<their words>"`, and run it again. `--force` does not pass it.

7. Validate:
   ```bash
   bts validate
   ```

## Step 2: Scaffolding

1. Create directories for all new files
2. Install dependencies if needed:
   - Node.js: `npm install` / `yarn add`
   - Go: `go mod tidy`
   - Python: `pip install` / `poetry add`
3. Create empty files or boilerplate as needed

**Environment check**: Run the build command once before writing any code.
If it fails with "command not found" or similar environment error → stop immediately
and report: "Build tool not available. Install [tool] before proceeding."
Do NOT proceed to task implementation if the build environment is broken.

## Step 3: Implementation Loop

**Reservations check**: If `.bts/specs/recipes/{id}/reservations.md` exists,
read it before starting. When implementing a file listed in the "Affected Files"
section, warn: "[RESERVATION] This area has unresolved concerns from debate:
{concern}. Proceed with extra caution."

For each task in dependency order:

**Dependency check**: If a task's `depends_on` includes a blocked or skipped task,
auto-skip it: `bts task status {id} {task-id} skipped --error "dependency blocked: {dependency-id}"`.

Every status move below goes through `bts task status`, never a hand edit
of tasks.json: `bts check task` rewrites the file after each run.

### ASSESS
- Read the task from tasks.json
- If status is `in_progress` → file may be partially written. Read the actual file
  and decide: complete the remaining parts, or rewrite from scratch.
- If status is `pending` → fresh start for this task
- Mark it started at once: `bts task status {id} {task-id} in_progress`

### IMPLEMENT
- Hold the contract the spec states; decide the rest here.
  `final.md` carries what code cannot cheaply falsify — invariants and
  their owners, boundary contracts, irreversible order, falsifiers. Those
  are binding. Function signatures, internal types and error plumbing are
  NOT in the spec by design: a compiler settles them in seconds, and
  specifying them in prose cost one measured recipe more verify rounds
  than writing the code would have taken. Choose them here, following
  the surrounding code.
- If a choice you are about to make would violate an invariant, change
  the choice — not the invariant. If the invariant itself is wrong, stop
  and say so; that is a spec change, not an implementation detail.
- **Modify scope (Phase 14)**: when `task.action == "modify"`, change
  the symbols listed in `task.modify_scope` (the same list that the
  final.md anchor carries after `scope=`; a `-name` entry is a symbol the
  task removes, and `__doc__` the module docstring). You may also add or change
  private module-level helpers and constants (a `_PATTERN`, an
  unexported func, a non-exported const) that only those symbols use,
  following the module's conventions: a pattern goes where the module
  keeps its other patterns, not inline to stay in scope. Imports and the
  module docstring follow from the change. Adding, removing, renaming or
  changing any other public symbol, or a private one that something
  outside the scope uses, is a scope violation; `bts check task` reports
  each one (`scope_violation`, below).
  If a required change exceeds scope:
    1. Stop work on the task.
    2. Mark it blocked: `bts task status {id} {task-id} blocked --error "scope_expansion: needs {new_symbols}"`.
    3. Defer to the user — either widen the anchor's `scope=` list in
       final.md (and mirror it in `task.modify_scope`) or split the
       task into two. Do not silently widen scope.
- For other actions, preserve unrelated code when modifying existing files.

### VERIFY
Run the project's build command:
```bash
# Detect and run appropriate build
# TypeScript: npx tsc --noEmit
# Go: go build ./...
# Rust: cargo check
# Python: python -m py_compile
```

**If build fails (Phase 15 retry ladder):**

1. Save the error message to a temp file `last_error.txt`, increment
   BOTH `retry_count` (total budget, never reset) AND `attempts_in_tier`
   (per-tier budget) in tasks.json, and persist `last_error` onto the task.
2. Ask the engine what to do next:
   ```bash
   bts retry next --recipe {id} --task {task-id} --json
   ```
   The response carries `{error_class, current_tier, next_tier, action,
   rationale, reset_attempts_in_tier}`.
   The engine reads `attempts_in_tier` to decide tier exhaustion —
   without the reset in step 4 below, upper tiers are skipped.
3. Execute the returned action:
   - `retry_inplace`    — fix in place, rebuild.
   - `strategy_switch`  — discard previous approach, try a different
     algorithm/API/data-structure. This is the behavior that was
     implicit in the pre-Phase-15 "stagnation check".
   - `spec_escalate`    — re-read the final.md block for this file,
     run `/bts-verify` focused on it. If the block needs additions,
     edit final.md (and re-validate the anchor).
   - `domain_escalate`  — run `/bts-verify domain.md` and confirm the
     invariant ownership for this file has not drifted. If it has,
     reconcile before continuing.
   - `architect_escalate` — invoke `/bts-architect escalate {id} {task-id}`
     to re-decompose the task. The architect may rewrite the anchor's
     scope= list, split the task into two, or update final.md.
   - `block`            — ladder exhausted:
     `bts task status {id} {task-id} blocked --error "retry_ladder_exhausted: {signature}"`,
     then move to the next task.
4. Persist the returned `next_tier` onto `task.retry_tier`. **If the
   response's `reset_attempts_in_tier` is `true`, set
   `task.attempts_in_tier` to 0** — each tier gets its own budget. Use
   the flag verbatim; do NOT recompute it by comparing tiers yourself
   (on the first failure the stored tier is 0 while the engine ran
   tier 1, and a hand-rolled `0 != 1` reset silently costs the ladder
   its architect-escalation tier). Append a one-line
   `task.escalation_notes` entry summarizing the transition
   (`tier N→M: {action} because {error_class}`).
5. Hard cap still applies: `retry_count >= settings.implement.max_build_retries`
   (default 8 — sized to cover the full ladder: 3+2+1+1+1) forces the
   block action regardless of the ladder's preference.

**If build passes:**
- `bts task status {id} {task-id} done` (it clears `last_error` and sets
  `updated_at`)

**MINI-CHECK (Phase 10)** — run before moving to next task:

```bash
bts check task --recipe {id} --task {task-id} --write
```

Interpret results:
  - 0 findings → continue to next task.
  - severity=major (e.g. import_drift) → persist via `--write` so the
    mid-run review (Step 5.5 / Phase 11) and final review can cite
    them. Do NOT flip the task to blocked — majors are advisory.
  - `scope_violation` (major) on a modify task: compared with the file
    as committed, the task changed a public symbol outside its
    `modify_scope`, or a private helper something outside the scope
    uses. Undo that part of the change, or, when the task really owns
    the symbol, follow the scope-expansion steps above. Leaving it is a
    finding the reviews will cite.
  - severity=critical (e.g. symbol_missing, owner_drift) → flip the
    task back: `bts task status {id} {task-id} pending --error "structure_critical: {detail}"`.
    These indicate spec-vs-code drift big enough to warrant rework.
  - `bts check task` exits 2 on critical, so shells checking `$?`
    see the failure.

- Move to next task.

**MID-RUN REVIEW (Phase 11)** — after each task transition, check the
mid-run cadence:

On (re)entry to the implementation loop, derive the counter from disk —
it is not persisted separately, so recompute instead of restarting at 0:
`completed_since_last_midrun` = number of `done` tasks whose id comes
after the end of the LAST `reviews/midrun-*.md` window (all done tasks
if no midrun file exists).

```
completed_since_last_midrun += 1
if settings.implement.midrun_review_every > 0 AND
   completed_since_last_midrun >= settings.implement.midrun_review_every:
    window = "{first-task-in-window}..{just-completed-task}"
    Use Skill("bts-review") with arguments: "--mid-run {window}"
    Read the resulting reviews/midrun-*.md. For each AGREED finding:
      - critical → flip task(s) back to pending with last_error
                   "midrun_critical: {short}" and restart the loop for
                   that window.
      - major    → append to per-task structure_findings.
      - minor    → log only.
    completed_since_last_midrun = 0
```

The counter resets after each mid-run run. When `midrun_review_every=0`
the entire block is skipped; the terminal Step 5.5 review still runs.

A build recipe (`bts recipe status {id}` shows type `build`) skips this block
too.  Its skeleton and falsify stages wrote most of the code before the
tasks, so the tasks close in one pass and no window of them matches a
stretch of new code.  The skeleton build, the falsifiers red then green,
mutation, interrogate and the terminal review check that code instead,
and `bts stats` expects no mid-run review for it.

**Crash safety**: tasks.json is the source of truth for implementation progress.
`bts task status` writes it on every status change. If the session
crashes, the next resume reads tasks.json and knows exactly where to continue.
No separate work-state save is needed during the loop — tasks.json IS the checkpoint.

### Log Each Task
```bash
bts recipe log {id} --action implement --result "task {task-id} done"
```

## Step 4: Checkpoint

Review task status:
- All `done` or `skipped` → continue to Step 5
- Any `blocked` → use AskUserQuestion ("N task(s) blocked. How to proceed?"):
  - "Skip blocked and continue" → `bts task status {id} {task-id} skipped` for each, continue
  - "Retry blocked tasks" → `bts task status {id} {task-id} pending --reset-retries` for each, go back to Step 3
  - "Stop and review" → stop and report blocked task details

> **Checkpoint**: Implementation tasks complete. Proceed directly to testing.
> Do NOT /clear — the test, prove-stage and review steps need implementation context.

## Step 5: Test

Update phase and run tests:
```bash
bts recipe log {id} --phase test
```

When `wireframe.md` has `generate` rows, run `bts check generated {id}`
first, so tests that read generated files (client types, a contract
document) see ones that match the code. It lists the files the
generators rewrote; read their diff, since it is part of the change.

Use Skill("bts-test") with arguments: {id}
The test skill will read final.md for test scenarios and tasks.json
for the list of implemented files.

**If tests fail** (bts-test does not output `<bts>TESTS PASS</bts>`):
- Do NOT proceed to review. Stop here.
- Report: "Tests failed. Fix implementation and re-run /implement {id} to retry from Step 5."
- The recipe stays in phase "test" for resume.

## Step 5.2: Able to fail (build recipe)

Skip this step unless `bts recipe status {id}` shows type `build`.

A falsifier that has only failed on the skeleton (at "not implemented")
and passed on the code has never been seen failing for its invariant's
reason.  For each `INV-NNN` in domain.md that this recipe introduces (a
`[carried]` row needs no mutation: its guard is existing code the change
keeps, and its test only has to stay green):

1. Find the guard: the line or step in the code that enforces the
   invariant (a check, an order, an effect done exactly once).
2. Write a mutation that breaks only that guard (remove the check,
   reorder the step, skip the effect or do it twice), as a git-style
   patch.  Edit a scratch copy of the file, never the file itself:
   ```bash
   cp src/relay.py "$TMPDIR/relay.py"   # edit the copy
   diff -u --label a/src/relay.py --label b/src/relay.py src/relay.py "$TMPDIR/relay.py" > "$TMPDIR/INV-NNN.patch"
   ```
3. Run it in a copy of the project:
   ```bash
   bts falsifier mutate {id} --inv INV-NNN --patch "$TMPDIR/INV-NNN.patch" --expect "<the falsifier's test id>" [--setup "<dependency install>"] [--teardown "<reset>"]
   ```
   - Killed (the falsifier failed and printed the test id): next invariant.
   - "the falsifier passed with the guard broken": the test does not
     assert the invariant's outcome.  Strengthen the test, rerun
     `bts falsifier check {id}`, and mutate again.  Never weaken the
     mutation to make it pass.
   - "the --expect text was not in its output": the run failed somewhere
     else (import, another test, a file missing from the copy).  Break
     only the guard.  When it adds "No setup ran in the copy", or says
     "the run stopped for want of a dependency", the copy lacks its
     environment: give it one with `--setup` or `implement.setup_cmd`
     (below), not a new patch.
   - An invariant held by a type or a configuration, with no code guard:
     `bts falsifier mutate {id} --inv INV-NNN --not-mutable "<reason>"`.

   The copy holds what git lists: tracked files, and untracked ones git
   does not ignore.  It runs the project's setup first
   (`implement.setup_cmd`, else the feature's), which installs what an
   ignored virtualenv or `node_modules` held.  A falsifier that reads
   another ignored file (a local env file, generated configuration)
   fails there before it reaches the guard.  Bring the file in with
   `--setup`, which replaces the project's setup for this run (chain the
   two with `&&` when both are needed), by its absolute path in the
   project:
   `--setup 'mkdir -p .env.d && cp /abs/project/.env.d/test.env .env.d/'`.
   `--rerun` repeats each run's setup; `--rerun --setup "<command>"`
   replaces it for every run.

   The copy holds files, not what the falsifier's command reaches outside
   it.  A falsifier that resets a database other worktrees share builds
   it from the copy's migrations, so a mutated migration stays in that
   database after the run.  Give such runs a teardown that rebuilds it:
   `--teardown "<reset>"`, or `implement.teardown_cmd` (else the
   feature's, `bts feature setup <feature> --teardown "<reset>"`).  It
   runs in the copy after each run, with the mutation undone, and
   `--rerun` repeats it.  bts warns when a mutation changes a migration
   and no teardown runs.  Each command in the copy sees `$BTS_MUTATION`
   and `$BTS_RUN_ID`, so a falsifier can use a database of its own named
   after the run instead.  When a teardown fails, the run is still
   recorded and the command fails: run the teardown from the project
   before the next step.

A later code change (review fixes) makes the runs stale; the Completion
step reruns them.

## Step 5.4: Interrogate

Adversaries try to break the change, each in a private copy of the
project, and only findings a rerun proves survive (prove stage P3):

Use Skill("bts-interrogate") with arguments: {id}

It prepares the seats, spawns the adversaries, verifies their findings on
a fresh copy, and has you fix what reproduced (with a regression test) and
recheck.  Continue when `bts interrogate verify {id} --recheck` reports no
open finding.

## Step 5.45: Drive the app

Drive the user journeys this change touches through the real app, the way
a user does, and record each with its evidence (prove stage P2):

Use Skill("bts-prove") with arguments: {id}

It uses the project's `verify-<app>` skill (made once by
`/bts-verification-skill`), plans the journeys, drives each with `bts prove
run`, and defers with an owner what cannot run here.  Continue when `bts
prove status {id}` shows every journey driven or deferred.

## Step 5.5: Review

Update phase:
```bash
bts recipe log {id} --phase review
```

Use Skill("bts-review") (full mode, no arguments — uses tasks.json for scope).

After review.md is generated, read it and fix all [ACTIONABLE] critical
and major items:
- For each [ACTIONABLE] finding, modify the code to address it
- After all fixes, re-run tests: use Skill("bts-test") with arguments: {id}
  (bts-test skips generation, re-runs tests, updates test-results.json).
  This is not optional: the stop hook refuses a pass recorded before the
  last code change (`impl_hash`).
- If tests fail → fix and let bts-test retry loop handle it
- Do NOT re-run /review after fixes (review runs once per implementation)

If no actionable items, there is nothing to fix: log the review below and
go on to Step 5.7.

```bash
bts recipe log {id} --action review --output review.md --result "N critical, N major (N actionable)"
```

## Step 5.7: Resolve Known Uncertainties

If final.md has a "## Known Uncertainties" section (loaded in Prerequisites
Step 4), walk each entry now that tests, the prove stage and review have all
run. For each Uncertainty entry:

1. Check whether the test suite, the prove stage (falsifiers, interrogate,
   driven journeys) or review
   actually exercised the `Why-deferred:` observation.
2. Classify each entry inline in final.md by appending ONE line:
   - `Resolved [L4]: <observation>` — a run confirmed the expected
     behavior: name the test or command (`[L5]` when the app was driven,
     with the `bts prove` journey).  A review or reading that only says it
     looks right is not a resolution: the gate counts `Resolved` only with
     `[L4]` or `[L5]`.
   - `Diverged: <observation>` — actual behavior differs from what the
     spec assumed. The spec needs to be synced with reality in Step 6.
   - `Still-unknown: <reason>` — none of the phases exercised this path
     (e.g., requires a specific device, network condition, or user action
     that neither the tests nor a driven journey reach). Keep in the watch-list for
     post-deploy validation.
   - When the outcome differs by part, write one line per part with the
     part as a qualifier: `Resolved (reads) [L4]: <observation>` and
     `Still-unknown (writes): <reason>`.  The entry counts as its least
     settled part.  A qualifier goes in parentheses or after "for"
     (`Resolved for reads: …`); anything else before the colon is not a
     classification and the completion gate will not count it.
3. Do NOT delete entries. The Known Uncertainties section is a persistent
   audit trail showing which runtime concerns were raised and how they
   were addressed.
4. Run `bts validate`: it names each line written like a resolution that
   the completion gate will not count (`resolution_malformed`).  Fix
   those before logging.

Log:
```bash
bts recipe log {id} --action resolve-uncertainties --result "N resolved, N diverged, N still-unknown"
```

Diverged entries stay inline in final.md's Known Uncertainties section as
documentation of what changed during implementation. `bts-sync` compares
code against spec and generates deviation.md from code-vs-spec diff; it
does NOT inspect Known Uncertainties entries. The Completion step below
reports Diverged and Still-unknown counts so the user is alerted to both
kinds of runtime findings even though deviation.md won't list them.

## Step 6: Sync

Always run sync (even if deviation.md exists from a previous run — code may have
changed since then, and sync is idempotent), except a sync the user
decided to finish without: when `bts recipe status {id}` lists
`sync_after_test` under `Overrides:`, go to Step 7.

After tests pass, update phase and sync:
```bash
bts recipe log {id} --phase sync
```

Use Skill("bts-sync") with arguments: {id}

## Step 7: Status

After sync:
```bash
bts recipe log {id} --phase status
```

Use Skill("bts-status") with arguments: {id}

## Completion

When all steps are done:
- A check below whose gate `bts recipe status {id}` lists under `Overrides:`
  is for a step the user decided to finish without: skip it, since
  IMPLEMENT DONE passes that gate under the override, and name the step
  in the completion summary (§ When the user decides to finish early).
- Verify tasks.json shows all tasks as `done` or `skipped`
- Verify no `blocked` tasks remain (all resolved or skipped)
- Verify review.md exists (review has run; `review_before_done`)
- Verify deviation.md exists (sync has run; `sync_after_test`)
- If final.md has a "## Known Uncertainties" section, confirm every entry
  carries a `Resolved [L4|L5]:`, `Diverged:`, or `Still-unknown:` line from Step 5.7.
- In the completion summary, say for each invariant and each journey the
  highest level it reached (L4 a falsifier or test ran, L5 the app was
  driven) and name what was deferred and each drive kept by the user's
  word, with the files it was kept for.  Nothing in the summary claims more
  than its run shows.
- A build recipe (`bts recipe status {id}` shows type `build`): run
  `bts falsifier check {id}`. Every invariant's test, `[carried]` ones
  included, must pass on the code as it is now; the stop hook checks it
  (`falsifiers_green`).  Then run
  `bts falsifier mutate {id} --rerun`: every mutation from Step 5.2 must
  still make its falsifier fail on the current code
  (`falsifiers_able_to_fail`).  A run that stopped before its test (a
  setup step failed, or the output lacks the mutation's `--expect` test
  id) is no verdict and is not recorded; both commands name it with the
  end of its output.  Run the command again once the environment settles.
- A recipe whose `wireframe.md` has `generate` rows: after the last code
  change, run `bts check generated {id}`.  Every generator must exit 0
  and write its files, and neither the code nor those files may change
  afterwards; a hand edit of a generated file counts as a change
  (`generated_current`).
- Every recipe: run `bts interrogate verify {id} --recheck`.  No finding
  may be open on the current code; a waived one carries the user's reason
  (`interrogate_clean`).  When it says the code changed too much since the
  adversaries' copies (a new code file, or more than
  `interrogate.rescope_files` code files whose code changed), run the scoped round in `bts-interrogate`, After a large
  change; once `interrogate.max_rescope_rounds` scoped rounds are held it
  prints a notice instead, and no round is required.
- Every recipe: `bts prove status {id}` must show every journey driven on
  the current code, kept by the user's word, or deferred (`app_proven`).
  Rerun `bts prove run` for a journey with no file list driven before the
  last code change, and for one whose listed files changed since its
  drive.  An edit outside a journey's list holds it until it is driven
  again or the user says it need not be (bts-prove, Done).  In the
  completion summary, name each kept drive with its files.
- Output `<bts>IMPLEMENT DONE</bts>`
- Tell the user (plaintext, after the marker):
  > **Implementation complete** — `{id}` done.
  > Check `deviation.md` for any follow-up items (code-vs-spec drift).
  > If final.md has a Known Uncertainties section, separately report:
  >   - `Diverged:` entries — runtime behavior differs from spec assumption;
  >     these do NOT appear in deviation.md (sync only handles code-vs-spec),
  >     so call them out explicitly here.
  >   - `Still-unknown:` entries — not exercised by the tests or the prove stage;
  >     watch for these post-deploy.
  > Next: run `/bts-recipe-blueprint` to start the next roadmap item, or `/bts-recipe-fix` for any bugs.

If unresolved blocked tasks remain:
- Report which tasks are blocked and why
- Ask user for guidance

### When the user decides to finish early

The user may decide to finish without a step that is left: the interrogate
round, the drive, the review or sync, or a falsifier or mutation rerun.  Do
not cancel the recipe, and do not move its phase with `bts recipe log
--phase`: a cancelled recipe reads as abandoned, and a hand-moved phase
hides which steps never ran.  For each gate the decision leaves unmet,
record it, in the project's record language:

```bash
bts recipe override grant {id} --gate <gate> --no-findings --reason "<the user's decision>"
```

The gates are `falsifiers_green`, `falsifiers_able_to_fail`,
`interrogate_clean`, `app_proven`, `review_before_done` and
`sync_after_test`; each IMPLEMENT DONE block names its gate and the
command.  An override is pinned to the code as it is now, so a later code
change makes it stale.  Then output `<bts>IMPLEMENT DONE</bts>`, and say
in the completion summary which steps were skipped and why.  The tests,
generated files and the records' own consistency cannot be overridden.
