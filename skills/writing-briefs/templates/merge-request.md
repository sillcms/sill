# Merge request: PR #{{PR}} for #{{ISSUE}}

Head when this brief was rendered: {{HEAD_SHA}} ({{RENDERED_AT}}). Tier claimed: {{TIER}}. That is a claim; tier it yourself.

Evidence:
- Review: {{REVIEW_URL}}. Verdict {{VERDICT}}, names commit {{REVIEWED_SHA}}, reviewer family {{REVIEWER_FAMILY}}.
- Review of process text: {{PROCESS_REVIEW}}
- Security check: {{SECURITY_CHECK}}
- QA: {{QA_REPORT}}
- Findings: every blocking finding is fixed or answered: {{REPLIES_PATH}}
- Rounds used: {{ROUND}} of 3
- If the head moved after review only by merges of `main`: {{CHAIN_NOTE}}

Every evidence line has a value or `skip: <reason>`.

Run the merge steps in `.claude/agents/cto.md` against the head you read yourself. Return the decision record.
