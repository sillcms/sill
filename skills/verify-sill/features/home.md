---
id: home
sources: [admin/src/routes/_app/index.tsx, admin/src/home.ts, admin/src/home.css, admin/src/capabilities.ts, api/internal/httpapi/home.go, api/internal/content/home.go, api/internal/httpapi/health.go, api/internal/httpapi/setup.go, api/internal/httpapi/deploys.go, api/internal/settings/setup.go, api/internal/deploy/history.go, api/internal/health/**]
last-verified: 45616146 2026-12-14
---
# Home dashboard

Every signed-in user sees a Home dashboard with the first-run checklist, the live site's publish state, work assigned to them, the content pipeline, this week's schedule, publishing metrics and site health. A card whose API is forbidden to the user is hidden.

## Sub-features

- `home-setup` shows the setup checklist until it is complete or dismissed.
- `home-live` shows the last good publish and, when newer, the failed publish's time, page reached and reason.
- `home-needs` shows overdue drafts, drafts due this week and missing alt text from `GET /api/v1/admin/me/assignments`.
- `home-pipeline` shows drafts, overdue, scheduled and published-this-week counts from `GET /api/v1/admin/entries/counts`.
- `home-week` lists scheduled new posts and scheduled changes in the browser's current week.
- `home-metrics` shows posts published in the last 7 days against the previous 7 days.
- `home-health` shows database, cache, background-job and sitemap checks, with warnings and failures marked.
- `home-permissions` hides a card whose route returns 403 instead of showing an error.
- `home-language` keeps admin text in English while entry titles use their own direction; the dashboard works in dark mode and at 390 px.

## How to get to it (user POV)

- Sidebar `Home` under `Content`, `/` after signing in, or the `Home` breadcrumb's root page.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The baseline has one draft and three published entries, but no assignments or scheduled posts.

- **Open.** `vs drive open / --as admin`. The page has `Welcome, Verify admin` and the cards `Finish setting up your site`, `Live site`, `Needs you`, `Content pipeline`, `This week`, `Metrics` and `Site health`.
- **Pipeline.** `vs drive api GET "/api/v1/admin/entries/counts?lang=en"` returns the same `drafts`, `overdue`, `scheduled` and `published_this_week` numbers as the `Content pipeline` card.
- **Assignments.** `vs drive api GET /api/v1/admin/me/assignments` returns the same overdue, due-this-week and missing-alt-text counts as `Needs you`; the baseline says `Nothing is waiting on you.`
- **Forbidden card.** `vs drive open / --as editor` shows the other cards but no `Live site` heading and no error for it.
- **Mobile and dark.** `vs drive shot --path home/mobile.png --mobile` and `vs drive shot --path home/dark.png --dark`; open both images. The mobile image is 390 px wide and has no horizontal scrolling.
- **Proof.** `vs drive snapshot --path home/open.aria` after Open, plus the two API outputs with `--out home/<name>.json`.

## Gotchas

- `This week` uses the browser's time zone; the API compares instants, not dates in the site's zone.
- `GET /api/v1/admin/me/assignments` does not include review rounds yet, so a review assigned to the user is not part of its numbers.
- `GET /api/v1/admin/deploys/live` does not record who started a run or what changed yet; the card shows only the fields the route returns.
- The verification stack uses the in-memory page cache, so a Redis failure cannot be induced there. A discarded River job is a controlled way to make one real health check fail.
