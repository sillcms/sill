---
name: judging-alternatives
description: >-
  Compare two independent solutions to the same task (for example one from Devin and one from Codex)
  and recommend which to land, both, or neither. Use after building-alternatives has produced a second
  solution. Read-only apart from temporary diagnostic tests you delete. Do NOT use for building either
  alternative (building-alternatives) or for ordinary review of a single change (reviewing-changes).
---

# Judge two solutions

Judge both solutions against the same contract. Do not favor the first because it came first, or the second because it is new. Treat each author's report as a claim to check.

## Time

Split your time evenly between the two. Do not finish validating one before starting the other. If time runs short, decide from the evidence you have, list what you did not check, and answer `inconclusive` if the decision depends on it.

## Establish the contract

Read both diffs before running anything. Derive the requirements from the task spec in `docs/specs/`, linked issues, ADRs, existing behavior and `AGENTS.md`, not from either solution. Run the same focused tests against both, plus any temporary test you write to probe a difference; delete those afterwards and judge the original diffs.

## Does the second solution qualify?

Answer each separately, true or false, regardless of which you prefer:

- **Same problem:** it meets the same contract, not a smaller or neighboring one.
- **Materially different:** a genuinely different design, not cosmetic variation.
- **Verified:** focused tests or a reproduction prove its claims. An unrelated passing suite does not count.
- **Safeguards kept:** cache purges, notifier-in-transaction, permission checks, language filters, migration safety and error mapping are intact.
- **Scope right:** focused, with no unrelated changes.

## Compare, in this order

1. **Contract, correctness and safety:** requirements met, edge and failure cases, security, data integrity, no regressions.
2. **Architecture:** the change lives in the narrowest package that owns it; public-site writes purge the right tags; no new queries on visitor routes without a reason; server and static-export output match.
3. **Verification:** regression tests for fixes, behavior tests for features, assertions that would fail on a real regression.
4. **Completeness:** migrations, routes, `Deps` wiring, capabilities, README and reference docs.
5. **Scope and maintainability:** no speculative abstraction, no duplicated rule that can drift, no drive-by refactors.
6. **Finish:** formatting, comments that follow `writing-comments`, clear errors for API callers.

The first criterion with a real, evidenced difference decides, unless the winner loses badly on an earlier one. Size, test count, novelty and style never decide on their own.

## Report

The qualification answers, then one recommendation: `first`, `second`, `either` (materially equal; do not invent a winner), `hybrid` (only when specific parts of both are needed and combine cleanly; name them) or `inconclusive`. Cite the test, command output or `file:line` behind each deciding point, list the tests you ran on each, and set your confidence by the evidence, not by how sure you sound.
