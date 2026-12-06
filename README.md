# Go CMS scaffold: Fiber API + static Astro site

The "Fiber API with an Astro front end" option from the Go CMS spec.

```
api/   Go 1.26, Fiber v3, pgx/v5, goose, River   -> JSON API on :8795
web/   Astro 7, static output                     -> builds pages from the public API
```

## Run it

```sh
cp .env.example .env            # then set ADMIN_TOKEN and PUBLIC_TOKEN (random, 16+ chars, different)
docker compose up -d            # PostgreSQL on :5442
cd api && go run ./cmd/server   # applies migrations, starts API + jobs
cd web && bun install && set -a && . ../.env && set +a && bun run build
```

## API

| Route | Token | What |
|---|---|---|
| `GET /api/v1/public/languages` | public | Active languages |
| `GET /api/v1/public/entries?lang=&type=` | public | Published entries |
| `GET /api/v1/public/entries/:type/:lang/:slug` | public | One published entry + its translations |
| `GET/POST /api/v1/admin/entries` | admin | List, create (always starts as draft) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | admin | Read, update, delete |
| `POST /api/v1/admin/entries/:id/status` | admin | `{"status":"published"}` (or draft, private, trash) |
| `GET/POST /api/v1/admin/deploys` | admin | Deploy history, deploy now |

Bodies are Portable Text arrays; `seo` holds title, description, canonical, robots, og_image.
Translations share a `translation_group`.

## Static deploy hook

Any write that touches published content, in the same transaction:

1. bumps `site_state.content_changed_at`,
2. queues a River `static_deploy` job `DEPLOY_DEBOUNCE` ahead (unique while waiting, so a burst of publishes makes one deploy).

The job POSTs `{"event":"site.content_changed",...}` to `DEPLOY_HOOK_URL`, signed with
`X-CMS-Signature: sha256=<HMAC>` when `DEPLOY_HOOK_SECRET` is set. Point it at a Cloudflare Pages
or Netlify build hook, or a CI workflow that runs `bun run build` and uploads `dist/`. Failures
retry with backoff; if content changes during a deploy, the job runs again. Each run is logged in `deploys`.

## Not in the scaffold yet

Real users, roles and capabilities (port Eventimio's auth), one table per content type, scheduled
publishing, taxonomies, menus, media, revisions, sitemaps and redirects, the admin app, MCP, plugins, tests.
