# API reference

The admin and public JSON API listens on `LISTEN_ADDR` (default `:8795`). Public routes take the read-only `PUBLIC_TOKEN`; admin routes take a user token created with `cms user create` or `POST /api/v1/admin/tokens`, sent as `Authorization: Bearer cms_...`.

## Users, roles and tokens

Roles follow WordPress' capability model:

- **contributor**: create and edit own drafts; cannot publish
- **author**: publish and edit own entries
- **editor**: edit and publish any entry
- **administrator**: everything, plus users, tokens and deploys

Authors and contributors only see and change entries whose `author_id` is their user. Editors and
administrators can work across authors. Every user can list, create and revoke their own API tokens;
only administrators can manage users and trigger deploys. API tokens are 32 random bytes, hex-encoded
with a `cms_` prefix. They are shown once, and only their SHA-256 hash is stored.

## API

| Route | Token | What |
|---|---|---|
| `GET /api/v1/public/languages` | public | Active languages |
| `GET /api/v1/public/entries?lang=&type=` | public | Published entries |
| `GET /api/v1/public/entries/:type/:lang/:slug` | public | One published entry + its translations |
| `GET /api/v1/public/redirects` | public | Managed redirect rules |
| `POST /api/v1/public/not-found` | public | Record one not-found hit as `{"path":"/..."}` |
| `GET/POST /api/v1/admin/entries` | user | List visible entries, create (always starts as draft, author is the caller) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | user | Read, update, delete within ownership and role rules |
| `POST /api/v1/admin/entries/:id/status` | user | Publish or schedule with `{"status":"scheduled","publish_at":"<RFC3339>"}` when the role may publish it |
| `GET /api/v1/admin/entries/:id/revisions` | user | List visible entry revisions (metadata only) |
| `GET /api/v1/admin/entries/:id/revisions/:rev` | user | Read a visible entry revision |
| `POST /api/v1/admin/entries/:id/revisions/:rev/restore` | user | Restore a revision when allowed to edit the entry |
| `GET/POST /api/v1/admin/deploys` | administrator | Publish history, publish now |
| `GET/POST /api/v1/admin/users` | administrator | List, create users |
| `PUT /api/v1/admin/users/:id/role` | administrator | Change role |
| `DELETE /api/v1/admin/users/:id` | administrator | Delete a user |
| `GET/POST /api/v1/admin/tokens` | user | List own tokens, create one (plaintext token returned once) |
| `DELETE /api/v1/admin/tokens/:id` | user | Revoke own token |
| `GET/POST /api/v1/admin/redirects` | editor | List, create redirects |
| `PUT/DELETE /api/v1/admin/redirects/:id` | editor | Update, delete a redirect |
| `GET /api/v1/public/terms?taxonomy=&lang=` | public | Categories or tags with counts of published entries (`limit` default 50, max 100; `offset`) |
| `GET /api/v1/public/terms/:taxonomy/:lang/:slug/entries` | public | Published entries in one category or tag, newest first (`limit`, `offset`) |
| `GET/POST /api/v1/admin/terms` | editor | List or create categories and tags |
| `GET/PUT/DELETE /api/v1/admin/terms/:id` | editor | Read, update or delete a term; language and taxonomy cannot change while entries or child terms use it |
| `GET/PUT /api/v1/admin/entries/:id/terms` | user | Read or replace an entry's terms (same permission as editing the entry; at most 100, same language) |
| `GET /api/v1/public/menus/:location/:lang` | public | Navigation menu tree with resolved `href`s; unknown menus are empty |
| `GET /api/v1/admin/menus`, `GET /api/v1/admin/menus/:id` | editor | List or read navigation menus |
| `PUT /api/v1/admin/menus/:location/:lang` | editor | Create or replace a whole nested menu (maximum 3 levels, 200 items) |
| `DELETE /api/v1/admin/menus/:id` | editor | Delete a navigation menu |
| `GET /api/v1/admin/not-found` | editor | Top 100 not-found paths by hits |
| `POST/GET /api/v1/admin/media` | author | Upload and list media |
| `PATCH/DELETE /api/v1/admin/media/:id` | author | Change alt text or delete owned media (editors may manage any) |
| `GET /media/<key>` | none | Public immutable media bytes on the site listener |

Bodies are Portable Text arrays; `seo` holds title, description, canonical, robots, og_image.
An image block has this shape:

```text
{"_type":"image","_key"?:string,"src":string,"alt":string,"width":int,"height":int}
```

`src` is a site path starting with `/media/`, as returned by a media upload. `alt` may be empty only
for a decorative image. `width` and `height` are positive pixel sizes.

Translations share a `translation_group`. A caller can attach a new entry to an existing group only
when their role would also let them edit the entry already in that group.
