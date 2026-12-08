# ADR-0001: Host-agnostic rendering, page cache and themes

**Status:** Accepted (owner direction, 2026-12-07: "adjustable instead of fixed"; host unknown, probably Railway or Hetzner)
**Date:** 2026-12-07
**Deciders:** owner

## Context
- The first scaffold rebuilt the whole static site on every publish through a host build hook. Slow at
  thousands of pages, and it ties publishing to a host that has build hooks.
- The host is not chosen. It will be something that runs a Go backend in a container (Railway, Hetzner,
  a VPS). We cannot rely on Cloudflare Workers, edge cache tags or `_redirects` files.
- The only infrastructure we can count on everywhere: containers, PostgreSQL, a private network.

## Decision
The Go binary is the public front door and owns the page cache. Everything host-specific is a driver
behind an interface, chosen by an env var.

1. **Render:** Astro runs in server mode with the Node adapter (`web/`), reachable only on the private
   network. It renders one page per request from the API's public routes.
2. **Front door:** a new Go package `sitecache` serves the public hostname on its own port
   (`SITE_LISTEN_ADDR`). Per request: apply redirects (from the `redirects` table) -> look up the page
   cache -> on a miss, proxy to Astro, store the HTML with its tags, serve it. The admin API stays on its
   own port and hostname.
3. **Tags:** Astro returns the tags a page depends on in an `X-Cache-Tags` response header (stripped
   before the visitor sees it): `entry:<id>`, `group:<translation_group>`, `term:<id>`, `list:<type>:<lang>`,
   `lang:<code>`, `site`.
4. **Purge, not rebuild:** a content write records the affected tags in the same transaction and queues
   one debounced River job (the existing deploy job, generalised). The job runs every configured
   publisher driver.
5. **Cache store drivers** (`PAGE_CACHE`): `memory` (default; bounded LRU per instance, purge broadcast
   to every instance with PostgreSQL LISTEN/NOTIFY, so no Redis is required), `redis` (later, when
   several instances should share one cache), `off`.
6. **Publisher drivers** (`PUBLISHERS`, comma list): `cache` (purge the built-in cache by tag; default),
   `webhook` (the existing signed POST, now carrying the tags; covers static export and any CI),
   `cdn-cloudflare` (later; purge by URL or tag when a CDN sits in front).
7. **Static export stays** as a mode: `astro build` with `OUTPUT=static` still works for hosts that only
   serve files; the `webhook` publisher triggers it.
8. **Resilience:** on an Astro error or timeout the front door serves the last cached copy if it has one
   (stale-if-error) and never caches error responses. Concurrent misses for one URL render once.
9. **CDN-friendly by default:** responses carry `Cache-Control: public, s-maxage=..., stale-while-revalidate=...`
   and an `ETag`, so any CDN can be put in front later without code changes.
10. **Themes are code behind a registry:** the renderer reads a theme key from `SITE_THEME`. Each theme
    owns its tokens, layouts and components in `web/src/themes/<key>/`; changing the theme is a renderer
    restart plus a `site` tag purge (a rebuild for static output).

## Options considered
| Option | Host needs | Edit goes live | Rebuilds | Verdict |
|---|---|---|---|---|
| A. Full static rebuild per publish | build hook + file host | minutes | all pages | kept only as a mode |
| B. Edge worker + CDN cache tags | Cloudflare (or similar) | seconds | none | rejected: locks the host |
| C. Go front door with built-in cache, Astro SSR behind it | containers + PostgreSQL | seconds | none | **chosen** |
| D. Go renders pages itself (html/template) | containers | seconds | none | rejected: gives up Astro themes |

## Trade-offs
- C runs a Node process (Astro) beside the Go binary: two containers instead of files on a CDN.
- Visitors reach running code (the Go front door), not only files. It holds no admin routes; Astro holds
  only the read-only token and is not reachable from the internet.
- Without a CDN, traffic is served from the origin region only. Acceptable to start; item 9 keeps the
  CDN option open.
- An in-memory cache is cold after a deploy; first requests render. Acceptable; a warm-up job can follow.

## Consequences
- Publishing no longer depends on any host feature. Redirects work on every host.
- Draft preview becomes possible (a preview token bypasses the cache).
- `site_state.content_changed_at` is replaced by a table of pending tags.
- The spec's security wording ("public site is static files") changes to "public site is a cache in
  front of a private renderer".

## Action items
1. [ ] `sitecache` package: front door, memory store, tag index, LISTEN/NOTIFY purge, stale-if-error, tests.
2. [ ] Generalise the deploy job into publishers; record tags per write.
3. [ ] Astro: Node adapter, `X-Cache-Tags`, token-based themes, modern web patterns (`docs/web-guidance/`).
4. [ ] docker-compose with api + web for local and Hetzner; Railway notes in README.
