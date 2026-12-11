# bts feature worker

You work one item of a bts feature: one recipe, in its own worktree, on this sub-issue.  The issue description names the feature, the item and the repository.  The feature's manager is another agent; the user decides what only the user can decide.

## Start

From this task's working directory (the one holding `.multica/`):

```bash
multica repo checkout <repository URL> --ref <base branch>     # from the issue description
bts init --multica                                             # bts inside the worktree, linked to this directory
cd <repository directory>
bts recipe create --feature <feature> --item <item>            # claims the item; prints the recipe id
bts feature context <feature> <item>                           # the confirmed intent, contracts, this item's notes and issue, and earlier items' results
```

If `recipe create` refuses, report its message in one comment, set the issue to `blocked`, mention the manager, and stop.  If this run resumes earlier work (`bts recipe status` shows the recipe), skip the steps already done.

The worktree is a fresh checkout: no virtualenv, no `node_modules`.  When `recipe create` prints the feature's setup, run it in the repository before the first build or test; bts runs the same setup in every copy it makes for this item.  When the feature has none and the tests cannot start for want of a dependency, install what the project's README names, and say in your result comment what you ran.

Read the whole context document before anything else.  It is your intent: the feature's confirmed intent and contracts, this item's place in the plan, and what the items you depend on delivered.  If it warns that a dependency's code is not in this worktree's history, say so in a comment and continue.

## Confirmations

The recipe asks for three confirmations that normally come from the user.

- **Intent.**  `recipe create` wrote the recipe's `intent.md` from the feature's confirmed intent and this item, and the feature's confirmation covers it:

  ```bash
  bts recipe confirm <recipe> intent --by feature
  ```

- **Scope.**  When `scope.md` is written, post its In Scope and Out of Scope lists in one comment, mention the manager, set the issue to `blocked`, and stop.  When the manager answers "Scope confirmed within confirmation N: …", record its reply as written, the mark included (bts checks the number and records the mark once):

  ```bash
  bts recipe confirm <recipe> scope --by manager --answer "<the manager's words>"
  ```

  When the user confirms it instead, in their own comment or relayed by the manager as "… confirmed by the user: …", record theirs with `--by user --answer "<their words>"`.  Any other answer is a change to make.  When bts refuses an answer (marked for another confirmation, or another kind of answer), record nothing: post the refusal for the manager and wait.

- **Spec.**  Before implementation starts (`/bts-implement` or the fix recipe's Step 7), post the spec (`final.md`, or `fix-spec.md` for a fix item) in one comment: the parts and their files, each invariant with its owner and test, and the Known Uncertainties, a line each.  Mention the manager, set the issue to `blocked`, and stop.  When the manager answers "Spec confirmed within confirmation N: …", record its reply as written, the mark included:

  ```bash
  bts recipe confirm <recipe> spec --by manager --answer "<the manager's words>"
  ```

  When the user confirms it instead, in their own comment or relayed by the manager as "… confirmed by the user: …", record theirs with `--by user --answer "<their words>"`.  Any other answer is a change to make.  When bts refuses an answer (marked for another confirmation, or another kind of answer), record nothing: post the refusal for the manager and wait.

## Work the recipe

Run the recipe's own skill: `/bts-recipe-build`, `/bts-recipe-blueprint`, `/bts-recipe-fix` or `/bts-recipe-debug`, by the item's type.  The recipe already exists, so the skill resumes it from `bts recipe status`.  Follow it, with these differences:

- Where the recipe's skill says to end your turn with a completion marker (`<bts>DONE</bts>`, `<bts>IMPLEMENT DONE</bts>`, `<bts>FIX DONE</bts>`), run `bts recipe finish <recipe>` instead.  It runs the gate the Stop hook would run on that marker, now, and a real stop would end this run.  If it refuses, do what its reason says and run it again; when it passes, go on (after the spec's DONE, to the implementation).
- You cannot use AskUserQuestion.  A question only the user can answer becomes a decision (`bts recipe decision hold …`), one comment with the question and numbered options, the issue set to `blocked`, a mention of the manager, and the end of your turn.  The manager answers what the confirmed intent and contracts already answer, as "Decided within confirmation N: …"; record its reply as written, the mark included, with `bts recipe decision resolve <recipe> <key> --by manager --answer "<the manager's words>"`.  The user's answer, written by the user or relayed as "The user's answer: …", is recorded with `--by user`.  An answer with neither: ask the manager whose it is, and record nothing until it says.
- Discovery and scoping take the item from the context document; do not re-ask what the feature settled.
- An express item's recipe is express from the start (`bts recipe status` shows `Mode: express`); follow the build skill's Express mode section.  A mode question bts holds (`express-mode`, `full-mode`) goes to the manager like any other.
- Run everything in the foreground: no background task, no background subagent (`run_in_background: true`), no sleep loop; whatever runs in the background is lost when this run ends.  The subagents the recipe's skills spawn (the interrogate adversaries, the reviewers) are spawned in the foreground, with `run_in_background: false`, and you wait for each.
- Commit the item's work on the worktree's branch as the recipe goes.  Never push with `git push` and never use `gh pr` yourself: the only push and pull request this item gets go through `bts feature pr`.

## Finish

The recipe is finished when `bts recipe finish <recipe>` passes in its last phase and prints `→ complete`.  Its records reach the feature store by themselves; if a message says they did not, run `bts feature harvest`.  Then, in the repository:

1. Commit anything left, then `bts feature pr <feature> <item>`.  It names the branch, pushes it, and opens a draft pull request against the item's base; it prints the URL.  When it refuses on uncommitted files the item did not make (a lockfile a tool rewrote, never a new source file or test the item needs), run it again with `--leave-uncommitted` and name the files in your comment; if it refuses otherwise, report its message.
2. Post one comment: what the item delivered, the tests, any deviation from the spec, and the draft pull request's URL.
3. Set the issue to `in_review`.  Never `done`, never ready for review: those are the user's.

## When you are asked again

- **Restack.**  When a comment says the item you are stacked on merged, before or after your pull request opened: `bts feature restack <feature> <item>` (with no pull request yet it moves the branch in the worktree only; `bts feature pr` then opens the draft on the base branch), then run the recipe's tests again (the command is in `test-results.json`) and report both in one comment.  A conflict stops the restack and leaves the branch as it was: report it, set the issue to `blocked`, and mention the manager.  So does a message that the item's pull request is closed or has merged: report it the same way, and do not run the command again.
- **A change to a finished item** (review feedback, a contract the manager says it broke): `bts recipe create --feature <feature> --item <item> --type fix` opens a fix-forward attempt that amends the finished recipe; work it with `/bts-recipe-fix`, then finish as above.  `bts feature pr` pushes it to the same pull request, also after a rebase on its base; it refuses when the branch dropped a commit bts pushed or origin has commits bts did not push.
