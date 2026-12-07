# Go CMS scaffold: Fiber API + Astro renderer

The "Fiber API with an Astro front end" option from the Go CMS spec.

```
api/   Go 1.26, Fiber v3, pgx/v5, goose, River
       -> admin/public JSON API on :8795
       -> host-agnostic public front door + page cache on :8080
web/   Astro 7 renderer                       -> private render origin on :4321
```

The Go front door is the only public web surface. It applies managed redirects, serves the
tagged page cache, reverse-proxies cache misses to Astro, and serves a stale cached page if
the renderer errors or times out. Astro and the admin API are meant to be reachable only on
the private network.

## Run it locally

```sh
cp .env.example .env            # then set PUBLIC_TOKEN and CMS_PUBLIC_TOKEN to the same random value
docker compose up -d            # PostgreSQL on :5442
cd api && go run ./cmd/cms user create \
  --email you@example.com --name "You" --role administrator
# copy the cms_... token: it is printed once and only its SHA-256 hash is stored
cd api && go run ./cmd/server   # applies migrations, starts API + jobs + front door
cd web && bun install && set -a && . ../.env && set +a && bun run dev
```

Visit the front door on `http://localhost:8080`. Use the user token as
`Authorization: Bearer cms_...` for `/api/v1/admin/*` on `:8795`. The Astro renderer keeps
using the separate read-only `PUBLIC_TOKEN`/`CMS_PUBLIC_TOKEN` value for `/api/v1/public/*`.

`astro build` with static output still works as an export mode for hosts that only serve files;
use the `webhook` publisher described below to trigger that build.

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
| `GET /api/v1/public/redirects` | public | Managed redirect rules |
| `POST /api/v1/public/not-found` | public | Record one not-found hit as `{"path":"/..."}` |
| `GET/POST /api/v1/admin/entries` | user | List visible entries, create (always starts as draft, author is the caller) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | user | Read, update, delete within ownership and role rules |
| `POST /api/v1/admin/entries/:id/status` | user | Publish or schedule with `{"status":"scheduled","publish_at":"<RFC3339>"}` when the role may publish it |
| `GET/POST /api/v1/admin/deploys` | administrator | Publish history, publish now |
| `GET/POST /api/v1/admin/users` | administrator | List, create users |
| `PUT /api/v1/admin/users/:id/role` | administrator | Change role |
| `DELETE /api/v1/admin/users/:id` | administrator | Delete a user |
| `GET/POST /api/v1/admin/tokens` | user | List own tokens, create one (plaintext token returned once) |
| `DELETE /api/v1/admin/tokens/:id` | user | Revoke own token |
| `GET/POST /api/v1/admin/redirects` | editor | List, create redirects |
| `PUT/DELETE /api/v1/admin/redirects/:id` | editor | Update, delete a redirect |
| `GET /api/v1/admin/not-found` | editor | Top 100 not-found paths by hits |
| `POST/GET /api/v1/admin/media` | author | Upload and list media |
| `PATCH/DELETE /api/v1/admin/media/:id` | author | Change alt text or delete owned media (editors may manage any) |
| `GET /media/<key>` | none | Public immutable media bytes on the site listener |

Bodies are Portable Text arrays; `seo` holds title, description, canonical, robots, og_image.
Translations share a `translation_group`. A caller can attach a new entry to an existing group only
when their role would also let them edit the entry already in that group.

## Front door and page cache

`SITE_LISTEN_ADDR` serves only public GET/HEAD traffic and asset proxying; no admin API is exposed
there. For each HTML request the front door:

1. applies an exact managed redirect first (`301`, `302`, `307` as `Location` redirects;
   `410` and `451` as those statuses),
2. looks up the path in the page cache,
3. on a miss, renders it through `RENDER_ORIGIN_URL` (singleflight: concurrent misses render once),
4. stores only `200 text/html` responses, using the comma-separated `X-Cache-Tags` response header
   and stripping that header before answering,
5. answers with an `ETag`, `Cache-Control: public, s-maxage=<PAGE_CACHE_TTL>, stale-while-revalidate=600`,
   and `304` for a matching `If-None-Match`,
6. passes origin `404`s through unchanged and records their paths in the not-found log,
7. never caches error responses, and serves the last purged or expired copy when the renderer
   errors or times out (otherwise a plain `502`).

Non-HTML assets are proxied through without caching in this layer. `PAGE_CACHE=memory` is a bounded
per-instance LRU (`PAGE_CACHE_MAX_MB`). `PAGE_CACHE=off` leaves the reverse proxy active but disables
the page cache. The store interface is deliberately serializable so a Redis driver can be added later
without changing publishers or the front door.

With several API instances, each instance has its own memory cache. Purges are broadcast on the
PostgreSQL `sitecache_purge` LISTEN/NOTIFY channel, and every instance applies them to its own store.

## Cache lifetime, redirects and themes

`PAGE_CACHE_TTL` is a Go duration (default `60s`, minimum `1s`) controlling how long an in-memory
page stays fresh. The same value is emitted as the shared-cache `s-maxage` in `Cache-Control`;
`stale-while-revalidate` remains 600 seconds, and stale-if-error copies are not limited by this TTL.

When the memory page cache is enabled, the front door also keeps the small redirect table in memory.
It loads that table at startup, reloads it when a purge carrying the `site` or `redirects` tag arrives,
and reloads it every minute as a safety net. With `PAGE_CACHE=off` redirect checks keep using the
database on each request.

`SITE_THEME` is read by the Astro renderer, not the Go API. Set it to one of the keys in
`web/src/themes/themes.json`; missing or unknown values use the catalog default, currently
`modern-minimalist`. The theme only changes newly rendered pages, so already cached pages change after
they expire or are purged.

## Tag publishing and static-export webhooks

Any write that touches published content records the affected tags in `pending_publish_tags` in the
same transaction and queues one debounced unique River job. Entry writes record `entry:<id>` and
`group:<translation_group>`; when a slug, type, language or status change affects navigation they
also record `list:<type>:<lang>` and `lang:<lang>` (old and new values when an entry moves).
Redirect writes (including automatic redirects for moved published entries) record the `redirects` tag.

When the debounce settles, the worker atomically drains all pending tags and runs every driver in
`PUBLISHERS` (comma-separated, default `cache`):

- `cache`: broadcasts those tags as page-cache purges through PostgreSQL NOTIFY.
- `webhook`: sends the existing signed static-export POST to `DEPLOY_HOOK_URL`; the JSON body now
  includes a `"tags"` array in addition to `event`, `reason` and `changed_at`. Add it as
  `PUBLISHERS=cache,webhook` when a static export or CI build should also run.

Failures retry with backoff, drained tags are restored for the retry, every run is logged in
`deploys`, and the job runs again when new tags arrive while it is working. Future CDN purgers can
implement the same small publisher interface.

## Redirects and not-found paths

Redirect sources are site paths such as `/old/`; targets are site paths or absolute `http(s)` URLs,
with status 301, 302, 307, 410 or 451. The Go front door enforces all five statuses on every host,
so hard 410/451 responses no longer depend on a CDN. When a published entry's URL changes (for
example because its slug was edited), the CMS upserts a 301 from the old entry URL to the new one.

At static-export build time `web/src/pages/_redirects.ts` still emits `dist/_redirects` in the
Cloudflare Pages / Netlify format. Only 301, 302 and 307 are real rules in that file format; 410 and
451 rows are emitted as comments for hosts that cannot represent them. They remain visible through
`GET /api/v1/public/redirects`. `POST /api/v1/public/not-found` upserts hit counts, and the admin
endpoint returns the 100 most-hit paths for editorial review.

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL connection string |
| `TEST_DATABASE_URL` | none | Test database; tests skip cleanly without it |
| `LISTEN_ADDR` | `:8795` | Admin/public JSON API listener |
| `SITE_LISTEN_ADDR` | `:8080` | Public front-door listener |
| `RENDER_ORIGIN_URL` | `http://localhost:4321` | Private Astro render origin |
| `PUBLIC_TOKEN` | required, 16+ chars | Read-only public API token used by Astro |
| `PAGE_CACHE` | `memory` | Page cache driver: `memory` or `off` (`redis` is reserved for later) |
| `PAGE_CACHE_MAX_MB` | `256` | Memory cache byte bound per instance |
| `PAGE_CACHE_TTL` | `60s` | Fresh lifetime for cached HTML and its `s-maxage` (Go duration, minimum `1s`) |
| `PUBLISHERS` | `cache` | Comma list of publish drivers: `cache`, `webhook` |
| `DEPLOY_HOOK_URL` | empty | Static export/CI hook; required when `webhook` is enabled |
| `DEPLOY_HOOK_SECRET` | empty | Optional HMAC secret for `X-CMS-Signature` |
| `DEPLOY_DEBOUNCE` | `30s` | Quiet period before a batch of content tags publishes |
| `CMS_API_URL` | `http://localhost:8795` | API base URL used by the Astro renderer |
| `CMS_PUBLIC_TOKEN` | none | Astro-side copy of the public read token |
| `SITE_THEME` | `modern-minimalist` | Astro theme key from `web/src/themes/themes.json` |
| `MEDIA_DRIVER` | `local` | Media storage driver (`local` only) |
| `MEDIA_DIR` | `./data/media` | Local media storage directory |
| `MEDIA_MAX_MB` | `10` | Maximum upload size in MiB |

## Docker and hosting

The repository includes a multi-stage `api/Dockerfile` (static binary, non-root) and optional
compose profiles for the whole stack:

```sh
docker compose --profile app up -d --build
```

The `app` profile starts PostgreSQL, the API/front door and the Astro renderer. The web image uses
Astro's dev server as a temporary server renderer until the wave-2 Astro SSR task replaces it with
the production Node adapter. In a real deployment expose only the front door (`8080`) publicly; keep
the API (`8795`) and renderer (`4321`) private.

### Railway notes

Railway can run the API image directly from `api/Dockerfile`, plus a separate web service and a
PostgreSQL database. Set `DATABASE_URL` from Railway PostgreSQL, choose a strong `PUBLIC_TOKEN`, set
the same value as `CMS_PUBLIC_TOKEN` on the web service, and point `RENDER_ORIGIN_URL` at the web
service's private Railway address and port. Route the public Railway domain only to the front-door
port (`8080` or the port configured in `SITE_LISTEN_ADDR`). No Railway build hook or CDN feature is
required for normal cache invalidation.

### Hetzner notes

On a Hetzner VM or container host, use the compose `app` profile or the two images directly. Put a
TLS terminator (for example Caddy or nginx) in front of `8080`, keep `8795` and `4321` on the private
interface/firewall, persist the PostgreSQL volume, and back up PostgreSQL. Because purges use
PostgreSQL LISTEN/NOTIFY, multiple API replicas can run behind the same load balancer without Redis.

## Not in the scaffold yet

One table per content type, taxonomies, menus, media, revisions,
the admin app, MCP, plugins, production Astro SSR output and token themes (the next wave-2 web task).
