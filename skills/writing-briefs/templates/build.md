# Build #{{ISSUE}}: {{ISSUE_TITLE}}

Goal: {{GOAL}}

- Base: `main` at {{BASE_SHA}}. Branch `{{BRANCH}}` in your own worktree `{{WORKTREE}}`.
- Issue: https://github.com/sillcms/sill/issues/{{ISSUE}}. Read all of it. Its acceptance checks, listed below, are the whole bar. Add no extra gate.
- Shared rules: {{SHARED_RULES}}
- Skills to load: {{SKILLS}}
- Migration number: {{MIGRATION_NUMBER}}

Acceptance checks:
{{ACCEPTANCE_CHECKS}}

## Steps

Copy these steps into your todo list word for word, before you start. A step that does not apply stays in the list as `skip: <reason>`. Never delete a step. Your report lists every skip.

1. Read `AGENTS.md`, the issue and the skills above. Write the goal and the smallest change that meets it in two lines.
2. If this is a bug: write the test that fails without the fix, and run it to watch it fail.
3. Make the change. Touch only the files the issue needs. A problem you find that `main` already has goes in your report as one line, not in this change.
4. Run `scripts/check.sh` until it prints `check: ok`.
5. If an acceptance check needs the running app: run it there, and keep the evidence path.
6. If `admin/` or `web/` changed: take screenshots with `scripts/pr-screenshots.sh` as `CONTRIBUTING.md` describes.
7. Commit with one plain sentence.
8. Push. Check that `git ls-remote origin {{BRANCH}}` prints your `HEAD`.
9. Open the pull request ready for review: title ends with `(#{{ISSUE}})`, body says `Closes #{{ISSUE}}` and follows `skills/writing-prs`.

## Boundaries

- Decide anything you can undo, and say what you chose and why. Stop only for an item in "What stays with the owner" in `docs/decision-policy.md`. Put it on the DECISION line.
- Never use the database `cms`, the main checkout, or a process you did not start.
- Never merge, approve or post reviews.

## Report

Your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, including every `skip:` step, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <PR, branch, file path or job id>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.
