# Wave 3: shared rules for every task

Read `AGENTS.md`, `README.md` and `docs/adr/0001-host-agnostic-rendering-and-cache.md` first, then your own spec file.

Six tasks run at the same time in separate checkouts and are merged afterwards. To keep merges small:

- Put your work in **new files**: a new package under `api/internal/<name>/`, a new route file
  `api/internal/httpapi/<name>.go` with one `register<Name>Routes(pub, adm, d)` function (copy the shape of
  `api/internal/httpapi/redirects.go`), and one new migration with the exact number your spec gives.
- In shared files make the **smallest possible edit**: one field in `httpapi.Deps`, one `register...` call in
  `httpapi.New`, a few wiring lines in `api/cmd/server/main.go`, new capability constants in `api/internal/auth/auth.go`,
  new table names appended to the `TRUNCATE` in `api/internal/testdb/testdb.go`. Do not reformat or reorder these files.
- Every write that changes what the public site shows calls `notify.PublicContentChangedTx(ctx, tx, tags)` in the same
  transaction, with the narrowest cache tags (see `content.tagsForChange` and the ADR tag list). Use the tag `site` only
  when every page can change (navigation).
- Errors: return typed errors (`ErrNotFound`, `ErrConflict`, `ValidationError`) and map them in `errorHandler`
  the way redirects does. Never send SQL or internal error text to clients.
- Tests: store tests against the real database (skip when `TEST_DATABASE_URL` is unset, use `testdb.Open/Reset/User`),
  and HTTP tests in `api/internal/httpapi/<name>_test.go` covering the happy path, validation, and that a role without
  the capability gets 403. Follow `redirects_test.go`.
- Update `README.md` (API table, env vars) and `.env.example` for anything you add.
- No new Go dependency unless your spec allows it. Say why in your report if you add one.
- Finish with `scripts/check.sh` printing `check: ok`, then commit. If you are running out of time, commit what
  passes and say what is missing; a smaller finished piece beats a large unfinished one.

## Final report

When you finish, your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <PR, branch, file path or job id>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.
