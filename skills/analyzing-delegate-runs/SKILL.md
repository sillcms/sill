---
name: analyzing-delegate-runs
description: >-
  Analyze recent Outsourcerer delegate runs (Devin, Codex, Claude reviewers) to find wasted time,
  repeated mistakes and gaps in specs or skills, and recommend concrete changes. Use when asked why
  delegates keep failing or stalling, after a wave finishes, or before writing the next wave's specs.
  Report only; do not edit specs or skills. Do NOT use for reviewing one branch or pull request
  (reviewing-changes) or comparing alternative implementations (judging-alternatives).
---

# Analyze delegate runs

Each delegate job leaves a folder at `~/.outsourcerer/jobs/<job-id>/` with `meta.json` (lane, model, verb, worktree), `status`, `reason` and the full stream in `out.log`. Find patterns across runs and turn them into changes to specs, skills or the orchestration.

## 1. Pick the runs

```sh
outsourcerer.sh status            # recent jobs, state, duration, model
```

Choose a mix of done, failed, permission-blocked and long runs, ideally across lanes. Note each job's task (its spec in `docs/specs/`) and how it ended.

## 2. Find each run's phases

`out.log` is JSON lines. Pull the assistant text, tool calls and results in order, and mark where the run explored, edited, tested, got blocked and reported. Note the duration of each phase. For a failed or blocked job also read `outsourcerer.sh explain <job>`.

Long logs: hand each run to a sub-agent with the log path, the spec path and the criteria below, so the raw log stays out of your context.

## 3. Judge each run

1. **Correctness:** did the result meet the spec? Did the later review or check confirm it?
2. **Efficiency:** time per phase against a reasonable baseline; where time went.
3. **Mistakes:** commands retried unchanged, tests run in parallel against the rule, edits outside the named files, a secret or credential pasted into a prompt.
4. **Instruction compliance:** `AGENTS.md`, the spec's rules, the five-line report contract.
5. **Blocks:** permission walls, sandbox write refusals, missing database, cloud gate refusals. Name the exact command or path that hit the wall.
6. **Suggestions:** the specific change that would have prevented each issue.

## 4. Report

A table per run (phase, time, result, time wasted, top issue). Then the patterns that repeat across runs; these matter most. Then recommendations ranked by time they would save, each naming the file to change (a spec, `docs/specs/<wave>/README.md`, a skill, `AGENTS.md` or the launch prompt), what to change, and the runs that show the problem.
