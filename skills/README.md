# Agent skills

Skills that agents working on this repository load on demand. `.claude/skills` and `.agents/skills` link here so Claude Code, Codex and other agents find the same files.

| Skill | Use it to |
| --- | --- |
| [reviewing-changes](reviewing-changes/SKILL.md) | Review a delegate's branch or a pull request before it lands. Every Devin task gets this review from Claude Opus 5.5. |
| [adversarial-reviewer](adversarial-reviewer/SKILL.md) | Hunt for defects an ordinary review misses, when asked, or to check your own change before handing it in. |
| [writing-cms-docs](writing-cms-docs/SKILL.md) | Write or edit README, ADRs, task specs, skills, guides and release notes. |
| [browser-verification](browser-verification/SKILL.md) | Check the public site or admin app in a real browser and collect evidence. |
| [verify-sill](verify-sill/SKILL.md) | Start an isolated stack for one checkout, drive mapped admin features with exact recipes, and keep the evidence. |
| [upgrading-sill](upgrading-sill/SKILL.md) | Upgrade a running Sill install while protecting its database, media and deployment order. |
| [sill-cli](sill-cli/SKILL.md) | Operate the `sill` CLI against a database for user bootstrap, role changes and entry import/export. |
| [ux-acceptance-coordinator](ux-acceptance-coordinator/SKILL.md) | Run a black-box editor journey from `acceptance/journeys/` with an isolated tester agent. |
| [building-cms-site](building-cms-site/SKILL.md) | Add public Astro pages while preserving the CMS content, URL, cache-tag, theme and static-export contracts. |
| [migrating-wordpress-site](migrating-wordpress-site/SKILL.md) | Move a whole WordPress site to Sill, from WXR and users through scan, import, theme and plugin mapping, to URL verification. |
| [wordpress-theme-port](wordpress-theme-port/SKILL.md) | Port a WordPress theme's design and templates to the CMS's Astro site. |
| [writing-comments](writing-comments/SKILL.md) | Write or edit Go doc comments and inline comments. |
| [triaging-bugs](triaging-bugs/SKILL.md) | Reproduce, diagnose and fix a reported bug with a regression test. |
| [writing-prs](writing-prs/SKILL.md) | Write a pull request title and description. |
| [writing-briefs](writing-briefs/SKILL.md) | Render the brief for a delegated build, fix round, re-review or merge request from a template, filled from `gh`. |
| [documenting-changes](documenting-changes/SKILL.md) | Copy the docs a merged pull request changed into the public docs site (sillcms/docs), or report docs missing in sill, on a free model. |
| [landing-branches](landing-branches/SKILL.md) | Merge a finished task branch onto main after others landed, resolving conflicts in shared files and fixing the check. |
| [building-alternatives](building-alternatives/SKILL.md) | Build an independent second solution to a task, for comparison. |
| [judging-alternatives](judging-alternatives/SKILL.md) | Compare two solutions to one task and recommend which to land. |
| [analyzing-delegate-runs](analyzing-delegate-runs/SKILL.md) | Find wasted time and repeated mistakes across delegate runs, and recommend fixes. |
| [wordpress-plugin-port](wordpress-plugin-port/SKILL.md) | Map WordPress plugin behavior and data to native CMS boundaries or future extension work. |
| [go-expert](go-expert/SKILL.md) | Write, review and test Go in `api/`: errors, context, concurrency, safety, security, and this repository's Fiber, pgx, River and slog conventions. |
| [modern-go](modern-go/SKILL.md) | Check what the `go` line in `api/go.mod` allows, modernize old idioms, and bump the Go version. |
| [go-performance](go-performance/SKILL.md) | Make working Go code faster with benchmarks, profiles, fewer allocations and cheaper queries. |
| [tanstack-admin](tanstack-admin/SKILL.md) | Write, review and test the admin app in `admin/`: TanStack Router routes, guards and search params, TanStack Query keys, loaders and mutations, and this repository's API client and form patterns. |

## Writing a skill

A skill is a folder with a `SKILL.md` file and, when they are needed, `references/`, `scripts/` and `assets/` folders:

```text
skills/example/
├── SKILL.md
├── references/
├── scripts/
└── assets/
```

`SKILL.md` is the only required file. Its frontmatter `description` is the trigger: name what the skill does, when to use it and when not to use it. Point negative cases at the neighbouring skill by exact name, so similar tasks route to the right instructions. Keep the description under 1024 characters and the frontmatter valid YAML.

Keep the body of `SKILL.md` under 500 lines. Move material the agent needs only in some runs to `references/`; a reference over 500 lines starts with a table of contents with line hints. Put reusable files in `assets/` and exact commands in `scripts/`.

Write directives and examples, not essays. Explain the why for rules that matter; an agent generalizes better from a constraint and its reason than from an unexplained prohibition. Describe goals and constraints rather than step-by-step procedures, so the agent can adapt and recover. If an exact sequence is fragile or ordering mistakes are expensive, write a script and point the skill to it.

Know which kind of skill you are writing. A capability skill supplies something the base model does not do consistently, such as a repository-specific command or file operation. A preference skill encodes this repository's chosen workflow and boundaries. Capability skills need periodic re-evaluation as models improve; preference skills need updating when the repository's practice changes.

## Trigger evals

A skill whose description does not route the right prompts to it is dead weight, and one that fires on a neighbour's prompts is worse. `skills/<name>/evals/triggers.json` holds 10 to 20 prompts for one skill, each marked `should-trigger`, `should-ignore` or `edge`. An edge case states its expected outcome in `trigger` and its reason in `why`; `instead` names the neighbouring skill that should take a prompt. The Go, review and writing skills have evals so far, because their descriptions overlap most.

```sh
scripts/skill-evals.sh --check                       # validate the eval files; scripts/check.sh runs the same check
scripts/skill-evals.sh --skill go-expert             # prints how many paid runs it would start, runs nothing
scripts/skill-evals.sh --skill go-expert --yes       # one skill, 3 runs per prompt
scripts/skill-evals.sh --runs 5 --out r.jsonl --yes  # every skill, results per run as JSON lines
```

Each run is a fresh `claude -p` in a detached worktree of `HEAD`, with project settings only, so user-level skills and memory do not compete, and edits and shell turned off. Installed plugins still load, so results can differ between machines with different plugins. Commit description changes before you rerun: uncommitted edits under `skills/` are not seen, and the script warns when there are some. A run ends after `--max-turns` (default 2) or `--timeout` seconds (default 300). A run passes when the skill under test loaded, through the Skill tool or by reading its `SKILL.md`, exactly when it should. The path the agent took is not graded, and neither is `instead`: the `neighbour` column shows how often the named neighbour took the prompt.

The report gives pass rates by kind next to the mean turns, tokens and cost per run, and lists failed prompts with how many of their runs failed, so a flaky prompt (1/3) stands apart from one that always misroutes (3/3). Runs that errored (no result, a timeout, claude logged out) are counted apart from the pass rates, and five in a row stop the suite. The exit status is 0 only when every run passed. `--out` gets one line per run as it finishes, with the model, the `claude` version, the commit and `loadTurn`, the turn in which each skill first loaded; a should-trigger prompt that fails with "hit the turn cap with nothing loaded" may need a higher `--max-turns` rather than a new description.

A full run costs real money: a capped run on Opus costs roughly $0.10 to $0.40, so 108 prompts times 3 runs is tens of dollars, which is why paid runs need `--yes`. Use `--skill` and `--model` for a cheaper pass.

## Retiring a skill

When a new model ships, rerun the skill evals with and without each capability skill, and compare tokens and turns as well as pass rate: two setups can score the same while one costs twice as much. A capability skill whose evals pass without the skill gets deleted. Do not keep it because it is already written: every loaded skill costs context and can steer a capable model away from a better answer. Build to delete by keeping each capability skill small, self-contained and separate from durable preference rules.

## Origin

These skills are adapted from the agent skills in [emdash-cms/emdash](https://github.com/emdash-cms/emdash), which are MIT licensed (copyright 2026 Cloudflare Inc.; license text in [EMDASH-LICENSE.txt](EMDASH-LICENSE.txt)). `adversarial-reviewer`, the two references under `writing-cms-docs/references/`, `acceptance/tester/SKILL.md` and the journeys in `acceptance/journeys/` are close copies with product names changed. `reviewing-changes`, `writing-cms-docs`, `browser-verification` and `ux-acceptance-coordinator` are rewritten for this Go and Astro stack.

`building-cms-site`, `wordpress-theme-port` and `wordpress-plugin-port` are rewrites of EmDash's `building-emdash-site`, `wordpress-theme-to-emdash` and `wordpress-plugin-to-emdash` skills for this CMS's shipped Go and Astro boundaries. `upgrading-sill` is written fresh for Sill's startup migrations and deployment model, and `sill-cli` for Sill's own Go CLI; EmDash's upgrade and CLI skills were models for shape only, and their text is not copied. EmDash's implemented plugin runtime skill is not copied. Missing CMS extension surfaces remain tracked in the **Plugins** and **Content features** GitHub epics.

`writing-comments`, `triaging-bugs`, `writing-prs`, `landing-branches` (from `merge`), `building-alternatives` and `judging-alternatives` (from `astro-adversary-blue` and `astro-adversary-purple`) and `analyzing-delegate-runs` (from `analyze-github-action-logs`) are adapted from the agent skills in [withastro/astro](https://github.com/withastro/astro) (`.agents/skills/`), which are MIT licensed (copyright 2021 Fred K. Schott; license text in [ASTRO-LICENSE.txt](ASTRO-LICENSE.txt)). The finding threshold and failure-handling checks in `reviewing-changes`, the "How to work" rules in `AGENTS.md`, and the server-first rule in `building-cms-site` come from Astro's code review skill, its `AGENTS.md` and its [design principles](https://docs.astro.build/en/concepts/why-astro/). Astro's `astro-developer` (a guide to Astro's own internals) and `changeset` (this repository has no packages or changelog) are not copied, and neither are its per-skill `evals/` files, which need Astro's eval runner.

`go-expert`, `modern-go` and `go-performance` come from [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) (MIT licensed) through an intermediate adaptation written for another company's Go services. They are rewritten for this repository's stack. Each skill's `NOTICE.md` names the upstream commit and holds the license text.

`tanstack-admin` adapts parts of the agent skills that ship inside the `@tanstack/router-core`, `@tanstack/react-router` and `@tanstack/router-plugin` npm packages (MIT licensed, copyright 2021-present Tanner Linsley); its `NOTICE.md` names the package versions, lists what was adapted and holds the license text. Its TanStack Query material is written fresh from the Query v5 documentation, since Query ships no agent skill.
