---
id: redirects
sources: [admin/src/routes/_app/redirects.tsx, admin/src/redirects.ts, api/internal/redirects/**, api/internal/httpapi/redirects.go, api/internal/sitecache/frontdoor.go, api/internal/sitecache/notfound*.go]
last-verified: 374fa0e3 2026-12-11
---
# Redirects and the 404 log

Editors send old addresses to new ones, and see which missing pages visitors hit so they can redirect or ignore them.

## Sub-features

- `redirects-create` adds a redirect with `From`, `To` and `Status` (`New redirect`).
- `redirects-validate` refuses a `To` that is not a site path or an absolute http(s) URL, such as `//evil.example`.
- `redirects-serve` makes the front door answer with the status and `Location`.
- `redirects-404-log` lists missing paths with `Hits`, `Last seen` and `New` or `Seen`.
- `redirects-mark-seen` marks every new 404 as seen after a confirmation.

## How to get to it (user POV)

- Sidebar `Redirects`, or `/redirects`; the `404 log` tab is `/redirects?tab=not-found`. Each tab shows a count.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline redirect `/old-about` to `/about/` (301).

- **Served.** `vs drive http HEAD /old-about` returns 301 with `"location":"/about/"`.
- **Open.** `vs drive open /redirects --as editor`. Heading `Redirects`, row `/old-about Exact /about/ 301 …`.
- **Refuse an open redirect.** `vs drive click --role button --name "New redirect"`, `vs drive fill --role textbox --name From --value /spring-sale`, `vs drive fill --role textbox --name To --value //evil.example`, `vs drive click --role button --name Save`. The dialog stays open and `To` shows `target must be a site path or an absolute http(s) URL`.
- **Create.** In the same dialog, `vs drive fill --role textbox --name To --value /about/`, `vs drive click --role button --name Save`, then `vs drive expect --role row --name "/spring-sale Exact /about/ 301 0 Actions for /spring-sale"`. Wait a second, then `vs drive http HEAD /spring-sale` returns 301 to `/about/`. Cross-check: `vs drive api GET "/api/v1/admin/redirects?q=evil"` returns no rows.
- **404 log.** `vs drive http GET /no-such-page` returns 404. `vs drive click --role tab --name "404 log 1"`. The count includes every new path, so it reads `404 log 2` when the Create step's `HEAD /spring-sale` came too early and was logged (see Gotchas); use the count shown in `vs drive snapshot`. Row `/no-such-page New 1 …` is listed.
- **Mark all as seen.** `vs drive click --role button --name "Mark all as seen"` opens `Mark every 404 as seen?`; the same command again confirms. The tab is now `404 log` with no count and the row says `Seen`.
- **Proof.** `vs drive shot --path redirects/table.png` after Create, `vs drive shot --path redirects/404-log.png` after Mark all as seen, and the `http` outputs (`--out redirects/<step>.json`).

`/spring-sale` and the seen 404 stay until `vs down`.

## Gotchas

- A saved redirect reaches the front door about a second later. A request in between gets a 404, and that 404 is logged.
- The 404 log records a path at most once per window, so two quick requests show `Hits` 1.
- Merging a term adds redirects (see terms.md), so the `Redirects` tab count can be higher than the seed's one.
- Cross-check through the front door (`vs drive http`), never the Astro port: redirects live in the front door.
