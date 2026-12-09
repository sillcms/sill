# Upgrade notes

## Removed `/api/v1/public` and `PUBLIC_TOKEN`

This change affects self-hosted deployments that call the former tokened build API from a custom theme, static exporter or script. Deployments that use only the bundled Astro renderer need no migration.

`/api/v1/public` was private deployment machinery, not the public content API. Owner decision D31 removes it without the six-month version overlap in [versioning.md](versioning.md). Send new content reads to the anonymous public API documented in [../reference/public-api.md](../reference/public-api.md), with no `Authorization` header.

| Removed route | Replacement |
| --- | --- |
| `GET /api/v1/public/languages` | `GET /api/public/v1/languages` |
| `GET /api/v1/public/entries` | `GET /api/public/v1/entries` |
| `GET /api/v1/public/entries/:type/:lang/:slug` | `GET /api/public/v1/entries/:type/:lang/:slug` |
| `GET /api/v1/public/terms` | `GET /api/public/v1/terms` |
| `GET /api/v1/public/terms/:taxonomy/:lang/:slug` | `GET /api/public/v1/terms/:taxonomy/:lang/:slug` |
| `GET /api/v1/public/terms/:taxonomy/:lang/:slug/entries` | `GET /api/public/v1/terms/:taxonomy/:lang/:slug/entries` |
| `GET /api/v1/public/menus/:location/:lang` | `GET /api/public/v1/menus/:location/:lang` |
| `GET /api/v1/public/settings` | `GET /api/public/v1/settings` |
| `GET /api/v1/public/redirects` | No public replacement |
| `POST /api/v1/public/not-found` | The front door records not-found paths it serves itself. A static export on another host uses `POST /api/public/v1/not-found` on the front door, which records a path only when the front door would also answer it with 404; see [the beacon](../reference/public-api.md#not-found-beacon) |

Entry and term lists are keyset-paged: pass the response's opaque `next_cursor` as `cursor` instead of using `offset`. `lang` is required on entry and term lists. Entry URLs are absolute, and entry objects carry their published translations and term summaries; read [../reference/public-api.md](../reference/public-api.md) for the exact response shape.

The redirect table is not public. The bundled static build still reads it from `/api/public/v1/redirects` on the private API listener, but the front door returns 404 for that path and the route is outside the public API contract.

Delete `PUBLIC_TOKEN` from the API environment and `CMS_PUBLIC_TOKEN` from renderer or build environments. Nothing in the bundled CMS reads either variable.
