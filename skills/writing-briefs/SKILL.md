---
name: writing-briefs
description: >-
  Write the brief that sends a build, a fix round, a re-review or a merge request to another agent,
  by rendering a template with scripts/brief.sh. The script fills the issue, title, acceptance
  checks, pull request, head and branch from gh, and refuses a brief with an unfilled slot, a stray
  issue number, a closed issue or a pull request title without the issue number. Use whenever you
  delegate work on a Sill issue or pull request. Do NOT use for the review itself
  (reviewing-changes), pull request descriptions (writing-prs), or task specs and other docs
  (writing-cms-docs).
---

# Write a brief

A brief written by hand goes out with the wrong issue number, lines left over from another task, or an empty slot. Render it from a template instead, and send exactly what the script prints.

## Pick the template

| Job | Template | Goes to |
| --- | --- | --- |
| Build an issue from `main` | `templates/build.md` | a builder agent |
| Fix the blocking findings of a review | `templates/fix-round.md` | a fresh builder agent, with the original brief and the last report |
| Check a new head against the earlier review | `templates/re-review.md` | the reviewer merge rule 3 in `docs/decision-policy.md` names |
| Ask for a merge decision | `templates/merge-request.md` | the `cto` subagent |

Start a fix round with a fresh agent. Resume the earlier agent only when the work needs state that lives in it, such as an open checkout or a running process. A first review needs no template: load `skills/reviewing-changes` and give the reviewer the pull request and an output path.

## Render it

```sh
skills/writing-briefs/scripts/brief.sh <template> --issue N [--pr N] \
  [--set KEY=VALUE] [--file KEY=PATH] [--allow-ref N] ...
```

- `brief.sh` fills `{{ISSUE}}`, `{{ISSUE_TITLE}}` and `{{ACCEPTANCE_CHECKS}}` (the lines under the issue's `## Acceptance checks` or `## Acceptance criteria` heading) from `gh issue view`, `{{PR}}`, `{{HEAD_SHA}}` and `{{BRANCH}}` from `gh pr view`, and `{{RENDERED_AT}}` from the clock. Never type these.
- Give every other slot with `--set KEY=VALUE`, or `--file KEY=PATH` for a multi-line value such as the findings. A `--set` cannot replace a value that came from `gh`.
- It prints the brief on standard output and `brief sha256: <hash>` on standard error. Log the hash with the job, so you can tell later which brief went out.

It exits 1 and prints nothing on standard output when:

- a `{{...}}` slot is left unfilled, or a slot's value is empty;
- a `#N` appears other than the issue, the pull request and each `--allow-ref N`, which catches lines left over from an earlier brief; the check covers code spans and URLs too, and `--allow-ref 9` allows `#9` only, never `#99`;
- the issue is not open;
- the pull request title does not end with `(#N)` for the issue (`(#90, #91)` passes for either).

Wrong arguments exit 2.

## Show a skipped step

A step or slot that does not apply is never deleted or left empty. It stays, written as `skip: <reason>`:

- In a template's numbered steps, the agent copies every step into its todo list word for word and marks one that does not apply `skip: <reason>`. The report's RISK line lists every skip.
- In a slot, the value is the skip: `--set SECURITY_CHECK="skip: no sensitive path changed"`. The script refuses an empty value but accepts a stated skip.

## What stays out of the brief

The templates are public. Model and lane choice, tool flags and owner contact details belong to the orchestrator's own setup, which adds them when it launches the agent, outside the brief text. Shared rules for a wave of tasks stay in that wave's README under `docs/specs/`; a build brief points at it in `{{SHARED_RULES}}`.

Text adapted from pstack is credited in [NOTICE.md](NOTICE.md).
