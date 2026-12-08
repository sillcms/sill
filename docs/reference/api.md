# API reference

The admin and public JSON API listens on `LISTEN_ADDR` (default `:8795`). Public routes take the read-only `PUBLIC_TOKEN`; admin routes take a user token created with `cms user create` or `POST /api/v1/admin/tokens`, sent as `Authorization: Bearer cms_...`.

## Versioning

The API version is the `/api/v1` path segment. Additive changes — new fields, endpoints and optional parameters — happen within v1. Removing or renaming a field, changing a field's type or meaning, or tightening validation needs `/api/v2`. A v2 release is announced in the release notes, and v1 remains available for at least six months after v2 ships. Deprecated fields are marked in this reference.

The `error` member of an error response is deprecated. It remains for one release with the same text as `detail` so existing clients keep working; read `detail` instead.

See [docs/api/versioning.md](../api/versioning.md) for the versioning policy, idempotent retries and rate-limit headers.

## OpenAPI

`GET /api/v1/openapi.json` serves the OpenAPI 3.1 description of this listener: the admin API and the `/api/v1/public` build API, with both bearer schemes, problem responses and paging limits. It needs no token. The anonymous content API on the front door has its own description at `/api/public/v1/openapi.json` (see [public-api.md](public-api.md)); the two are separate files because they live on different listeners with different auth, and only the public one is reachable from the site.

The sources are `api/openapi/admin.json` and `api/openapi/public.json`. A Go test fails when a registered route is missing from them or they describe a route that does not exist. `scripts/gen-api-types.sh` generates TypeScript types into `web/src/lib/api/`, used by the fetch wrapper in `web/src/lib/api/client.ts`; `scripts/check.sh` fails when the generated files are stale.

## Errors and request IDs

Error responses are RFC 9457 problem details with the `application/problem+json` content type:

```json
{
  "type": "about:blank",
  "title": "Unprocessable Entity",
  "status": 422,
  "detail": "title is required (at most 500 characters)",
  "error": "title is required (at most 500 characters)",
  "instance": "/api/v1/admin/entries",
  "code": "validation",
  "request_id": "9f1c2f66-b89f-44b0-a7f7-c8f142f7e2e8",
  "errors": [
    {"field": "title", "message": "title is required (at most 500 characters)"}
  ]
}
```

| Member | Meaning |
| --- | --- |
| `type` | `about:blank`; the CMS does not publish problem-type pages |
| `title` | The HTTP status text |
| `status` | The HTTP status code |
| `detail` | The safe error message; internal errors use `internal error` |
| `error` | Deprecated duplicate of `detail` |
| `instance` | The request path |
| `code` | One of `validation`, `not_found`, `forbidden`, `conflict`, `unauthorized`, `too_large`, `rate_limited`, `bad_request` (any other client error, such as 405), `internal` |
| `request_id` | The response's request id |
| `errors` | For a validation error that names a field, one object with `field` and `message` |

Every API response carries `X-Request-Id`. The server reuses the request's header value when it is an RFC 9110 token of at most 64 characters and otherwise generates a UUID. Problem responses carry the same value in `request_id`, and the log line for a 500 response includes it.

## Users, roles and tokens

Roles follow WordPress' capability model:

- **contributor**: create and edit own drafts; cannot publish
- **author**: publish and edit own entries
- **editor**: edit and publish any entry
- **administrator**: everything, plus users, tokens, deploys and webhooks

Authors and contributors only see and change entries whose `author_id` is their user. Editors and
administrators can work across authors. Every user can list, create and revoke their own API tokens;
only administrators can manage users, trigger deploys and register webhooks. API tokens are 32 random bytes, hex-encoded
with a `cms_` prefix. They are shown once, and only their SHA-256 hash is stored. Token lists include
`last_used_at` (`null` until first use), updated at most once a minute. When `TOKEN_MAX_LIFETIME` is
set, a new token's `expires_at` is capped to it and older tokens are refused.

## API

| Route | Token | What |
|---|---|---|
| `GET /api/v1/openapi.json` | none | OpenAPI 3.1 description of this API |
| `GET /api/v1/public/languages` | public | Active languages |
| `GET /api/v1/public/entries?lang=&type=` | public | Published entries |
| `GET /api/v1/public/entries/:type/:lang/:slug` | public | One published entry + its translations |
| `GET /api/v1/public/redirects` | public | Managed redirect rules |
| `POST /api/v1/public/not-found` | public | Record one not-found hit as `{"path":"/..."}` |
| `GET/POST /api/v1/admin/entries` | user | List visible entries (optional filters `type`, `lang`, `status`, `q` on title or slug, `translation_group`), create (always starts as draft, author is the caller) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | user | Read, update, delete within ownership and role rules |
| `PUT /api/v1/admin/entries/:id` | user | Requires `If-Match: "<version>"` from the loaded entry (428 without it, 400 when it is not one strong quoted version, 409 `stale_version` with `current_version` when it is old); returns the new version in `ETag`. `?autosave=1` saves without writing a revision. A changed `translation_group`, or a changed `publish_at` on a published entry, is refused with 422 rather than dropped |
| `POST /api/v1/admin/entries/:id/draft/publish` | user | On a published entry, PUT and revision restore save to a working draft the public site never reads; this makes the draft live (`If-Match` required, publish rights, queues a deploy). Unpublishing folds the draft into the entry |
| `DELETE /api/v1/admin/entries/:id/draft` | user | Discard the working draft (`If-Match` required, edit rights) |
| `POST /api/v1/admin/entries/:id/status` | user | Publish or schedule with `{"status":"scheduled","publish_at":"<RFC3339>"}` when the role may publish it |
| `GET /api/v1/admin/entries/:id/translations` | user | Every active site language in the entry's translation group (`not_started` when no entry exists). `entry_exists` says whether the language has an entry; entries the caller cannot access omit `entry_id`, `translation_status` and `source_changed`. The flag is set when the default-language entry's title, body or SEO changes. Entry create/update accepts `translation_status` as `in_progress`, `needs_review` or `done`; only explicitly setting `done` clears `source_changed` |
| `GET /api/v1/admin/entries/:id/revisions` | user | List visible entry revisions (metadata only) |
| `GET /api/v1/admin/entries/:id/revisions/:rev` | user | Read a visible entry revision |
| `POST /api/v1/admin/entries/:id/revisions/:rev/restore` | user | Restore a revision when allowed to edit the entry |
| `GET/POST /api/v1/admin/deploys` | administrator | Publish history, publish now |
| `GET/POST /api/v1/admin/webhooks` | administrator | List outgoing webhook endpoints with their last delivery status, register one with `{"url","events","secret"}` ([webhooks guide](../guides/webhooks.md)) |
| `DELETE /api/v1/admin/webhooks/:id` | administrator | Remove an endpoint; its queued deliveries are dropped |
| `GET/POST /api/v1/admin/users` | administrator | List, create users |
| `PUT /api/v1/admin/users/:id/role` | administrator | Change role |
| `DELETE /api/v1/admin/users/:id` | administrator | Delete a user |
| `GET/DELETE /api/v1/admin/users/:id/tokens` | administrator | List a user's tokens, revoke all of them (404 for an unknown user) |
| `GET/POST /api/v1/admin/tokens` | user | List own tokens, create one (plaintext token returned once) |
| `DELETE /api/v1/admin/tokens/:id` | user | Revoke own token |
| `GET/POST /api/v1/admin/redirects` | editor | List, create redirects; a source ending in `/*` is a pattern and its target may use `:splat` |
| `PUT/DELETE /api/v1/admin/redirects/:id` | editor | Update, delete a redirect |
| `GET /api/v1/admin/redirects/suggestions` | editor | Most-hit not-found paths with up to 3 published-entry target suggestions (`limit` default 50, max 100) |
| `GET /api/v1/public/terms?taxonomy=&lang=` | public | Categories or tags with counts of published entries (`limit` default 50, max 100; `offset`) |
| `GET /api/v1/public/terms/:taxonomy/:lang/:slug/entries` | public | Published entries in one category or tag, newest first (`limit`, `offset`) |
| `GET/POST /api/v1/admin/terms` | editor | List or create categories and tags |
| `GET/PUT/DELETE /api/v1/admin/terms/:id` | editor | Read, update or delete a term; language and taxonomy cannot change while entries or child terms use it |
| `GET/PUT /api/v1/admin/entries/:id/terms` | user | Read or replace an entry's terms (same permission as editing the entry; at most 100, same language) |
| `GET /api/v1/public/menus/:location/:lang` | public | Navigation menu tree with resolved `href`s; unknown menus are empty |
| `GET /api/v1/admin/menus`, `GET /api/v1/admin/menus/:id` | editor | List or read navigation menus |
| `PUT /api/v1/admin/menus/:location/:lang` | editor | Create or replace a whole nested menu (maximum 3 levels, 200 items) |
| `DELETE /api/v1/admin/menus/:id` | editor | Delete a navigation menu |
| `GET /api/v1/public/settings` | public | Verification tags and, per language, site name, tagline and the published home entry (`{type, slug}`) |
| `GET /api/v1/admin/settings` | administrator | Read site settings, including the read-only `default_language` |
| `PUT /api/v1/admin/settings` | administrator | Replace site settings: `google_site_verification`, `bing_site_verification`, `timezone` (IANA name, default `UTC`), `seo_templates`, and `languages.<code>.{site_name, tagline, home_entry_id}`. Unknown keys are rejected; the home entry must be in that language |
| `GET /api/v1/admin/not-found` | editor | Top 100 not-found paths by hits |
| `POST/GET /api/v1/admin/media` | author | Multipart upload and list media |
| `POST /api/v1/admin/media/uploads` | author | Create a pending row and a 15-minute signed direct upload from `{"filename","content_type","size"}` (`501` with local storage) |
| `POST /api/v1/admin/media/uploads/:id/complete` | author | Verify the uploaded object and make the media row live |
| `PATCH/DELETE /api/v1/admin/media/:id` | author | Change default-language alt text/caption or delete owned media (editors may manage any) |
| `GET/PUT /api/v1/admin/media/:id/translations/:lang` | author | Read or replace alt text and caption for one language; reads fall back to default-language values and mark them with `alt_fallback`/`caption_fallback` |
| `GET /media/<key>` | none | Public immutable media bytes on the site listener, or a 301 redirect when `MEDIA_PUBLIC_URL` is configured |

Alt text is limited to 1,000 runes and captions to 2,000 runes; NUL bytes and invalid UTF-8 are validation errors. Uploads accept JPEG, PNG, GIF, WebP, AVIF and PDF files. JPEG, PNG, GIF and WebP images whose header is unreadable, whose width or height exceeds 12,000 pixels, or whose area exceeds 40 megapixels are rejected with a 422 validation error. JPEG, PNG and WebP uploads are stored without EXIF, XMP, IPTC or text metadata and without re-encoding; a JPEG orientation tag is preserved so rotated photos stay upright, PNG color profiles are kept, and GIF bytes are unchanged.

Bodies are Portable Text arrays; entry `seo` holds title, description, canonical, robots, og_image.

Terms carry a smaller `seo` object with `title` and `description`. Those per-term values override the matching taxonomy template in site settings (`seo_templates.category` or `seo_templates.tag`), which overrides the site-wide `seo_templates.title` and `seo_templates.description`. Templates are plain text. The only variables are `%title%` (the term name), `%description%` (the term description) and `%site%` (the site name for the archive language). Any other lowercase `%name%` token is a validation error; percent text without that shape is left unchanged. Empty values fall through to the next level, then to the term name or description. The output is HTML-escaped by the renderer.
An image block has this shape:

```text
{"_type":"image","_key"?:string,"src":string,"alt":string,"caption"?:string,"width":int,"height":int}
```

`src` is a site path starting with `/media/`, as returned by a media upload. Public entry responses replace
`alt` and `caption` with the media library text for the entry language, falling back to the default language.
`alt` may be empty only for a decorative image. `width` and `height` are positive pixel sizes.

Translations share a `translation_group`. A caller can attach a new entry to an existing group only
when their role would also let them edit the entry already in that group.
