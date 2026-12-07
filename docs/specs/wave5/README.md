# Wave 5: shared rules for every task

Read `AGENTS.md`, `CONTRIBUTING.md`, `docs/adr/0001-host-agnostic-rendering-and-cache.md`, `docs/adr/0002-static-build-mode.md` and the skills that fit your task (`skills/building-cms-site/` for web work, `skills/writing-comments/` always), then your own spec file.

| Task | Issue | Spec |
| --- | --- | --- |
| Public `AGENTS.md` | #111 | [agentsmd.md](agentsmd.md) |
| Web Bot Auth and bot handling | #106 | [webbotauth.md](webbotauth.md) |
| API error model and versioning | #101 (part) | [apierrors.md](apierrors.md) |
| MCP server on the admin port | #61 | [mcp.md](mcp.md) |
| S3-compatible media storage (S3, R2) | #20 | [storage.md](storage.md) |
| Structured logs, request logs, OpenTelemetry export | #141 | [logging.md](logging.md) |
| Public read-only content API (D8) | #138 | [publicapi.md](publicapi.md) |
| Strip photo metadata, refuse decompression bombs | #136 | [uploadsafety.md](uploadsafety.md) |

Public API discovery (#100), MCP discovery (#103) and the agent catalogs (#104) wait for the owner's decision on exposing a read-only API through the front door. Agent OAuth (#102) waits for login (#51), and WebMCP forms (#105) for the forms plugin (#68).

Tasks run at the same time in separate checkouts and merge afterwards. To keep merges small:

- Put your work in **new files** where you can. In shared files (`api/internal/sitecache/frontdoor.go`, `api/internal/config/config.go`, `api/cmd/server/main.go`, `api/internal/httpapi/httpapi.go`, `web/src/pages/[...path].astro`) make the smallest edit and do not reformat or reorder.
- Anything public must look the same in server mode and `OUTPUT=static` (ADR-0002), and new public URLs go in the static build.
- Every response the Astro renderer produces carries `X-Cache-Tags` with the narrowest tags that can change it.
- No new dependency unless your spec allows it.
- Go tests skip cleanly without `TEST_DATABASE_URL`; web logic gets `bun test` unit tests next to it in `web/src/lib/`.
- Update `docs/reference/` or `docs/guides/` and `.env.example` for anything you add.
- Run `scripts/check.sh` until it prints `check: ok`. For web work also run `cd web && bun run build` and `cd web && OUTPUT=static bun run build`. Then commit with one plain sentence. Do not push.

## Final report

When you finish, your final message is EXACTLY these five lines, nothing before them:
OUTCOME: <done | partial | blocked> - <one sentence on what changed>
PROOF: <the command(s) you ran and their result, or the file/PR that shows it>
RISK: <what could still be wrong, or "none known">
DECISION: <the one question the owner must answer, or "none">
LINK: <PR, branch, file path or job id>
Put any longer detail in a file and give its path on LINK. Never claim "done" without PROOF.
