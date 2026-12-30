# Public content API

The front door exposes a JSON API under `/api/public/v1` on `SITE_LISTEN_ADDR`. Its content routes are read-only; the one write route is the [not-found beacon](#not-found-beacon). It is public and untokened: do not send a user token to it. The same routes are also available on the API service for the private Astro renderer; visitor traffic should use the front-door address.

## Routes

| Route | Response |
|---|---|
| `GET/HEAD /api/public/v1/languages` | `{"data":[...]}` with active languages |
| `GET/HEAD /api/public/v1/entries?lang=&type=&limit=&cursor=&page=&counts=` | Published entries, newest `published_at` first |
| `GET/HEAD /api/public/v1/entries/:type/:lang/:slug` | One published entry |
| `GET/HEAD /api/public/v1/comments/:entry` | Approved comments of one published entry |
| `GET/HEAD /api/public/v1/content-model` | The declared content types, their public custom fields and the declared taxonomies; see [Content types and custom fields](#content-types-and-custom-fields) |
| `GET/HEAD /api/public/v1/terms?lang=&taxonomy=` | `{"data":[...]}` with the terms of one taxonomy, or of all without `taxonomy` |
| `GET/HEAD /api/public/v1/terms/:taxonomy/:lang/:slug` | One term |
| `GET/HEAD /api/public/v1/terms/:taxonomy/:lang/:slug/entries?limit=&cursor=&page=` | Published entries with pages assigned to the term |
| `GET/HEAD /api/public/v1/menus/:location/:lang` | One public navigation menu tree |
| `GET/HEAD /api/public/v1/globals/:lang` | `{"data":{"phone":"555 0100",...}}`: each public global's value in `lang`, or in the default language when `lang` has none. A global with no value in either is left out; an inactive language returns 404 |
| `GET/HEAD /api/public/v1/settings` | Verification tags, SEO defaults, the default share image path, the site icon (`site_icon`, an image object like a theme image), site address, maintenance mode, robots.txt override, analytics script settings (`provider` and `site_id`, or `null`), comment settings (`comments.enabled` and `comments.types`, never the blocked words), the chosen `theme` and per-language site settings (empty values omitted). `theme` is `{"key","options"}` with that theme's options only, an image as `{"url","width","height","version"}`; it is missing while no theme is chosen |
| `GET/HEAD /api/public/v1/search?q=&lang=&limit=` | Published entries matching `q`, best match first |

Entry lists return `{"data":[...],"counts":{"en":12,...},"next_cursor":"..."}`. Term lists return `{"data":[...],"next_cursor":"..."}`. Term archives return `{"data":[...],"term":{...},"translations":[...],"next_cursor":"..."}`; `counts` has a total for each active language with published entries of the requested type, `translations` lists the term's translations in the other active languages, and `term.count` is the archive's total of published entries whose type has pages. Pass the opaque `next_cursor` back as `cursor` for the next page; the cursor is URL-safe base64. To open one page of an entry list or a term archive directly, use [`page`](#numbered-pages) instead. `limit` defaults to 50 and is clamped to at most 100. `lang` is required for entry and term lists; a missing or unknown language returns 422. Invalid cursors also return 422, and a cursor that no page returned, or whose entry or term has changed or gone since, answers with `Cache-Control: no-store`. Draft, scheduled, private and trashed entries are never returned. `type` on the entry list takes the key of any declared type, and an unknown one returns an empty list with `Cache-Control: no-store`; the detail route answers 404 for one. `taxonomy` is `category`, `tag` or the key of a [declared taxonomy](#declared-taxonomies); an unknown one returns 422 on the term list and 404 in a path.

A comments answer is `{"data":[...],"more":false}` with the approved comments of the entry, oldest first and at most 200; `more` is true when approved comments beyond those 200 exist. There is no comment paging yet. A comment object has only `id`, `parent_id`, `name`, `body` and `created_at`: never an email address or moderation state. `parent_id` is present only on a reply, and replies go only one level deep. An approved reply stays out while its first comment is not approved. The answer is 404 when the entry is missing, unpublished or in the trash, when its type is no longer declared, and when the id is not written as the API returns it (lower case, with dashes). Comments that are already approved stay in the answer when comments are switched off or the entry closes new comments.

### Numbered pages

`page=40&limit=10` on the entry list or a term archive returns the fortieth page of ten entries in one request. It holds the same entries, in the same order and with the same `next_cursor`, as following the cursor that far, also where entries share a publish time or a language shows the default language's entries.

- `page` starts at 1, and `limit` keeps its default of 50 and its largest size of 100.
- `page` times `limit` may be at most 100,000. To read further into a list, continue with the `next_cursor` of the last page inside that range.
- A page past the end returns `200` with an empty `data`, a `next_cursor` of `null` and the list's usual counts, and `Cache-Control: no-store`. Divide the count of the list by `limit` to know how many pages it has.
- A `page` that is not a positive integer or lies past the first 100,000 entries returns 422, and so does `page` together with `cursor`. The term list has no `page`.

`counts=false` on the entry list leaves the counting out: `counts` is then an empty object. Set it when you read a whole list with `cursor` and do not need the totals.

### Time limit

Each query for an entry list, a term list, a term archive, their counts or a `cursor` may take at most 3 seconds, the wait for a database connection included. A request whose query runs past that returns 503 with `Retry-After: 5` and no database detail. The front door serves its cached copy instead when it has one that no publish has purged.

The redirect table is not part of this API. The bundled static build reads it from the private API listener, and the front door returns 404 for `/api/public/v1/redirects`.

Menu locations are free lowercase slugs. The bundled site renders two: `main` in the header and `footer` in the footer, one menu per language. An unknown location returns an empty `items` list; the site then keeps its built-in Home and Blog header links and shows no footer links. Menu edits publish the `site` cache tag, which every rendered page carries.

An entry object has only these fields: `id`, `type`, `lang`, `slug`, `url`, `title`, `body`, `seo`, `published_at`, `updated_at`, `translation_group`, `translations`, `terms`, `comments_closed`, and `fields`. `type` is the key of any declared content type, not only `post` or `page`. URLs are absolute and derive from `SITE_URL`; `url` is empty for an entry whose type has no pages (an empty `url_pattern`). The published entry chosen as a language's homepage in Settings has the language root as its `url` (`https://example.com/`, `https://example.com/de/`), here, in `translations` and in search results; its own address redirects there. Choosing another homepage changes the `url` of both entries, and the publish that follows the save purges the cached answers. `comments_closed` is true when the entry closes comments; false does not mean they are open where the site or type settings have them off. Image `src` values in `body` and `seo.og_image` are absolute as well. Translations contain `lang`, `slug` and `url` for published translations. Embedded terms are compact summaries with `id`, `taxonomy`, `slug`, and `name`; the term routes use the existing public term and counted-term shapes. A term's public `seo` object contains its optional title, description and robots overrides. Archive translations carry `robots`, the translation term's own robots value (empty when unset).

## Content types and custom fields

`GET/HEAD /api/public/v1/content-model` returns `{"data":{"model_hash","types":[...],"taxonomies":[...]}}`: the content types declared in the server's code, each with `key`, `label`, `singular`, `plural`, `icon`, the switches `drafts`, `revisions`, `preview`, `search` and `seo`, `url_pattern`, `list_columns` and `fields`, and the [declared taxonomies](#declared-taxonomies). It has the shape of the admin manifest without the admin-only fields and without `help`, which is written for editors. `model_hash` covers only what this answer holds, so it equals the admin manifest's when there is nothing to leave out. The `ETag` is the quoted `model_hash`, and a request whose `If-None-Match` matches it gets `304`. See [Define a content type](../guides/content-types.md).

A published entry of a type with custom fields carries them as `fields`, an object keyed by field key, without the admin-only fields and without fields that have no value. Values are the stored JSON values: strings, numbers, booleans, arrays of strings, and ids for media and reference fields.

## Declared taxonomies

Every site has the taxonomies `category` and `tag`. `taxonomies` in the content model lists the ones a site declares besides them, each with `key`, `label`, `singular`, `plural`, `nested`, `types` (the content types whose entries can have its terms) and `url_pattern` (the path of a term's archive without the language prefix, or empty when its terms have no archive). It is empty when none is declared. A copy of the content model cached from a version of Sill without the key can lack it, since `model_hash` is the same; read that as empty.

The term routes serve every declared taxonomy, with or without archives, so do not put private information in term names. An entry's `terms`, a term's `count` and its archive include only entries whose type the taxonomy covers.

## Search

`GET /api/public/v1/search?q=&lang=` runs PostgreSQL full-text search over published entries in one active language and returns `{"data":[...]}`. Each hit has `type`, `slug`, `title`, `excerpt`, `rank`, an absolute `url` and `published_at` when one is set. Title words rank above body words. The `excerpt` is a plain-text fragment of the body around the match, with no highlight markup; a page that wants highlighting marks the query words itself.

- `q` is required. It is trimmed and limited to 200 characters and 12 words; an empty, longer, NUL-containing or invalid UTF-8 value returns 422, and more than 12 words returns 422 with an error on field `q`. It is parsed with `websearch_to_tsquery`, so `"quoted phrase"`, `or` and a leading `-` work and no input is a syntax error.
- `lang` is required and must be an active language; otherwise 422.
- `limit` defaults to 20 and is clamped to at most 50. There is no cursor.
- Draft, scheduled, private and trashed entries are never returned, and neither are entries whose `seo.robots` contains `noindex` or whose type has its `search` switch off or no pages.

Each language searches with the PostgreSQL text-search configuration mapped from its code by the `entry_search_config` SQL function (migration `00017_entry_search.sql`): `en` uses `english`, `de` uses `german`, and so on for every language PostgreSQL ships a stemmer for. Languages without one, such as Hebrew, use `simple`, which matches whole lowercased words without stemming. The `entries.search` column stores the weighted vector and has a GIN index over published rows; changing the mapping for a language needs its entries rewritten (for example `UPDATE entries SET lang = lang WHERE lang = 'xx'`) to refresh their stored vectors.

Search responses are cached at the front door like every other route (see below) and purged on every publish, but they reach clients with `Cache-Control: no-store` instead of the public max-age, so no browser or CDN copy outlives a publish. The API service itself still sends a shareable header, which is what lets the front door store them. The cache key keeps only `q`, `lang` and `limit`: `q` is trimmed, its inner whitespace collapsed and lowercased (text-search configurations lowercase every word, so case never changes the result), `limit` is clamped to 1–50 with 20 as the default, and any other parameter is dropped, so `?q=Hello%20%20World&lang=en&utm_source=x` and `?lang=en&q=hello+world&limit=20` share one entry. Searches have their own slice of the memory cache (a sixteenth of `PAGE_CACHE_MAX_MB`), so a flood of distinct searches only evicts other searches, never pages, resized images or other API responses. A cache miss reaches the database: the active-language lookup every public route makes, then one search query that does a GIN index lookup, ranks every match in the language and builds a headline for at most `limit` rows. Only when some of those rows have out-of-date search text (see [How entries store values](../guides/content-types.md#how-entries-store-values)) does it query again for the next matches, until it has `limit` hits or no match is left. The per-IP rate limit below applies as for every other route, and on top of it each client may make at most 30 searches per minute that miss the front-door cache; beyond that a miss returns the same 429 with `RateLimit-Limit: 30`, or the expired copy when one is cached and not yet purged by a publish. Cache hits never spend this budget. The search runs in its own transaction and its database queries together may take at most 500 ms, enforced with `statement_timeout`; a search whose queries run past that returns 503 with `Retry-After: 5` and no database detail. Reading the rows of the last query does not count, so a search that has its answer sends it even when it ends slightly later. 503 rather than 422 because the limit trips on load and data size as much as on the query itself, and because the front door serves a cached copy, when it has one, in place of a 5xx.

### Search for agents

`GET/HEAD /.well-known/search?q=&lang=&limit=` is the same search at a well-known address for AI agents. It answers `404` (with `Cache-Control: no-store`) until the site turns on `agent_settings.surfaces.search_for_agents` (see [AI policy](../guides/ai-policy.md)). While it is on, the front door answers it exactly as `/api/public/v1/search`: the same parameters and validation (`q` and `lang` required, `limit` 1–50), the same `{"data":[...]}` of published entries, the same cache entry (a search made at either address is a cache hit at the other), `Cache-Control: no-store`, and the same per-IP rate limit and 30-misses-per-minute search budget, shared between both addresses. `/.well-known/api-catalog` lists `/.well-known/search` only while the switch is on. A settings save takes effect once its purge reaches the front door, which reads the switch from the in-memory settings copy that purge refreshes, so the route adds no database query of its own.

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
curl 'https://cms.example/api/public/v1/globals/he'
```

Read the next entry page with the cursor returned by the first response:

```sh
curl 'https://cms.example/api/public/v1/entries?lang=en&type=post&cursor=<next_cursor>'
```

Open the third page of ten entries directly:

```sh
curl 'https://cms.example/api/public/v1/entries?lang=en&type=post&limit=10&page=3'
```

`HEAD` can replace `GET` on every content route when only headers are needed.

## Caching, CORS and rate limits

Anonymous `GET` responses that succeed are cached at the front door for 60 seconds by default ([**Settings > Cache**](../guides/caching-and-publishing.md#cache-lifetimes) in the admin changes it), one copy for all requests that differ only in unknown parameters or in a `limit` or `page` with the same effect. The empty entry list of an unknown `type` and a numbered page past the end are sent with `Cache-Control: no-store` and are not cached. Except for search (above), the cached responses carry:

```http
Cache-Control: public, max-age=60, stale-while-revalidate=300
```

With a longer lifetime, `max-age` stays at 60 and an `s-maxage` gives a CDN the longer one.

Cached responses have strong ETags and answer matching `If-None-Match` requests with 304. Publishing content purges this cache through the same publish-tag purge mechanism as pages; a cache hit does not query the database.

Before looking up or writing a cache entry, the front door rewrites the query to only the parameters that route reads, in the route contract's fixed order, and sends that same rewritten query upstream. Unknown parameters are dropped rather than merely ignored, equivalent parameter order and encoding spellings share one entry, and a repeated parameter keeps the first value the API would read.

CORS allows anonymous cross-origin reads: `Access-Control-Allow-Origin: *` and `Access-Control-Allow-Methods: GET, HEAD, OPTIONS`, with no credential support. `OPTIONS` returns 204. Other methods return 405. Visitor `Cookie` and `Authorization` headers are stripped before the request is proxied to the API service. A request that carries a `cms_session` cookie or an `Authorization` header, even an empty one, is never stored in the front-door cache and gets `Cache-Control: private, no-store` with no CDN tag headers; see [Caching and publishing](../guides/caching-and-publishing.md#front-door-and-page-cache).

`PUBLIC_API_RATE` is the per-client-IP token bucket rate in requests per minute (default 120). Exceeded requests return 429 with `Retry-After` and `RateLimit-Limit`, `RateLimit-Remaining`, and `RateLimit-Reset` headers. The immediate peer address is the client key unless it belongs to a CIDR in `TRUSTED_PROXIES`; only then is the rightmost untrusted address in `X-Forwarded-For` used. Because the default trusted proxy list is empty, clients cannot spoof the header to change their bucket. Setting `PUBLIC_API_RATE=0` disables the public API and makes its routes return 404.

A restore of a backup over the site has two phases. While it stops running work and backs up the current site, the public API answers as usual. While it replaces the database, the front door answers from its cache, also with a copy older than 60 seconds, and a request it has no copy for gets `503` with `Retry-After` (see [What answers during a restore](api.md#what-answers-during-a-restore)).

Static rendering mode has no public content API: the same routes return 404 regardless of `PUBLIC_API_RATE`.

## Not-found beacon

`POST /api/public/v1/not-found` is the one write route, and only the front door serves it. A static export built with `NOT_FOUND_BEACON_URL` calls it from its 404 page, so 404s served by another host still reach the not-found log (see [Static mode on other hosts](../guides/hosting.md#static-mode-on-other-hosts)). The body is JSON, `{"path":"/old-post/","referrer":"https://example.com/page"}`, at most 1 KiB, sent with any content type; `navigator.sendBeacon` sends it as `text/plain`, so browsers need no CORS preflight. `path` follows the not-found log's rules: it starts with `/`, has at most 200 characters and no control characters, otherwise the response is 400. An accepted beacon returns 204 with no body; the log's write budget and filters still decide whether it is written. Each client may send 10 beacons a minute, keyed like the rate limit above; beyond that it gets 429. The path is recorded only when a GET of it through the front door would be a 404 as well: front-door routes such as `/media/` and `/api/`, redirect sources, files in the static build and pages the renderer serves are never recorded, so a beacon cannot add a row that a plain request could not. In live mode, checking a page the front door has not cached costs one render, as that GET would. `path` must not carry a query or fragment, and the body must be valid UTF-8. It also works in static rendering mode, and returns 404 when `PUBLIC_API_RATE=0`.
