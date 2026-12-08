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
- **Checks:** the `check` job (`scripts/check.sh`) must pass, and the branch must be up to date with
  `main`. The `linked-issue` job fails unless the pull request closes an issue and its title ends with
  that issue's number; it skips Dependabot's version-bump pull requests. The `link-check` job (`scripts/link-check.sh`) seeds content in two
  languages, builds the site with `OUTPUT=static` and fails on internal links that 404, redirect or
  miss the trailing slash, wrong canonicals or hreflang, and sitemap or `robots.txt` gaps. Run it
  locally with `scripts/link-check.sh` (it creates and wipes its own database in the compose
  PostgreSQL), or point it at a throwaway database with `LINK_CHECK_DATABASE_URL`.
- **Lint:** the `check` job also runs golangci-lint (config in `api/.golangci.yml`) and fails only
  on issues in lines the pull request changes. Run the same check locally from `api/`:
  `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --new-from-rev=origin/main ./...`.
- **Review:** a model or person other than the author reviews the change, and the review is posted
  on the pull request. Fix each finding, or answer it with the reason it is not a bug.

## Merging

Pull requests are squash-merged, so the PR title becomes the commit on `main`. Merged branches are
deleted.

| Change | Who merges |
| --- | --- |
| Docs, tests, site pages and other low-risk changes | the author's agent, once the check passes and the review passes |
| A database migration, login or tokens, deploy or the front door (Dockerfiles, compose, `sitecache`), or a new dependency | the owner |

## After merging

Close the issue if the merge did not close it, and mark the work done wherever it is tracked.
