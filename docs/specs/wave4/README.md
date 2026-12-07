# Wave 4: shared rules for every task

Read `AGENTS.md`, `README.md`, `docs/adr/0001-host-agnostic-rendering-and-cache.md`, `docs/adr/0002-static-build-mode.md` and the skills that fit your task (`skills/building-cms-site/` for web work, `skills/writing-comments/` always), then your own spec file.

Several tasks run at the same time in separate checkouts and are merged afterwards. To keep merges small:

- Put your work in **new files** where you can. In shared files (`api/internal/sitecache/frontdoor.go`, `api/internal/config/config.go`, `api/cmd/server/main.go`, `web/src/pages/[...path].astro`, `web/src/components/Seo.astro`) make the smallest edit and do not reformat or reorder.
- Server mode and `OUTPUT=static` must produce the same public output for anything you add (ADR-0002). Add new public URLs to the static build.
- Every HTML or text response the Astro renderer produces carries `X-Cache-Tags` with the narrowest tags that can change it.
- No new runtime dependency in Go or in `web/` unless your spec allows it; say why in your report if you add one.
- Tests: Go tests skip cleanly without `TEST_DATABASE_URL`; web logic gets `bun test` unit tests next to it in `web/src/lib/`.
- Update `docs/reference/` or `docs/guides/` and `.env.example` for anything you add. Do not put reference tables back into `README.md`.
- Never paste secrets or the database URL into files or reports. `TEST_DATABASE_URL` is already in your environment.
- Finish with `scripts/check.sh` printing `check: ok`, then commit. If you cannot run it, run the Go packages and `bun test` you touched and say so.

## Final report

When you finish, your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <PR, branch, file path or job id>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.
