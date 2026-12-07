# Agent skills

Skills that agents working on this repository load on demand. `.claude/skills` and `.agents/skills` link here so Claude Code, Codex and other agents find the same files.

| Skill | Use it to |
| --- | --- |
| [reviewing-changes](reviewing-changes/SKILL.md) | Review a delegate's branch or a pull request before it lands. Every Devin task gets this review from Claude Opus 5.5. |
| [adversarial-reviewer](adversarial-reviewer/SKILL.md) | Hunt for defects an ordinary review misses, when asked, or to check your own change before handing it in. |
| [writing-cms-docs](writing-cms-docs/SKILL.md) | Write or edit README, ADRs, task specs, skills, guides and release notes. |
| [browser-verification](browser-verification/SKILL.md) | Check the public site or admin app in a real browser and collect evidence. |
| [ux-acceptance-coordinator](ux-acceptance-coordinator/SKILL.md) | Run a black-box editor journey from `acceptance/journeys/` with an isolated tester agent. |

## Origin

These skills are adapted from the agent skills in [emdash-cms/emdash](https://github.com/emdash-cms/emdash), which are MIT licensed (copyright 2026 Cloudflare Inc.; license text in [EMDASH-LICENSE.txt](EMDASH-LICENSE.txt)). `adversarial-reviewer`, the two references under `writing-cms-docs/references/`, `acceptance/tester/SKILL.md` and the journeys in `acceptance/journeys/` are close copies with product names changed. `reviewing-changes`, `writing-cms-docs`, `browser-verification` and `ux-acceptance-coordinator` are rewritten for this Go and Astro stack.

EmDash skills that teach its own product (`building-emdash-site`, `creating-plugins`, `emdash-cli`, `upgrading-emdash`) are not copied. Their equivalents for this CMS are tracked as GitHub issues and are written as the matching features land.
