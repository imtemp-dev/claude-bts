---
name: bts-falsify
description: >
  Turn each invariant in a build recipe's domain.md into a test against
  the skeleton's public surface that fails now, for the invariant's own
  reason, and record each with `bts falsifier run`; a [carried] invariant
  is recorded with its existing test, which passes now. The same tests
  must pass when implementation is done.
user-invocable: true
allowed-tools: Read Write Edit Grep Glob Bash
argument-hint: "[recipe-id]"
effort: high
---

# Falsify

An invariant is a claim about code that does not exist yet. It has no
truth value until something runs. Here each invariant becomes the test
that would prove it false, written before the code, so implementation has
a target a run can check and the spec has nothing left to argue about.

## Read

- `domain.md` § 2: each invariant's id, statement, owner and enforcement,
  whether it is `[carried]`, and the illegal cells.
- The skeleton files, for the public surface each test calls.

## Write one test per invariant

In the project's test framework, next to its other tests:

- Name it by the behaviour it checks, under the project's naming rules:
  `test_one_issue_per_pr`, `RefusesASecondIssueForOnePr`.  Its row in
  `final.md` § 2 ties it to the invariant; put the id in the name only
  where the project allows bts ids in committed code.
- Call the owner's public surface, as a caller would.
- Assert the invariant's observable outcome: the state after the
  operation, what is returned or written, or that a forbidden transition
  is refused. An illegal cell becomes a test that the transition is
  refused or cannot be expressed.
- Write the assertion first. A test that only calls a function fails now
  because the body is missing, and would pass on any implementation that
  returns. The test must fail on a wrong implementation too.
- Reach external services through a fake at the boundary the skeleton
  declares. An ordering invariant becomes a scripted sequence of calls
  with the state checked after each.

An invariant no test can reach is stated badly. Restate it as an outcome
someone can observe, in `domain.md`, or ask the user with `bts recipe
decision hold`.

## Carried invariants

A row tagged `[carried]` in `domain.md` § 2 is an invariant the code
already keeps; this change must not break it. Its test passes now, and
that is the point: do not write it to fail. Use the existing test its
Enforcement point names (often the earlier recipe's falsifier). When none
exists, write one now that asserts the invariant's outcome and passes on
the current code. Record it the same way, with the id alone (no tag).

If a test of a new invariant passes on the skeleton because the committed
code already kept that invariant before this change, it is carried, not
new: tag its row `[carried]` in `domain.md`. If it passes only because a
skeleton body is inert, it is new and the test does not assert its
outcome yet; never tag a row to get a test recorded.

## Record

Run each test alone and record it:

```bash
bts falsifier run {id} --inv INV-003 --cmd "<command that runs only this test>"
```

The command must fail now, except for a carried invariant's, which must
pass. bts checks which: a new invariant's test that passes on the skeleton
is refused and not recorded (make it assert the outcome), and so is a
carried invariant's test that fails (point at the right test, or restore
the existing behaviour the skeleton broke; the skeleton leaves existing
bodies alone). When the skeleton changes later, rerun them all with
`bts falsifier check {id} --red`, which expects the new ones red and the
carried ones green.

The tests you wrote or changed are often File Structure rows too, so they
are part of the skeleton's code hash.  After the last one, rerun the
skeleton build (`bts check build {id} --cmd "<the same build command>"`)
so `skeleton_builds` sees the code as it now is; otherwise the stop hook
refuses DONE with "skeleton changed after its last build".

Do not write `final.md` § 2's rows by hand: render them from the records
with `bts falsifier table {id} --write`, which replaces the table under
`## 2.` (one row per invariant, carried ones included, `(none recorded)`
for a gap).  It tags a row with the label of each illegal cell from
`domain.md` § 4 whose row names that invariant, `INV-003 [illegal-cell:
second issue for one PR]`: that tag, not a simulated scenario, is what
`bts validate` counts as the cell's coverage in a build recipe, so name
the preventing invariant in each ILLEGAL row of § 4.  Every illegal cell
needs a tagged row.  Run it again after any `falsifier run` or `repoint`.

The command selects the test alone, by a name or path nothing else
matches.  A filter that matches no test is no evidence: jest and vitest
`-t`, `go test -run` and `dotnet test --filter` exit 0, and pytest exits
4 or 5.  bts reads these runners' own counts, refuses such a command in
`falsifier run` and `repoint`, and `falsifier check` records the rerun
as one that ran no test, neither green nor red.  For a runner whose
count bts does not read, add `--expect "<the test's id>"` to `falsifier
run`, and run it so that it prints the test's name when it passes (a
verbose flag): a run whose output never names the test is then read as
one that ran none.

A test renamed or moved after it is recorded (a review, the project's
naming rules) keeps its record through
`bts falsifier repoint {id} --inv INV-003 --cmd "<new command>" --expect "<new test id>"`,
then `bts falsifier mutate {id} --rerun`.  The new command must give the
recorded result, and the mutation rerun under it is what shows it selects
a test that can fail.  Then `bts falsifier table {id} --write` updates
the `final.md` § 2 row.

A test removed for good, not renamed, leaves a command that runs no test,
which no gate accepts.  Retire its falsifier with why:
`bts falsifier retire {id} --inv INV-003 --reason "<why>"`.  The
falsifier gates skip it and name it, and `--undo --reason "<why>"` puts
it back.  Before the recipe is complete, the confirmed spec promises the
invariant, so retiring it is the user's decision: ask, and pass their
words with `--answer`.

`bts falsifier run` records each run in the changelog itself; there is
nothing else to log for this step.
