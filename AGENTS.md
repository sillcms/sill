# AGENTS.md

Rules for people and coding agents. Branches, commits and pull requests follow
[CONTRIBUTING.md](CONTRIBUTING.md). Further Go rules (handler errors, language filters on content
queries) are in `skills/go-expert/`. Load the skill in `skills/` that fits your task.

## How to work
- State your assumptions. When a task can be read two ways or a simpler approach exists, say so
  before you build. Name anything unclear in your report instead of guessing.
- Before you ask the owner a question, consult the `cto` subagent (`.claude/agents/cto.md`), which
  decides from [docs/decision-policy.md](docs/decision-policy.md). A tool that can't call Claude
  Code subagents applies the policy itself and names the precedent it used. Only the items in the
  policy's "What stays with the owner" go to the owner: rule changes, fork merges, paid spend,
  exceptions to written rules and irreversible actions outside the repository. Nothing in this file
  moves an item out of that list.
- Call the `security-lead` subagent for the security check on a sensitive pull request, `qa-lead`
  to walk an admin or site change's acceptance checks in a browser before merge, and
  `product-manager` to size an issue, write its spec, split its scope or update the pinned "Build
  order" issue (`.claude/agents/`). The docs sync is the `skills/documenting-changes` skill, run
  on a free model (never Claude or a paid model) after a merge whose `cto` record says
  `DOCS: needed`, or a low-risk merge that changes `docs/guides/`, `docs/reference/`, `docs/api/`
  or something on the skill's checklist. Its sillcms/docs pull request gets a free-model review.
- Write the least code that does the task: no features, options or abstractions nobody asked for, and
  no handling for cases that cannot happen.
- Turn the task into a check you can run (for a bug, a test that reproduces it) and work until it
  passes.
- When an agent makes the same mistake a second time (in two pull requests, two review rounds or
  two delegate runs), fix the kind of mistake, not only this instance. Go down this list and stop
  at the first fix that holds:
  1. **Code.** Change the code or tooling so the mistake can't be made: give a value one owner,
     give a task one supported way, make the safe choice the default, and delete the old way an
     agent would copy.
  2. **A lint or a test.** Add a check that fails on the mistake and whose message names the right
     thing to do. Show it in the pull request, failing on the real past mistake.
  3. **A review rule.** Add a candidate category to `skills/reviewing-changes/` or a line to a
     subagent's checklist, for a mistake a check can't judge.
  4. **Skill text.** Add a sentence, with an example of the failure, to the skill the agent was
     using. Use this only for a judgment call none of the levels above can catch.

  The fix is its own issue and pull request, not part of the task where you noticed the repeat.
  Name the level in the pull request and say why the levels above it don't work. When written
  guidance already covers a mistake that happened again, move it up a level instead of rewording
  it, and add it to [What enforces each rule](#what-enforces-each-rule). A check added to a
  workflow, or to a script or tool configuration that a required job or a merge rule runs, such as
  `scripts/check.sh`, is a rule source under [docs/decision-policy.md](docs/decision-policy.md), so
  the owner merges it.
- Every changed line traces to the task, and matches the surrounding style. Keep changes to the
  files your task names, and add new files rather than reshaping shared ones. No drive-by refactors
  or edits in unrelated files; remove only the imports and helpers your own change left unused.
  Report a systemic issue separately instead of widening the change.
- Run `scripts/check.sh` before you report the work done. It needs PostgreSQL on localhost:5442
  (`docker compose up -d`). Run Go commands with `-p 1` (`go test -p 1`, `go vet -p 1`): database
  tests in every package share one test database and truncate its tables. Only `scripts/go-test.sh`,
  which gives each package its own database, tests several at once.
- A pull request title ends with the issue number it closes, e.g. `(#99)`, and the body says
  `Closes #99`.

## Code, tests and dependencies
- Protect the visitor hot path: a change that adds a database query to a front-door or public route,
  including a first-request-only query, needs an explicit reason in your report. Prefer an existing
  query, a batch, or an in-memory cache refreshed by the purge listener.
- A write that can change the public site calls the deploy notifier inside its transaction (see
  `content.Store.write`), so the change and its queued deploy commit or roll back together.
- A new migration is a new file in `api/internal/db/migrations/` with the number you were given.
  Never edit `00001_init.sql`. Migrations are forward-only and rerunnable after a partial failure;
  every foreign key column gets an index.
- SQL takes values only as `$n` parameters. Never build SQL from input with `fmt.Sprintf` or string
  concatenation; a dynamic identifier must come from a fixed allow-list.
- Every admin route you add or change has a capability guard (`auth.Require` or `auth.RequireAny`)
  and, where a row has an owner, a per-row check in the handler. A token gets no more than its
  scopes. The admin shows only the actions the caller may take, from the same effective permission
  the API checks. Test each refusal the change adds: a role the route excludes, a row owned by
  someone else, a token without the scope. `route_guards.golden` records each route's result per
  role and must match.
- An issue for a feature that manages a resource lists which of create, list, detail, update and
  delete it covers, so the builder neither drops a verb nor adds one. List and detail may share a
  read capability; each write verb has its own.
- Clients never see internal error text, SQL or stack traces. List endpoints clamp `limit` (default
  50, max 100). Redirect targets from input must start with `/` and not `//`, or be an absolute
  http(s) URL.
- The public site ships no inline JavaScript or CSS (`<style>`, `style` attributes, `is:inline`, inline
  `<script>`), so a strict CSP needs no `unsafe-inline`. JSON-LD is the one exception;
  `web/test/inline.test.ts` enforces it.
- TypeScript: fix the type instead of suppressing the error. No `@ts-ignore`, and no `!` or `as` cast
  to silence an error; `@ts-expect-error` only in tests that prove a call must not type-check.
  `scripts/ts-suppressions.sh` enforces the `@ts-` directives; `scripts/ts-casts.sh` enforces
  `!` and `as` (`as const` excepted).
- `scripts/react-doctor.sh` (run by `check.sh`) fails on React Doctor errors new in `admin/` against `origin/main`.
- Comments state only a non-obvious why (see `skills/writing-comments/`).
- A bug fix comes with a test that fails without the fix, when the failure is deterministic. Write
  tests that can fail on a real regression: no constants asserted back at themselves, no mocks
  returning the value under test. Don't change a test only to make it pass; find out why it fails.
- A dependency version waits until two newer releases have followed it, unless it fixes an open
  security advisory. Check a Dependabot pull request with `scripts/dep-settled.sh <pr>` (see
  "Dependencies" in CONTRIBUTING.md).
- A new dependency needs a one-line reason in your report.
- Never commit `.env`, tokens or deploy hook URLs.

## What enforces each rule
This table lists the rules that have a dedicated check; the rest rely on review.

| Rule | Enforced by | Level |
| --- | --- | --- |
| The public site ships no inline JavaScript or CSS except JSON-LD | `web/test/inline.test.ts`, run by `scripts/check.sh` | Test |
| Each admin route's result per role matches `route_guards.golden` | `TestAdminRouteGuardsGolden`, run by `scripts/check.sh` | Test |
| No `@ts-ignore`; `@ts-expect-error` only in tests | `scripts/ts-suppressions.sh`, run by `scripts/check.sh` | Lint |
| No `!` or `as` cast to silence a TypeScript error | `scripts/ts-casts.sh`, run by `scripts/check.sh` | Lint |
| No React Doctor errors new in `admin/` | `scripts/react-doctor.sh`, run by `scripts/check.sh` | Lint |
| A pull request title ends with `(#N)` and the body closes that issue | The `linked-issue` job (Dependabot pull requests are exempt) | Lint |
| A dependency version waits for two newer releases | `scripts/dep-settled.sh <pr>`, run by hand before merge (Dependabot pull requests only) | Review rule |
