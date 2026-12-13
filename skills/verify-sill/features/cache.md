---
id: cache
sources: [admin/src/routes/_app/cache.tsx, admin/src/cache.ts, api/internal/sitecache/**, api/internal/purgeurls/**, api/internal/deploy/**, api/internal/httpapi/cache.go]
last-verified: 374fa0e3 2026-12-11
---
# Page cache

The front door keeps rendered public pages in a page cache. Administrators see when the cache was last cleared and by whom, clear it, and see whether CDN purging is set up.

## Sub-features

- `cache-status` shows `Last cleared` (`Never` until the first clear) and `Cleared by`.
- `cache-clear` clears the page cache (`Clear cache`) and confirms with the toast `Cache clear queued.`
- `cache-hit` serves a repeated public request from the cache without rendering it again.
- `cache-cdn` shows `CDN purging` with `Status` `Not configured` when no CDN is set.

## How to get to it (user POV)

- Sidebar `Cache` under `Settings` (administrators only), or `/cache`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The stack has not cleared its cache yet.

- **Warm.** `vs drive http GET /about/` twice. The first answer may say `"rendered":true`; the second says `"rendered":false`: the cache served it.
- **Open.** `vs drive open /cache --as admin`. Heading `Cache`, `Last cleared` `Never`, and `CDN purging` `Not configured`.
- **Clear.** `vs drive click --role button --name "Clear cache"`, then `vs drive expect --text "Cache clear queued."`. `Last cleared` shows the time and `Cleared by` `Verify admin`. Cross-check: `vs drive api GET /api/v1/admin/cache` has `last_cleared_by` with `"name":"Verify admin"`.
- **Missed after clear.** The clear is queued, so wait a second, then `vs drive http GET /about/` says `"rendered":true`, then `"rendered":false` on the next request.
- **Proof.** `vs drive shot --path cache/after-clear.png` and the `http` outputs (`--out cache/<step>.json`).

## Gotchas

- The front door sends no cache-status header. `vs drive http` reports `rendered` from the Astro log: a request that reaches Astro missed the cache.
- The cache lives in the server's memory. Restarting the server empties it and invalidates the proof.
- Publishing an entry purges its pages about a second later (the publish debounce); a recipe that publishes changes what this one sees.
