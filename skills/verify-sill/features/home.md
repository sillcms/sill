---
id: home
sources: [admin/src/routes/_app/index.tsx, admin/src/home*.ts*, admin/src/home.css, admin/src/capabilities.ts, api/internal/httpapi/home.go, api/internal/content/home.go, api/internal/content/list_page.go, api/internal/content/content.go, api/internal/content/publishing.go, api/internal/httpapi/health.go, api/internal/httpapi/cache.go, api/internal/sitecache/hitcounter.go, api/internal/httpapi/setup.go, api/internal/httpapi/deploys.go, api/internal/settings/setup.go, api/internal/deploy/history.go, api/internal/health/**]
last-verified: 45616146 2026-12-14
---
# Home dashboard

Every signed-in user sees a Home dashboard with the first-run checklist, work assigned to them, the content pipeline, the next 7 days' schedule, publishing metrics and site health. Editors and administrators also see the live site's publish state. A card whose API is forbidden to the user is hidden.

## Sub-features

- `home-setup` shows the setup checklist until it is complete or dismissed.
- `home-no-homepage` shows a settings manager the no-homepage notice with a `Choose a homepage` link when the default language has none.
- `home-live` shows the last good publish and, when newer, the failed publish's time, page reached and reason.
- `home-needs` shows overdue drafts, drafts due this week, reviews waiting on the user and missing alt text from `GET /api/v1/admin/me/assignments`.
- `home-pipeline` shows drafts, overdue, scheduled, in-review, changes-requested and published-this-week counts, plus drafts per agent, from `GET /api/v1/admin/entries/counts`.
- `home-week` (the `Next 7 days` card) lists scheduled new posts and scheduled changes from now to seven days ahead, from `GET /api/v1/admin/entries`.
- `home-metrics` shows posts published and the page cache hit rate in the last 7 days against the previous 7 days.
- `home-health` shows database, cache, background-job and sitemap checks, with warnings and failures marked.
- `home-permissions` hides a card whose route returns 403 instead of showing an error. An author's client does not request `Live site` at all, so the 403 is proved at the API.
- `home-language` keeps admin text in English while entry titles use their own direction; the dashboard works in dark mode and at a 390 px viewport.

## How to get to it (user POV)

- Sidebar `Home` under `Content`, `/` after signing in.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The baseline has one draft and three published entries, but no assignments or scheduled posts.

- **Open.** `vs drive open / --as admin`. The page has `Welcome, Verify admin` and the cards `Finish setting up your site`, `Live site`, `Needs you`, `Content pipeline`, `Next 7 days`, `Metrics` and `Site health`.
- **Pipeline.** `vs drive api GET "/api/v1/admin/entries/counts?lang=en"` returns the same `drafts`, `overdue`, `scheduled`, `in_review`, `changes_requested` and `published_this_week` numbers as the `Content pipeline` card. On the baseline they are drafts 1, overdue 0, scheduled 0, in review 0, changes requested 0 and published this week 3.
- **Assignments.** `vs drive api GET /api/v1/admin/me/assignments` returns the same overdue, due-this-week, reviews-waiting and missing-alt-text counts as `Needs you`; the baseline says `Nothing is waiting on you.`
- **Mobile and dark.** `vs drive shot --path home/mobile.png --mobile` and `vs drive shot --path home/dark.png --dark`; open both images. The mobile image is 780 px wide (a 390 px viewport at device scale factor 2); a wider image means the page scrolls sideways.
- **Cards (as admin, before switching to the editor).** Each card is checked by its heading and text: `Live site` says `No publish has run yet.`, `Next 7 days` says `Nothing is scheduled in the next 7 days.`, `Metrics` shows `1` with `0 in the previous 7 days` (the seed publishes one English post, which counts; pages do not) and, under `Page cache hit rate`, a percentage, and `Site health` lists its checks. The setup checklist shows only while setup is incomplete and not dismissed.
- **Hit rate.** `vs drive http GET /about/` twice, wait 70 seconds, then `vs drive api GET "/api/v1/admin/cache/stats?days=7"`: `current.hits` is at least 1, and `Page cache hit rate` on a reloaded Home shows `current.hit_rate` as a whole percentage.
- **Editor live card.** `vs drive api GET /api/v1/admin/deploys/live --as editor` returns 200. `vs drive open / --as editor` then shows the `Live site` heading with the other cards.
- **Forbidden card.** `vs drive api GET /api/v1/admin/deploys/live --as author` returns 403. `vs drive open / --as author` then shows the other cards but no `Live site` heading and no error for it.
- **Hebrew titles.** The baseline has no Hebrew assignment, so the `dir="auto" lang="he"` title is not driven here; `admin/src/home-page.test.tsx` ("an administrator sees the live site card and Hebrew entry titles keep their direction") covers it.
- **No-homepage notice.** The baseline has a published page `home`, so the notice is not driven here; `admin/src/home-page.test.tsx` covers its administrator and editor cases.
- **Proof.** `vs drive snapshot --path home/open.aria.yml` right after the first Open (before the editor open), plus the two API outputs with `--out home/<name>.json`.

## Gotchas

- `Next 7 days` runs from the moment of the request to seven days ahead, so it does not depend on a time zone. The calendar week in the site's zone is only in the pipeline's `Published this week`, which the server computes.
- `Next 7 days` reads `GET /api/v1/admin/entries` with `sort=scheduled_at`, which orders by when each entry next goes live (`list_page.go`). Its filter reads `entries` and also `entry_drafts`, where a live post's scheduled change keeps its time, and `scheduled_kind` is set in `content.go`. The `Metrics` card reads `GET /api/v1/admin/metrics/summary` from `api/internal/content/publishing.go`. Both are in `sources`.
- `GET /api/v1/admin/deploys/live` opens to editors; authors get 403. The card shows only the fields the route returns.
- The verification stack uses the in-memory page cache, so a Redis failure cannot be induced there. There is no recipe yet for making a health check fail, so `Site health` is checked in its all-ok state only.
