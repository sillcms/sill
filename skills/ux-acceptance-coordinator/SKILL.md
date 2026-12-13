---
name: ux-acceptance-coordinator
description: >-
  Coordinate black-box, agent-driven UX acceptance journeys against a disposable CMS instance. Use
  when preparing, dispatching, verifying or reporting a browser journey performed by a separate tester
  agent that has no repository context. Do NOT use for deterministic regression tests (triaging-bugs),
  ordinary code review (reviewing-changes), or browser verification you perform yourself
  (browser-verification).
---

# Coordinate UX acceptance testing

Run a goal-driven browser journey with a tester that has no repository context. Keep site preparation, private success checks and product diagnosis in the coordinator context.

The journeys in `acceptance/journeys/` describe editor tasks in the admin app. Until the admin app exists every journey has `status: needs-profile`; keep it that way rather than testing a journey against raw API calls.

## Prepare the run

1. Read the selected journey in `acceptance/journeys/`.
2. Check its `status` and `requires` frontmatter. If the status is `needs-profile`, report the missing requirements and stop. Do not substitute a simpler setup or relax the journey.
3. Read the tester instructions in `acceptance/tester/SKILL.md`.
4. Run `scripts/acceptance-stack.sh up <run-id>`. It starts the compose services and the admin dev server with their own project, database and ports, waits for `/readyz`, writes `acceptance/runs/<run-id>/run.json` and prints the start URL. Use the file's `database_url` with `sill user create` for the journey's users, then seed its content through the admin API using the administrator token.
5. Add the tokens and seeded IDs to the run-data file under `acceptance/runs/<run-id>/`. Never send the run-data file or any token to the tester.

## Isolate the tester

Start the tester outside the repository checkout, for example as a separate agent session whose working directory is an empty temporary folder. Extract the brief with `skills/ux-acceptance-coordinator/scripts/extract-tester-brief.sh <journey-file>`; never copy sections by hand. Give the tester only:

- the contents of `acceptance/tester/SKILL.md`;
- the extracted `Tester brief`;
- the start URL and the persona's login;
- a writable folder for its report and screenshots.

Do not give the tester `AGENTS.md`, repository skills, source files, route names, the coordinator checks or implementation context. If the agent mechanism would still expose the checkout, say so and prepare the handoff for the owner to launch instead.

## Verify and report

Wait for the tester to finish or give up. Keep its action log, screenshots and report as written.

Run the journey's `Coordinator checks` yourself through the public and admin APIs with the tokens from the run-data file; query the database only when the API cannot establish the result. The tester's claim is not proof of completion.

Classify the run as one of:

- `PASS`: the checks passed and the tester found no material friction.
- `PASS_WITH_FRICTION`: the checks passed and the tester found a concrete UX issue.
- `FAIL_PRODUCT`: the site stayed usable, but the goal was not achieved.
- `FAIL_INFRASTRUCTURE`: the stack, browser control or seed data prevented a meaningful attempt.
- `INCONCLUSIVE`: the evidence cannot separate product and test failures.

Report the functional result separately from UX findings, with the path taken, failed or confusing actions, evidence and check results. File each confirmed UX issue as a GitHub issue with its screenshot.

Stop the exact stack after collecting evidence, even when the journey fails: `scripts/acceptance-stack.sh down <run-id>`. Keep it running only when the owner asks to inspect it.
