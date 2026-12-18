---
paths:
  - ".bts/**"
authoritative_for:
  - json_schema
  - field_names
  - file_paths
---

# BTS File Schema Reference

When creating or updating files in `.bts/specs/`, you MUST follow these exact JSON schemas.
After creating or modifying any JSON file, run `bts validate` to verify compliance.

## manifest.json

```json
{
  "current_draft": "draft.md",
  "level": 2.5,
  "documents": {
    "research/v1.md": {
      "type": "research",
      "created_at": "2026-03-18T10:00:00Z"
    },
    "draft.md": {
      "type": "draft",
      "created_at": "2026-03-18T10:30:00Z",
      "based_on": ["research/v1.md"],
      "incorporates": ["debates/001-auth-strategy"],
      "verified_by": "verification.md"
    },
    "verification.md": {
      "type": "verification",
      "created_at": "2026-03-18T10:35:00Z"
    },
    "debates/001-auth-strategy": {
      "type": "debate",
      "created_at": "2026-03-18T11:00:00Z",
      "based_on": ["draft.md"]
    }
  }
}
```

Required fields:
- `current_draft` (string): path to the draft file (always `"draft.md"`)
- `level` (number): document level 0.0-3.0
- `documents` (object): keys are file paths, values are DocumentEntry objects

DocumentEntry required fields:
- `type` (string): one of "discover", "research", "scope", "domain", "architect-decision", "wireframe", "draft", "debate", "simulation", "verification", "implementation", "test-result", "deviation", "review", "final"; older recipes may carry "finalize" for final.md, which is still accepted, but `bts recipe log` records "final"
- `created_at` (string): ISO 8601 timestamp

DocumentEntry optional fields:
- `based_on` (array of strings): parent document paths
- `incorporates` (array of strings): debate/simulation paths incorporated
- `resolves` (array of strings): gap identifiers resolved
- `verified_by` (string): verification document path

Optional manifest fields (review-comment tracking):
- `open_comments` (object): map of doc filename → BTS callout count.
  Populated by `bts comment apply --finalize`.
- `blocking_comments` (object): map of doc filename → `[!BTS-BLOCK]`
  callout count. The recipe cannot finalize while sum > 0.

## recipe.json

```json
{
  "id": "r-001-oauth-auth",
  "type": "blueprint",
  "topic": "OAuth2 authentication",
  "phase": "verify",
  "iteration": 2,
  "level": 2.5,
  "started_at": "2026-03-18T10:00:00Z",
  "updated_at": "2026-03-18T12:00:00Z"
}
```

Required fields:
- `id` (string): unique recipe identifier
- `type` (string): "analyze", "design", "blueprint", "build", "fix", or "debug"
- `topic` (string): what the recipe is about
- `phase` (string): current phase — "discovery", "scoping", "research", "domain-model", "architect", "wireframe", "draft", "assess", "improve", "verify", "debate", "simulate", "audit", "skeleton", "falsify", "finalize", "cancelled", "implement", "test", "review", "sync", "status", "complete"
- `iteration` (number): current verify iteration count
- `level` (number): assessed document level 0.0-3.0
- `started_at` (string): ISO 8601 timestamp
- `updated_at` (string): ISO 8601 timestamp

Optional fields:
- `ref_recipe` (string): referenced recipe ID (for fix recipes that reference the original); set with `bts recipe create --ref`
- `amends` (string): the completed recipe a fix recipe changes; set with `bts recipe create --type fix --amends`.  Once the fix completes, its records answer for the files it touched
- `amends_also` (string array): the further completed recipes the fix changes, from a repeated `--amends` (the first stays in `amends`, so an older binary still reads the recipe).  The fix answers only for a target's files it touched: a target none of whose files it changed keeps its drift warning
- `mode` (string): absent for the full recipe; "express" for a small build recipe (no architect runners or debate, no review round on final.md, one interrogate adversary), made with `bts recipe create --type build --express` or, before its architect step, `bts recipe mode <id> express`; "full" once `bts recipe mode <id> full` has moved an express recipe to the full recipe, which is one way.  Each choice or move is a changelog entry with action `mode`.  bts asks about the mode through decisions `express-mode` (a confirmed scope of at most three In Scope items) and `full-mode` (an express recipe whose domain.md introduces more than eight invariants)

## diagnosis.md (fix recipe)

Located at `.bts/specs/recipes/{id}/diagnosis.md`. Markdown format with sections:
Symptom, Reproduction, Root Cause, Affected Files, Impact, Related Recipe.

## fix-spec.md (fix recipe)

Located at `.bts/specs/recipes/{id}/fix-spec.md`. Markdown format with sections:
Current Behavior, Expected Behavior, Changes (per file: function, current, fixed, rationale),
Edge Cases, Regression Test.

## changelog.jsonl

Each line is a JSON object:

```json
{"time":"2026-03-18T10:00:00Z","action":"research","output":"research/v1.md"}
{"time":"2026-03-18T10:30:00Z","action":"draft","output":"draft.md","based_on":["research/v1.md"]}
{"time":"2026-03-18T10:35:00Z","action":"verify","input":"draft.md","result":"2 critical, 3 major"}
{"time":"2026-03-18T11:00:00Z","action":"improve","output":"draft.md","incorporates":["debates/001"]}
{"time":"2026-03-18T11:30:00Z","action":"debate","output":"debates/001-auth","result":"concluded: OAuth2"}
{"time":"2026-03-18T12:30:00Z","action":"assess","result":"Level 2.5","level":2.5}
```

Required fields:
- `time` (string): ISO 8601 timestamp. **Key name is "time", not "timestamp".**
- `action` (string): one of "discover", "research", "domain-model", "architect", "wireframe", "draft", "improve", "verify", "debate", "simulate", "audit", "assess", "sync-check", "finalize", "implement", "test", "sync", "status", "adjudicate", "review", "comment-apply", "resolve-uncertainties", "midrun-review", "defend", "restore" (a verified document put back as its rounds read it, as a stop's remedy prints it); and, written by bts commands and hooks, "skeleton", "falsify", "falsifier-check", "mutate", "generated", "claim", "interrogate", "prove", "phase", "confirm", "amended", "mode", "continue" (the same set as `ChangelogActions` in engine/validator.go; a test checks it)

Optional fields:
- `input` (string): what was acted on
- `output` (string): what was produced
- `based_on` (array of strings): dependencies
- `incorporates` (array of strings): incorporated debates/simulations
- `resolves` (array of strings): resolved gaps
- `result` (string): summary of outcome
- `level` (number): level after this action
- `bts_version` (string): the bts build that wrote the entry; bts stamps it. Every phase change is an entry with action `phase` and result `<from> → <to>`
- `passed` (object): on the `phase` entry of a completion through the stop hook's gates, the `marker` it passed (`DONE`, `DONE build` for a build recipe's DONE, `IMPLEMENT DONE` or `FIX DONE`) and the `overrides` (each `gate`, `doc`, `doc_hash`) its gates applied, `[]` when none did; the stop hook writes it, and the reports read it as the recipe's history

## verify-log.jsonl

Located at `.bts/specs/recipes/{id}/verify-log.jsonl`. Each line is a JSON object:

```json
{"time":"2026-03-18T10:35:00Z","iteration":1,"critical":2,"major":3,"minor_resolvable":1,"minor_deferred":0,"doc":"draft.md","full_pass":true,"status":"continue"}
{"time":"2026-03-18T11:00:00Z","iteration":2,"critical":0,"major":1,"minor_resolvable":2,"minor_deferred":1,"doc":"draft.md","status":"continue"}
{"time":"2026-03-18T11:20:00Z","iteration":3,"critical":0,"major":0,"minor_resolvable":0,"minor_deferred":1,"doc":"draft.md","full_pass":true,"status":"converged"}
```

Required fields:
- `time` (string): ISO 8601 timestamp
- `iteration` (number): verify iteration number (1-based, per document)
- `critical` (number): count of critical issues
- `major` (number): count of major issues
- `status` (string): "continue", "converged" (critical=0, major=0, minor_resolvable=0), or "failed" (convergence budget exhausted)

Optional fields:
- `minor_resolvable` (number): [resolvable] minors — block completion
- `minor_deferred` (number): [deferred] minors — runtime watch-items, do not block
- `minor` (number): LEGACY pre-split count; readers treat it as resolvable
- `info` (number): count of info suggestions
- `doc` (string): basename of the verified document. Absent on legacy
  entries, when all documents shared one iteration counter and one
  convergence verdict — so a wireframe round could satisfy draft.md's
  completion gate. Readers narrow by this field; a log with no `doc`
  anywhere is treated as one undifferentiated legacy stream.
- `full_pass` (bool): true when the round verified the whole document,
  false/absent for a `--scope delta` round. Only a full pass may satisfy
  completion (`full_pass_before_final`).
- `dimensions` (string[]): which semantic passes produced these counts —
  any of `verify`, `audit`, `simulate`, canonicalised (lowercased,
  de-duplicated, sorted). Absent on rounds written before `--dimension`
  existed. Together with `full_pass` this is the round's **measurement
  class**: the convergence budget compares a round only against rounds of
  the same class, and completion requires all three
  (`bts-verification-protocol.md § Measurement Strength`).
- `budget` (number): the `verify.max_iterations` in effect when the round
  was judged. The convergence verdict is recomputed over the whole
  history from CURRENT settings, so without this the log cannot say which
  regime produced a given `status`.
- `agent_evidence` (string): "observed" or "none" — whether a subagent
  finished between the previous round and this one. Evidence that
  verification ran in a forked context, deliberately not a gate.
- `doc_hash` / `verification_hash` (string): `sha256:<hex>` of the
  verified document and of `verification.md` as of this round, with line
  endings normalised. These are what the rule-3 gates compare against.
  They live here, in tracked state, precisely so the gates hold in a
  worktree or a fresh clone — the local snapshot directory does not
  travel, and a file's mtime describes the checkout rather than the
  document's history.

Entries are written by `bts recipe log {id} --from-verification <verification.md>`
(preferred — parses the `<bts-findings>` block atomically) or by the
explicit split flags. Always pass `--doc <verified-doc-path>`: it scopes
convergence and the findings ledger to that document, records the
verified revision's hash, and snapshots it for
`bts recipe verify-focus <doc>`. Pass `--scope full|delta` to record the
round's coverage.
Pass `--dimension` once per semantic pass actually run
(`--dimension verify --dimension audit`); declaring one that did not run
makes the budget compare incomparable numbers.

Used by the stop hook and by `bts recipe assess-precheck` — the same
function, so the loop has one oracle — to gate `<bts>DONE</bts>`: the
spec document's own recent entries must show `verify.confirm_passes`
(default 2) consecutive rounds that are each clean (critical=0, major=0,
minor_resolvable=0), a full pass, running every dimension, carrying a
`doc_hash`, agreeing on the same `doc_hash`, and each carrying a
DIFFERENT `verification_hash` — and the last must not be
`status: failed`. One clean round is a sample, not a measurement, and
two rows citing one verification.md are one sample recorded twice
(`bts-verification-protocol.md § Completion Evidence`).

## findings.jsonl

Located at `.bts/specs/recipes/{id}/findings.jsonl`. Append-only event
log giving verification findings a stable identity across rounds — the
substrate the stagnation rule in `bts-verification-protocol.md` needs.
Written automatically by `bts recipe log --from-verification --doc` when
the `<bts-findings>` block carries a `findings` array.

```json
{"id":"F-7fb1c391","doc":"draft.md","iteration":1,"severity":"critical","title":"retry policy contradicts the timeout section","anchor":"§3","status":"open","timestamp":"2026-03-18T10:35:00Z"}
{"id":"F-7fb1c391","doc":"draft.md","iteration":2,"severity":"critical","title":"retry policy contradicts the timeout section","status":"fixed","timestamp":"2026-03-18T11:00:00Z"}
```

Fields:
- `id` (string): `F-` + 8 hex chars of sha256(doc + normalised title).
  Assigned by `bts`, never by hand.
- `doc`, `iteration`, `severity`, `title`, `anchor`: as reported
- `status` (string): `open`, `unreported`, `fixed`, `deferred`,
  `dismissed`. **`unreported` is not a closure** — a finding the latest
  round stopped mentioning. It becomes `fixed` only after a second
  consecutive silent round, and never while its anchor is still
  producing findings of any age — a restatement that is merely carried
  from an earlier round keeps the anchor live just as a brand-new one
  does. Deferred watch-items do not, since they are accepted carry-
  forwards rather than evidence the section is still defective. Absence
  is what a repair looks like, and also what a verifier rewording the
  same defect looks like
  (`bts-verification-protocol.md § Finding Identity`).
- `reason` (string, optional): why it was dismissed

Current state is the fold of the events (last event per ID wins, with
open-round and reopen counters accumulated). Inspect with
`bts recipe findings list {id}`; never hand-edit the file.

## debate.json

Located at `.bts/specs/debates/{debate-id}/debate.json` — the project
tree, which is where `bts debate log` writes it and where `bts debate
list` reads it. `/bts-debate` writes its round markdown under
`.bts/specs/recipes/{id}/debates/{debate-id}/` instead, so a debate
normally has a half in each tree. `bts validate` treats the debate ID as
the unit and looks in both, taking its list of IDs from the recipe's own
tree so one recipe is not held to another's debates. `meta.json` is
accepted as a legacy name for this file; nothing writes it any more.

Two copies of the same debate that DISAGREE are the failure this
arrangement can produce — `bts doctor` reports it under `documents`.

```json
{
  "id": "001-auth-strategy",
  "topic": "OAuth2 vs JWT",
  "rounds": 3,
  "conclusion": "OAuth2 with Redis session cache",
  "decided": true,
  "started_at": "2026-03-18T11:00:00Z",
  "updated_at": "2026-03-18T11:30:00Z"
}
```

Required fields:
- `id` (string): debate identifier
- `topic` (string): debate topic
- `rounds` (number): number of completed rounds
- `decided` (boolean): whether a conclusion was reached
- `started_at` (string): ISO 8601 timestamp
- `updated_at` (string): ISO 8601 timestamp

Optional fields:
- `conclusion` (string): the decision reached (plain text, not object)

## tasks.json

Located at `.bts/specs/recipes/{id}/tasks.json`:

```json
{
  "recipe_id": "r-1710720000000",
  "started_at": "2026-03-18T10:00:00Z",
  "updated_at": "2026-03-18T14:00:00Z",
  "tasks": [
    {
      "id": "t-001",
      "file": "src/auth/types.ts",
      "action": "create",
      "status": "done",
      "description": "Auth type definitions",
      "anchor": "src/auth/types.ts create",
      "depends_on": [],
      "retry_count": 0,
      "last_error": ""
    },
    {
      "id": "t-002",
      "file": "src/auth/session.ts",
      "action": "modify",
      "status": "in_progress",
      "description": "Token refresh path",
      "anchor": "src/auth/session.ts modify scope=validateToken,refreshSession",
      "modify_scope": ["validateToken", "refreshSession"],
      "depends_on": ["t-001"],
      "retry_count": 2,
      "attempts_in_tier": 2,
      "retry_tier": 1,
      "last_error": "TS2345: Argument of type 'string' is not assignable"
    }
  ]
}
```

bts rewrites tasks.json when a command records something in it (`bts check task`, retries, `bts task status`), and it leaves out optional fields that are empty (`depends_on: []`, `retry_count: 0`, `last_error: ""`).  Nothing set is lost, but the file changes under you.  Move a task's status with `bts task status {id} {task-id} <status> [--error "<text>"] [--reset-retries]`; for any other edit, read the file again after a bts command.

Required fields:
- `recipe_id` (string): recipe this task list belongs to
- `started_at` (string): ISO 8601 timestamp
- `updated_at` (string): ISO 8601 timestamp
- `tasks` (array): list of task objects

Task object required fields:
- `id` (string): unique task identifier (e.g., "t-001")
- `file` (string): target file path
- `action` (string): "create" or "modify"
- `status` (string): "pending", "in_progress", "done", "blocked", "skipped"
- `description` (string): what this task does
- `anchor` (string): "path action" — must match a **wireframe.md File
  Structure row** (its `File` and `Action` cells) verbatim, or, for
  recipes anchored before the table became the source, a
  `<!-- task-anchor: path action -->` comment in final.md. `bts verify`
  enforces the 1:1 mapping against the union of the two.
- `modify_scope` (array of strings): REQUIRED when action=="modify" on a
  file that is not a test (a test file's tests are in scope without it) —
  authorized symbol list; the anchor carries the same list after `scope=`.
  Private module-level helpers and constants that only these symbols use
  may change too; `bts check task` reports any other changed public
  symbol as `scope_violation` (major, advisory).  In a test file the
  tests are in scope too (jest `test(...)` calls, pytest `test*`
  functions, go `Test*` functions), and so is what only they use.  A
  name the task removes is written `-name` (`scope=render,-legacy_render`): it is not
  looked for in the file, and a declaration of it still there is
  reported as `removal_pending` (major); a helper only the scope's own or
  removed code used, and no other file names, may go with it.  `__doc__`
  stands for the module docstring or leading comment, for a row whose
  change edits only that.  A name keeps its dots (`Server.Handle`,
  `storage.buckets.clips`).  A file that declares no symbols (a config
  or data file, documentation, a dotfile such as `.gitignore`) may
  leave it empty.

Task object optional fields:
- `depends_on` (array of strings): task IDs this depends on
- `retry_count` (number): TOTAL build retry attempts (hard-cap budget vs
  `implement.max_build_retries`; persisted across sessions, never reset)
- `attempts_in_tier` (number): retry-ladder per-tier counter — reset to 0
  on every tier transition (Phase 15)
- `retry_tier` (number): current retry-ladder tier 1..5 (Phase 15)
- `escalation_notes` (array of strings): one entry per tier transition
- `structure_findings` (array of objects): per-task MINI-CHECK results
  `{task_id, category, severity, detail}` (Phase 10)
- `pre_image_sha` / `post_image_sha` (string): file sha256 before
  IMPLEMENT / after VERIFY build pass
- `last_error` (string): last build error message (for stagnation detection)

## test-results.json

Located at `.bts/specs/recipes/{id}/test-results.json`:

```json
{
  "recipe_id": "r-1710720000000",
  "run_at": "2026-03-18T15:00:00Z",
  "framework": "jest",
  "iterations": 2,
  "status": "pass",
  "exit_code": 0,
  "command": "npx jest",
  "recorded_by": "bts",
  "impl_hash": "sha256:4f1c…",
  "total": 15,
  "passed": 15,
  "failed": 0,
  "skipped": 0,
  "test_files": [
    "src/__tests__/auth.test.ts",
    "src/__tests__/session.test.ts"
  ],
  "failures": [],
  "notes": ["Fixed off-by-one in token expiry check"]
}
```

The core is written by `bts test run {id} --cmd "..."` — it executes
the command and derives `status` from the ACTUAL exit code
(`recorded_by: "bts"`). `status`, `exit_code`, `timed_out`, `iterations`,
`recorded_by`, `impl_hash` MUST NOT be hand-edited; supplement only the
descriptive fields (counts, test_files, scenario_coverage, failures,
notes) after the final run.  The next `bts test run` keeps test_files,
scenario_coverage and notes, and drops failures, which were the previous
run's.  `bts doctor` flags hand-recorded files (missing `recorded_by`).

`impl_hash` fingerprints the files tasks.json names, as they were when
the command ran. The implement and fix stop gates refuse a pass whose
`impl_hash` no longer matches those files: any code change after the
run, a review fix included, needs another `bts test run`. Test files
are not part of it, because `test_files` is filled in after the run.
A recipe with no tasks.json (a fix recipe) fingerprints the whole git
tree instead: every file `git ls-files -co --exclude-standard` lists,
tests included, outside `.bts/`, `.claude/` and `.verify/`, so any edit
in the project needs another run.  Outside a git repository such a
recipe records no fingerprint.  The interrogate and prove records use
the same fingerprint, so a drive must write only under `.verify/` (or
a gitignored path), or its own output reads as a code change.

Required fields:
- `recipe_id` (string): recipe this test run belongs to
- `run_at` (string): ISO 8601 timestamp
- `framework` (string): test framework used (e.g., "jest", "go", "pytest")
- `iterations` (number): how many fix-and-rerun iterations
- `status` (string): "pass" or "fail"
- `total` (number): total test count
- `passed` (number): passing test count
- `failed` (number): failing test count
- `skipped` (number): skipped test count

Optional fields:
- `timed_out` (boolean): written by `bts test run` when `--timeout` stopped
  the command while it still ran; `status` is then "fail" and `exit_code`
  137.  A wait before the tests (a lock, a device) counts toward the
  timeout unless the run passed `--wait-timeout` and the command touched
  `$BTS_STARTED_FILE` once its wait was over; a run timed out before that
  touch says nothing about the tests: rerun it with a larger `--timeout`,
  or with the touch and `--wait-timeout`.  A run stopped while still
  waiting writes no test-results.json.
- `test_files` (array of strings): test file paths
- `failures` (array of objects): failure details `{"test": "name", "error": "message"}`
- `notes` (array of strings): observations for sync step

## build-evidence.json

A build recipe's runs, at `.bts/specs/recipes/{id}/build-evidence.json`,
and `generated` for any recipe whose wireframe has `generate` rows.
Only the CLI writes it; never edit it by hand.

```json
{
  "skeleton": {"command": "mypy relay", "exit_code": 0, "code_hash": "sha256:…", "run_at": "…"},
  "falsifiers": {
    "INV-001": {
      "command": "pytest -q tests/test_relay.py -k test_one_issue_per_pr",
      "red":   {"command": "…", "exit_code": 1, "code_hash": "sha256:…", "run_at": "…"},
      "green": {"command": "…", "exit_code": 0, "code_hash": "sha256:…", "run_at": "…"},
      "mutation": {"patch": "mutations/INV-001.patch", "patch_hash": "sha256:…", "files": ["relay/main.py"],
                   "command": "…", "exit_code": 1, "expect": "tests/test_relay.py::test_one_issue_per_pr", "matched": true,
                   "base_hash": "sha256:…", "isolation": "git-ls-files", "run_at": "…"}
    },
    "INV-002": {"command": "…", "not_mutable": "held by the type of Decision; no code guard to break"},
    "INV-003": {"command": "pytest -q tests/test_cursor.py -k old_token",
                "green": {"command": "…", "exit_code": 0, "code_hash": "sha256:…", "run_at": "…"}}
  },
  "generated": {
    "runs": [{"command": "make openapi", "exit_code": 0, "code_hash": "sha256:…", "run_at": "…"}],
    "files": ["api/openapi.json"], "files_hash": "sha256:…", "changed": ["api/openapi.json"],
    "code_hash": "sha256:…", "run_at": "…"
  }
}
```

- `bts check build {id} --cmd "<typecheck>"` writes `skeleton`.
- `bts falsifier run {id} --inv INV-NNN --cmd "<test>"` writes a falsifier
  and its `red` run, and refuses a test that passes on the skeleton, or
  that fails before any test fails at its assertion (a missing
  dependency, pytest counting only errors, go's `[build failed]`); `check
  --red` and `repoint` hold such a run to the same rule (bts #167).  For
  an invariant domain.md § 2 tags `[carried]` (INV-003 above) it is the
  reverse: it writes the `green` run and refuses a test that fails.
  Either way it refuses a command that ran no test (bts #28): jest,
  vitest, pytest, go test and dotnet test are read by their own counts,
  and `--expect "<test id>"`, written as the falsifier's `expect`, holds a
  runner bts does not read to that id appearing in the output.
  `repoint` refuses such a command the same way.
  Under `run.wrap` (settings.yaml), `run`, `repoint`, `check` and `mutate`
  run the falsifier, and a mutation's teardown, inside the wrapper.  A run
  that did not pass, ended before the wrapper touched `$BTS_STARTED_FILE`
  and shows no test in its output records nothing, and so does a run whose
  command runs the wrapper again that timed out or failed with no test in
  its output: `check` and `mutate --rerun` keep the previous run, and the
  others refuse it (bts #83).  A test shows only as a runner's summary in
  its exact line shape, or as the test's id once the command, however a
  wrapper quoted it, is taken out (bts #333).  bts warns before any
  wrapped command (these, `test run`, `prove run`, `check generated`)
  that names the wrapper itself; one reached through a script or make
  target is not seen, so drop the wrapper from recorded commands and the
  scripts they call (bts #334, #335).
- `bts falsifier check {id}` reruns every falsifier and writes `green`;
  with `--red` it writes `red` again after the skeleton changed, except
  for a carried invariant, whose rerun is expected to pass and is written
  as `green`.  `falsifiers_red` wants introduced invariants red and
  `carried_green` wants carried ones green on the skeleton;
  `falsifiers_green` wants every one green;
  `falsifiers_able_to_fail` asks a mutation of introduced ones only.
  A rerun that stopped before its test (a missing dependency, or a failure
  whose output lacks the mutation's `expect` test id) writes nothing and
  keeps the previous run; the check names it and exits non-zero.  A rerun
  that ran no test (its filter matches nothing since the test was renamed,
  moved or removed) is written with `no_tests`, the runner's own words;
  it is neither green nor red, the three gates name it, and the check
  exits non-zero.
- `bts falsifier retire {id} --inv INV-NNN --reason "<why>"` writes
  `retired` (`reason`, `answer`, `phase`, `command`, `code_hash`, `at`) on
  a falsifier whose test is gone for good; its earlier runs stay.  Before
  the recipe is `complete` it also takes `--answer` with the user's words.
  The four falsifier gates skip a retired falsifier and name it when they
  fail on another; `check` and `mutate --rerun` skip it, and write nothing
  on one retired while they ran; `mutate --patch` refuses it, before its
  run and after it, and so does `--not-mutable` (bts #304); `recipe
  status` and `bts doctor` show it.  `--undo --reason "<why>"`, a
  `repoint` whose new command passes, or a carried invariant's test
  recorded anew clears it.
- `code_hash` is the recipe's code files when the command ran (tasks.json's
  files, or the wireframe's File Structure rows before tasks.json exists).
  The gates `skeleton_builds`, `falsifiers_red` and `falsifiers_green`
  count a run only while the files still hash the same.
- `bts falsifier mutate {id} --inv INV-NNN --patch <file> --expect "<test id>"`
  applies a patch that breaks the invariant's guard to a copy of the project
  (what `git ls-files -co --exclude-standard` lists, or a walk outside git;
  never `.git` or `.bts`), runs the falsifier there and writes `mutation`.
  It counts as killed only when the run fails and prints the `--expect`
  text.  The patch is stored under `mutations/`, and when it is recorded
  it may change only the recipe's code files, and never a test.  A file
  under a test directory such as `tests/` is a test unless a directory
  in `implement.code_paths` holds it and the rest of its path is not a
  test's; the interrogate rescope count reads the same rule (bts #324).
  `--not-mutable "<reason>"` writes `not_mutable`; `--rerun` reapplies
  every stored patch to the current code (with `--setup`, in place of each
  run's stored setup), but only the patch its run recorded: one changed
  since (its `patch_hash` differs) is refused, keeps its run, and is
  recorded anew with `--patch` (bts #286).  A rerun checks each patch as
  `--patch` does: one that no longer changes any of the recipe's code
  files, or that changes a test, is refused and keeps its run, and the
  run it records carries the files the patch changes now (bts #304).
  A teardown (`--teardown`, `implement.teardown_cmd`, else the feature's)
  runs in the copy after each run, with the mutation undone, and is
  written as `teardown`; `--rerun` repeats it, and `--rerun --teardown`
  replaces it.  A teardown that fails leaves the run written and the
  command failing.
  The commands in the copy see `BTS_MUTATION` and `BTS_RUN_ID`.  An
  interrupt (SIGINT, SIGTERM) stops the run in flight with its process
  group, runs the teardown, writes nothing for that run (a rerun keeps
  the runs that finished) and exits 130.  A patch is applied only as
  written: one that no longer applies, after an edit near the lines it
  changes, is refused, hunk by hunk, with where text equal to those lines
  is now and the line the patch was written for (text that may be other
  code), or that none is left, to be written anew; the patch is stored
  only with the run that records it.  A hunk whose context and changed
  lines stand in more than one place is refused too (bts #284), when
  recorded and on a rerun, and asks for more lines of context.
  `applied_with` appears only on runs before bts #268, which placed such a
  patch with less context.  A run that
  failed for want of a dependency records it as `missing_dependency`, and
  its error names `--setup`, as does a failed run where no setup ran.
  On `--rerun`, a run that stopped before its test (its setup failed in
  the copy, it failed without printing `expect`, or it ran no test)
  writes nothing and keeps the previous `mutation`, so it never reads as
  a survivor.  A first run that ran no test is refused, not recorded.
  Gate `falsifiers_able_to_fail` counts a mutation only while `base_hash`
  matches the code on disk, and never one with `applied_with`; `bts
  doctor` names those too, and a pin's revert with `applied_with` keeps
  gate `interrogate_clean` from counting its finding fixed until it is
  pinned again (bts #299).
- `bts check generated {id}` runs each generator the wireframe's
  `generate` rows name, in row order, stopping at the first failure, and
  writes `generated`: the runs, the rows' paths, `files_hash` over them
  after the runs, the paths the runs rewrote (`changed`) or did not write
  (`missing`), and `code_hash` with `code_files` (each file's hash).  The
  code is the recipe's code files less the agent's tooling (`.claude/`,
  `.bts/`, `.verify/`), which no generator reads, so editing a skill's
  flows does not make the check stale.  Gate `generated_current` at
  IMPLEMENT DONE counts it only when every run passed, the rows still name
  the same paths and generators, and both `code_hash` and `files_hash`
  still match the disk; when the code moved, it names the files that
  changed.

## final.md: Known Uncertainties

Each open question in a spec's `## Known Uncertainties` section is an
entry headed `### U-NNN: <title>`, with a `Why-deferred:` or
`Opens-with:` line while it is open.  /bts-implement Step 5.7 classifies
it by adding one line that starts with a marker, bare (no indentation,
list marker or emphasis):

```markdown
Resolved [L4]: `go test ./cache/...` covers the expiry path.
Resolved [L5]: the checkout journey (bts prove) shows the total.
Diverged: the code retries twice where the spec said once.
Still-unknown: needs a real device; watch after release.
Resolved (reads) [L4]: `TestRead` passes.
Still-unknown for writes: no device here.
```

- `Resolved` needs a level: `[L4]` when a test or command confirmed it,
  `[L5]` when the app was driven.  A reasoned (`[L1]`–`[L3]`) or
  unlevelled `Resolved` does not count.
- When the outcome differs by part, write one line per part, with the
  part in parentheses or after `for` before the level.  The entry
  counts as its least settled part.
- IMPLEMENT DONE (and `bts recipe finish`) blocks while an entry has no
  counted line.  `bts validate` names each line that starts like a
  resolution but will not count (`Resolved:`, `- Resolved [L4]:`,
  `**Diverged:**`, `Still unknown:`, `Resolution:`) as
  `resolution_malformed`.

## deviation.md

Located at `.bts/specs/recipes/{id}/deviation.md`. Markdown format:

```markdown
# Deviation Report: {topic}

Generated: {ISO8601}
Recipe: {id}

## Summary
- Matches: N
- Not Implemented: N
- Spec Additions Needed: N
- Deviations: N

## Not Implemented
| ID | Item | File | Driver | Severity | Reason |
|----|------|------|--------|----------|--------|

## Spec Additions
| ID | Item | File | Driver | Severity | Description |
|----|------|------|--------|----------|-------------|

## Deviations
| ID | Item | Spec Says | Code Has | Driver | Severity | Resolution |
|----|------|-----------|----------|--------|----------|------------|
```

Required sections:
- Summary with counts
- Tables for each category (may be empty)

Every row carries a unique `D-NNN` ID, at least one Driver (comma-separated:
`code-diff | sync-check | interrogate:<id> | prove:<journey> | review:<id> |
test:<name> | midrun:<window>`) and a Severity (critical / major / minor /
info); `bts validate` checks them, as /bts-sync's Step 5 describes.

## project-status.md

Located at `.bts/specs/project-status.md`. Markdown format:

```markdown
# Project Status

Updated: {ISO8601}

## Features

| Recipe | Type | Topic | State | Tests | Deviations |
|--------|------|-------|-------|-------|------------|

## Architecture

### Implemented Files
(tree of implemented files with recipe attribution)

## Deviations

| Recipe | Item | Type | Status |
|--------|------|------|--------|

## Next Steps
(recommendations based on current state)
```

Required sections:
- Features table with state for each recipe
- Architecture section
- Deviations aggregate
- Next steps recommendations

## intent.md

Located at `.bts/specs/recipes/{id}/intent.md`. Markdown format:

```markdown
# Intent: {topic}

Status: EXPLORING | CONFIRMED

## Problem
{pain point or gap}

## Purpose
{why this needs to exist}

## Users
{who and their context}

## Success Criteria
{measurable outcomes}

## Direction
{agreed path forward}

## Key Decisions
- {decision with reasoning}

## Research Notes
{findings from investigation}
```

Status transitions: EXPLORING → CONFIRMED (mutual agreement).
Updated incrementally during discovery conversation.

## vision.md

Located at `.bts/specs/vision.md`. Markdown format:

```markdown
# Vision: {product name}

Status: DRAFT | CONFIRMED
Created: {ISO8601}
Updated: {ISO8601}

## Purpose
{What is being built and why}

## Users
{Who will use this}

## Core Components
- {Component}: {role}

## Technical Constraints
- {constraint}

## Success Criteria
- {criterion}
```

Status transitions: DRAFT → CONFIRMED (user confirms).
Updated when direction changes — always re-confirm after edits.

## roadmap.md

Located at `.bts/specs/roadmap.md`. Markdown format:

```markdown
# Roadmap: {product name}

Status: DRAFT | CONFIRMED
Progress: {done}/{total}

## Items

- [x] {description} (recipe: {recipe-id})
- [ ] {description}
- [-] {description} (skipped: {reason})
```

Checkbox convention: `[x]` done, `[ ]` pending, `[-]` skipped.
Active items get `(recipe: {id})` annotation when a recipe starts.
Go code counts checkboxes for progress hints — no complex parsing needed.

## IMPORTANT RULES

1. **Use exact field names** as shown above. `"time"` not `"timestamp"`. `"decided"` not `"status"`.
2. **`conclusion` is a string**, not an object. Write structured conclusions as a single sentence.
3. **`documents` in manifest is a flat map** where keys are file paths and values are DocumentEntry objects. Not categorized lists.
4. **Always run `bts validate` after creating/modifying any JSON file in `.bts/`.**
5. **Always create `recipe.json`** at the start of a recipe. This is how `bts recipe status` finds the active recipe.
