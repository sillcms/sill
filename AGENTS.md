# AGENTS.md — rules for every agent working in this repo

Go CMS: `api/` is Go (Fiber v3, pgx/v5, goose, River), `web/` is an Astro 7 site rendered behind the Go front door (static export still available). See README.md and docs/adr/.

## How to work
- Think before coding: state your assumptions; when a task can be read two ways or a simpler approach
  exists, say so before you build. If something is unclear, name it in your report instead of guessing.
- Simplicity first: the least code that does the task. No features, options or abstractions nobody
  asked for, and no handling for cases that cannot happen.
- Surgical changes: every changed line traces to the task. Match the surrounding style; remove only
  the imports and helpers your own change left unused.
- Goal-driven: turn the task into a check you can run ("write a test that reproduces the bug, then
  make it pass") and loop until it passes.

## Always
- Follow [CONTRIBUTING.md](CONTRIBUTING.md) for branches, commits and pull requests: a PR title ends
  with the issue number it closes, e.g. `(#99)`, and the body says `Closes #99`.
- Run `scripts/check.sh` before you say you are done. It needs PostgreSQL on localhost:5442
  (`docker compose up -d`); tests use `TEST_DATABASE_URL` (database `cms_test`).
- Go: `gofmt -s`, never run parallel builds: `go test -p 1`, `go vet -p 1`.
- Handlers are `func(c fiber.Ctx) error`; return errors and let `errorHandler` map them. Never send
  internal error text, SQL or stack traces to clients.
- New migrations are new files in `api/internal/db/migrations/` with the number you were given.
  Never edit `00001_init.sql`.
- Every write that can change the public site must call the deploy notifier inside its transaction
  (see `content.Store.write`).
- Tests that need the database skip cleanly when `TEST_DATABASE_URL` is unset.
- Keep changes to the files your task names; add new files rather than reshaping shared ones.
- Scope discipline: no drive-by refactors or "while I'm here" edits in unrelated files. Report a
  systemic issue separately instead of widening the change.
- The public site ships no inline JavaScript or CSS: no `<style>` elements, `style` attributes, `is:inline`
  or inline `<script>`, so a strict CSP needs no `unsafe-inline`. JSON-LD is the one exception.
  `web/test/inline.test.ts` enforces it.
- Protect the visitor hot path: a change that adds a database query to a front-door or public route,
  including a first-request-only query, needs an explicit reason in your report. Prefer an existing
  query, a batch, or an in-memory cache refreshed by the purge listener.
- SQL takes values only as `$n` parameters. Never build SQL from input with `fmt.Sprintf` or string
  concatenation; a dynamic identifier must come from a fixed allow-list.
- List endpoints clamp `limit` (default 50, max 100). Redirect targets from input must start with `/`
  and not `//`, or be an absolute http(s) URL.
- Queries on content tables (`entries`, `terms`, `menus`) filter by language unless they deliberately
  span a translation group.
- Migrations are forward-only and must be able to rerun after a partial failure. Every foreign key
  column gets an index.
- A bug fix comes with a test that fails without the fix, when the failure is deterministic.
- A test must be able to fail on a real regression: no constants asserted back at themselves, no mocks
  returning the value under test. Never change a test only to make it pass; find out why it fails.
- Dependency versions wait until two newer releases have followed them, unless they fix an open
  security advisory; check a Dependabot pull request with `scripts/dep-settled.sh <pr>` (see
  "Dependencies" in CONTRIBUTING.md).
- TypeScript: fix the type instead of suppressing the error. No `@ts-ignore`, and no `!` or `as` cast
  to silence an error; `@ts-expect-error` only in tests that prove a call must not type-check.
- Comments are for future readers of the code (see `skills/writing-comments/`): only a non-obvious why. No narration, no justification,
  no references to tasks, issues or reviews.
- Skills for this repo are in `skills/` (see `skills/README.md`). Load the one that fits the task.

## Never
- Commit `.env`, tokens or deploy hook URLs.
- Add a dependency without a one-line reason in your report.
