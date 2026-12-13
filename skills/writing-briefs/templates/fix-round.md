# Fix round {{ROUND}} of 3: PR #{{PR}} for #{{ISSUE}}

Goal: {{GOAL}}

You are a fresh agent. Read these first:
- Original brief: {{BRIEF_PATH}}
- Builder's last report: {{PREV_REPORT_PATH}}
- Review: {{REVIEW_URL}}. It reviewed commit {{REVIEWED_SHA}}.

Branch `{{BRANCH}}`, head {{HEAD_SHA}}. Work in your own worktree `{{WORKTREE}}`. If the remote head is not {{HEAD_SHA}}, stop with OUTCOME blocked.

Blocking findings, copied from the review, numbered as there:
{{FINDINGS}}

## Steps

Copy these steps into your todo list word for word. A step that does not apply stays as `skip: <reason>`.

1. For each finding, check it against the code at {{HEAD_SHA}}: run the trigger it names, or read the lines.
2. For each finding, either fix it with a test that fails without the fix, or write a reply that says why it is not a bug, with the command and output that show it. Nothing else changes.
3. If a finding has already had two fixes that failed the same check, stop fixing. Write the premise both fixes assumed in one sentence, test that premise directly, and report what you found.
4. Run `scripts/check.sh` until it prints `check: ok`.
5. If a fix touches a path an acceptance check covers in the running app: run that check there, and keep the evidence path.
6. Push. Check that `git ls-remote origin {{BRANCH}}` prints your `HEAD`.
7. Write `{{REPLIES_PATH}}`: one line per finding, `<n>: fixed in <sha>` or `<n>: not a bug - <reason and evidence>`.

## Report

Your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, including every `skip:` step, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <the replies file, then the PR or branch>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.
