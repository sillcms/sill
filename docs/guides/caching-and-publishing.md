# Caching and publishing

How the Go front door serves pages in live mode, and how a content change reaches visitors without rebuilding the site. The decision behind this design is [ADR 0001](../adr/0001-host-agnostic-rendering-and-cache.md); static build mode is covered in [Hosting](hosting.md#static-mode).

AI crawler access and training reservations are configured separately in [Control AI use of public content](ai-policy.md).

## Front door and page cache

`SITE_LISTEN_ADDR` serves the public site, its assets and the public API; no admin API is exposed
there. For each request for a page the front door:

1. applies a managed redirect first (`301`, `302`, `307` as `Location` redirects;
   `410` and `451` as those statuses),
2. answers `405` with `Allow: GET, HEAD` to any method but `GET` and `HEAD` (the visitor comment form below is the one `POST` exception),
3. sends a path with extra slashes to [the page's one address](#one-address-per-page),
4. looks up the page in the page cache, under [one spelling of its address](#one-address-per-page),
5. on a miss, renders it through `RENDER_ORIGIN_URL` (singleflight: concurrent misses render once),
6. stores only `200 text/html` and `200 text/markdown` responses, plus `200` responses in plain text,
   JSON, RSS or XML that opt in with `X-Cache-Tags`, such as `llms.txt`, the feeds and the
   [sitemaps](#sitemaps). It reads the comma-separated tags from that header and strips the header before answering,
7. answers with an `ETag`, a `Cache-Control` with the [lifetime of that kind of page](#cache-lifetimes),
   and `304` for a matching `If-None-Match`. The header also has `stale-if-error`: one week (`604800`) for entries
   and their markdown mirrors, and one day (`86400`) for every other page, so a CDN
   in front keeps serving its copy while Sill is down. A CDN can serve a withdrawn page for that
   long if its purge failed or was capped, so in URL mode set `CDN_PURGE_ALL_URL`.
8. passes origin `404`s through unchanged and records their paths in the not-found log,
9. never caches error responses, and serves the last expired, unpurged copy when the renderer
   errors or times out (otherwise a plain `502`).

The visitor comment form is the one writing path of the front door. It passes only `GET` and `HEAD` of
`/_comments/<entry id>/new` and `/_comments/<entry id>/sent`, and `POST` of `/_comments/<entry id>/new`,
to the renderer. Every answer has `Cache-Control: no-store`; it is never put in the page cache, served
stale or tagged for a CDN. A `POST` must be `application/x-www-form-urlencoded`, at most 96 KiB, and
must prove the site's own address by `Origin`, or by `Sec-Fetch-Site: same-origin` or the `Referer`
when no browser `Origin` is present. The front door strips cookies, `Authorization` and the internal
site-key header before forwarding. One client address may make 30 form requests in 15 minutes, and 10
of them for one entry; past that the answer is `429` with `Retry-After`. The thank-you page (`/sent`)
has a separate limit of 60 requests, so sending the last allowed comment still shows it. In static mode these addresses
answer `404`, because the form needs the front door.

A link to a page with a query string, such as `/blog/hello/?utm_source=newsletter`, uses the copy cached
for `/blog/hello/`. The front door drops the query before it asks the renderer, so a page looks the same
with any query. A redirect that only adds the trailing slash keeps the query, and scripts in the browser,
analytics included, still read it from the address bar. Four addresses use their query: the search page,
which gets only its `q`, the comment form's `reply_to`, `/_image/` (below) and the
[public API](../reference/public-api.md).

A custom theme therefore can't read the query on the server: apart from the search page and the
built-in comment form, `Astro.url.searchParams` is empty on every page. Give each version of a page its own path, or read `location.search` in a script
under `web/src/scripts/`. A component with Astro's `server:defer` does not work, because Astro sends its
props in the query.

A custom theme can't receive a form or any other `POST` at a site address either, in live mode or in
static mode: apart from the built-in comment form above, the front door answers `405` before the
renderer sees the request, so an Astro endpoint that exports `POST` and Astro actions don't work there.
Send the form to a service of your own at another address.

### One address per page

A page is stored once, however its address is spelled. In live mode the front door reads the path of
every request one way before it looks for a page:

| Spelling | Example | Read as |
|---|---|---|
| Escaped letters, digits, `-`, `.`, `_` and `~` | `/%61bout/` | `/about/` |
| `.` and `..` segments | `/blog/../about/` | `/about/` |
| Escapes in lower case, or letters sent without an escape | `/%d7%a9/`, `/ש/` | `/%D7%A9/` |
| Escaped tabs and line breaks | `/about%09/` | `/about/` |

The visitor gets the page at the address they asked for, without a redirect. The cached copy, a purge
of the address and the not-found log use the one spelling. Other escapes stay, so `/what%3F/` and
`/a%2Cb/` are pages of their own, and so does a `%` that starts no escape, as in `/50%/`. In static mode
every path is used as it was sent, so `/about%09/` is a page that is not found.

A path that is escaped twice, so that an escaped percent sign (`%25`) stands before two hex digits, is
not an address of the site. The front door answers `404` for `/%2561bout/` in live and static mode, also
when a redirect you manage has that source. The request log shows such a request as
`/[escaped twice]/`, and the not-found log leaves it out.

A path with repeated slashes, an encoded slash (`%2F`), a backslash or an encoded backslash (`%5C`)
redirects to the same path with single slashes: `/blog//hello/` and `/blog%2Fhello/` go to
`/blog/hello/`. The front door keeps no copy of a page under the address with extra slashes. The
redirect keeps the query and works in live and static mode.

A redirect you manage for such a path wins, because managed redirects are checked first. For the same
reason the redirect is a `302` with `Cache-Control: no-store`: a browser that remembered it would never
ask for the redirect you add later.

With `APP_ENV=development` the front door leaves the paths of the `astro dev` server alone, such as
`/@fs//app/web/…` and `/src/…`, and passes their query on. In production those paths are like any
other.

Astro's `/_image/` endpoint is the exception to these storage rules: the front door stores successful transformed images in
the page store by their full URL, including the query string that identifies the transformation, and
serves them with `Cache-Control: public, max-age=31536000`. It keeps each one fresh for that same
year. Replacing a media file's bytes, deleting the item or changing its text purges its images at once. It passes on only the URLs the site's
images use: an uploaded media file named by its `/media/` path (the renderer reads it from its
`CMS_MEDIA_URL`) or a URL under `MEDIA_PUBLIC_URL`, written exactly as the site writes it; one of the
widths 640, 750, 828, 960, 1080, 1280, 1600 or 1920; WebP at quality 85; and no height. Anything else
gets `400`. A client may ask the renderer for 120 copies the cache does not hold yet per minute; past
that it gets `429`. At most 4 copies are made at once, and a request that waits longer than half the
render timeout gets `503`. The renderer's endpoint applies the same transform rules itself, and the
front door answers `404` for any other spelling of the `/_image/` path. Static builds keep converted images in `<STATIC_OUTPUT_DIR>/astro-cache`
and remove the ones the latest build no longer uses. Other assets are proxied through
without caching in this layer. `PAGE_CACHE=memory` is a bounded
per-instance LRU (`PAGE_CACHE_MAX_MB`). `PAGE_CACHE=off` leaves the reverse proxy active but disables
the page cache. `PAGE_CACHE=redis` keeps the pages in a Redis or Valkey server
(`PAGE_CACHE_REDIS_URL`) that every API instance shares.

With several API instances and `PAGE_CACHE=memory`, each instance has its own memory cache. Purges
are broadcast on the PostgreSQL `sitecache_purge` LISTEN/NOTIFY channel, and every instance applies
them to its own store. With `PAGE_CACHE=redis` a page rendered by one instance is served by all of
them. Every instance still applies each purge to the shared store, after reloading its own settings,
so a page another instance rendered with the old settings in the meantime is purged too.

The Redis driver keeps each entry, fresh or purged, until the later of 24 hours and the entry's own
expiry (a year for a resized image, its [lifetime](#cache-lifetimes) for a page), so a page can still be served when
the renderer fails. A purge marks an entry stale without removing its bytes; they stay until that
time or until Redis evicts them. The driver relies on the server's own memory limit for size: set
`maxmemory` and an eviction policy of `volatile-lru`. Every page key has an expiry. The purge state (a counter, the
last purge of each tag and a floor) has none, so `volatile-lru` never evicts it. A purge records
only its tags, and a read compares the page with them, so purging `site` costs the same as purging
one entry. The driver keeps purge records for the 100,000 most recently purged tags; dropping older
ones raises the floor, so pages rendered before it read as purged and are rendered again. It does
not support Redis Cluster.

Redis never holds a visitor for long. Each Redis call has half a second in total, without retries,
and a call that fails or times out counts as a miss and the page is rendered. After a failure the
instance skips Redis for a second, so a down server does not add a timeout to every request. The API
starts even when Redis is down.

While Redis can't be reached, pages, public API answers and images go out with `Cache-Control: no-store`
and without CDN tags, because the front door can't tell whether a purge came while they rendered. A CDN
then takes no new pages, so the renderer gets more load until Redis is back. The copies the CDN already
has stay until their lifetime runs out.

Every public write bumps the purge generations of its tags in PostgreSQL in the write's own
transaction, and those rows are the durable copy of the invalidation. With both drivers the purge
listener compares them with the broadcasts it heard, once a minute and each time it connects, and applies
every purge it missed. A broadcast that is lost, for example because the connection died without an
error, therefore leaves an old page in Sill's own cache for about a minute at most, however long its
lifetime is. In that minute the API server can hand a CDN the old page again. If the CDN was purged before
that, it keeps the page until its [lifetime](#what-a-cdn-keeps) runs out, or until you use **Clear cached
pages** in **Publishing**.

An API server that can't reach PostgreSQL can't find a purge it missed. With `PAGE_CACHE=memory` it keeps
serving its copies until their lifetime runs out or it connects again. With Redis it serves no copy as
fresh from the moment it notices the lost connection.

Redis holds only the reconciled copy. When the purge listener starts, reconnects its PostgreSQL LISTEN connection or sees a Redis
call fail, it closes that instance's shared-cache hits, reads the durable generations and applies
them to Redis before opening the hits again. A purge therefore cannot be lost when PostgreSQL did
not retain its NOTIFY, when the process restarted while a retry was pending, or when Redis was down:
the generation waits in PostgreSQL, and after Redis recovers the old page is a miss rather than a
fresh hit.

A request that carries the `cms_session` cookie or an `Authorization` header (even an empty one), or
whose path the router sends to the preview handler (`/preview/<token>`, matched without regard to
case or a trailing slash), always gets `Cache-Control: private, no-store`, on every front-door route (`SITE_LISTEN_ADDR`; the admin API and `/mcp` listen elsewhere) and every
status, including errors Fiber sends before routing, whatever the renderer or the cache set. Its
response has no `Cache-Tag`, `CDN-Cache-Control`, `Surrogate-Key`, `Surrogate-Control`,
`Cloudflare-CDN-Cache-Control`, `Edge-Control` or `CDN_TAG_HEADER` header, and the
front door never stores it in the page cache, so only an anonymous request fills the cache. A
signed-in editor can still be served a page an anonymous visit cached, because the front door renders
pages without the visitor's credentials, but no browser or CDN keeps that answer. `CDN_TAG_HEADER`
cannot be `Cache-Control`.

Entry pages send `Last-Modified` from the entry's `updated_at` in server mode, except pages that show comments, which moderation changes without a new `updated_at`. In static build mode
the front door serves files with an `ETag` but no per-entry `Last-Modified`; the sitemap's `lastmod`
carries the same date.

### Hit rate

The **Metrics** card on Home shows which share of page requests the page cache answered in the last 7
days, next to the 7 days before. With `integrations:read` (editors and administrators),
`GET /api/v1/admin/cache/stats` returns the same rate for any period up to 14 days, such as
`?hours=24`, and how many hits and misses there were. Without it there are no numbers, not even the
rate, and Home says that it is available to people who can see integrations.

A hit is a page served from the cache, and a miss is one the renderer had to make first. These count
as neither:

- requests that are never cached: media, stylesheets and other files, redirects, previews, comment forms,
  and pages that are not found;
- an old copy served because the renderer failed;
- public API requests and resized images;
- pages that a CDN in front of the site answers itself. Sill never sees those requests, so behind a CDN
  the rate describes only the rest and is usually lower than what visitors get.

In static mode the front door serves built files without the page cache, so there is nothing to count.

Each server process counts in memory and writes its counts to PostgreSQL once a minute and when it
shuts down, so serving a page never waits for the database, and a process that is killed loses at most
the last minute. While the database is down the counts wait in memory and go to the hour it comes back
in. Hours are kept for 35 days.

## Web Bot Auth

With `CMS_SIGNING_KEY` set, the front door serves the CMS's public Ed25519 key at
`/.well-known/http-message-signatures-directory` in both live and static mode. The key id is the
public JWK's RFC 7638 thumbprint; the private seed is never served. Without the variable the URL is
a 404 and no outgoing request is signed. Deploy hook requests carry two HMACs made with
`DEPLOY_HOOK_SECRET` when it is set: `X-CMS-Signature` over the body, and `X-CMS-Timestamp-Signature` over
`<X-CMS-Timestamp>.<body>`. A receiver should check the second and refuse old timestamps, because the
body-only signature can be replayed. When the key is configured, requests also carry RFC 9421 Web Bot
Auth headers. Those
signatures cover the destination authority and the `Signature-Agent` directory URL and expire five
minutes after creation.

The front door also verifies signed bot requests by fetching the agent's key directory over HTTPS.
Directory fetches never follow redirects, are limited to 1 MiB and ten seconds, refuse loopback,
private, link-local and unspecified network addresses at dial time, and are cached in memory for one
hour (at most 100 directories). Verification only affects logs: a verified request is logged with
the agent host, a bad signature is rate-limited in the log, and neither verification nor a fetch
failure changes the response, cache key or cache behavior. Crawler permission and training policy
remain in `robots.txt`; bots receive the same page bytes whether or not they sign.

Administrators see the verified bots of the last 30 days in the Signed bots card under Settings →
Agents. A bot's name there is the directory host and key id it declared: a valid signature proves the
request came from whoever holds that key, not who owns the host, so the card labels the names
unverified.

## Markdown mirrors

Every published entry has a markdown representation beside its HTML URL: `/about/` is `/about.md`,
`/blog/hello/` is `/blog/hello.md`, and the home page is `/index.md`; language prefixes stay in the
path. A `GET` or `HEAD` whose `Accept` header prefers `text/markdown` over `text/html` is rendered
from that mirror. The front door caches HTML and markdown under their own paths, so one purge by
entry tag refreshes both. Entry responses carry `Vary: Accept` and a
`Link: </path.md>; rel="alternate"; type="text/markdown"` header. Static exports write the same
`.md` files, and in static build mode the front door picks the `.md` file or the HTML page by the same rule.
With the `markdown_copies` switch off (see [Switch agent files and structured data](ai-policy.md#switch-agent-files-and-structured-data))
the mirrors answer `404`, entry pages carry no markdown `Link` or `Vary: Accept`, and a request that
prefers `text/markdown` gets the HTML page.

## Agent indexes

`/llms.txt` summarizes the site and links each language's published pages and the newest 50 entries
of every other type with pages at their markdown mirror URLs; its summary comes from `SITE_DESCRIPTION` or the home page's SEO
description. `/llms-full.txt` contains every published entry as markdown, default language first, up
to 5 MB. `/sitemap.md` lists the mirror URL of every published entry whose type has pages as a markdown index. All three are
generated in live and static mode and depend on `site` plus the `list:<type>:<lang>` tags of
every type in every active language. Each of these files and `/AGENTS.md` has its own
switch in the stored agent settings; a file switched off answers `404`, and with markdown copies off
`/llms.txt` and `/sitemap.md` link the HTML pages instead of the mirrors.

`/AGENTS.md` tells agents that the public site needs no credential, lists active languages and URL
prefixes, and shows examples for paths the site answers. Those examples are generated from the active
languages and published entries. The site summary comes from `SITE_DESCRIPTION` or the home page's
SEO description, and the AI policy uses the same resolved `SITE_AI_*` values as `robots.txt`, which
remains the authority. It is generated in live and static mode with the same cache tags as the other
agent indexes.

## RSS feeds

Each active language has an RSS 2.0 feed at `/rss-<lang>.xml` with its newest 20 indexable
entries of every type with pages except `page`, absolute URLs and a `lastBuildDate` taken from the newest update among them. Every page links its
language's feed with `<link rel="alternate" type="application/rss+xml">`. Feeds are generated in
live and static mode; the front door caches them under `list:<type>:<lang>` of each of those types, `lang:<lang>` and
`site`, so publishing, unpublishing or retitling an entry refreshes the feed.

## Sitemaps

Each active language has a sitemap at `/sitemap-<lang>.xml`, and `/sitemap-index.xml` lists them. The
front door caches both. The index carries `site`; a language sitemap also carries the `list:<type>:<lang>` and
`lang:<lang>` tags of every active language, because it links translations, and `term:<id>` of every term
with an archive. Publishing, unpublishing, moving or editing an entry therefore refreshes it, and so
does switching a language on or off. Publishing an entry again without changing anything visitors see moves
only its `lastmod`; the cached sitemap shows the new date once its copy expires (one hour by
[default](#cache-lifetimes)).

## Tag publishing and publishers

Any write that touches published content records the affected tags in `pending_publish_tags` in the
same transaction and queues one debounced unique River job. Entry writes record `entry:<id>` and
`group:<translation_group>`; when a slug, type, language or status change affects navigation they
also record `list:<type>:<lang>` and `lang:<lang>` (old and new values when an entry moves). An edit
to a published entry's title, body or SEO fields also records `list:<type>:<lang>`, because indexes
display those fields.

Redirect writes, including the automatic redirect for a moved published entry, record the `redirects` tag: the front door checks redirects before the page cache, so no cached page has to be purged. Term writes record `term:<id>`, and renaming or deleting a term also records `list:post:<lang>`; a write to a published entry also records `term:<id>` for every category and tag it was on, so their archives refresh. Menu writes record `site`, because navigation can appear on every page; publishing, unpublishing, moving or deleting an entry that a menu links to adds the same tag. When the API starts with another [content model](content-types.md) than the site was last published under, it records `site` once.

The debounce is `DEPLOY_DEBOUNCE`. By default it is one second when a publish only removes cached pages, so
visitors see a change within a few seconds, and 30 seconds with a static build, a CDN or a deploy hook.
When it is over, the worker atomically drains all pending tags and runs every driver in
`PUBLISHERS` (comma-separated, default `cache`):

- `cache`: broadcasts those tags as page-cache purges through PostgreSQL NOTIFY.
- `static`: rebuilds the whole Astro site with `OUTPUT=static` and atomically switches
  `STATIC_OUTPUT_DIR/current` after a successful build. It ignores individual tags because every
  publish rebuilds everything. `SITE_RENDER_MODE=static` requires this driver.
- `cdn`: asks a CDN in front of the front door to purge the same tags; see below.

### Deploy hooks

The Publishing screen lists configured hooks under **Rebuild on another service**.
With no hooks configured, it shows a link to this section.

Deploy hooks are configured separately as `DEPLOY_HOOKS=name=url,...`; the legacy single
`DEPLOY_HOOK_URL` is the hook named `default`. An enabled hook whose admin setting is `publish`
runs in that publish. Each run is its own retrying job, POSTs the same JSON body (`event`,
`reason`, `changed_at` and `tags`) and appears in deploy history as kind `hook`. Hooks have a job queue
of their own, so a slow hook does not hold up cache purges. When another driver fails and the publish
runs again, a hook that already has a delivery for the same changes is not called a second time,
unless that delivery ended as `failed`. A hook turned off after its run was queued is not called; its
run ends as `failed` with that reason. `webhook` remains
accepted in `PUBLISHERS` so existing configurations start, but hook delivery no longer depends on
it; new configurations can omit it.

Failures retry with backoff, drained tags are restored for the retry, every run is logged in
`deploys`, and the job runs again when new tags arrive while it is working.

### Who a run is credited to

The **Who** column of the Publishing history and the **Started by** row of the Live site card name the
user whose change started the run, or `System` when there is none. A run that publishes several changes
names the user who made the newest one.

When an administrator made that change while [viewing the admin as another
user](admin.md#view-the-admin-as-another-user), both show
`<user> (by <administrator>, viewing as)`. Deploy hook runs show only the user.

### Who sees the history

Editors and administrators see the Live site card and the Publishing history, and only administrators
can run a past publish again. Each caller sees only the names they may open elsewhere in the admin:

- Editors do not see the names of deploy hooks. A change to a global or a language shows as **Publish**,
  without its name, because only administrators open those.
- An API token sees summaries and the failed page only with every scope they can draw on:
  `entries:read`, `entries:edit_any`, `terms:manage`, `menus:manage`, `redirects:manage`, `media:upload`
  and `media:manage_any`. It sees who made a change with `entries:read` or `users:manage`.

### Manual cache clear

An administrator (`settings:manage`) can clear every cached public page from **Publishing** in
the admin, or with `POST /api/v1/admin/cache/clear`. Clearing records the `site` tag and queues the
debounced publish job in one transaction, so every configured publisher runs and the run is logged in
`deploys`. The action is rate-limited to once a minute across all API instances (`429` with
`Retry-After`), and **Publishing** (`GET /api/v1/admin/cache`) shows when the cache was last
cleared and by whom.

An editor can clear single addresses instead, with `POST /api/v1/admin/cache/purge` and
`{"paths": ["/about", "/blog/hello"]}` (up to 50). The front door files every cached page under a
`path:<address>` tag as well as its content tags, so the purge records those tags and reaches every
instance and the CDN the same way an edit does. Each call is its own **Cache purge** row in the
Publishing history, with the addresses and who cleared them. The row says the clear was recorded; if a batch
of only address purges then fails, a second row, **Purged single addresses**, shows the failure. When the
purge shares a batch with a publish, the publish row shows the failure instead. A trailing slash is ignored, so `/about` also clears
`/about/`, and a page's markdown copy is filed under both its addresses, so purging `/blog/hello` or
`/blog/hello.md` clears it. A batch of only address tags does not purge the public API or, in static
mode, the whole CDN, and it runs no static build or deploy hook. This still holds when a server restarts
or its Redis or database connection recovers, unless the purge generation table has reached its
1,000-row bound with only address purges left; recovery then uses the oldest remaining purge as the
public API boundary, so an API response cached before it can be dropped. When the CDN purges by tag,
the batch also drops the `every-publish` fallback tag: a response whose full tag list did not fit
the tag header cannot be purged by address. Editors can
also republish the site with `POST /api/v1/admin/deploys`; clearing everything stays with
administrators. Both editor actions allow 10 calls a minute per user, counted on each API instance
separately. A token scoped to `deploys:manage` can still publish: that scope includes `deploys:run`.

### Purging a CDN

Pages already carry `Cache-Control: public, s-maxage=...`, so a CDN placed in front of the front
door caches them. Without a purge it shows an old page until its copy runs out, so Sill tells such a CDN
to keep every page for [one minute only](#what-a-cdn-keeps). Add the `cdn` driver (`PUBLISHERS=cache,cdn`) to purge the
CDN on publish; it then gets the full lifetimes. It works in two halves:

- The front door puts the purge tags of every response a CDN may cache in the `CDN_TAG_HEADER`
  response header (default `Cache-Tag`), so the CDN stores each response under its tags.
  `Surrogate-Key` is space-separated; any other header name gets a comma-separated list. The header
  is sent only while the `cdn` driver is configured, and CDNs that read it remove it before the
  visitor sees it.
- After a publish, the driver runs after every other driver and sends the same tags the front
  door's own cache drops as JSON, `{"<CDN_PURGE_FIELD>": ["entry:...", ...]}`, with
  `CDN_PURGE_METHOD` (default `POST`) to `CDN_PURGE_URL`, at most 100 tags per request. When
  `CDN_PURGE_AUTH` is set, its value goes in the `CDN_PURGE_AUTH_HEADER` header (default
  `Authorization`). The request does not follow redirects, and a non-2xx answer fails the publish so
  it retries.

| Response | Tags |
|---|---|
| Pages, feeds and other rendered files, with or without a query string | the page's own tags, such as `entry:<id>`, `list:<type>:<lang>` and `site` |
| Resized images (`/_image/`) and media files (`/media/...`) | `media:<id>` |
| Public API (`/api/public/...`) | `public-api`, which every publish purges |
| Redirects served by the front door | `redirects` and `site` |
| `robots.txt` from the site settings | `site` |
| Static mode files | `site` and the file's address tags; every publish purges `site` while the site is in static mode |

A response whose tag list would pass 4 KiB, such as a page that references hundreds of terms or
images, is tagged `every-publish` instead. CDNs drop tags past 16 KiB without an error, so a long
list would be only partly purgeable. The driver adds `every-publish` to every purge, so such a page
is refetched after any publish.

Every page carries the `site` tag, and menu and settings changes publish it, so they purge the whole
CDN cache for the site. The API discovery documents and the bot key directory change only with a
new release of the server, so they carry no tag.

Cloudflare (an API token with the Zone, Cache Purge permission):

```
PUBLISHERS=cache,cdn
CDN_PURGE_URL=https://api.cloudflare.com/client/v4/zones/<zone-id>/purge_cache
CDN_PURGE_AUTH=Bearer <api-token>
```

The defaults (`POST`, `Authorization`, field `tags`, header `Cache-Tag`) match Cloudflare's purge
by tag. HTML is not cached by Cloudflare by default; add a cache rule that makes the site's pages
eligible for cache and respects the origin's `Cache-Control`.

Fastly:

```
PUBLISHERS=cache,cdn
CDN_PURGE_URL=https://api.fastly.com/service/<service-id>/purge
CDN_PURGE_AUTH_HEADER=Fastly-Key
CDN_PURGE_AUTH=<api-token>
CDN_PURGE_FIELD=surrogate_keys
CDN_TAG_HEADER=Surrogate-Key
```

Any other CDN or caching proxy that accepts a tag purge as a JSON array over HTTP works the same way.

#### Purging by URL

For a CDN that can purge only by URL, set `CDN_PURGE_MODE=urls` and `SITE_URL` to the public site
address. The driver then turns the drained tags into absolute page URLs under `SITE_URL` and sends
them as `{"<CDN_PURGE_FIELD>": ["https://...", ...]}`, with the field defaulting to `files` and at
most `CDN_PURGE_BATCH` (default 30) URLs per request. The front door sends no tag header in this
mode. The URLs follow the Astro routes, whose path rules have a Go copy in the `redirects` package;
a test pins both to the same cases in `web/test/site-paths.json`.

| Tag | URLs purged |
|---|---|
| `path:<address>` | the address, its trailing-slash page, and its markdown mirror or inverse page |
| `comments:<id>` | the same addresses as `entry:<id>`, and the public API's list of the entry's comments |
| `entry:<id>`, `group:<id>` | the entry page and its markdown mirror, the language root for a configured home, the address another language borrows it at under language fallback, and old addresses a move left a redirect at |
| `list:post:<lang>` | every page of the blog index, the language root while it has no homepage, the RSS feed, the language sitemaps, the agent indexes and every term archive page of the language |
| `list:page:<lang>` | the language sitemaps and the agent indexes |
| `list:<type>:<lang>` of another type with pages | every page of the type's list, the RSS feed, the language sitemaps and the agent indexes |
| `term:<id>` | every page of the term archive, the pages of its published entries and their markdown mirrors, and the language sitemaps |
| `lang:<lang>` | every published page of the language, its home, blog, term archives and feed |
| `site` | every URL above for every active language, plus `/robots.txt`, `/sitemap-index.xml` and the sitemaps of languages that are switched off |
| `media:<id>`, `media-file:<key>` | the file's `/media/` URL and its `/_image/` copy at each of the eight widths, written as the site links them; with `MEDIA_PUBLIC_URL`, also the copies linked by the public object URL, and that URL itself when it is on the site's host |

A `media:<id>` tag finds the file only while the media item exists, so deleting one also publishes
`media-file:<key>` with the file's storage key. No response carries that tag, and a CDN that purges by
tag is never sent it. A deploy webhook receives it with the other tags. A `MEDIA_PUBLIC_URL` on
another host is outside the CDN that purges the site, so its objects are not purged.

The site links an image copy with the file's version (`v`), and the purge lists the versions the file had. The CDN
stores a request with any other version too, so in this mode it may keep a copy that has a version for one hour
(`s-maxage=3600`), and then asks the front door again. Browsers keep their year.

A purge lists a page's address in one spelling and without a query. In this mode a page asked for with
a query or at [another spelling](#one-address-per-page) is therefore sent with
`Cache-Control: public, max-age=0, must-revalidate`: the CDN asks the front door before it serves that
copy again.

The `public-api`, redirect and `every-publish` tags have no URL form. Public API and redirect
responses stay cached until their `s-maxage` runs out, which in this mode is
[one minute at most](#what-a-cdn-keeps) unless `PAGE_CACHE_TTL` is longer. The exception is an entry's
comment list, whose normal public API address the `comments:<id>` purge lists. So does the old address
of a deleted entry, and a deleted term's archive and the entry pages that showed it, because the
URLs are worked out after the term is gone; a term's old archive address after a slug change is not
purged either.

A publish can expand to many URLs: every page shows the language's navigation, so publishing or
unpublishing an entry purges its whole language. When a publish carries the `site` tag, or expands
to more than `CDN_PURGE_MAX_URLS` (default 1000) URLs, the driver sends one request to
`CDN_PURGE_ALL_URL` with `CDN_PURGE_ALL_BODY` as its body, using the same method and auth header.
Without `CDN_PURGE_ALL_URL` it purges the first `CDN_PURGE_MAX_URLS` URLs and logs
`deploy.cdn_purge_capped`; the rest expire with their `s-maxage`. The list puts the pages named by
`entry` and `group` tags first, then term archives and the entries of those terms, and the language-
and site-wide pages last, so the cap cuts the broad part. Every edit of an entry carries the tags of
its terms, so editing a post in a category with hundreds of posts can pass the cap and, with
`CDN_PURGE_ALL_URL` set, trigger a full purge. An archive also lists the page after its last one, so the page a list just stopped
filling is purged too.

Cloudflare purge by URL, for example on a plan without purge by tag:

```
PUBLISHERS=cache,cdn
SITE_URL=https://www.example.com
CDN_PURGE_MODE=urls
CDN_PURGE_URL=https://api.cloudflare.com/client/v4/zones/<zone-id>/purge_cache
CDN_PURGE_AUTH=Bearer <api-token>
CDN_PURGE_ALL_URL=https://api.cloudflare.com/client/v4/zones/<zone-id>/purge_cache
CDN_PURGE_ALL_BODY={"purge_everything":true}
```

## Redirects and not-found paths

Redirect sources are site paths such as `/old/`; a source ending in `/*` matches every path under that
prefix, and a `:name` segment matches any one segment. Exact matches come first, then the pattern
with the longest text before its first parameter or `*`. Targets are site paths or
absolute `http(s)` URLs, with status 301, 302, 307, 410 or 451. A pattern target may use `:splat` for
the rest of the matched path and `:name` for a segment (see the
[API reference](../reference/api.md#redirect-rules)). The front door counts each redirect it serves
in memory and writes the counts to the database every 30 seconds. The Go front door enforces all five statuses on every host,
so hard 410/451 responses no longer depend on a CDN. When a published entry's URL changes (for
example because its slug was edited), the CMS upserts a 301 from the old entry URL to the new one.

At static build time `web/src/pages/_redirects.ts` still emits `_redirects` in the
Cloudflare Pages / Netlify format, with `:name` and `/*` patterns as they are and the rules in the
front door's order. Only 301, 302 and 307 are real rules in that file format; 410 and
451 rows are emitted as comments for hosts that cannot represent them. The build reads the table
from the private API listener; the front door does not expose it publicly. The front door upserts
not-found hit counts itself, with the latest referrer (origin and path only) and whether only crawlers
have asked for the path, judged by User-Agent. Each hit is also counted per UTC day for 30 days. The admin
endpoints list, filter, export and ignore these paths for editorial review; see the API reference.
A static export served by another host reports its 404s through a beacon instead; see
[Static mode on other hosts](hosting.md#static-mode-on-other-hosts).

## Cache lifetimes

A stored copy is served without asking the renderer until a publish purges it or its lifetime runs out.
Each kind of response has its own lifetime. An administrator (`settings:manage`) changes them in
**Settings > Cache**, or with `cache_lifetime_seconds` in
[`PUT /api/v1/admin/settings`](../reference/api.md), from `0` to `86400` seconds.

| Kind | What it covers | Default lifetime | `stale-while-revalidate` |
|---|---|---|---|
| `home` | the root page of each language, whether a homepage or the latest-posts fallback | 5 minutes | 10 minutes |
| `entries` | entry pages and their markdown mirrors | 1 hour | 10 minutes |
| `archives` | lists of entries, term archives and their numbered pages | 10 minutes | 10 minutes |
| `search` | the search page and the public API's search | 1 minute | none; browsers and CDNs get `no-store` |
| `feeds` | RSS feeds | 5 minutes | 10 minutes |
| `sitemaps` | sitemaps, `llms.txt`, `llms-full.txt`, `sitemap.md` and `AGENTS.md` | 1 hour | 10 minutes |
| `public_api` | the public API, search left out | 1 minute | 5 minutes |
| `robots` | `robots.txt` | 5 minutes | 10 minutes |
| `redirects` | managed redirects (`301`, `302`, `307`) and the redirects the renderer makes | 5 minutes | none |

- The lifetime is how long the front door serves its own copy, and the `s-maxage` it sends. A browser
  keeps a public API answer for one minute at most (`max-age`), because no purge reaches a browser.
- `0` renders the page for every request and sends `Cache-Control: public, max-age=0, must-revalidate`.
  The last copy is still kept for a renderer failure.
- A lifetime below the default shortens `stale-while-revalidate` in proportion; a longer one leaves it
  as it is. It is never over 10 minutes, because some browsers follow it for their own copy.
- When a purge reaches a copy that is still being rendered, the visitor who asked for it gets it with
  `Cache-Control: no-store` and without CDN tags, and the next request renders the page again. With
  `PAGE_CACHE=off` any purge counts, whatever its tags.
- A stored lifetime that is not a whole number, which only a change made directly in the database can
  leave, counts as not set. The API logs `settings.cache_lifetimes_invalid`, and the next save in
  **Settings > Cache** replaces it.
- A page without the `site` tag, such as one a custom theme adds without `X-Cache-Tags`, has no setting.
  It stays at one minute, because no publish purges it.
- Resized images, `/_astro/` files and media keep their own lifetimes. Private answers, previews, errors
  and answers that set a cookie are not cached.
- Saving a lifetime purges `site`, so the new value applies to every page and on every API instance.
- In static mode the built files keep `Cache-Control: public, max-age=60`. Only the lifetimes of the
  public API and its search, of managed redirects and of a `robots.txt` stored in the settings (or the
  one `SITE_NOINDEX` makes) apply.

A page also links to stylesheets and scripts that only the renderer build it came from has. The renderer
therefore sends `X-Sill-Build`, a hash of its source files and `SITE_*` variables, and the front door
removes the header before it answers. From the first answer with a new value, copies of another build are
rendered again, whatever their lifetime. A CDN does not learn of a new build: after you deploy a changed theme or
renderer, use **Clear cached pages** in **Publishing**.

### `PAGE_CACHE_TTL`

`PAGE_CACHE_TTL` (a Go duration, minimum `1s`) is empty by default. When it is set, it takes the place of
the default lifetime of every page kind: `home`, `entries`, `archives`, `feeds`, `sitemaps`, `robots` and
the pages without a setting, all with a `stale-while-revalidate` of 10 minutes. It does not change `search`,
`public_api` and `redirects`. A lifetime saved in **Settings > Cache** wins over it, for its kind only.

### What a CDN keeps

A CDN gets the lifetimes above only while Sill purges it by tag: the `cdn` driver is in `PUBLISHERS`,
`CDN_PURGE_MODE` is not `urls`, and purging is not turned off in **Publishing**. In every other case Sill
cannot remove an old page there, so the `s-maxage` is one minute at most, with a `stale-while-revalidate` of 10
minutes at most. Purging by URL counts as such a case, because it [can't list every address](#purging-by-url).
A longer `PAGE_CACHE_TTL` raises the limit to its own value.

Turning CDN purging off shortens only the answers sent after that, on every API server at once. A copy the
CDN has already keeps its old lifetime, so use **Clear cached pages** first and wait until that publish has
finished: one that starts after the switch skips the CDN.

A publish tries a CDN purge up to five times. If every try fails, the CDN keeps an old page for the
`s-maxage` above and up to 10 minutes more while it fetches the new one: an hour or more for an entry page.
The history in **Publishing** shows that publish as failed, and you can retry it there.

## Redirects in memory

With `PAGE_CACHE=memory` the front door also keeps the redirect table in memory. It loads the table at startup, reloads it when a purge carrying `site` or `redirects` arrives, and reloads it every minute as a backstop, so a redirect change takes effect after the publish debounce (`DEPLOY_DEBOUNCE`) or within a minute. With `PAGE_CACHE=off` every request checks the database.

## Not-found log limits

The not-found log skips paths over 200 characters and common scanner probes (dotfiles such as `/.env` and `/.git/`, and server-script extensions). It keeps at most 5,000 rows: every 100th write prunes the rows with the fewest hits and the oldest last hit. The same pass drops daily counts older than 30 days. Ignored paths keep counting hits but stay out of the default list, the suggestions and the new count.
