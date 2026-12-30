# Contributing

How work moves from an issue to `main`. The same rules apply to people and coding agents; the code
rules are in [AGENTS.md](AGENTS.md).

## Issues

Every change starts from a GitHub issue. Larger work gets a spec in `docs/specs/` that the issue
links to.

## Branches

Branch from `main` and keep the branch short-lived: one issue, one branch.

| Prefix | For |
| --- | --- |
| `feat/` | new behavior |
| `fix/` | a bug fix |
| `docs/` | documentation only |

## Commits

A commit message is one plain sentence that says what changed, for example
`Front door passes the renderer's redirects to the visitor instead of following them`. No type
prefixes. Add a body when the why is not obvious.

## Pull requests

- **Title:** what the change does, ending with the issue number it closes:
  `Page quality for agents: JSON-LD graph, lastmod and a real 404 (#99)`. Several issues:
  `(#90, #91)`. The squash merge adds the pull request number, so the commit on `main` ends with
  both: `... (#99) (#115)`.
- **Body:** the Changes, Testing and Docs sections and one `Closes #N` line per issue it finishes, as the
  [writing-prs skill](skills/writing-prs/SKILL.md) describes; the pull request template starts it.
- **Screenshots:** a change to `admin/` or `web/` shows each affected screen at desktop and mobile
  size: before and after for a changed screen, after only for a new one, with alt text and extra
  states in a collapsed `<details>`, as the [tanstack-admin](skills/tanstack-admin/SKILL.md) and
  [building-cms-site](skills/building-cms-site/SKILL.md) skills describe. When a screen has a Claude
  design, show the design on the left and the built screen on the right, light and dark where the
  design has both. `scripts/pr-screenshots.sh` captures them (`--color-scheme dark` for dark mode,
  a `design=` file or URL per row for the design column), publishes them to the public `pr-screenshots` branch and prints the tables; from a
  fork, run it with `--dry-run` and drag the images into the pull request.
- **Checks:** the `check` job (`scripts/check.sh`) must pass. The branch need not be up to date
  with `main`: the merge queue runs `check` and `link-check` again on top of the latest `main`
  before it merges. On a pull request that changes only `admin/` (and documentation), `check` skips the
  Go tests, except when it changes `admin/src/pt/fixtures/`, which they read; the merge queue runs them. A branch that conflicts with `main` needs `main` merged in first. The
  `linked-issue` job fails unless the pull request closes an issue and its title ends with
  that issue's number; it skips Dependabot's version-bump pull requests. The `link-check` job (`scripts/link-check.sh`) seeds content in two
  languages, builds the site with `OUTPUT=static` and fails on internal links that 404, redirect or
  miss the trailing slash, wrong canonicals or hreflang, and sitemap or `robots.txt` gaps. Run it
  locally with `scripts/link-check.sh` (it creates and wipes its own database in the compose
  PostgreSQL), or point it at a throwaway database with `LINK_CHECK_DATABASE_URL`.
- **Lint:** the `check` job also runs golangci-lint (config in `api/.golangci.yml`) and fails only
  on issues in lines the pull request changes. Run the same check locally from `api/`:
  `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --new-from-rev=origin/main ./...`.
- **Review:** a reviewer from a model family other than the builder's reviews the change (GPT-6.2
  Astra for process text), and the review is posted on the pull request and names the commit it
  reviewed. Fix each blocking finding or answer it with the reason it is not a bug; rule 5 in
  [the decision policy](docs/decision-policy.md) covers minor findings and accepted answers.

## Merging

Pull requests are squash-merged, so the PR title becomes the commit on `main`. Merged branches are
deleted.

| Change | Who merges |
| --- | --- |
| Docs, tests, site pages and other low-risk changes | the author's agent, once the check passes and the review passes |
| A database migration, a dependency change, or process docs (skills, other agents, `AGENTS.md`, this file), except those in the next row | the `cto` subagent |
| Login, sessions, tokens and passwords, capability checks and the route guard tests, route wiring, migrations on credential tables; previews, backups and secrets; the front door (`sitecache`), the public API, what visitors can read, and redirects; deploy (Dockerfiles, compose) | the `cto` subagent, with a review that checked security, and it tells the owner after each merge |
| Rule sources (workflows and the scripts and configuration they run, everything under `.claude/` but skills, any `CLAUDE.md`, `.mcp.json`, the decision policy, and the parts of `AGENTS.md` and this file that say who decides, reviews or merges); held dependency bumps; `LICENSE` and `SECURITY.md`; any pull request from a fork | the owner |

[docs/decision-policy.md](docs/decision-policy.md) lists the exact paths for each tier.

## Dependencies

- **Wait for two releases.** Take a version only after two newer releases have followed it: when
  TypeScript 7.0.2 is the newest release, it waits. `scripts/dep-settled.sh <pr>` checks a
  Dependabot pull request and prints the newest settled version of each package it bumps; merge it
  only when the script exits 0. When it holds, bump to the settled version it prints instead, or wait.
- **Security fixes skip the wait.** An update that moves a package from below to at or past the
  patched version of an open Dependabot alert (a CVE or GitHub advisory) for the same manifest lands
  once the check passes; the script lets it through. An alert with no patched release yet exempts
  nothing.
- **Cooldowns stay on.** Dependabot waits 7 days after a release (14 for a major version), and bun
  refuses package versions younger than 3 days when it resolves a version range (`minimumReleaseAge`
  in `web/bunfig.toml` and `admin/bunfig.toml`); an exact version pin skips that gate, so pin only
  versions that pass `scripts/dep-settled.sh`.
- **No TypeScript suppressions.** Fix the type instead of silencing it. `scripts/ts-suppressions.sh`
  (part of `scripts/check.sh`) fails on `@ts-ignore` anywhere in `web/`, `admin/` and `scripts/`, on
  `@ts-expect-error` outside `*.test.ts` and `*.test.tsx` files, and on `@ts-nocheck` outside
  `*.gen.ts` files. Use `@ts-expect-error` only in a test that proves a call must not type-check. A `!` or
  `as` cast that hides an error is banned too; `scripts/ts-casts.sh` (also part of `scripts/check.sh`)
  fails on an assertion outside its baseline, with `as const` allowed.

## After merging

Close the issue if the merge did not close it, and mark the work done wherever it is tracked.
