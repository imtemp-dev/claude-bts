---
name: bts-interrogate
description: >
  Adversaries try to break a finished change, each in a private copy of the
  project; only findings a rerun proves survive. Prove stage P3, run by
  /bts-implement Step 5.4 before review.
user-invocable: true
allowed-tools: Read Write Edit Grep Glob Bash Agent AskUserQuestion
argument-hint: "[recipe-id]"
---

# Interrogate: try to break the change

Recipe: $ARGUMENTS (if empty, use the active recipe from `bts recipe status`).

pstack's rule: a finding survives only when a run proves it. bts makes the
adversaries hand over a command that fails while the code is wrong, reruns
it itself in a fresh copy, and keeps only what fails again.

## Step 1: Prepare the seats

```bash
bts interrogate prepare {id}            # two adversaries; one for an express recipe
bts interrogate prepare {id} --adversaries 3   # a contested or security-sensitive change
bts interrogate prepare {id} --setup "<command>"   # the copies need a setup the settings do not give
```

An express build recipe (`Mode: express` in `bts recipe status {id}`) takes one
seat by default, whose angle is the change's scope: each In Scope item and
the invariants that hold it.  Its spawn, verify and fixes run as below.

It prints the scope (the recipe's code files) and, for each seat, its
angle, its private copy and its report path. It also records, in
`interrogate.json`, the code the copies hold: each code file's content
hash, or for a recipe that names no code files (a fix recipe) the git
commit and the files that differ from it. That record is what tells a
small change after the run from a large one (After a large change,
below).

Each copy first runs the project's setup, as every copy bts makes does
(Step 4).  When none applies and the project has ignored dependency
directories (`node_modules`, a virtualenv), prepare names those the
copies lack.  If the tests need them, run the setup in each seat's copy
before Step 3, and give it to the later copies with `implement.setup_cmd`
or `--setup`.

## Step 2: Write the intent

From `final.md`, write a short intent: what the change must do and must
never do, in the user's terms, with the invariants from `domain.md` by id.
Every adversary gets the same intent.

## Step 3: Spawn the adversaries

Spawn every seat **in a single message**, one `Agent` call each, with
`subagent_type: "bts-adversary"` and `model: "opus"`. Give each:

- its seat name, angle, `copy` path and `report` path, as printed;
- the scope and the intent;
- this brief: "Break this change from your angle. Prove each finding with
  a command that exits non-zero while the code is wrong, run in your copy,
  and give in expect the text it prints when it fails at your assertion.
  List the files you wrote in repro_files. Leave out anything you did not
  run. No findings is a valid result."

Wait for every notification. Do not poll and do not read their copies.

## Step 4: Verify

```bash
bts interrogate verify {id}
```

bts reruns each finding's command in a fresh copy of the current code with
its repro files and marks it `reproduced` (failed again) or `dropped` (no
command, passed, stopped before its assertion, or a repro that replaced
code under test).  A run stopped before its assertion when it failed
without printing the finding's `expect` text.  A rerun the timeout stopped
has no verdict, and a hang may be the defect itself, so that finding stays
open (`reproduced`, named as timed out): recheck it with
`bts interrogate verify {id} --recheck --timeout <larger>` before changing
any code.  If it passes, it is `fixed`, and later rechecks guard it like any
fixed finding; if it stops before its assertion on the same code, it is
dropped, as verify would have; if it fails, fix it as below.  If the hang
is the defect, fix it and recheck.  Once the code has changed, a stop is
no longer dropped: make its command reach the assertion on the current
code, or waive it with the user's agreement if it no longer applies.  A
slow finding fixed this way needs the larger `--timeout` on later
rechecks too.
Read the dropped reasons; do not argue them back in.

A command that passes because a fix landed before verify is rerun on the
code the adversaries saw, which a git repository keeps.  Failing there, it
is `fixed`, marked fixed before verify, and needs no recheck until the code
changes again.  Without that record it stays dropped, and the reason says
so.

A copy holds what git lists, so an ignored virtualenv or `node_modules` is
not in it.  Every copy (the adversaries' too) first runs the project's
setup: `implement.setup_cmd` in `.bts/config/settings.yaml`, else the
feature's setup, or `--setup "<command>"` on prepare (with or without
`--rescope`), verify and `--recheck`.  The run records the setup its
adversaries' copies ran, and verify, `--recheck` and pin run it when
given no `--setup`, so a setup given to prepare once reaches them.
When reruns stop on a missing dependency and the recipe's own tests fail
in such a copy too, verify records nothing and says so: give the copies a
setup and verify again.  A recheck keeps those findings' status.

## Step 5: Fix what reproduced

For each `reproduced` finding:

1. Fix the code.
2. Make the finding's check part of the project's own tests (a regression
   test that failed before the fix), and rerun the tests with
   `Skill("bts-test")`.
3. Recheck all findings on the current code:

```bash
bts interrogate verify {id} --recheck
```

A finding is `fixed` when its command now passes. A later code change makes
a recheck stale; run `--recheck` again before completion.  A rerun that
stops before its assertion (no `expect` text, or a pinned test's id, in
the failing output) is not recorded: the finding keeps its status, and the
recheck names it with the end of its output.  Run the recheck again once
whatever failed first (a dev server, a shared database, machine load)
settles; never pin or waive a finding for a stop like that, which passes
once the environment does.  A stop that lasts because the code no longer
has what the command drove is the pin case below.  A rerun the timeout stopped
is not recorded either: rerun the recheck with a larger `--timeout`, and
if it times out again run its command by hand, since a hang may be the
defect itself.

A fix may refuse the input another way than the finding's command asserts
(a 400 where the repro wants a narrowed result or another error code), so
the command keeps failing though the defect is gone.  Close it with the
regression test from item 2 and a patch that reverts only the fix in the
code, never a test:

```bash
bts interrogate pin {id} --finding F-00N --cmd "<the regression test alone>" --revert <file> --expect "<its test id>"
```

bts runs the test on the current code (it must pass) and in a copy with the
patch applied (it must fail and print its id), then marks the finding
`fixed`; later rechecks rerun the pinned test.  This is a fix, not a waiver:
it needs no agreement, but the test must really pin the fix.  Pin a
`fixed` finding the same way when its command can no longer run (a later
refactor removed what it drove): bts reruns that command first and pins
only when it stops before its assertion (or runs no test), never when it
still passes or fails at its assertion (then the fix regressed: recheck
and fix it).  A finding with no `expect` text cannot tell those apart, so
a failure with no sign that the command could not run (such as a missing
command or module) is refused: recheck it, which reopens it, then fix it
or pin it as a reproduced finding.  A missing dependency counts as a stop
only when the recipe's own tests pass in a fresh copy; otherwise give the
copies a setup first.  The pinned test replaces the command in later
rechecks.

A finding may stay unfixed only if the user agrees. Ask with
`AskUserQuestion`, then record the user's reason:

```bash
bts interrogate waive {id} --finding F-00N --reason "<the user's reason>"
```

When a later change makes a waiver's reason untrue, ask the user again
and run the same command with the new reason: it restates the waiver and
the changelog keeps the old reason beside it.

## After a large change: a scoped round

A clean run does not go stale by itself, so code reworked after it would
never be attacked. bts compares the code with what the adversaries
copied. A small change keeps the cheap path: rerun the tests, the
falsifiers and the drives on the current code. The change is large when
either holds, counting code files only (tests and documentation files
such as `.md` do not count):

- a code file the adversaries did not see exists now (a new file), or
- more than `interrogate.rescope_files` (2 by default) of the code
  files they saw changed their code (a deleted one counts).

A file whose only change is to comments, docstrings or blank lines does
not count, and neither does what a rebase or merge brought in from
upstream: bts kept the code the adversaries saw and carries the upstream
change onto it before comparing. A file the round's task list did not
name yet is compared with the commit the round started from, so a
comment-only change there does not count either. `bts interrogate verify
{id} --recheck` names the files it set aside.

Then `interrogate_clean` blocks IMPLEMENT DONE and FIX DONE until a scoped
round has attacked the change, and `bts interrogate verify {id}
--recheck` says so. Run it on the same record:

```bash
bts interrogate prepare {id} --rescope        # one adversary on the changed files
```

It refuses when the current round is not verified yet or no code
changed. It prints the scope (the files changed since the last round,
with the changed lines where bts could tell them) and one seat whose
angle is that change. Write the intent as in Step 2, spawn the seat as
in Step 3 with the scope it printed, lines included, then run
`bts interrogate verify {id}`: it reads only the new seat's report, and
its findings are numbered after the earlier ones, which keep their
status. Fix and recheck as in Step 5. Add `--adversaries 2` or `3` for a
rework of a contested or security-sensitive part.

Scoped rounds are bounded by `interrogate.max_rescope_rounds` in
`.bts/config/settings.yaml` (4 by default). Once the recipe has held that
many, a further large change no longer blocks: the recheck prints a
notice and records it in the changelog, and the tests, falsifiers and
drives rerun on the current code as for a small change. Do not ask the
user whether to run another round each time; the setting is the answer.
A scoped round is still yours to run when the change reworks a contested
part.

## Done

`bts interrogate verify {id} --recheck` reports no open finding and does
not ask for a scoped round. The stop hook checks the same at IMPLEMENT
DONE and FIX DONE (`interrogate_clean`).
