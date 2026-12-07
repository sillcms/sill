# hygiene: follow-ups from the page cache work (no migration)

Four small, independent fixes. Do them in this order and commit after each.

1. `PAGE_CACHE_TTL` env (Go duration, default `60s`, minimum `1s`) replaces the fixed 60 s freshness in
   `api/internal/sitecache`; `s-maxage` in the `Cache-Control` header follows it. Config test included.
2. The front door asks the database for a redirect on every request. Cache the whole redirect table in memory inside
   the site app: load at start, reload when a purge with the tag `site` or `redirects` arrives through the existing
   LISTEN/NOTIFY listener, and reload at least every 60 s as a safety net. Redirect writes must emit a `redirects` tag
   (check `redirects.Store.write` and the entry move path). With `PAGE_CACHE=off` keep the per-request lookup.
   Test: a new redirect takes effect after the purge notification without a restart.
3. `not_found_log` can grow without limit. Do not record paths longer than 200 characters or that look like scanner
   probes (file extensions such as `.php`, `.env`, `.asp`, `.aspx`, `.cgi`, `.sql`, `.bak`, `.git`, and paths under
   `/wp-admin`, `/wp-content`, `/wp-includes`, `/.`), and cap the table at 5,000 rows by deleting the rows with the
   fewest hits and oldest `last_seen` when the cap is passed (in the same statement or a cheap follow-up, not on every
   request: once per 100 inserts is fine). Tests for the filter and the cap.
4. Docs and polish: README section on `SITE_THEME`, `PAGE_CACHE_TTL`; fix the footer indentation in
   `web/src/layouts/Base.astro` (formatting only, no visual change).
