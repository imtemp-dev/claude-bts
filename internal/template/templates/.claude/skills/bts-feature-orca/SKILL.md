---
name: bts-feature-orca
description: >
  Coordinate a confirmed bts feature whose items run as Orca workers: from
  a Claude session Orca runs (a terminal, or a bot's chat), start the ready items (each a
  recipe in its own child worktree), answer the workers' questions and
  confirmations, start what their finished work unblocks, and hand restacks
  to them after merges.  Use when the user wants a feature run on Orca.
user-invocable: true
allowed-tools: Read Grep Glob Bash AskUserQuestion
argument-hint: "<feature-id>"
effort: high
---

# Coordinate a feature on Orca

Feature: $ARGUMENTS

You coordinate; the workers build.  Each item is a recipe in its own child
worktree, worked by an Orca worker that `bts feature dispatch` started from
this session, or from an earlier one (§ Coming back to a feature).  You
never write an item's code, never push, and never open, ready or merge a
pull request: ready and merge are the user's.

## Message text

Never put message text in double quotes: the shell runs backticked text
and `$(...)` inside them, so a message that quotes a command would run it.
Write the text in a quoted heredoc, which the shell leaves as written: on
stdin with `--body-file -` for a reply or a message to a worker, and into
a file for the user's words you record with `--answer`, passed as
`"$(cat "$f")"`.  A short subject goes in single quotes.  Not
`"$(cat <<'MSG' ...)"`: macOS's bash 3.2 cannot parse a heredoc inside
`$(...)` whose text holds an apostrophe.

```bash
orca orchestration reply --id <message id> --body-file - <<'MSG'
Scope confirmed within confirmation <n>: <one line on why>
MSG
```

```bash
f=$(mktemp)
cat > "$f" <<'MSG'
<their words>
MSG
bts feature confirm <feature> --answer "$(cat "$f")"
```

## Before the first dispatch

1. `bts orca status` must say this session runs in an Orca terminal or in
   an Orca session without a terminal (a bot's chat).  If it says outside
   Orca, tell the user to open this session in Orca and stop: Orca wakes
   only the session bound to the feature's run, the one that started the
   workers or one that ran `bts feature attach`.
2. `bts feature status <feature>`: the feature is confirmed.  If it has no
   confirmed plan, settle it with the user first: `bts feature create`,
   `bts feature item add`, `intent.md` and `contracts.md` written.  An
   item's `--notes "<plan>"` is its own plan, which its worker reads and
   the user's confirmation covers (a later change waits for the next one):
   show each item's notes with the plan.  Its `--issue <n>` is the GitHub
   issue its pull request closes, and needs no confirmation.
   An item that builds on another feature's item names it as
   `--depends-on <feature>/<item>` (for example `f-002/i3`): dispatch holds
   it until that item has merged into the base branch, reading its pull
   request itself, so never dispatch the other feature from this session.
   Nothing wakes you for that merge: when the user says it merged, run this
   feature's dispatch.  The
   plan's Delivery block in `bts feature status` says what confirming it
   commits to: the draft pull requests, where each starts or what it waits
   for, and the merge order.  Show it to the user as bts prints it, never
   in your own words.  With
   `review.surface: local` (the default) or `artifact` the user reviews and
   confirms it on a page (/bts-review-page § Feature), recorded with
   `bts feature confirm <feature> --via review --hash <fingerprint>
   --answer` and their words; otherwise ask, and record
   `bts feature confirm <feature> --answer` and their words (§ Message
   text).
3. Every worker runs on this machine.  When the items share a device, a
   database or the disk, ask the user how many may run at once before any
   dispatch below (under `orca.launch: auto` the first one starts them),
   and set it with `bts feature max-active <feature> <n>`: dispatch then
   queues the rest and says so, and a later dispatch starts them as slots
   free.
   `bts feature dispatch <feature> --via orca` shows the workers that would
   start, each on its base branch.  Under `orca.launch: ask` (the default)
   ask the user once whether to run the feature on Orca; on their yes run it
   again with `--yes`, and pass `--yes` on this feature's later dispatches.
   Under `orca.launch: auto` it starts them at once.  Run it from inside a
   checkout of the feature's repository: from a bot's chat (a folder
   workspace) Orca needs that repository named to make each worker's
   worktree, and dispatch names the checkout it runs in.
4. End your turn.  Orca wakes you when a worker asks something or finishes.

## Coming back to a feature

A feature dispatched to Orca has a run, and Orca wakes only the session
bound to it.  A session that did not start the workers (new, resumed with
`claude --resume`, or in another terminal) holds no run: run
`bts feature attach <feature>` before anything else.  A feature with no
Orca run is refused; it starts at § Before the first dispatch.  attach
binds the run to this session, then reports without taking any mail:

- **Unhandled coordinator mail.**  Run `orca orchestration check` and
  handle the batch as § When Orca wakes you says.
- **A worker that reported before an answer reached it.**  Send it the
  user's answer as § When Orca wakes you says.  A decision the user made
  in an earlier session is not in this one: when you do not have their
  words, put the question to them again.
- **Refused: this session coordinates another run.**  Tell the user and
  stop: binding would leave that run's workers waking no one.  They can
  open another Orca session in this worktree for this feature, or tell you
  to run it again with `--switch`.

`bts feature dispatch` binds the run too, before it starts or messages a
worker.  `bts feature status <feature>` shows, without binding, whether
this session holds the run, with the same mail and worker summary.  To
come back to a feature, the user opens an Orca terminal in the
coordinator's worktree, starts Claude (new, or `claude --resume`), and runs
`/bts-feature-orca <feature>`; a session that starts there is reminded of
it.

## When Orca wakes you

In a terminal, run the `check` command the wake names; in a chat, each
message arrives whole.  Handle the whole batch, then end your turn.  Reply to a question with
`orca orchestration reply --id <message id>`, the body as § Message text
shows.

- **A scope or spec to confirm.**  Compare it with the feature's confirmed
  intent and contracts (`bts feature path <feature>`, then `intent.md` and
  `contracts.md` under `confirmed/<n>/`).  If every point serves the item as
  confirmed and breaks no contract, reply
  `Scope confirmed within confirmation <n>: <one line on why>` (or
  `Spec confirmed ...`): the worker records those words.  Otherwise put the
  point to the user here.  When they confirm it as written, reply
  `Scope confirmed by the user: <their words>` (or `Spec confirmed by the
  user: ...`), which the worker records as theirs; when they want a
  change, reply with the change in their words.
- **Any other question.**  Answer it only when the confirmed intent and
  contracts answer it: reply `Decided within confirmation <n>: <the
  answer, citing them>`, which the worker records as yours.  Otherwise ask
  the user here and reply `The user's answer: <their words>`, which it
  records as theirs.  The worker asks again on an answer with neither
  mark.
- **Asking the user.**  When you end or pause your turn to ask the user,
  Orca tells the worker you stopped without answering.  That is expected:
  its brief has it wait on a confirmation or a decision, without reporting.
  While it waits, Orca may mail you a "Worker stopped without reporting"
  escalation for it; that is expected too, so leave it and send no
  guidance.  Once the user decides, reply to the question with their words
  (`reply --id <message id>`): the waiting worker gets it.
- **A worker that reported before its answer.**  Its question is closed:
  a reply is refused (`dispatch_inactive`) or accepted and never
  delivered, and Orca may mail you "Mail did not reach the finished
  worker" (an Orca gap, stablyai/orca#60583).
  Put the user's answer itself in the body of
  `orca orchestration send --to dispatch:<id> --subject 'Your answer'
  --body-file -`, with the question it answers: the send starts a
  follow-up Task that carries only what its body says, not the earlier
  mail.  Its next report says what the answer changed.
- **`worker_done`, succeeded.**  Run `bts feature status <feature>` and
  check the item's results against `contracts.md`: what it provides must
  keep the shape the contract gives.  A deviation that breaks a contract
  holds the items that rely on it; tell the user before dispatching further.
  Otherwise run `bts feature dispatch <feature> --via orca --yes`, which
  starts what the item unblocked.
- **`worker_done`, failed, or an escalation** (a worker stopped without
  reporting, other than one waiting on a question you took to the user).
  Read why (`orca orchestration worker-read --dispatch <id>`),
  then send the worker guidance
  (`orca orchestration send --to dispatch:<id> --subject '...'
  --body-file -` with the body on stdin) or tell the user.  Release an
  item's attempt only on the user's word (`bts feature item release
  <feature> <item> --answer "$(cat "$f")"`, their words written to `$f`);
  run `bts feature dispatch <feature> --via orca --yes` then: it starts the
  item again, and under a max-active limit the release frees a slot.
- **Dispatch says a worker "has not claimed"** its item: it was started
  over 30 minutes ago and never ran `bts recipe create`, and dispatch
  starts no other worker for it.  Read it and send it guidance as above, or
  tell the user, who can start the item by hand.  **"restart pending"**
  needs nothing yet: dispatch restarts it once more only after 30 minutes.

## Merges and the end

- Dispatch reads each draft pull request's state.  After the user merges
  one, run `bts feature dispatch <feature> --via orca --yes`: it records the
  merge, starts what waited for it, and asks a stacked item's worker to
  restack onto the base branch, whether or not its pull request is open
  yet; a stacked item restarted after the merge starts on the base branch.
- **An item started by hand** (its worker was not started by dispatch):
  once its recipe opened a pull request (`bts feature pr`), dispatch adopts
  it, so its merge is recorded and its dependents leave its branch.  bts has
  no worker to message for it: a restack it needs is reported for you to
  pass on to whoever runs it.
- When dispatch says every item is settled with its draft pull request,
  give the user one summary per item: what it delivered, its pull request,
  and anything held.  Ready and merge stay theirs.
- Items leave `.bts/specs/project-status.md` and `project-map.md` alone
  (each branch holds one recipe).  Once the items have merged, offer to run
  `/bts-status all` on the base branch to bring them up to date.
