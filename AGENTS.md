# AGENTS.md — rules for every agent working in this repo

Go CMS: `api/` is Go (Fiber v3, pgx/v5, goose, River), `web/` is a static Astro 7 site. See README.md.

## Always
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

## Never
- Commit `.env`, tokens or deploy hook URLs.
- Add a dependency without a one-line reason in your report.
