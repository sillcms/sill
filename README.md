# Go CMS scaffold: Fiber API + static Astro site

The "Fiber API with an Astro front end" option from the Go CMS spec.

```
api/   Go 1.26, Fiber v3, pgx/v5, goose, River   -> JSON API on :8795
web/   Astro 7, static output                     -> builds pages from the public API
```

## Run it

```sh
cp .env.example .env            # then set PUBLIC_TOKEN (random, 16+ chars)
docker compose up -d            # PostgreSQL on :5442
cd api && go run ./cmd/cms user create \
  --email you@example.com --name "You" --role administrator
# copy the cms_... token: it is printed once and only its SHA-256 hash is stored
cd api && go run ./cmd/server   # applies migrations, starts API + jobs
cd web && bun install && set -a && . ../.env && set +a && bun run build
```

Use the user token as `Authorization: Bearer cms_...` for `/api/v1/admin/*`. The Astro build
keeps using the separate `PUBLIC_TOKEN` for `/api/v1/public/*`.

## Users, roles and tokens

Roles follow WordPress' capability model:

- **contributor**: create and edit own drafts; cannot publish
- **author**: publish and edit own entries
- **editor**: edit and publish any entry
- **administrator**: everything, plus users, tokens and deploys

Authors and contributors only see and change entries whose `author_id` is their user. Editors and
administrators can work across authors. Every user can list, create and revoke their own API tokens;
only administrators can manage users and trigger deploys. API tokens are 32 random bytes, hex-encoded
with a `cms_` prefix. They are shown once, and only their SHA-256 hash is stored.

## API

| Route | Token | What |
|---|---|---|
| `GET /api/v1/public/languages` | public | Active languages |
| `GET /api/v1/public/entries?lang=&type=` | public | Published entries |
| `GET /api/v1/public/entries/:type/:lang/:slug` | public | One published entry + its translations |
| `GET/POST /api/v1/admin/entries` | user | List visible entries, create (always starts as draft, author is the caller) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | user | Read, update, delete within ownership and role rules |
| `POST /api/v1/admin/entries/:id/status` | user | `{"status":"published"}` (or draft, private, trash) when the role may publish it |
| `GET/POST /api/v1/admin/deploys` | administrator | Deploy history, deploy now |
| `GET/POST /api/v1/admin/users` | administrator | List, create users |
| `PUT /api/v1/admin/users/:id/role` | administrator | Change role |
| `DELETE /api/v1/admin/users/:id` | administrator | Delete a user |
| `GET/POST /api/v1/admin/tokens` | user | List own tokens, create one (plaintext token returned once) |
| `DELETE /api/v1/admin/tokens/:id` | user | Revoke own token |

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

One table per content type, scheduled publishing, taxonomies, menus, media, revisions, sitemaps and
redirects, the admin app, MCP, plugins.
