# API reference

The admin JSON API listens on `LISTEN_ADDR` (default `:8795`). Admin routes take a user token created with `sill user create` or `POST /api/v1/admin/tokens`, sent as `Authorization: Bearer cms_...`. The renderer and other content consumers use the anonymous public content API documented in [public-api.md](public-api.md).

## Versioning

The API version is the `/api/v1` path segment. Additive changes — new fields, endpoints and optional parameters — happen within v1. Removing or renaming a field, changing a field's type or meaning, or tightening validation needs `/api/v2`. A v2 release is announced in the release notes, and v1 remains available for at least six months after v2 ships. Deprecated fields are marked in this reference.

The `error` member of an error response is deprecated. It remains for one release with the same text as `detail` so existing clients keep working; read `detail` instead.

See [docs/api/versioning.md](../api/versioning.md) for the versioning policy, idempotent retries and rate-limit headers.

## OpenAPI

`GET /api/v1/openapi.json` serves the OpenAPI 3.1 description of this admin listener. It needs no token. The content API has its own description at `/api/public/v1/openapi.json` (see [public-api.md](public-api.md)); the two are separate files because they have different routes and authentication.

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
- **editor**: edit and publish any entry, republish the site and clear single cached pages
- **administrator**: everything, plus users, tokens, deploys and webhooks

Authors and contributors only see and change entries whose `author_id` is their user. Editors and
administrators can work across authors. Every user can list, create and revoke their own API tokens;
only administrators can manage users and register webhooks, and only editors and administrators can trigger deploys. API tokens are 32 random bytes, hex-encoded
with a `cms_` prefix. They are shown once, and only their SHA-256 hash is stored. Token lists include
`last_used_at` (`null` until first use), updated at most once a minute. When `TOKEN_MAX_LIFETIME` is
set, a new token's `expires_at` is capped to it and older tokens are refused. Lists also show
`token_prefix` and `token_last4` (empty for tokens made before they were recorded), so a token can be
recognised without its secret, and `expires_soon`, true while the token expires within seven days.

A new token can be narrowed two ways. `access: "read"` allows only `GET` and `HEAD` requests (and
read-only MCP tools); the default is `read_write`. `scopes` lists the capabilities the token may use,
each one the owner's role has; like OAuth scopes, they are intersected with the owner's current role
on every request, so a token never holds more than its owner, even after a demotion. A scoped token
is refused on the routes no scope covers, like an OAuth token, and cannot create or replace tokens.
Tokens without `scopes` keep the owner's full role.

## Agent sign-in with OAuth

Agents use the OAuth 2.1 authorization-code flow with Proof Key for Code Exchange (PKCE). The OAuth
client must already exist in `oauth_clients`, and its exact callback URL must be present in that
client's `redirect_uris` list. The CMS does not accept a client secret; agents are public clients.

1. Discover the protected resource at `GET /.well-known/oauth-protected-resource` and the
   authorization server at `GET /.well-known/oauth-authorization-server`. Use the returned endpoint
   URLs and choose only values advertised in `scopes_supported`.
2. Generate a PKCE verifier of 43–128 characters, its `S256` challenge, and an unpredictable `state`.
3. Sign in to the CMS, then open `/oauth/authorize` with `response_type=code`, `client_id`, the
   registered `redirect_uri`, a space-delimited `scope`, `state`, `code_challenge`, and
   `code_challenge_method=S256`. The user reviews the scopes and approves or denies access.
4. Verify that the callback's `state` matches the value sent in step 3. An approval returns `code`;
   a denial returns `error=access_denied`.
5. Exchange the code at `POST /oauth/token` as `application/x-www-form-urlencoded` with
   `grant_type=authorization_code`, `code`, `client_id`, `redirect_uri`, and `code_verifier`.
6. Send the returned access token as `Authorization: Bearer <access_token>`. Access tokens last 15
   minutes. To continue after expiry, post `grant_type=refresh_token`, `refresh_token`, and
   `client_id` to `/oauth/token`; refresh tokens last 30 days and rotate on every successful use.

An OAuth token grants only the intersection of the requested scopes and the signed-in user's role.
Requesting a known scope that the user lacks fails the authorization request; a token can never add
a capability to the user's role. OAuth tokens get `403` on the own-account session routes
(`/api/v1/admin/sessions`, `/api/v1/admin/sessions/:id`, `/api/v1/admin/login-history` and sign-out
with `DELETE /api/v1/admin/session`), which no scope covers, and on the profile routes under
`/api/v1/admin/session/` and `PATCH /api/v1/admin/session`. Reusing an authorization code or a
rotated refresh token fails with `invalid_grant` and revokes every access and refresh token issued
from that code. A failure on the server's side returns `500` with `server_error`; retry the request
later.

The supported scopes are the capability names used by the admin API:

| Area | Scopes |
| --- | --- |
| Entries | `entries:read`, `entries:create`, `entries:edit_own`, `entries:publish_own`, `entries:delete_own`, `entries:edit_any`, `entries:publish_any`, `entries:delete_any` |
| Media | `media:upload`, `media:manage_any` |
| Taxonomy and navigation | `terms:manage`, `menus:manage`, `redirects:manage` |
| Account administration | `users:manage`, `tokens:manage_own`, `tokens:manage_any`, `preferences:manage_own` |
| Site administration | `settings:manage`, `deploys:manage`, `deploys:run`, `cache:purge_paths`, `webhooks:manage`, `integrations:read`, `exports:manage`, `imports:manage`, `backups:manage` |

## Two-step verification

The code step allows ten failed attempts per user in 15 minutes, across sessions and API replicas. Anyone who knows a user's password can complete the password step and use those attempts with wrong codes, blocking that user's code step for 15 minutes after the last failure. That denial-of-service edge is the trade-off of a per-user guess limit: without it, distributed clients could keep guessing codes against the account.

## API

| Route | Token | What |
|---|---|---|
| `GET /.well-known/oauth-protected-resource` | none | RFC 9728 protected resource metadata for the admin API |
| `GET /.well-known/oauth-authorization-server` | none | RFC 8414 authorization server metadata |
| `GET/POST /oauth/authorize` | session | Start and approve or deny an OAuth authorization-code request |
| `POST /oauth/token` | none | Exchange an authorization code or rotate a refresh token |
| `GET /api/v1/openapi.json` | none | OpenAPI 3.1 description of this API |
| `GET/POST /api/v1/admin/entries` | user | List visible entries (optional filters `type`, `lang`, `status`, `q` on title or slug, `translation_group`), create (always starts as draft; the author is the caller unless `author_id` names another user, which needs `entries:edit_any`). Admin reads include `cover` (id, url, mime, width, height, alt) and `author` (id, display name or name, avatar_url) |
| `GET/PUT/DELETE /api/v1/admin/entries/:id` | user | Read, update, delete within ownership and role rules. Create and update accept `cover_media_id` (a live uploaded image; `null` removes it), `excerpt` (at most 1000 characters) and `author_id`; each one left out keeps its stored value. Changing `author_id` to another user needs `entries:edit_any` (403 otherwise) and takes effect at once, also on a published entry |
| `PUT /api/v1/admin/entries/:id` | user | Requires `If-Match: "<version>"` from the loaded entry (428 without it, 400 when it is not one strong quoted version, 409 `stale_version` with `current_version` when it is old); returns the new version in `ETag`. `?autosave=1` saves without writing a revision. A changed `translation_group`, or a changed `publish_at` on a published entry, is refused with 422 rather than dropped |
| `POST /api/v1/admin/entries/:id/draft/publish` | user | On a published entry, PUT and revision restore save to a working draft the public site never reads; this makes the draft live (`If-Match` required, publish rights, queues a deploy). Unpublishing folds the draft into the entry |
| `DELETE /api/v1/admin/entries/:id/draft` | user | Discard the working draft (`If-Match` required, edit rights) |
| `GET/POST /api/v1/admin/entries/:id/preview-links` | user | List the entry's preview share links, newest first (`limit` default 50, max 100), or create one with optional `{"expires_at":"<RFC3339>"}` (default 7 days, at most 30 days ahead). The response to a create carries the plaintext `token` and the page `url` (`<SITE_URL>/preview/<token>/`) once; only a hash is stored. Each link reports `status` (`active`, `expired`, `revoked`), `open_count` and `last_opened_at`. Listing needs access to the entry; creating needs the right to publish it, or authorship plus the right to edit it (a contributor may preview their own draft), because a link makes unpublished content public |
| `DELETE /api/v1/admin/entries/:id/preview-links/:linkId` | user | Turn a share link off; it stays listed as `revoked` |
| `POST /api/v1/admin/entries/:id/status` | user | Publish or schedule with `{"status":"scheduled","publish_at":"<RFC3339>"}` when the role may publish it. `{"status":"trash"}` sets the entry's `trashed_at` and `purge_at` (30 days later); a daily job deletes it for good at `purge_at` unless its status changes first, which clears both |
| `GET /api/v1/admin/entries/:id/translations` | user | Every active site language in the entry's translation group (`not_started` when no entry exists). `entry_exists` says whether the language has an entry; entries the caller cannot access show only `lang`, `name` and `entry_exists`. Otherwise each language also has `entry_id`, `title`, publication `status`, `translation_status`, `source_changed`, `updated_at` and `translator` (who last edited the working draft, else who made the latest recorded content change, else the author); `title` and `updated_at` include a published entry's working draft. When the source changed, `source_changed_at` and `source_changed_by` say when and by whom the latest flagging source change was made; both are absent for a translation flagged before these were recorded, until the source changes again. The flag is set when the default-language entry's title, body, SEO, excerpt or cover changes. Entry create/update accepts `translation_status` as `in_progress`, `needs_review` or `done`; explicitly setting `done` clears `source_changed` |
| `POST /api/v1/admin/entries/:id/translation/up-to-date` | user | Clear `source_changed` on an entry the caller may edit, keeping its `translation_status`; bumps the version (ETag) unless the flag was already clear. An entry in the default language is a source, not a translation: `422`. Also records the source as it is now, as creating a translation and setting `translation_status` to `done` do |
| `GET /api/v1/admin/entries/:id/translation/progress` | user | Side-by-side translation of an entry the caller may access, against the default-language entry in its group (`422` when there is none). Blocks have no identity shared across languages, so they are aligned by position: `paragraphs_translated` of `paragraphs_total` counts the source's text blocks whose block at the same position in the translation (its working draft included) is a text block with text that is not empty and not a copy of the source's. `recorded_source_version` is the source version the translation was last brought up to date with (created, set to `done` or marked up to date), or `null` when none was recorded. The source is read with its working draft, as the side-by-side pane shows it, and the caller needs access to the source entry too (`403` otherwise). `title_changed`, `seo_changed`, `excerpt_changed`, `cover_changed` and `changed_blocks` compare that recorded source with the source now; each change is `changed` (with `index` in the current source and `recorded_index` in the recorded one), `added` (`index` only) or `removed` (`recorded_index` only). `changed_blocks` is `null` when no source was recorded. Identical blocks at the start and end are matched directly; when the rest is still more than about a million block pairs, it is compared by position |
| `GET /api/v1/admin/entries/:id/revisions` | user | List visible entry revisions (metadata only) |
| `GET /api/v1/admin/entries/:id/revisions/:rev` | user | Read a visible entry revision |
| `POST /api/v1/admin/entries/:id/revisions/:rev/restore` | user | Restore a revision when allowed to edit the entry |
| `GET /api/v1/admin/deploys` | administrator | Deploy history, newest first and paged (`limit` default 50, max 100; `offset`). Each run has `kind` (`publish`, `republish`, `hook`, `cache_clear`, `cache_purge`, or `unknown` for runs recorded before kinds were), `status`, `started_at`, `finished_at`, `duration_ms`, `pages_total`, `pages_done`, `failed_page`, `failure_reason`, `hook_name` and `http_status`. `failure_reason` is a fixed sentence per failure class (build failed, build timed out, deploy hook failed, CDN purge failed, anything else); no response carries the error text; the server log gets the failure cause, and raw build output is discarded. A `cache_purge` run repeats the purge of a change an earlier run already lists, such as the second purge after a media file is deleted; it is listed only when it failed. `failed_page` is the page path a failed build was rendering, or empty when the build output did not name it with certainty |
| `POST /api/v1/admin/deploys` | editor | Publish now as a `republish` run (`deploys:run`, or `deploys:manage`, which includes it), logged with `actor_id`. Editors are rate-limited to 10 calls a minute per user on each API instance (`429` with `Retry-After`); administrators are not |
| `GET /api/v1/admin/deploys/live` | administrator | `live`: the newest succeeded `publish` or `republish` run; `latest_failed`: the newest failed run when it started after `live`. Either is `null` when there is none |
| `GET /api/v1/admin/deploys/:id` | administrator | One run; `404` for an unknown or non-numeric id |
| `GET /api/v1/admin/deploy-hooks` | administrator | Configured deploy hooks in configuration order. Each has `name`, a masked `url` (the final path segment is hidden except its last four characters; userinfo and the query never appear), `enabled`, `runs` (`publish` or `manual`) and `last_run`; full hook URLs never appear in a response |
| `PATCH /api/v1/admin/deploy-hooks/:name` | administrator | Change `enabled` and/or `runs`; omitted fields keep their values. `runs: "manual"` leaves an enabled hook out of automatic publishes. An unconfigured name is `404`; an invalid `runs` is `422` |
| `POST /api/v1/admin/deploy-hooks/:name/run` | administrator | Queue one manual hook run (`202`). An unconfigured name is `404`; a disabled hook is `409` because it does not run even manually until re-enabled |
| `GET/POST /api/v1/admin/webhooks` | administrator | List outgoing webhook endpoints with their last delivery status, register one with `{"url","events","secret"}` ([webhooks guide](../guides/webhooks.md)) |
| `DELETE /api/v1/admin/webhooks/:id` | administrator | Remove an endpoint; its queued deliveries are dropped |
| `GET/POST /api/v1/admin/users` | administrator | List, create users |
| `PUT /api/v1/admin/users/:id/role` | administrator | Change role |
| `DELETE /api/v1/admin/users/:id` | administrator | Delete a user |
| `GET/DELETE /api/v1/admin/users/:id/tokens` | administrator | List a user's tokens, revoke all of them (404 for an unknown user) |
| `GET /api/v1/admin/users/tokens` | administrator | List every user's tokens with `owner_name` and `owner_email`, newest first (`limit` default 50, max 100) |
| `GET/POST /api/v1/admin/tokens` | user | List own tokens, create one with optional `name`, `expires_at`, `access` and `scopes` (plaintext token returned once) |
| `PATCH/DELETE /api/v1/admin/tokens/:id` | user | Rename (`{"name"}`) or revoke own token |
| `POST /api/v1/admin/tokens/:id/rotate` | user | Replace own token: the old secret stops working in the same transaction that creates the replacement, which keeps name, access and scopes, gets a new id and, when the old token had an expiry, the same lifetime again from now. The plaintext is returned once; scoped tokens are refused |
| `GET /api/v1/admin/sessions` | user | List the signed-in user's live sessions with device, client IP, creation, last activity and expiry; `current` marks the cookie session making the request |
| `DELETE /api/v1/admin/sessions` | user | Sign out every other session; requires the session cookie, not an API token |
| `DELETE /api/v1/admin/sessions/:id` | user | Sign out one of the signed-in user's sessions |
| `GET/PATCH /api/v1/admin/session` | user | Read the signed-in user's profile (`display_name`, `time_zone`, `theme`, `avatar_url`, `email_managed_by`, which names the identity provider that owns the address or is null, and `password_change_due` with `password_age_days`, set when the password policy's `change_every_days` has passed since the password was set; a reminder only, never for users without a password), or change `name`, `display_name`, `time_zone` (IANA name) or `theme` (`system`, `light`, `dark`); omitted fields stay. The admin interface language is `admin_locale` in `/api/v1/admin/me/preferences`. Writes refuse OAuth tokens |
| `PUT/DELETE /api/v1/admin/session/avatar` | user | Set the profile photo to an uploaded JPEG, PNG, GIF, WebP or AVIF `media_id` (other types are 422), or remove it; the media item stays |
| `DELETE /api/v1/admin/session/account` | session cookie | Delete your own account with `current_password`; 422 when you are the last administrator. A wrong password is 401 and is recorded as a `reauth_password` failure; like the other reauthentication routes, 10 failures in 15 minutes return 429. API and OAuth tokens are refused |
| `GET/POST/DELETE /api/v1/admin/session/email-change` | user (POST and DELETE: session cookie) | Show, request or cancel a pending email change. Requesting and cancelling refuse API and OAuth tokens with 403, as passkey and two-step management do. The request takes `new_email` and `current_password`, replaces any pending change, and queues a confirmation link (valid 24 hours) to the new address and a notice to the old one; 403 when `email_managed_by` is set, 409 when the address is in use. The password check is the same reauthentication as account deletion (401 when wrong, logged, 429 after 10 failures). Request and resend return 503 and store nothing while no mail transport is configured (`MAIL_DRIVER` unset) |
| `POST /api/v1/admin/session/email-change/resend` | session cookie | Send a new confirmation link, which replaces the earlier one and restarts the 24 hours. Requests and resends share a limit of five per user per hour |
| `POST /api/v1/admin/email-change/confirm` | none | Spend the link's `token` (needs `X-CMS-CSRF`); 400 for an unknown or used link, 410 when expired, 409 when the address was taken meanwhile |
| `GET /api/v1/admin/login-history` | user | List successful and failed sign-in and reauthentication steps for the signed-in user (`limit` default 50, max 100; `offset`); `method` is `password`, `totp`, `recovery_code`, `reauth_password`, `reauth_totp`, `passkey` or `oidc` |
| `GET/PUT /api/v1/admin/me/preferences` | user | Read or replace the signed-in user's admin preferences (an OAuth token needs the `preferences:manage_own` scope): `admin_locale` (a language tag such as `he` or `en-US`; empty means the admin default) and `home_sections`, the Home sections in display order as `{"id","visible"}` (ids lower-case letters, digits, `-` or `_`, unique, at most 50). PUT replaces both; an omitted field is reset and an unknown key is rejected. A user who saved nothing gets `""` and `[]` |
| `GET /api/v1/admin/notifications` | user | The signed-in user's notifications, newest first, as `{"items","unread_count"}`; `unread_count` counts every unread notification whatever the page, so the bell can ask with `limit=1`. `unread=true` lists only unread ones (`limit` default 50, max 100, `offset`). Each has `id`, `event`, `title`, `body`, `link` (an admin path, may be empty), `read_at` and `created_at`. Needs `preferences:manage_own` |
| `PATCH /api/v1/admin/notifications` | user | Mark notifications read: `{"ids": [...]}` (at most 100) or `{"all": true}`. Ids that belong to someone else are ignored. Answers `{"unread_count"}` |
| `GET/PUT /api/v1/admin/me/notification-preferences` | user | Read or replace how the signed-in user hears about events: `email_enabled`, `events` (each known event, `true` when it may send email; today only `token.expiring`), and `quiet_hours` (`{"start","end","time_zone"}` with `HH:MM` local times and an IANA zone, default `UTC`; a window that ends before it starts runs past midnight) or `null`. PUT replaces everything; an omitted field gets its default (email on, every event on, no quiet hours) and an unknown event is 422. Email held by quiet hours goes out when they end; queued email is dropped once `email_enabled` is false |
| `POST /api/v1/admin/session/passkey/begin` | none | Start a usernameless passkey sign-in and return WebAuthn assertion options; passkey routes are 404 when `PASSKEYS_ENABLED` is false |
| `POST /api/v1/admin/session/passkey/finish` | none | Sign in with the browser's PublicKeyCredential JSON; sets a verified `cms_session` cookie and satisfies two-step verification |
| `GET /api/v1/admin/session/oidc` | none | `{enabled, name}`: whether single sign-on is configured, and the provider name for the sign-in button |
| `GET /api/v1/admin/session/oidc/start` | none | Browser navigation that starts a single sign-on and redirects (303) to the provider. Optional `redirect`: a path starting with `/` (not `//`, no backslash) under `ADMIN_URL`, or an absolute `http(s)` URL on `ADMIN_URL`'s origin or `OIDC_RETURN_ORIGINS`; 422 otherwise. Sets the `cms_oidc_binding` cookie that ties the sign-in to this browser for 10 minutes. 404 when single sign-on is off |
| `GET /api/v1/admin/session/oidc/callback` | none | The provider's redirect back. Spends the sign-in state, verifies the ID token and nonce, applies the single sign-on policy and starts a session under the password sign-in's lockout, two-step verification and session rules. Redirects to the return target, to `ADMIN_URL/login?sso=two_factor` when a code is still needed (with `redirect=<path>` added when the return target is an admin page other than `/`; a target on another `OIDC_RETURN_ORIGINS` origin is dropped), or to `ADMIN_URL/login?sso=<reason>` on failure. Provider tokens are never stored |
| `POST /api/v1/admin/session/two-factor` | pending session | Complete a password sign-in with either `code` (six-digit authenticator code) or `recovery_code`; rotates the pending `cms_session` cookie into a verified session |
| `GET/PUT /api/v1/admin/security/oidc-policy` | administrator | Read the configured provider name and replace the single sign-on policy: `allowed_domains` (empty allows any), `default_role` for accounts created at first sign-in (`editor`, `author` or `contributor`), `invite_only` (only existing accounts sign in) and `link_verified_email` (a verified provider email signs in to an existing account with that email; turn on only for a provider that owns the domain's mailboxes). Unverified provider emails are always refused |
| `GET /api/v1/admin/security/passkeys` | session cookie | List the signed-in user's passkeys; API tokens are refused |
| `POST /api/v1/admin/security/passkeys/register/begin` | session cookie | Start adding a passkey with the current password and return WebAuthn creation options; API tokens are refused |
| `POST /api/v1/admin/security/passkeys/register/finish` | session cookie | Store a passkey attestation with an optional display `name`; API tokens are refused |
| `PATCH/DELETE /api/v1/admin/security/passkeys/:id` | session cookie | Rename or remove one of the signed-in user's passkeys; delete requires the current password and API tokens are refused |
| `GET/POST/DELETE /api/v1/admin/security/two-factor` | session cookie | Read two-step verification status, start authenticator enrollment with the current password (the response shows the otpauth URI and ten recovery codes once), or disable it with the current password or current `code` when policy does not require the user's role; API tokens are refused |
| `POST /api/v1/admin/security/two-factor/verify` | session cookie | Enable a pending authenticator enrollment with `code`; rate limited; API tokens are refused |
| `POST /api/v1/admin/security/two-factor/recovery-codes` | session cookie | Replace recovery codes with the current password or current `code` and return the new plaintext set once; API tokens are refused |
| `GET/PUT /api/v1/admin/security/two-factor-policy` | administrator | Read or replace `required_roles`; users in those roles must enroll and use two-step verification and cannot disable it |
| `GET/PUT /api/v1/admin/security/session-policy` | administrator | Read or replace session lifetimes in seconds (`idle_timeout_seconds` 60-31536000, `absolute_lifetime_seconds` 300-31536000, idle not above absolute) |
| `GET/PUT /api/v1/admin/security/password-policy` | user (PUT: administrator) | Read or replace new-password rules: `min_length` 8-128 (default 12), `breach_check`, `block_site_name`, `lockout_attempts` (0 off, else 3-100) with `lockout_minutes` (1-1440 when on), and `change_every_days` (0 off, up to 3650; a reminder in `GET /api/v1/admin/session`, never a sign-in block). With `breach_check` on, new passwords are checked against Pwned Passwords by k-anonymity; listed passwords are refused and a failed check refuses the change. With `block_site_name` on, a password may not contain the site name, the user's name or a word of it, or their email's local part (names under four characters are ignored). With lockout on, that many failed password sign-ins for one email from one client (an IPv4 address or an IPv6 /64) since its last success there, within `lockout_minutes`, answer 429 from that client until they age out; other clients can still sign in, so a stranger cannot lock out a known user. Unknown emails lock the same way. Users without `settings.manage` get a summary: `min_length`, `max_length`, `breach_check`, `block_site_name` |
| `POST /api/v1/admin/password-check` | user | Check `password` against the policy without storing it. Returns `ok`, `failures` (`code` is `too_short`, `too_long`, `contains_name` or `breached`, with a `message`), `breach_checked` and, when it is true, `breach_count`. The breach lookup runs only with `breach_check` on and an acceptable length; if Pwned Passwords cannot be reached, `breach_checked` is false and the check still answers. 120 checks per user per 15 minutes; OAuth tokens are refused |
| `PUT /api/v1/admin/session/password` | session cookie | Change your password with `current_password` and `new_password`. The current password is the same reauthentication as account deletion (401 when wrong, logged, 429 after 10 failures). Signs out every other session and removes your OAuth codes and tokens, personal API tokens, passkeys and any outstanding reset link; this session stays signed in. API and OAuth tokens are refused |
| `POST /api/v1/admin/password-reset/request` | none (`X-CMS-CSRF` header) | Ask for a reset link for `email`. Always 202, with the same work whether or not the address has an account; a queued job mails an active account a single-use link that expires in an hour, through the same mailer as other account email. 10 requests per IP and 3 per email per hour; 503 while no mail transport is configured |
| `GET/POST /api/v1/admin/redirects` | editor | List, create redirects (see [Redirect rules](#redirect-rules)). The list takes `q` (substring of source or target), `match` (`exact` or `pattern`) and `type` (a status), and returns `totals` beside `data` |
| `PUT/DELETE /api/v1/admin/redirects/:id` | editor | Update, delete a redirect |
| `POST /api/v1/admin/redirects/test` | editor | Report what a visitor to `path` gets: the winning `rule`, the expanded `target`, the redirect `chain`, `loop`, the `destination` path and the `target_entry` there with its status. An optional `rule` (and `rule_id` to replace) is tested as if saved |
| `POST /api/v1/admin/redirects/import` | editor | Create redirects from a CSV body of `source_path,target,status` rows (header optional, status defaults to 301, at most 1000 rows). Returns one result per row: `ready`, `created`, `exists` or `invalid` with `error` and `field`. `?dry_run=true` checks without saving |
| `POST /api/v1/admin/redirects/bulk` | editor | The same as import for JSON `{"redirects": [...], "dry_run": false}` |
| `GET /api/v1/admin/redirects/export` | editor | Every redirect as CSV in the format import reads |
| `GET /api/v1/admin/redirects/suggestions` | editor | Most-hit not-found paths that are not ignored, with up to 3 published-entry target suggestions (`limit` default 50, max 100). `suggestions` lists each target with a `reason`: `close_match` (the slugs differ by at most a third of their length) or `similar_words` (they share a word of 3 or more characters); `suggested_targets` holds the same targets as plain strings |
| `GET /api/v1/admin/redirects/counts` | editor | Tab counts: `redirects` (all redirects) and `not_found_new` (not-found paths not yet marked seen, not ignored and not crawler-only) |
| `GET/POST /api/v1/admin/terms` | editor | List or create categories and tags. The list filters by `taxonomy`, `lang`, `q` (name or slug) and `unused=true`, orders by taxonomy, language, `position` and name, and answers `{"data", "total"}`; each term adds `position`, `entry_count` (entries in its language, trash excluded) and `languages` (its translation group's languages) |
| `POST /api/v1/admin/terms/move` | editor | Set the manual order from `{"term_ids"}`: each term's `position` becomes its index. The terms must share one taxonomy and language. Unlisted terms keep their position and can tie with listed ones, so send every term of the list being ordered (at most 100). The public site ignores the order |
| `POST /api/v1/admin/terms/bulk-delete` | editor | Delete every term in `{"term_ids"}` (1 to 100), or none when an id is unknown. Each deleted term's archive address, and each `page/N/` it had, gets a 301 redirect to the blog index of its language; redirects others manage at those addresses are kept, and a redirect that would close a loop is skipped |
| `POST /api/v1/admin/terms/bulk-translate` | editor | For each term in `{"term_ids", "lang"}` whose translation group has no term in `lang`, create one there copying taxonomy, slug, name, description and SEO; each listed term's translation in `lang`, created or existing, gets its parent's translation in `lang` as parent when one exists and it has none yet. Returns the created terms |
| `GET/PUT/DELETE /api/v1/admin/terms/:id` | editor | Read, update or delete a term; language and taxonomy cannot change while entries or child terms use it. When the archive address changes, PUT records a 301 redirect from the old address, and from each `page/N/` the archive has, and returns the first-page one beside `data` as `redirect` (`source_path`, `target`; null when none was recorded); a redirect pattern covering the new address refuses the change with 422. DELETE redirects the archive address and its pages to the blog index, as bulk delete does |
| `POST /api/v1/admin/terms/:id/merge` | editor | Merge the term into `into_id` (same taxonomy and language): move its entries, redirect its archive address and pages to the kept term, move its translations into the kept term's group where that language is free, give its children its parent, then delete it. Returns `term`, `entries_moved` and `redirect` |
| `GET/PUT /api/v1/admin/entries/:id/terms` | user | Read or replace an entry's terms (same permission as editing the entry; at most 100, same language). Both answer `{"data", "version"}`; a PUT that sends the `version` it read is refused with 409 when the terms changed since, and one without `version` replaces the set unchecked |
| `GET /api/v1/admin/menus`, `GET /api/v1/admin/menus/:id` | editor | List or read navigation menus |
| `PUT /api/v1/admin/menus/:location/:lang` | editor | Create or replace a whole nested menu (maximum 3 levels, 200 items) |
| `POST /api/v1/admin/menus/:location/:lang/copy-from/:source_lang` | editor | Create a menu as a copy of another language's menu, with entry links pointed at their translations |
| `DELETE /api/v1/admin/menus/:id` | editor | Delete a navigation menu |
| `GET /api/v1/admin/settings` | administrator | Read site settings, including the read-only `default_language` |
| `PUT /api/v1/admin/settings` | administrator | Replace site settings: `google_site_verification`, `bing_site_verification`, `timezone` (IANA name, default `UTC`), `site_url`, `maintenance_mode`, `robots_txt`, `scheduled_publishing`, `render_mode`, `language_fallback`, `seo_templates`, `default_share_image_id`, and `languages.<code>.{site_name, tagline, description, home_entry_id}`. Unknown keys are rejected; the home entry must be in that language and the share image must be a live image in the media library. A save republishes every page. Send `updated_at` from the last read to get `409` instead of overwriting a newer save |
| `GET /api/v1/admin/cache` | administrator | Read when the site cache was last cleared manually (`last_cleared_at`) and by whom (`last_cleared_by`: `id`, `name`, `email`, or `null`). Needs `settings:manage` |
| `POST /api/v1/admin/cache/clear` | administrator | Clear every cached public page by recording the `site` tag and queueing a debounced publish job in one transaction (`202`). Needs `settings:manage`. Rate-limited to once a minute across all API instances (`429` with `Retry-After` and `RateLimit-*` headers), logged with `actor_id` and added to the deploy history as a finished `cache_clear` run |
| `POST /api/v1/admin/cache/purge` | editor | Clear the cached copies of 1 to 50 addresses, `{"paths": ["/about"]}`, in every instance and the CDN through a debounced publish (`202`). Each path starts with a single `/` and is at most 2,048 characters (`422` names the bad one); a trailing slash is ignored. No public API purge, static rebuild or deploy hook runs. When purging the CDN by tag, the purge also drops the every-publish fallback tag: a response whose full tag list did not fit the tag header cannot be purged by address. Needs `cache:purge_paths`. Rate-limited to 10 calls a minute per user on each API instance, so N instances allow up to N × 10 (`429` with `Retry-After`), and logged with `actor_id` |
| `GET /api/v1/admin/health` | user | `checks`: `database`, `cache`, `jobs` and `sitemap`, each with `status` (`ok`, `warning` or `problem`), a fixed `message` and `checked_at`. `jobs` is a problem when a job was discarded in the last 24 hours and a warning when one has waited more than 10 minutes; `sitemap` warns in static mode when the oldest unpublished change has waited more than 30 minutes for a successful deploy. Messages never carry error text. `GET /readyz` stays the public probe. Needs `entries:read` |
| `GET /api/v1/admin/sitemap` | user | The sitemap index `url` under `SITE_URL`, `page_count` (one blog index per active language, published entries in active languages and term archives with published entries, less noindex entries and archives; cached for up to a minute) and `last_built_at` (the last successful static build in static mode, `null` in server mode). Needs `entries:read` |
| `GET /api/v1/admin/metrics/summary?days=7` | user | Posts published in the last `days` days (`current`) and the `days` before (`previous`), in `total` and per active language. `days` is 1 to 90 (`422` otherwise), default 7. Needs `entries:read` |
| `GET /api/v1/admin/setup` | user | First-run checklist: `items` in this order, each `{key, done, link}`: `site_address` (site address set), `languages` (a default and at least one more active language, or the checklist dismissed), `two_step` (the caller has an authenticator app or a passkey), `invite` (another active user or a pending invite), `analytics` (analytics integration connected) and `first_post` (a published post). `link` is the admin path of the screen that does the step, or `null` while no admin screen does it yet. Also `complete` (every item done) and `dismissed`. Needs `entries:read` |
| `POST /api/v1/admin/setup/dismiss` | administrator | Hides the checklist for every user (`dismissed: true`) and returns it. Needs `settings:manage` |
| `GET/POST /api/v1/admin/languages` | administrator | List every language, inactive ones included, default first (`code`, `name`, `url_prefix`, `is_default`, `active`, `direction`); or add one from `{"code","name","url_prefix","direction","active"}`. The prefix defaults to the lower-cased code and must be a lower-case language tag that no other language and no default-language page uses, trashed pages and unpublished draft slugs included. Fixed first segments such as `api`, `mcp`, `tag` and `blog` are reserved |
| `PATCH /api/v1/admin/languages/:code` | administrator | Change `name`, `url_prefix`, `direction`, `active` or set `is_default: true`. The default language cannot be switched off, given a prefix or unset; moving the default gives the previous default its lower-cased code as prefix. Every change purges the public site. When an active language's address changes, its old home, blog index pages, published entry and term archive pages, and the markdown mirrors of its home and entries, get 301 redirects to the new ones, except an old address the change gives to another language, and redirects already pointing at a moved address follow it. A language that starts serving a prefix, by being added, switched on or moved, removes the redirects at its home and blog pages and the entry and term redirects under its prefix |
| `GET /api/v1/admin/translations/summary` | editor | Per language: `total` translation groups and the counts `not_started`, `in_progress`, `needs_review`, `done` and `source_changed`; trashed entries are not counted |
| `GET /api/v1/admin/translations` | editor | Translation groups with an entry outside the trash, most recently edited first (working drafts included): `translation_group`, `type` and `languages`, every active language's state as in `GET /entries/:id/translations`. Filters: `type`, `missing=<code>` (no entry outside the trash in that active language), `source_changed=true\|false`; `limit` default 50, max 100, and `offset` |
| `GET /api/v1/admin/integrations` | editor | Integration directory: every provider (`provider`, `name`, `category`, `description`) with `status` (`connected`, `attention` or `not_connected`), `summary`, `last_checked_at` and `stale` (a connected or attention status not checked in 24 hours). Filters `status` and `category` narrow `items`; `counts` per status always cover every provider. Status only, never credentials. Needs `integrations:read` |
| `GET/PUT /api/v1/admin/integrations/analytics` | administrator | Read or replace the analytics connection: `provider` (`plausible`, or `null` to disconnect), `site_id` (a lowercase domain without a scheme or path) and `show_home_card`. A save republishes every page. Needs `settings:manage` |
| `GET /api/v1/admin/integrations/analytics/status` | editor | Analytics connection status: `connected`, `provider`, `api_key_set` and `last_visit_at` (`null` until a sync has seen a visit). `api_key_set` only says `ANALYTICS_API_KEY` is configured; the key is never returned. Needs `integrations:read` |
| `GET /api/v1/admin/analytics/summary` | editor | Visitors and page views for the last 7 days against the 7 before, with the change, from the totals the hourly sync stores (no provider call). `409` when no site is connected or `ANALYTICS_API_KEY` is not set. Needs `integrations:read` |
| `GET /api/v1/admin/analytics/top-pages` | editor | The week's top pages as `{path, views}`, most viewed first, from the stored sync. `limit` defaults to 50, at most 100. `409` as for the summary. Needs `integrations:read` |
| `GET/POST /api/v1/admin/exports` | administrator | Export run history, newest first (`limit` default 50, max 100, and `offset`); or start one from `{"format","types","langs","include_drafts","include_media"}`. `format` is `json` (JSON lines in the format `sill entries import` reads) or `wxr` (WordPress eXtended RSS). Trashed entries are never exported; drafts and private entries only with `include_drafts`. With `include_media` the file is a zip: `export.xml` for WXR or `entries.jsonl` plus `media.jsonl` for JSON, the used media files under `media/<storage key>`, and `manifest.json` with each file's size and SHA-256. Starting counts the matching entries per type and per language (`total`, `counts`) and answers `202`; `422` when nothing matches. Needs `exports:manage` |
| `GET /api/v1/admin/exports/:id` | administrator | One run: `status` (`queued`, `running`, `succeeded`, `failed`), `progress` (entries written), `error` (why the last attempt failed), `expires_at` and `downloadable` |
| `GET /api/v1/admin/exports/:id/download` | administrator | The export file as an attachment; `409` until the run has succeeded, `410` once it has expired (seven days after it finished). Files live in `EXPORT_DIR` |
| `POST /api/v1/admin/imports/wordpress/wxr` | administrator | Upload a WordPress export (WXR) as multipart `file` and start a scan (`202` with the queued run). The scan writes no content, users, terms, media, menus or redirects: its `report` counts posts, pages, categories, tags, authors, media, menus, comments and custom post types (`unsupported_post_types`), lists objects using Elementor, Divi or WPBakery markup as `unsupported` without claiming a conversion, partitions published post and page permalinks into `kept` and `need_redirect`, and records each post, page, category, tag, author and attachment address in `permalinks.objects` with its exact destination path and outcome. `permalinks.notices` lists cautions to check by hand, such as a site exported from a folder below the domain root. Files over 64 MiB get `413`; a malformed file gets `422` and queues nothing. Uploads live under `wordpress-imports/` in `EXPORT_DIR` so a scan can resume. Needs `imports:manage` |
| `GET /api/v1/admin/imports/wordpress/runs/:id` | administrator | One run: `status` (`queued`, `running`, `scanned`, `succeeded`, `failed`), the scan `report` or import `import_report` once finished, `error` (why the last attempt failed) and the resumable `checkpoint` |
| `POST /api/v1/admin/imports/wordpress/runs/:id/import` | administrator | Start importing a scanned WXR run (`202` with the new import run). The worker imports authors, categories, tags, media attachments it can fetch from public HTTP or HTTPS URLs, posts, pages and navigation menus; Gutenberg block content becomes Portable Text, and imported images become local media in featured and inline positions. A permalink the scan classified as `kept` creates no redirect. A representable moved permalink creates an exact `301`, marked `only_when_missing` so it applies only where the site would otherwise answer `404`, in the same resumable run; the import never overwrites an editor's redirect, and `import_report.permalink_conflicts` lists collisions, loops, unsafe paths and unavailable mappings with the source and destination paths. `import_report.permalink_notices` carries the scan's notices, and asks for a new scan when the scan predates permalink mappings and so gave the import no redirects to write. Attachment fetches refuse non-public addresses, including after redirects; unavailable, oversized or unsupported files are listed in `import_report.media_errors` and do not stop the run. Navigation item order and parent-child structure carry over. Items for imported posts and pages link those entries; custom links that are valid site paths or HTTP(S) URLs keep their label and URL. Unsupported navigation items are listed in `import_report.menu_item_errors` and do not stop the run. A menu whose normalized location already has a menu in the import language is skipped without changing the existing menu or its items; `import_report.menu_errors` names the WordPress menu and the location. WXR authors never carry passwords or roles. An author whose email already exists in Sill is linked to that account and left unchanged; every other author is created as a contributor with no usable password and listed in `import_report.account_follow_up` for a password reset. Password-protected posts and pages become drafts because Sill has no password-protected public entries. Starting the same scan again returns the same import run. Needs `imports:manage` |
| `POST /api/v1/admin/imports/wordpress/runs/:id/retry` | administrator | Resume a stopped scan or import: requeues the same run's job, which continues from the persisted checkpoint and WordPress-ID map instead of starting over, and never creates a second run, duplicates already imported objects or writes a second copy of an import redirect. `409` once the run has finished |
| `GET/POST /api/v1/admin/backups` | administrator | List database backups newest first (`kind` `manual`, `scheduled` or `pre_restore`, `status`, `progress`, `size_bytes`, `expires_at`, `downloadable`; `limit` default 50, max 100, and `offset`), or queue a manual backup (`202`). `409` while a backup is queued or running, or when `pg_dump` cannot run on the API server. Needs `backups:manage` |
| `GET /api/v1/admin/backups/status` | administrator | Last successful backup, `next_run_at` (null when `BACKUP_INTERVAL` is off), `retention_days`, backup storage use and free space, the last drill and any restore in progress; `problem` says why backups cannot run, or is empty |
| `GET/DELETE /api/v1/admin/backups/:id` | administrator | Read one backup (poll it for progress), or delete it and its file. Delete answers `409` while the backup, or a drill or restore using it, is queued or running |
| `GET /api/v1/admin/backups/:id/download` | administrator | The `pg_dump` custom-format file; `409` before it succeeded, `410` once the file expired |
| `GET/POST /api/v1/admin/backups/drills` | administrator | List drills and restores (`kind=drill` or `kind=restore` narrows it), or queue a drill of `{"backup_id"}` or, with no body, of the newest downloadable backup. A drill restores the backup into a scratch database, compares every table's row count with the backup and checks each live media file can be read; `result` is `passed`, `problems` (listed in `problems`) or `failed`. The database user needs `CREATEDB` |
| `GET /api/v1/admin/backups/drills/:id` | administrator | One drill or restore, with `stage` and `progress` while it runs |
| `GET /api/v1/admin/backups/:id/restore-preview` | administrator | Changes nothing. `can_restore`, the `problems` that block it (unfinished or expired backup, a different database schema, no `pg_dump`, another restore queued, another API server running), `impact` since the backup (`entries_created`, `entries_updated`, `entries_published`, `media_uploaded`), the last drill of this backup, the `steps` a restore takes and the `confirm_phrase` |
| `POST /api/v1/admin/backups/:id/restore` | administrator | Needs a browser session: an API or OAuth token, or a session request that also sends an `Authorization` header, gets `403` and no restore starts. Queue a restore over the live site with `{"confirm": "<confirm_phrase>"}` (`422` when it differs, `409` when the preview shows problems or another restore is queued). Add `"force": true` to restore while other API servers are running; the job checks again before it starts and fails without it. The job turns on maintenance mode, stops writes (every non-GET API request answers `503` and the other job queues pause until the restore ends), signs everyone out, backs up the current site (`pre_restore`), restores the backup in one transaction, signs everyone out again and sets maintenance mode back as it was. If the server stops mid-restore, the next start or the hourly backup job lifts the write stop and puts maintenance mode back. Backups, drills and restores run one at a time across all servers Backup history and the job queue survive the restore; media files are not restored |
| `GET /api/v1/admin/not-found` | editor | Not-found paths by hits, with `hits_30d`, latest `referrer`, `bot`, `ignored_at` and `seen_at`. Filters: `q` (path substring), `min_hits`, `from`/`to` (UTC dates, inclusive, on last seen), `new=true` (not yet marked seen), `ignored=true` (ignored paths instead of the rest), `bots=true` (include paths only crawlers requested); `limit` default 50, max 100, and `offset` |
| `GET /api/v1/admin/not-found/export` | editor | The same filtered rows as CSV (`path,hits,hits_30d,first_seen,last_seen,referrer,bot,ignored_at,seen_at`), without paging |
| `POST /api/v1/admin/not-found/:path/ignore` | editor | Ignore one logged path, escaped as a single segment (`/old/` is `%2Fold%2F`); `404` when it is not in the log |
| `POST /api/v1/admin/not-found/ignore` | editor | Ignore `{"paths": [...]}` (1 to 100); returns `{"ignored": n}`, the number found in the log |
| `POST /api/v1/admin/not-found/seen` | editor | Mark every logged path seen, so `not_found_new` drops to 0 |
| `POST/GET /api/v1/admin/media` | author | Multipart upload and list media. An opaque JPEG or PNG upload, here or through a signed upload, stores a blurhash and dominant colour (skipped, not refused, when the decoded image would exceed 64 MiB), which public entries return on the cover and on body image blocks as `blurhash` and `dominant_color`, with `version` (the first 8 hex of the file's sha256, which the site adds to resized image URLs as `v` so a replaced file gets new addresses). The list takes `q`, `folder_id`, `type` (`image` or `document`) `missing_alt=true` (images with no alt text in `lang`), `unused=true` (files no entry or saved draft uses) and `sort` (`newest`, the default, `oldest`, `name` or `size`, largest first). Each item carries `use_count`, the number of entries that use it |
| `POST /api/v1/admin/media/uploads` | author | Create a pending row and a 15-minute signed direct upload from `{"filename","content_type","size"}` (`501` with local storage) |
| `POST /api/v1/admin/media/uploads/:id/complete` | author | Verify the uploaded object and make the media row live |
| `PATCH/DELETE /api/v1/admin/media/:id` | author | Change default-language alt text/caption, folder or `focal_point` (`{"x","y"}` from 0 to 1, `null` for the centre), or delete owned media (editors may manage any). Public covers and body image blocks carry the focal point as `focal_x` and `focal_y`, and the themes use it as `object-position` where they crop an image |
| `PUT /api/v1/admin/media/:id/file` | author | Multipart `file` that overwrites the file's bytes at the same key and address, with the upload size limit and sanitizing (`413` over the limit). The type must match the current one (`422` naming it otherwise). Keeps id, filename, texts in every language and folder; updates size, dimensions, `sha256` and placeholder and clears the focal point. Needs `media:manage_any` or the caller's own upload. A second replace or a delete of the same file waits for this one. Purges `media:<id>` and the file's URLs; no publish needed |
| `GET /api/v1/admin/media/:id/usage` | author | The saved entries that use the file as cover, in their body or as share image (`slot`), most recently changed first, at most 50. Read from the `media_references` index, which triggers on entries and drafts keep current |
| `GET/PUT /api/v1/admin/media/:id/translations/:lang` | author | Read or replace alt text and caption for one language; reads fall back to default-language values and mark them with `alt_fallback`/`caption_fallback` |
| `GET /media/<key>` | none | Public media bytes on the site listener, sent with `Cache-Control: public, max-age=0, must-revalidate` and validators (`304` on a match), or a 301 redirect when `MEDIA_PUBLIC_URL` is configured |
| `GET /preview/<token>/` | share link | The entry's working copy, draft included, in the active theme on the site listener. Every request is rendered and counted as one open; the page is never stored in the page cache and is sent with `Cache-Control: private, no-store`, `X-Robots-Tag: noindex, nofollow` and `Referrer-Policy: no-referrer`. An expired or turned-off link gets 410, an unknown one 404, and a renderer failure a 503 "not ready" page with `Retry-After`. Request logs show the path as `/preview/[redacted]/`. Not available while the site is in static mode |

Site behavior settings:

- `site_url` is the public address as an http(s) origin such as `https://example.com`; a trailing slash is removed and a path, query, fragment or out-of-range port is rejected. It is informational for now: it is stored and returned in the admin and public settings, and nothing uses it yet. `SITE_URL` stays the public address for the renderer, OAuth issuer, bot sign-in and webhook links, so changing only `site_url` republishes no pages.
- `maintenance_mode: true` makes the front door answer every page request with `503`, `Retry-After: 3600` and `Cache-Control: no-store`, without calling the renderer. `/robots.txt`, `/media/`, the public API and OAuth endpoints keep working. A missing value means `false`.
- `robots_txt` (at most 10,000 characters; line breaks and tabs are the only control characters allowed) is served verbatim at `/robots.txt` by the front door, in server and static mode. Empty keeps the file the renderer generates.
- `scheduled_publishing: false` pauses the scheduler: due scheduled entries and scheduled changes wait, and all of them go out on the first run (within a minute) after it is turned back on. A missing value means `true`.
- `render_mode` is the saved override: `live`, `static`, or `null` to follow `SITE_RENDER_MODE`. A missing value means `null`, so a save that leaves it out keeps following the environment. `effective_render_mode` (read-only) is the mode the site runs in. `static` is refused with 422 unless `PUBLISHERS` includes `static`, and a saved `static` runs as `live` while the server has no static publisher. Publishes run the static build only while the effective mode is `static`; switching to static republishes the site, which queues a build. A change of the effective mode is logged as `settings.render_mode_changed` with `from`, `to` and `actor_id`. The front door keeps rendering pages live until the first static build exists, so switching a running site does not take it down, while the public API, API discovery and previews are off as soon as the mode is static; switching to `live` needs the renderer at `RENDER_ORIGIN_URL` running.
- `language_fallback` sets, per content type (`post`, `page`), what a language shows for an entry with no published translation in it: `hide` (the default) answers 404 and leaves it out of lists; `default` shows the default language's version. Then `GET /api/public/v1/entries/{type}/{lang}/{slug}` returns the default-language entry with that slug when `lang` has no entry there and no translation of it, and `GET /api/public/v1/entries?lang=` lists those entries among its own, newest first, counted in `counts`. Borrowed entries keep their own `lang` and `url`, so the page's canonical address stays the default language's. Term archives, search, feeds and sitemaps keep to the requested language. The public settings return the rules too. A missing or empty rule means `hide`.

The front door reads maintenance mode, robots.txt and the render mode from the in-memory settings cache, so there is no query per request. The purge listener reloads the cache after each purge and after it reconnects, and the cache also reloads every minute, so a missed notification is corrected within a minute.

Alt text is limited to 1,000 runes and captions to 2,000 runes; NUL bytes and invalid UTF-8 are validation errors. Uploads accept JPEG, PNG, GIF, WebP, AVIF and PDF files. JPEG, PNG, GIF and WebP images whose header is unreadable, whose width or height exceeds 12,000 pixels, or whose area exceeds 40 megapixels are rejected with a 422 validation error. JPEG, PNG and WebP uploads are stored without EXIF, XMP, IPTC or text metadata and without re-encoding; a JPEG orientation tag is preserved so rotated photos stay upright, PNG color profiles are kept, and GIF bytes are unchanged.

Bodies are Portable Text arrays; entry `seo` holds title, description, canonical, robots, og_image.

Terms carry a smaller `seo` object with `title`, `description` and `robots`. Those per-term values override the matching taxonomy template in site settings (`seo_templates.category` or `seo_templates.tag`), which overrides the site-wide `seo_templates.title` and `seo_templates.description`. Templates are plain text. The only variables are `%title%` (the term name), `%description%` (the term description) and `%site%` (the site name for the archive language). Any other lowercase `%name%` token is a validation error; percent text without that shape is left unchanged. Empty values fall through to the next level, then to the term name or description. The output is HTML-escaped by the renderer.

SEO defaults per type sit beside the archive templates: `seo_templates.post`, `seo_templates.page`, `seo_templates.category` and `seo_templates.tag` each take `title`, `description` and `noindex`. For posts and pages, `%title%` is the entry title and `%description%` its own SEO description; the site-wide `seo_templates.title` and `seo_templates.description` apply to archives only.

- **Title:** the entry or term's own SEO title, then its type's title template, then, for archives, the site-wide template, and last the entry title or term name.
- **Description:** the entry or term's own SEO description, then its type's description template (archives: then the site-wide template and the term description), then `languages.<code>.description`. The blog index uses `languages.<code>.description` alone.
- **Robots:** an entry's or term's own `seo.robots` wins, even one without `noindex`. Without one, `noindex: true` on its type or taxonomy applies. An entry that ends up noindex renders `<meta name="robots" content="noindex">` and is left out of the sitemap and its hreflang alternates. A term archive renders its robots value as the robots meta, and one with no published entries adds `noindex` to it. A noindex archive is left out of the sitemap and offers no hreflang alternates, and other archives drop it as an alternate in both the sitemap and their head (each public archive translation carries its own `robots`).
- **Share image:** an entry without its own `seo.og_image` uses `default_share_image_id` for `og:image` and `twitter:image`. Deleting that media item clears the setting.

Each language's term is its own row, so title, description and robots are set per language. Admin term responses (`GET /api/v1/admin/terms`, `GET/PUT /api/v1/admin/terms/:id` and create) add `search_appearance`: `own_title` and `own_description` are true when the term sets that field to non-blank text instead of using the templates, and `noindex` is true when the term's own `seo.robots` contains `noindex` (the taxonomy default is not included).

Entry create, update and autosave (`PUT ...?autosave=1`), the MCP entry tools and `sill entries import` check every
body block against the server's block schemas. A block whose `_type` is not listed below is rejected. On every block
except `image`, `children`, when present, must be an array of spans (`_type`, when present, is `span`) with string `text` and
string-array `marks`, and `markDefs`, when present, an array of objects with string `_key`, `_type` and optional string `href`. Fields not named
here, including `_key`, are kept as they are. A `null` body is stored as `[]`.

| `_type` | Shape |
|---|---|
| `block` | Paragraph, heading, quote or list item: `style`? string, `listItem`? string, `level`? number. The renderers draw `normal`, `h2`, `h3`, `h4` and `blockquote` styles and `bullet` and `number` list items, and show any other value as plain text |
| `image` | See below |
| `video` | Video embed: `url` absolute `https` URL; `title`? and `caption`? strings |
| `gallery` | `images`: non-empty array of image objects with the image block's fields; `caption`? string |
| `divider` | No other fields |
| `table` | `rows`: non-empty array of `{"_key"?:string,"cells":[string]}`; `headerRow`? boolean |
| `button` | Button link: `text` non-blank string; `href` site path or absolute http(s) URL |
| `code`, `codeBlock` | `code`? string, read instead of the span `children` when present; `language`? string |
| `importedHtml` | A block an importer could not convert: `html`? string of at most 256 KiB, the original markup; `blockName` and `attrs`, the source block's name and attributes, are not checked. Review-only: public entry responses (and so the site, feeds and preview links) omit it. Admin entry reads carry `imported_html_count`, and the admin entry list takes `imported_html=true` or `false` |

The schemas are versioned on the server. When a block shape changes, the older version stays registered and a block
that matches any version is accepted, so a body saved under an older shape can still be saved back.

Public entry responses serve only link targets the site can follow: a site path, an absolute http(s) URL or a
`mailto:` address. A `markDefs` entry with any other `href` (such as `javascript:` or `data:`) is left out, along with
its key in the spans' `marks`, so the text stays without the link; a `button` with such an `href` is left out.

An invalid block is a `422` validation problem. Its `errors` entry has `field` `body`, `path` locating the value (for
example `body[2].images[0].src`) and `block_type`, the block's `_type`, omitted when the block has none.

An image block has this shape:

```text
{"_type":"image","_key"?:string,"src":string,"alt":string,"decorative"?:boolean,"caption"?:string,"width":int,"height":int}
```

`src` is a site path starting with `/media/`, as returned by a media upload. Public entry responses fill empty
`alt` and `caption` values from the media library text for the entry language, falling back to the default language;
text saved on the block wins. Set `decorative` to true for a decorative image: its `alt` must be empty and stays empty
instead of falling back to the media library. `width` and `height` are positive pixel sizes.

Translations share a `translation_group`. A caller can attach a new entry to an existing group only
when their role would also let them edit the entry already in that group.

### Redirect rules

A redirect `source_path` is an exact site path or a pattern. A pattern has `:name` segments, each
matching one non-empty path segment, and may end in `/*`, which matches the rest of the path (also
nothing). The target uses `:name` and `:splat` to carry the matched values, only in its path:
`/news/:year/:slug/` to `/blog/:slug/`, or `/docs/*` to `https://docs.example.com/:splat`. An exact
source wins; among patterns the one with the longest text before its first parameter or `*` wins,
then one without `*`. Each redirect reports `match_kind` (`exact` or `pattern`) and `params`.

A redirect also reports `entry_id` when an entry's URL change created it, `created_by` and
`created_by_name` for the user who added it (null when no user did, as for an entry move), and
`hits_30d`, the times the front door served it in the last 30 days. Hits are counted in memory and
written every 30 seconds, so the newest hits show up after the next write.

A redirect applies before the site serves anything at its source, so an editor's rule wins over a live
page. A redirect a WordPress import wrote reports `only_when_missing: true` and applies only where the
site would otherwise answer `404`: a page, file, markdown mirror, language fallback or trailing-slash
redirect at that address is served instead. Updating such a redirect makes it an ordinary rule and
clears the flag.

Create, update, import and bulk create refuse a `301`, `302` or `307` that would send some visitor
in a loop through it (`422`, field `target`): the check follows chains from every rule's source and
target, so a pattern reaching an exact rule counts, and it includes the site's own redirect that adds
a trailing slash, so `/old/` to `/old` is a loop. Redirect writes run one at a time. Create and update
also return a `check` beside `data`: the
[test](#api) result for the source, or for a pattern a sample path with each parameter set to its
name.
