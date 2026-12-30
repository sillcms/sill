---
id: publishing
sources: [admin/src/routes/_app/publishing.tsx, admin/src/publishing-host.ts, admin/src/publishing-host-card.tsx, admin/src/routes/_app/cache.tsx, admin/src/deploys.ts, admin/src/sitezip.ts, admin/src/cache.ts, admin/src/publishing.css, api/internal/sitecache/**, api/internal/purgeurls/**, api/internal/deploy/**, api/internal/settings/cache.go, api/internal/httpapi/deploys.go, api/internal/httpapi/sitezip.go, api/internal/httpapi/cache.go]
last-verified: 186989f1 2026-12-30
---
# Publishing

Editors and administrators read the live publish state and publishing history, republish the site, create the finished site as files and clear cached pages. Administrators also see and run the configured deploy hooks, clear every cached page and manage CDN purging.

## Sub-features

- `publishing-host` connects Cloudflare Pages, shows the connection and publish state, replaces the key, turns automatic publishing on after the first manual publish and disconnects.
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

### Publishing host

The verification stack must never contact Cloudflare, and the host key check does not follow `CLOUDFLARE_API_BASE_URL`, so this recipe answers only the publishing-host and deploy API routes in the browser. The rest of the admin uses the real verification API. Use a Playwright script attached to the stack Chromium (`run.json` has `cdp_url`); intercept `**/api/v1/admin/integrations/publishing**`, `**/api/v1/admin/deploys/live**`, `**/api/v1/admin/deploys?**`, `**/api/v1/admin/deploys` and, to prove the polling path, answer `**/api/v1/admin/events` with 503. Keep the returned project, token and account id made up.

- **Empty.** Answer GET `/integrations/publishing` with `connected:false`. Open `/publishing` as admin. **Connect a host** offers only Cloudflare Pages. Capture desktop and mobile screenshots.
- **Refused key.** Open **Connect Cloudflare Pages**, paste a made-up token and account id, answer POST `/integrations/publishing/test` with 422 on `key`, choose **Check key**, and check that the API's own message appears beside the key while the key stays in the dialog. Capture both sizes.
- **Choose and connect.** Answer the next key check with two projects. The project choice is a combobox named `Project`, focus moves to it, and the dialog says publishing replaces what is online there now. Choose one and **Connect**; PUT `/connection` carries the key once, the dialog closes and the card says `Saved and hidden` plus why automatic publishing is not available yet. Capture both sizes.
- **Publish.** Answer POST `/deploys` with 202, then first one running publish row and after a short delay the successful live state. Choose **Publish now** in the UI. With the event stream unanswered, the card changes to **Publishing**, says `Uploading the files`, then changes to **Live** with `Published. The new version is online.` Capture both sizes of both states.
- **Failed key.** Answer `latest_failed` with the fixed Cloudflare token-refusal reason. The host card says `Last publish failed`, explains that Cloudflare Pages refused the key and what to do next, and makes **Replace key** primary. Capture both sizes.
- **Replace.** Open **Replace key**, paste a made-up replacement, answer POST `/connection/replace-key` with 204 and check that the dialog closes. The replacement is nowhere in the document afterwards.
- **Disconnect.** Open **Disconnect** and capture the confirmation. **Keep connected** sends nothing and leaves the card connected. Confirming **Disconnect** sends DELETE `/connection` and returns the card to the empty state. Capture both sizes.
- **Restored.** Answer the status with `restored:true, enabled:false`. The card says publishing is off because the connection was restored from a backup and offers **Turn publishing on** to a manager. Capture both sizes.
- **Environment.** Answer the status with an `environment` object. The card shows the project and address, says the server's configuration decides the connection, and offers no switch, replace or disconnect. Capture both sizes.
- **Server not set up.** Answer the status with `upload_available:false, upload_unavailable_reason:"publisher_off"`. With nothing connected the card explains what to add to `PUBLISHERS` and offers no **Connect**; with a connection it says `Publishing is off`, claims no upload, and keeps **Replace key** and **Disconnect**. The page's button reads **Republish site**. Capture both sizes.
- **Not in static mode.** The same with `upload_unavailable_reason:"render_mode"`: the card links to **Render mode** in Settings. Capture both sizes.
- **Unreadable key.** Answer the status with `key:"unreadable", enabled:false`. The card says the saved key can't be read, makes **Replace key** primary and offers no **Turn publishing on**. Capture both sizes.
- **No projects.** Answer the key check with an empty `projects` list. The dialog says the account has no Pages project yet and offers **Check again**. Capture both sizes.
- **Read-only.** Repeat the connected state as editor: the state is visible, the switch is disabled, and Connect, Replace key, Disconnect and Turn publishing on are absent.

Cross-check the browser proof by scanning the document and query cache for the made-up keys after closing the dialog and after connecting; neither may appear. Do not call Cloudflare or any other external host.

### Cloudflare Pages rows

The `pages` publisher is not part of the usual verification stack, because uploads must never reach Cloudflare. To check these rows, run the API with `PUBLISHERS=static,pages`, static-mode settings and a throwaway `STATIC_OUTPUT_DIR` that already has a `current` build, then write a `pages-upload.json` state with a made-up project and no failure. **Live site** shows `Cloudflare Pages`, the project address as a link and `Last upload`. Adding the fixed `failure` text to that file shows `Last failure`; the API response never carries credentials or raw upload output. Capture desktop and mobile screenshots of both states.

## Gotchas

- The purge step leaves one more publishing-history row; deploy history is append-only. It rewarms `/about/` before ending, so it leaves no cache state another recipe depends on. `vs down && vs up` restores the baseline.
- The address purge's history row has kind `publish`, because it is a named publish batch; successful re-purge rows are the ones hidden from history.
- Wait for the history row before the front-door check: the row means the publish worker ran, while the toast only means the purge was queued.
- `Clear everything` has a one-minute cooldown and empties the whole cache, so this recipe proves the user path with one address instead.
