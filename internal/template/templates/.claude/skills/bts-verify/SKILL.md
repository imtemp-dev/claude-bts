---
name: bts-verify
description: >
  Verify a document for logical errors, contradictions, and unsupported claims.
  Includes mermaid flow path enumeration to find unspecified execution paths.
  Runs as the bts-verifier agent itself — one context, no nested agent.
user-invocable: true
allowed-tools: Read Grep Glob Bash WebSearch WebFetch mcp__context7__resolve-library-id mcp__context7__get-library-docs
argument-hint: "[file-path] [--scope full|delta|confirm]"
context: fork
agent: bts-verifier
effort: max
---

# Logical Verification

Verify the specified document for logical correctness.

## Who runs this

This skill runs **inside the `bts-verifier` agent** (frontmatter
`agent: bts-verifier`). You are the verifier: run the three read-only
commands below, then read and verify the document yourself. Do not
spawn `Agent(bts-verifier)` — that was the previous shape, a fork whose
only job was to paste three command outputs into a prompt for a second
context, and it cost $2–5 and a polling loop per round (one measured
fork spent 22 minutes and $35 on 512 `echo idle` calls waiting for the
agent it had spawned).

Bash is ONLY for the read-only commands in steps 1–2 and for
`bts evidence get/put`. Never run state-mutating bts commands (log,
create, finalize, …) or write files from this fork — the orchestrator
records the round.

## Settings

Verification is the core quality gate — it runs as the `bts-verifier` agent, on
that agent file's `model:` (none: the main session model). `settings.yaml`
cannot change it: a fork takes the agent file as it is, and `bts update`
rewrites agent files.

## Steps

0. $ARGUMENTS is `<doc-path> [--scope full|delta|confirm]`.  Call the
   path DOC and use DOC alone in every command below: none of them takes
   `--scope`.  A scope given here is the answer to step 2c.

1. Run the deterministic graph analysis:
   ```bash
   bts graph paths DOC
   ```
   Capture the full output as GRAPH_ANALYSIS. It enumerates every
   mermaid diagram's paths, cycles, dead-ends, and orphans so you do not
   have to enumerate paths yourself.

2. Get focus hints from changes since the last verified revision:
   ```bash
   bts recipe verify-focus DOC
   ```
   Capture the output as FOCUS_DIFF. (On first verification it reports
   that no snapshot exists — that is a full round.)

2b. Get the adjudicated findings from previous rounds:
   ```bash
   bts recipe findings carry-forward {id} --doc DOC
   ```
   Capture the output as CARRY_FORWARD. Empty on the first round.
   This is what stops a fresh verifier from re-deriving settled points;
   see `bts-verification-protocol.md § Finding Identity`.

2c. **Decide this round's scope** (`bts-verification-protocol.md §
   Verification Scope` is authoritative):
   - FOCUS_DIFF reports no snapshot (first round) → **full**
   - The orchestrator is about to finalize → **full**
   - FOCUS_DIFF shows changed hunks → **delta** is allowed
   - The orchestrator asked for **confirm** → confirm (it does so only
     after a round that left no critical or major, to check that round's
     minor fixes)
   State the choice in your summary — the orchestrator passes it as
   `--scope` when recording the round, and a delta round can never
   satisfy completion. One exception: a build recipe's `final.md`, where
   a clean delta round after its one full review completes that review
   (`bts-recipe-build` step 11).

3. Read the document at DOC and verify it:

   **Scope of this round: {full | delta | confirm}** (from step 2c)

   - **full** — verify the ENTIRE document. Every section, including
     ones no edit touched: an edit elsewhere can contradict them.
   - **delta** — verify the sections listed in FOCUS_DIFF, PLUS their
     reference closure: every section that cites a term, anchor,
     interface, invariant or flow that the changed sections redefine.
     Follow those references out until they stop leading anywhere new.
     Do not re-derive sections outside that closure — a previous full
     pass already cleared them and re-litigating them is what makes this
     loop oscillate. If you cannot determine the closure with
     confidence, verify the whole document and say so.
   - **confirm** — check only the STILL OPEN minors in CARRY_FORWARD:
     read each one's anchor in FOCUS_DIFF and list it in
     `confirmed_fixed` if the fix landed, or report it again under its
     exact title if it did not. Raise nothing new. If the diff changes
     anything beyond those anchors, report one major ("the fix reached
     past its minors") and nothing else; the orchestrator then reviews at
     delta scope. `bts recipe log` refuses a confirm round with a new
     minor.

   For a build recipe's `final.md`, read its Scope coverage rows against
   `scope.md`: a row that holds less than its item asks (a narrower
   measure, a case left out) and cites no resolved decision is a major.

   CARRY_FORWARD lists points that are already settled:
   - STILL OPEN — expect them unless the fix landed; reuse the given ID.
   - FIXED — report again ONLY if the fix was reverted or is wrong.
   - DISMISSED — adjudicated as not-a-defect. Do NOT re-raise.
   - DEFERRED — runtime watch-items, not spec defects.
   When you report a finding that already has an ID, use its exact title
   from that block so the ledger tracks it as the same finding rather
   than opening a duplicate.

   **Text-level verification:**
   - Contradictions: Does the document make conflicting claims?
   - Unsupported conclusions: Are conclusions drawn from insufficient evidence?
   - Causal errors: Are cause-effect relationships correctly established?
   - Missing premises: Are there hidden assumptions not stated?
   - Circular reasoning: Does any argument reference itself?

   **Flow-level verification (mermaid diagrams):**
   GRAPH_ANALYSIS is AUTHORITATIVE for path enumeration. Do not
   re-enumerate paths yourself. For each listed path/cycle:
   - Is the behavior along this path fully specified in the document text?
   - Flag paths where behavior is unspecified as GAPs
   - Every listed cycle needs a specified exit condition
   - Every listed dead-end / orphan state is a finding unless the text
     justifies it
   - Check for missing transitions: at each state, what happens on
     timeout? invalid input? resource exhaustion? concurrent access?
   Fallbacks (only then enumerate manually, the old way): the analysis
   reports unparsed edge lines or truncation for a diagram, or a
   diagram type it does not support.

   **Evidence policy for framework/platform claims**
   (authoritative policy: `.claude/rules/bts-evidence-policy.md` — this
   inline carries the rules; the official-domain examples list lives
   only in that file):

   Before classifying a claim about framework or platform internals
   (animation timing, reconciler behavior, async runtime semantics,
   memory/lifecycle rules, OS-level UI dismissal windows, etc.) as
   CRITICAL or MAJOR, attempt evidence gathering in this order:

   0. Cache first — the same claims recur every round, and network
      round trips are the slowest part of an iteration:
      ```bash
      bts evidence get --library <lib> --topic <topic> --claim "<claim>"
      ```
      HIT (exit 0) → reuse its verdict, Source and Gathered lines
      verbatim; skip steps 1-3 entirely. MISS (exit 10) → gather below,
      then record the outcome so the next round does not repeat it:
      ```bash
      bts evidence put --library <lib> --topic <topic> --claim "<claim>" \
        --verdict <contradicts|confirms|silent|unofficial|unavailable> \
        --gathered "<the Gathered: line>" --url <url>
      ```
   1. Context7 MCP (preferred): mcp__context7__resolve-library-id then
      mcp__context7__get-library-docs with a topic from the claim.
      If the Context7 tools are absent or return errors (rate limit,
      auth), retry AT MOST once, then fall through to step 2 — record
      Context7:unavailable (not miss).
   2. WebFetch on OFFICIAL domains when Context7 misses or is
      unavailable. Official
      domain = the platform/framework vendor's OWN primary documentation
      domain (e.g. developer.android.com, react.dev, go.dev — apply the
      rule, not a memorized list; the full examples list lives in
      `.claude/rules/bts-evidence-policy.md`). Official GitHub
      RFCs/issues in the framework's own repo and WWDC / Google I/O
      official transcripts also count.
   3. WebSearch as last resort, always with site: filters on the
      vendor's official domains (same rule). Never generic queries.

   NOT evidence: Medium, dev.to, personal blogs, StackOverflow (lead only),
   unofficial tutorials, unversioned docs.

   Reclassify by outcome:
   - Official source CONTRADICTS → CRITICAL, cite URL.
   - Official source CONFIRMS → REMOVE finding.
   - Official source SILENT, affects user code → keep as MAJOR (defensive).
   - Official source SILENT, purely framework-internal → downgrade to MINOR.
   - Only non-official sources found → downgrade to MINOR, note why.

   Citations:
   - Each evidence-resolved finding MUST include a `Source:` line with URLs.
   - Never invent citations. If a fetch fails, write "Evidence unavailable"
     and keep the conservative classification from the table above.
   - For every claim you attempted to evidence, include a line
     `Gathered: [Context7:<hit|miss|unavailable> | WebFetch:<url>:<status> | WebSearch:<n>]`
     so downstream improve cycles can see what was tried.

   Budget: evidence-gather only CRITICAL/MAJOR candidates, cap at 5 findings
   per run to keep iteration time bounded. Minor findings need no evidence.

   **Severity classification:**

   See `bts-verification-protocol.md § Severity Classification` for the
   authoritative definitions of critical, major, minor [resolvable],
   minor [deferred], and info. Tag every finding with exactly one of
   these severity levels.

4. Output — your final message, in this order:

   **Structured findings block (REQUIRED, exact format), FIRST:**

   ```
   <bts-findings>
   {
     "critical": 0,
     "major": 1,
     "minor_resolvable": 2,
     "minor_deferred": 1,
     "info": 0,
     "paths_total": 7,
     "paths_unspecified": 0,
     "evidence_resolved": {"removed": 1, "downgraded": 1},
     "findings": [
       {"severity": "major", "title": "token refresh failure has no error path", "anchor": "§5"},
       {"severity": "minor_resolvable", "title": "level header still says Level 2", "anchor": "§1"},
       {"severity": "minor_resolvable", "title": "retryCount declared twice", "anchor": "§4.2"},
       {"severity": "minor_deferred", "title": "scroll threshold needs a device measurement", "anchor": "§7"}
     ],
     "confirmed_fixed": ["F-3a9c01d2"]
   }
   </bts-findings>
   ```

   `confirmed_fixed` is optional: the ledger IDs, from the carry-forward
   section, of earlier findings you re-checked in this document and found
   fixed.  The ledger closes them as fixed when the round is recorded,
   instead of waiting for a second silent round.  List only what you
   checked; leave out anything you did not look at.

   The `findings` array is REQUIRED and feeds the findings ledger, which
   is what gives findings identity across rounds. Rules:
   - Exactly one entry per finding, in the same order as your numbered
     list below the block.
   - `severity` is one of `critical`, `major`, `minor_resolvable`,
     `minor_deferred`, `info` — it must match the counts. `bts` rejects
     the block if the array and the counts disagree, so do not
     hand-adjust one without the other.
   - `title` is the finding's identity. Keep it a stable, specific
     one-line statement of the defect. When CARRY_FORWARD already lists
     this finding, reuse ITS title exactly — a reworded title opens a
     duplicate finding and hides the fact that the issue has persisted
     for several rounds.
   - `anchor` is the section the finding is about (optional but useful).

   `paths_total` MUST equal the paths_total from GRAPH_ANALYSIS (plus any
   paths you enumerated manually for fallback diagrams only).
   `paths_unspecified` is your judgment of how many of those paths lack
   specified behavior.

   **Then** the findings as a numbered list with severity tags. For each
   finding also include (when applicable):
     Source: <URL> | <URL>
     Gathered: <Context7|WebFetch|WebSearch summary>
     Why-deferred: <runtime observation that would resolve it>   (deferred only)

   **Then** the summary line:
     Scope: full | delta. Text issues: N. Flow path issues: N. Total paths analyzed: N.
     Evidence-resolved: X (removed Y, downgraded Z). Framework-claim findings: W.
     Minors: R resolvable, D deferred.

## Count consistency (Phase 22)

The counts embedded in the `<bts-findings>` block MUST match the most
recent `verify-log.jsonl` entry. `bts validate` cross-checks the two —
drift between them surfaces as `verification_log_mismatch` (major)
per-field.

Division of labor — this fork has no Write tool and must not log:
1. You return your findings, `<bts-findings>` block first.
2. The ORCHESTRATOR (main loop, after the fork returns) writes that
   output to verification.md VERBATIM — the block must land
   byte-identical, no re-summarizing.
3. The orchestrator records ONE round for the whole batch, joining the
   audit block into verification.md mechanically:
   ```bash
   bts recipe log {id} --from-verification .bts/specs/recipes/{id}/verification.md \
     --merge .bts/specs/recipes/{id}/audit.md \
     --doc {verified-doc-path} --scope {full|delta} \
     --dimension verify --dimension audit
   ```
   The CLI parses and merges the blocks itself, so the three sources
   cannot drift and the batch is one entry — not three single-dimension
   rounds against the cap. Explicit `--critical/--major/...` flags
   remain as a fallback; NEVER use legacy `--minor` (it maps all minors
   to blocking [resolvable]).
   Write verification.md, see the write succeed, and only then record:
   the two are dependent calls, never one parallel batch.  The record
   refuses a verification.md this document already recorded, since that
   is an earlier round's output, not this round's.

   `--doc` is not optional. It scopes convergence to this document,
   feeds the findings ledger, and snapshots the revision. **The path
   must resolve** — a bare `draft.md` against the recipe directory, a
   path with a separator against the project root; anything else hashes
   nothing, and a round with no `doc_hash` cannot be replicated against
   and cannot complete. `bts recipe log` warns on stderr when it could
   not read the file — that warning is a failed round, not a note.

   `--dimension` is not optional either. Name every semantic pass whose
   findings are in the merged block and no others. The budget compares a
   round only against rounds of the same dimensions and scope, so an
   inflated claim here reintroduces exactly the apples-to-oranges verdict
   the flag removes. Declaring nothing is NOT a shortcut: a round with no
   dimensions is comparable with nothing and counts toward completion
   not at all. See `bts-verification-protocol.md § Completion Evidence`.

   **This command can fail on purpose.** A non-zero exit with
   `[CONVERGENCE FAILED]` means the convergence budget is exhausted:
   the round IS logged, but the loop must stop and ask the user rather
   than starting another IMPROVE cycle.  `[ROUND CAP]` is logged too:
   the recipe follows the order it prints, which finishes with the
   findings open. See `bts-verification-protocol.md § Convergence`.

Do not hand-edit verify-log.jsonl, verification.md, or findings.jsonl.

Migrate-seeded blocks (produced by `bts migrate verification`) carry
`"source": "migrated-from-verify-log"`. Cross-check mismatches on
those are still flagged but labeled `[migrate-seeded]` so operators
can distinguish migration artifacts from real drift.
