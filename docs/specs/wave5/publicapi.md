# Public read-only content API at `/api/public/v1` (#138)

Owner decision D8: published content gets an open, read-only JSON API on the public site, so agents, mobile apps and other sites can read it without scraping HTML. It is a separate surface from the build API.

| Surface | Path | Who | Stays |
| --- | --- | --- | --- |
| Build API | `/api/v1/public/*` on the API port | the Astro renderer, `PUBLIC_TOKEN` | private, unchanged (it also takes `POST /not-found`) |
| Admin API, MCP | `/api/v1/admin/*`, `/mcp` | editors, agents with tokens | private |
| **Public API (new)** | `/api/public/v1/*` on the front door | anyone | public |

## Build

1. **Routes**, `GET` and `HEAD` only, in a new file `api/internal/httpapi/publicapi.go`, registered without a token. They reuse the existing store methods:
   - `/api/public/v1/languages`
   - `/api/public/v1/entries?lang=&type=&limit=&cursor=`: published entries, newest `published_at` first. `limit` defaults to 50, max 100. The cursor is opaque (base64 of `published_at` + id). The response is `{data, next_cursor}`. `lang` is required (content tables filter by language); a missing or unknown `lang` answers 422. Add a keyset-paginated store method; do not change `ListPublished`, which the build uses.
   - `/api/public/v1/entries/{type}/{lang}/{slug}`: one entry, with its terms and translations.
   - `/api/public/v1/terms?lang=&taxonomy=`, `/api/public/v1/terms/{taxonomy}/{lang}/{slug}`, `.../entries` (paginated as above).
   - `/api/public/v1/menus/{location}/{lang}`
   - Not exposed: redirects, the 404 log, revisions, media listings, drafts, scheduled entries, users.
2. **Public shape.** A separate response type, never the store's `Entry`: `id, type, lang, slug, url` (absolute, from `SITE_URL`), `title, body, seo, published_at, updated_at, translations: [{lang, url}], terms`. Leave out `author_id`, `status`, `publish_at`, `created_at` and `translation_group`. Image `src` and `seo.og_image` become absolute URLs. A test fails if a field outside this list appears.
3. **Front door.** `/api/public/v1/*` is proxied to the API and cached in the site cache like pages: `Cache-Control: public, max-age=60, stale-while-revalidate=300`, `ETag` with `304`, and purged by the existing purge listener on every publish. A cache hit makes no database query.
   - CORS: `Access-Control-Allow-Origin: *`, methods `GET, HEAD, OPTIONS`, no credentials. Any cookie or `Authorization` header from the visitor is dropped before proxying.
   - Rate limit per client IP (in memory, token bucket): 120 requests a minute, `429` with `Retry-After` and `RateLimit-*` headers. Settings `PUBLIC_API_RATE` (per minute, `0` turns the API off: 404) and `TRUSTED_PROXIES` (CIDRs whose `X-Forwarded-For` is believed; default none, so a visitor cannot choose their own key).
   - Other methods answer 405.
4. **Errors** use the problem+json model from `apierrors.md` if it has landed, else `{"error": ...}` as today, never internal text.
5. **Discovery**: `Link: </api/public/v1/openapi.json>; rel="service-desc"` on the API responses, and a hand-written OpenAPI 3.1 document at `/api/public/v1/openapi.json` (embedded file) describing exactly these routes. (#100 builds the api-catalog on top of it.)
6. **Static mode** (`OUTPUT=static`): no public API; say so in the docs.
7. **Docs:** `docs/reference/public-api.md` (routes, fields, paging, caching, limits, CORS, examples with curl) and the two settings in `docs/reference/configuration.md`.
8. **Tests:** draft and scheduled entries never appear; the field allow-list; limit clamping and cursor paging over 120 entries; `lang` required; CORS and `OPTIONS`; a cookie is not forwarded; 429 after the budget, and a spoofed `X-Forwarded-For` from an untrusted peer does not change the key; a publish purges a cached response; no route outside the list is reachable through `/api/public/v1`.

This changes the front door, so the owner merges it.

## Done when

`curl https://<site>/api/public/v1/entries?lang=en` returns published posts with no token, paginates, is cached and purged on publish, and `scripts/check.sh` passes.
