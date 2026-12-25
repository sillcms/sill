---
id: cache-settings
sources: [admin/src/routes/_app/settings/cache.tsx, admin/src/routes/_app/settings/index.tsx, admin/src/settings.ts, api/internal/cachelifetime/**]
last-verified: 7e8c8d1f 2026-12-25
---
# Cache lifetimes

Administrators set how long a stored copy of each kind of page is served before it is rendered again.

## Sub-features

- `cache-lifetime-save` saves one lifetime in seconds; an empty field means the default.
- `cache-lifetime-refused` keeps the settings from other roles.

## How to get to it (user POV)

- Sidebar `Settings`, then `Cache`, or `/settings/cache`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Every field is empty.

- **Open.** `vs drive open /settings/cache --as admin`. Heading `Cache`; `Save changes` is disabled.
- **Save.** `vs drive fill --role textbox --name "Home pages" --value 7200`, `vs drive click --role button --name "Save changes"`, `vs drive expect --text "Settings saved."`. Cross-check: `vs drive api GET /api/v1/admin/settings` has `"cache_lifetime_seconds":{"home":7200}`.
- **Refused.** `vs drive open /settings/cache --as editor`, `vs drive expect --text "Only administrators can manage settings."`.
- **Proof.** `vs drive shot --path cache-settings/saved.png` after the save.

The lifetime stays until `vs down`.

## Gotchas

- The front door's `Cache-Control` does not show the new lifetime to a CDN that is not purged by tag, so check the save through the API.
