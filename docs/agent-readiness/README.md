# Agent readiness baseline

The agent readiness scan measures whether the public site exposes content in forms that agents can discover and understand. Its committed baseline protects checks that already pass without blocking known gaps.

## Run the scan

Start the application stack and seed at least one published post:

```sh
docker compose --profile app up -d --build
scripts/agent-readiness.sh
```

The script scans the newest published post and writes `latest.json` and `latest.md` in this directory. Pass a base URL and content path to select another page:

```sh
scripts/agent-readiness.sh http://localhost:8080 /en/example-post
```

Run `scripts/agent-readiness.sh --gate` to compare the latest report with `baseline.json`. The gate fails only when a scored check that passed in the baseline no longer passes. Informational checks and baseline failures do not block development.

The default compose configuration reads posts from the API on port 8795. For another deployment, set `CMS_API_URL` when the API is not available at the scanned base URL. Passing a content path skips the API lookup.

## Known gaps

The baseline is a real scan of the Compose stack on 2026-12-07 with one published post: score 38 of 100, 6 of 16 scored checks passing. These scored checks fail:

| Failing scored check | Tracking issue |
| --- | --- |
| `content-signal`, `ai-bot-rules` | [#96](https://github.com/itaides/go-cms/issues/96) |
| `markdown-negotiation`, `markdown-mirror` | [#97](https://github.com/itaides/go-cms/issues/97) |
| `llms-txt`, `llms-full-txt` | [#98](https://github.com/itaides/go-cms/issues/98) |
| `page-html-quality` | [#99](https://github.com/itaides/go-cms/issues/99) |
| `link-header-api-catalog` | [#100](https://github.com/itaides/go-cms/issues/100) |
| `ard-catalog` | [#104](https://github.com/itaides/go-cms/issues/104) |
| `agents-md` | [#111](https://github.com/itaides/go-cms/issues/111) |

When a change makes a failing check pass, run the scan and commit the new report as `baseline.json`, so the gate protects that check too.

## Run the checks from the admin API

`POST /api/v1/admin/agent-readiness/run` runs the checks that need only HTTP against `SITE_URL` and returns the score with each check's `status`, `meaning` and `fix`; `GET /api/v1/admin/agent-readiness` returns the last result. It ports 15 of the 16 scored checks. `ard-catalog` is not ported: Sill serves no ARD catalog yet, so there is nothing to compare against. The shell scan stays the full scan, and its score differs from the API's by that one check.
