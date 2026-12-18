---
name: bts-prove
description: >
  Drive the user journeys a change touches through the real app, with the
  project's verify-<app> skill, and record each run with its evidence
  (bts prove). Prove stage P2, run by /bts-implement Step 5.45.
user-invocable: true
allowed-tools: Read Write Edit Grep Glob Bash Skill AskUserQuestion
argument-hint: "[recipe-id]"
---

# Prove: drive the app the way a user does

Recipe: $ARGUMENTS (if empty, use the active recipe from `bts recipe status`).

Tests check the code; this checks the app.  Each journey runs through the
real entry point and leaves evidence a reviewer can open.

## Step 1: The verification skill

Look for `.claude/skills/verify-*/SKILL.md`.

- None: run `Skill("bts-verification-skill")` first.
- The change has nothing a user drives (an internal refactor, a library
  internal with no behaviour change): record it and stop.

```bash
bts prove plan {id} --no-surface "<why nothing a user drives changes>"
```

## Step 2: Plan the journeys

From the verify skill's `features/` map and the wireframe's File Structure
rows, name every user journey this change touches.  Add a feature file for
a journey the map lacks.

```bash
bts prove plan {id} --journey <name> [--journey <name>...] --feature features/<file>.md
```

Each `--journey` value is one name, commas included.  A journey planned by
mistake comes off the plan with `bts prove plan {id} --drop "<name>"`, as
long as it was never driven.

Name the invariants each journey's run observes with `--inv INV-...`
(call plan once per journey when the lists differ).  An invariant whose
mutation edited only prompt text (a SKILL.md section, a knowledge file,
a prompt template) is guarded by the model: its test read the words, so
a journey must drive the model through it, on synthetic inputs, never a
real person's data.  `app_proven` names any such invariant no journey
observes.

```bash
bts prove plan {id} --journey <name> --inv INV-018,INV-019
```

When a drive is costly (a device, a long flow) and a journey reaches only
some of the recipe's code files, name them with `--files`, best before
its first drive: an edit to another file then leaves its drive standing,
though the gate still asks the user about it.  Build the list from the
journey's entry file on the path it drives and follow its imports among
the recipe's files, then add the shared files those reach the screen
through: styles and themes, config, routes, and string or translation
files.  Do not build it from the files the change touched.  Leave
`--files` off when unsure, and every edit counts.  The list only widens.
A journey already driven without one takes a list that counts from its
next drive.  The files that guard a prompt-guarded invariant the journey
observes (`--inv`) count as listed without being named.

```bash
bts prove plan {id} --journey <name> --files src/screens/Card.tsx,src/api/cards.ts,src/theme.ts
```

## Step 3: Drive each journey

Write one drive command per journey, following the verify skill's Launch,
Doctor, Drive, Evidence and Cleanup sections: it launches the app, drives the
journey, **exits non-zero when the end state is not what the journey
expects**, writes its evidence under `.verify/<journey>/`, and cleans up.

```bash
bts prove run {id} --journey <name> --cmd "<drive>" --verdict .verify/<name>/verdict.json --evidence .verify/<name>/<file>
```

The drive has `--timeout` seconds (900 by default).  A drive that waits
for a device or a lane (a lock other workers share) touches
`$BTS_STARTED_FILE` as soon as it holds them, before anything else
(`[ -z "$BTS_STARTED_FILE" ] || touch "$BTS_STARTED_FILE"`, which exits 0
outside bts), and the run passes `--wait-timeout <seconds>`, sized to the
longest lane wait the project documents or has seen: the wait then has its own budget and
`--timeout` counts from the touch.  A drive still waiting when that
budget runs out is stopped and records nothing, so the journey's last
drive stands.  Without `--wait-timeout` the wait counts toward
`--timeout`, and a timed-out line says whether the drive had touched the
file.  When the project sets `run.wrap` in `.bts/config/settings.yaml`,
its wrapper takes the lock and touches the file; the drive then does
neither, since taking the lock again would wait on itself.

On the timeout the drive's process group gets SIGTERM, and SIGKILL if any
of it still runs 30 seconds later, so a drive that starts servers or
takes locks cleans up in a `trap ... TERM` (an EXIT trap alone does not
run under every shell).  A server started in its own process group or
session gets no signal: the trap stops it by its pid.

A drive has a third outcome besides passed and failed: **not driven**.
Once it holds its lane, and before it clears old evidence or takes the
journey's first step, the drive runs the verify skill's Doctor against
the target, reading the installed build's identity from the target
itself, never from a file in this checkout.  When the target holds
another worktree's build, the drive installs this checkout's build; when
it cannot get the target ready, it writes one line saying why
(`[ -z "$BTS_NOT_READY_FILE" ] || echo "<why>" > "$BTS_NOT_READY_FILE"; exit 1`)
and stops.  `bts prove run` then records nothing, an earlier drive of the
journey stands with its evidence, and the line says `not driven` with the
reason: make the target ready and drive again.  Only Doctor writes that
file: a build or install of this checkout that fails, or anything that
goes wrong after the journey's first step, is a failed drive, because it
can be the change's own fault.  Do not check the target before the drive
takes its lane, where another worktree can install during the wait.

Run each journey's `bts prove run` as its own command (a background task
when it may wait for a lane), not one script that drives them all: the
agent harness stops a background task after two hours, waits for a lane
included, and a script stopped there leaves every later drive undriven.
`--wait-timeout` does not lift that limit: keep the wait budget, the
timeout and the 30-second grace under two hours (bts warns when they are
not).
When drives stopped part-way (a script stopped, a session ended), run them
again with `--resume`: a journey whose last drive, with
the same `--cmd`, `--evidence` and `--verdict`, passed on the code as it
is now is skipped, and the line says so.  `--resume` does not notice an
edited drive script, so leave it off after changing a drive.

The drive writes its verdict on every run, failing ones included: each
check it made and whether it passed,
`{"checks": [{"check": "<what it compared>", "pass": true|false, ...}]}`.
A run counts only when it exits 0, its verdict was written by this run
with at least one check and no failed one, and every `--evidence` file
exists and is not empty, and the code did not change while it drove: a
code edit made while the drive waited for a lane leaves a run that proves
neither version, and `bts prove run` names both fingerprints.  Do not edit
the recipe's code files while a drive runs; drive again after an edit.  The exit code alone proves nothing: a drive
that always exits 0 would pass.  When it fails, the app is wrong or the drive is: fix the one
that is wrong; never weaken the drive to make it pass.

## Step 4: Defer what cannot run here

A journey that needs something this machine cannot provide (an installed
platform app, real credentials, a production-only target) is deferred with
the reason and the owner who runs it on the real target:

```bash
bts prove defer {id} --journey <name> --reason "<what it needs>" --owner "<who runs it, where>"
```

Deferrals are listed at completion and never count as passes.  Defer only
what truly cannot run here; drive the rest.

## Done

`bts prove status {id}` shows every journey driven or deferred.  A later
code change makes a drive stale: rerun its `bts prove run` before
completion.  For a journey planned with `--files`, only an edit to one of
them makes it stale; an edit to another file holds the gate for that
journey, naming the files and their state id, until it is driven again
or the user says it need not be.  On a hold, first check whether a
listed file reaches a changed one: it imports it, directly or through
another recipe file, or renders its styles, config, routes or strings.

- If one does, the list was too narrow: widen it with the changed files
  and drive the journey again.

  ```bash
  bts prove plan {id} --journey <name> --files <changed files>
  ```

- If none does, ask the user, naming the journey, the files, what changed
  in each, and how you know the change does not reach the journey (the
  imports you followed).  Record their own words with the state id the
  gate printed for those files.  `keep` refuses an id whose files moved
  after you asked: ask again about them as they are now.  A later edit
  asks again, about only the files the earlier word does not cover.

  ```bash
  bts prove keep {id} --journey <name> --state <state> --answer "<the user's words>"
  ```

The stop hook checks the same at IMPLEMENT DONE (`app_proven`).
