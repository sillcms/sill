---
id: publishing
sources: [admin/src/routes/_app/publishing.tsx, admin/src/routes/_app/cache.tsx, admin/src/deploys.ts, admin/src/sitezip.ts, admin/src/cache.ts, admin/src/publishing.css, api/internal/sitecache/**, api/internal/purgeurls/**, api/internal/deploy/**, api/internal/settings/cache.go, api/internal/httpapi/deploys.go, api/internal/httpapi/sitezip.go, api/internal/httpapi/cache.go]
last-verified: 2026-12-30
---
# Publishing

Editors and administrators read the live publish state and publishing history, republish the site, create the finished site as files and clear cached pages. Administrators also see and run the configured deploy hooks, clear every cached page and manage CDN purging.

## Sub-features

- `publishing-live` shows the live site's last successful publish, who started it, its duration and page count, or the newest failure after it. With the `pages` publisher configured it also shows the Cloudflare Pages address, last upload and last fixed failure message.
- `publishing-history` lists publish, republish, cache clear and hook runs newest first, with paging.
- `publishing-site-zip` creates the finished static site as `site.zip`, shows its file count and creation time, offers its download and explains when this server cannot build static files.
- `publishing-republish` queues a whole-site republish from `Republish site`.
- `publishing-retry` queues a finished publish or cache clear again with `Run again`.
- `publishing-purge` clears typed public addresses from the page cache with `Clear addresses`.
- `publishing-clear-all` clears every cached page after confirmation; administrators only.
- `publishing-hooks` lists configured deploy hooks, their state and last run, and runs or reconfigures them; administrators only.
- `publishing-cdn` shows CDN purging status and, once configured, turns it on or off and tests the connection; administrators only.

## How to get to it (user POV)

- Sidebar `Publishing` under `Settings`, or `/publishing`.
- `/cache` redirects here for old links and bookmarks.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The seed's writes have finished as one successful publish row; no deploy hook or CDN is configured.

- **Open.** `vs drive open /publishing --as admin`. Heading `Publishing`; `Live site` is `Live`; the `Publishing history` table has a first row whose `What` starts `Created redirect '/old-about' and`; `Clear cached pages` has `Addresses`, `Clear addresses` and `Clear everything`; `Host it yourself` names the site address and, in the usual verification stack without static build directories, says `This server cannot build static files`; `Deploy hooks` says `No deploy hook configured`; `CDN purging` is `Not configured`. Record `vs drive snapshot --path publishing/initial.aria.yml`. The usual verification stack has no `pages` publisher, so no Cloudflare Pages row appears.
- **Warm the cache.** `vs drive http GET /about/ --out publishing/about-warm-1.json`, then `vs drive http GET /about/ --out publishing/about-warm-2.json`. The first answer may say `"rendered":true`; the second says `"rendered":false`: the cache served it. Warm a second page too: `vs drive http GET /blog/seed-post-one/ --out publishing/post-warm-1.json`, then `vs drive http GET /blog/seed-post-one/ --out publishing/post-warm-2.json` says `"rendered":false`.
- **Clear one address.** `vs drive fill --role textbox --name Addresses --value /about`, `vs drive click --role button --name "Clear addresses"`, then `vs drive expect --text "Clearing /about."`. When the run finishes, `vs drive expect --text "Purged the address /about" --timeout 15000` passes and the row names `Verify admin`. Cross-check: `vs drive api GET "/api/v1/admin/deploys?limit=1" --out publishing/deploys.json` has `"status":"succeeded"` and `"summary":"Purged the address /about"`.
- **Miss, then hit, with the second page still cached.** `vs drive http GET /about/ --out publishing/about-purged-1.json` says `"rendered":true`; `vs drive http GET /about/ --out publishing/about-purged-2.json` says `"rendered":false`. `vs drive http GET /blog/seed-post-one/ --out publishing/post-after-purge.json` still says `"rendered":false`: clearing `/about` left its cached copy alone.
- **Proof.** `vs drive snapshot --path publishing/after-purge.aria.yml` after the row appears, `vs drive shot --path publishing/after-purge.png`, and `vs drive shot --path publishing/after-purge-mobile.png --mobile` for the stacked history rows.

- **Host it yourself.** When the API was started with `WEB_DIR` pointing at this checkout's `web/` and an existing throwaway `STATIC_OUTPUT_DIR`, the card instead offers `Create files`. Click it with `vs drive click --role button --name "Create files"`, wait until `vs drive api GET /api/v1/admin/site-zip --out publishing/site-zip.json` says `"status":"ready"`, then the page shows `site.zip`, its file count, `Download` and `Create again`. `vs drive snapshot --path publishing/site-zip.aria.yml` and `vs drive shot --path publishing/site-zip.png` record the ready card. Downloading is checked through the API route because the drive command has no browser-download assertion.

### Cloudflare Pages rows

The `pages` publisher is not part of the usual verification stack, because uploads must never reach Cloudflare. To check these rows, run the API with `PUBLISHERS=static,pages`, static-mode settings and a throwaway `STATIC_OUTPUT_DIR` that already has a `current` build, then write a `pages-upload.json` state with a made-up project and no failure. **Live site** shows `Cloudflare Pages`, the project address as a link and `Last upload`. Adding the fixed `failure` text to that file shows `Last failure`; the API response never carries credentials or raw upload output. Capture desktop and mobile screenshots of both states.

## Gotchas

- The purge step leaves one more publishing-history row; deploy history is append-only. It rewarms `/about/` before ending, so it leaves no cache state another recipe depends on. `vs down && vs up` restores the baseline.
- The address purge's history row has kind `publish`, because it is a named publish batch; successful re-purge rows are the ones hidden from history.
- Wait for the history row before the front-door check: the row means the publish worker ran, while the toast only means the purge was queued.
- `Clear everything` has a one-minute cooldown and empties the whole cache, so this recipe proves the user path with one address instead.
