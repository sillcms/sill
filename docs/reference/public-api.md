# Public content API

The front door exposes a read-only JSON API under `/api/public/v1` on `SITE_LISTEN_ADDR`. It is public and untokened: do not send `PUBLIC_TOKEN` or a user token to it. The tokened `/api/v1/public` API on `LISTEN_ADDR` remains a private build API for the renderer.

## Routes

| Route | Response |
|---|---|
| `GET/HEAD /api/public/v1/languages` | `{"data":[...]}` with active languages |
| `GET/HEAD /api/public/v1/entries?lang=&type=&limit=&cursor=` | Published entries, newest `published_at` first |
| `GET/HEAD /api/public/v1/entries/:type/:lang/:slug` | One published entry |
| `GET/HEAD /api/public/v1/terms?lang=&taxonomy=` | `{"data":[...]}` with categories or tags |
| `GET/HEAD /api/public/v1/terms/:taxonomy/:lang/:slug` | One term |
| `GET/HEAD /api/public/v1/terms/:taxonomy/:lang/:slug/entries` | Published entries assigned to the term |
| `GET/HEAD /api/public/v1/menus/:location/:lang` | One public navigation menu tree |

Entry lists and term-entry archives return `{"data":[...],"next_cursor":"..."}`. Pass the opaque `next_cursor` back as `cursor` for the next page; the cursor is URL-safe base64. `limit` defaults to 50 and is clamped to at most 100. `lang` is required for entry and term lists; a missing or unknown language returns 422. Invalid cursors also return 422. Draft, scheduled, private and trashed entries are never returned. The term list itself keeps the build API's offset paging: `limit` defaults to 50 and is clamped to 100, and `offset` defaults to 0.

Menu locations are free lowercase slugs. The bundled site renders two: `main` in the header and `footer` in the footer, one menu per language. An unknown location returns an empty `items` list; the site then keeps its built-in Home and Blog header links and shows no footer links. Menu edits publish the `site` cache tag, which every rendered page carries.

An entry object has only these fields: `id`, `type`, `lang`, `slug`, `url`, `title`, `body`, `seo`, `published_at`, `updated_at`, `translations`, and `terms`. URLs are absolute and derive from `SITE_URL`; image `src` values in `body` and `seo.og_image` are absolute as well. Translations contain `lang` and `url` for published translations. Embedded terms are compact summaries with `id`, `taxonomy`, `slug`, and `name`; the term routes use the existing public term and counted-term shapes.

Every response carries discovery metadata:

```http
Link: </api/public/v1/openapi.json>; rel="service-desc"
```

`GET /api/public/v1/openapi.json` serves the OpenAPI 3.1 description.

## Examples

```sh
curl 'https://cms.example/api/public/v1/entries?lang=en&type=post&limit=50'
curl 'https://cms.example/api/public/v1/entries/post/en/hello-world'
curl 'https://cms.example/api/public/v1/terms?lang=en&taxonomy=category'
curl 'https://cms.example/api/public/v1/menus/main/en'
```

Read the next entry page with the cursor returned by the first response:

```sh
curl 'https://cms.example/api/public/v1/entries?lang=en&type=post&cursor=<next_cursor>'
```

`HEAD` can replace `GET` on every content route when only headers are needed.

## Caching, CORS and rate limits

Successful GET responses are cached at the front door for 60 seconds and carry:

```http
Cache-Control: public, max-age=60, stale-while-revalidate=300
```

Cached responses have strong ETags and answer matching `If-None-Match` requests with 304. Publishing content purges this cache through the same publish-tag purge mechanism as pages; a cache hit does not query the database.

CORS allows anonymous cross-origin reads: `Access-Control-Allow-Origin: *` and `Access-Control-Allow-Methods: GET, HEAD, OPTIONS`, with no credential support. `OPTIONS` returns 204. Other methods return 405. Visitor `Cookie` and `Authorization` headers are stripped before the request is proxied to the API service.

`PUBLIC_API_RATE` is the per-client-IP token bucket rate in requests per minute (default 120). Exceeded requests return 429 with `Retry-After` and `RateLimit-Limit`, `RateLimit-Remaining`, and `RateLimit-Reset` headers. The immediate peer address is the client key unless it belongs to a CIDR in `TRUSTED_PROXIES`; only then is the rightmost untrusted address in `X-Forwarded-For` used. Because the default trusted proxy list is empty, clients cannot spoof the header to change their bucket. Setting `PUBLIC_API_RATE=0` disables the public API and makes its routes return 404.

Static rendering mode has no public content API: the same routes return 404 regardless of `PUBLIC_API_RATE`.
