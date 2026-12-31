# Upgrade notes

## Check before you upgrade

Sill has no tagged release yet, so these notes are for anyone who runs an earlier build of `main`. Each point can stop an existing setup from working. The [changelog](../../CHANGELOG.md) lists everything else.

| If you | Before you upgrade |
| --- | --- |
| have very many entries, working drafts or terms | Expect a short pause. Migration 176 replaces the slug checks on those tables with the wider Unicode rule, checks every existing row and locks the three tables for that time; 300,000 entries took under half a second on a development machine. Every slug written through Sill passes the new checks, because the old rule (lower-case ASCII letters, digits and single dashes, at most 200 bytes) is a strict part of the new one; only a row written straight into the database with a longer or malformed slug would stop the validation, and the error names it. |
| manage users with a scoped or OAuth token | Use a token without scopes, or a signed-in administrator. A scoped token gets `403` when it creates, invites or reactivates a user, changes a role or publishing permission, or changes the sign-in, session, two-step or password policies. It can still list, deactivate and delete users and revoke invites. |
| read the `role` of people or invites in a script | Expect other values than the four built-in roles once an administrator makes [custom roles](../reference/api.md#custom-roles), and an empty `role` on a used or revoked invite whose role was deleted. `GET /api/v1/admin/users?role=` with a role that doesn't exist now answers `200` with an empty list, not `422`. |
| reset someone's two-step verification with a token | Do it on the **Users** page. `DELETE /api/v1/admin/users/:id/two-factor` answers `403` to every token, and needs the administrator's own password in the body. It now also works while the person's codes still work, and removes their passkeys. |
| use a session cookie of a trusted browser in an API client | Handle `403` with problem code `second_step_required` before creating or rotating an API token, approving an OAuth app, changing the password or email, deleting the account, resetting someone's two-step verification or sending their password reset, saving the sign-in, session or password rules, creating or inviting a user, starting a WordPress import, resending or renewing an invite link, changing someone's role or publishing permission, reactivating a user, creating or changing a custom role, or downloading a backup. Send `password` with a current `code` or a `passkey` assertion to `POST /api/v1/admin/session/proof` (`password` alone when the person has neither), then send the first request once more with the same body and `Idempotency-Key`. The proof lasts ten minutes on that session. |
| start WordPress imports with a scoped token | The import no longer creates author accounts. It lists the authors in `account_follow_up`; an import that an administrator starts creates them. |
| connect an MCP client that sends several calls in one request | Send one call per request. `/mcp` answers `400` to a list. Only protocol version 2025-03-26 has such lists. |
| retry create requests with `Idempotency-Key` | A key used before the upgrade answers `422` for the rest of its 24 hours. Check whether the first request created the item before you send it with a new key. |
| send large requests | A route that takes no file accepts 3 MiB. An entry body can have 2 MiB of JSON, and as much again in the addresses of its links, counted once for every piece of text in a link. Its texts can insert 1,000 globals. The `seo` object can have 64 KiB. A larger stored entry stays published, but can't be saved until it is smaller. |
| read entry texts with MCP `list_entries` | Read an entry whose answer has `body_omitted` true with `get_entry`. `list_entries` counts bodies, `seo` objects, excerpts and custom fields toward 1 MiB in list order; the first entry whose text does not fit, and the entries after it, carry no `body` or `fields`, while `seo` and `excerpt` stay. |
| scheduled entries with `sill entries import` | Schedule them again in the admin. An entry without a recorded scheduler goes back to draft when it is due. |
| sign in with OpenID Connect | The issuer needs `https`, unless it runs on the same machine. The token and key addresses of a provider on another host can't be on the server itself. |
| have a query or a fragment in `SITE_URL` | Remove it, or the API does not start. |
| restore backups from the admin | Install `psql` on the server, of the same major version as `pg_dump` and `pg_restore`. The Docker image has it. |
| store media in a bucket | The bucket has to support `CopyObject` and the `If-None-Match` header. AWS S3, R2 and MinIO do. No new permission is needed. |
| have, or had, a language switched off, or chose a homepage in Settings | Nothing. The upgrade removes redirects that moved entries left outside the prefix of a language that is still switched off. After it, save **Settings** once: that removes a redirect that a moved entry left at the root of a language with a chosen homepage. Then open **Redirects** and look for others, marked *auto: created when an entry moved*, whose source is the address of a live page, such as one of an entry whose language you changed or switched on again. Delete those. The mark is gone once the entry is deleted. If you publish to static files or use a CDN, publish the site again. |
| send webhooks | Stop every old server before the first new one starts. The first start encrypts the stored secrets with a key derived from `SESSION_ENCRYPTION_KEY`, and an older server then signs with an empty secret. Backups from before the upgrade hold the secrets as plain text: change them if other people can read those backups. |
| use a `SESSION_ENCRYPTION_KEY` the start check refuses | The server does not start, with `SESSION_ENCRYPTION_KEY is too easy to guess; use a long random value` in the log. Make a new key with `openssl rand -hex 32` and put it in the environment. A character run, keyboard row or common word is refused only when that one piece is at least half as long as the key; a repeated pattern and fewer than four different characters are always refused. Afterwards [change the signing secret](../guides/webhooks.md#change-the-signing-secret) of every outgoing webhook. If your value is not the output of a random generator, even one the check accepts, replace it with a long random value from `openssl rand -hex 32`, then change the signing secret of every outgoing webhook. |
| use a `TOTP_ENCRYPTION_KEY` the start check refuses | The server does not start, with `TOTP_ENCRYPTION_KEY is too easy to guess; use a long random value` in the log. A new key can't read the saved authenticator secrets, so follow [the steps for this key](#replace-a-totp_encryption_key-the-start-check-refuses) **before** you upgrade. |
| run the API on a host that starts the new server before it stops the old one, such as Railway | Stop every old server before the first new one starts, also when the update has no migration. Old and new servers take different locks for scheduled addresses and for mail reports. Side by side, they could accept two scheduled changes for one address, or for one language of a translation group, and the later one fails when it goes live; and a returned mail could stay without its mark in the list of mails that were not delivered. |
| have managed redirects with non-Latin letters or percent codes in the source | Open **Redirects** after the upgrade. A rule that never matched because of its spelling now applies, and two rules that turn out to lead to each other send visitors in a loop until you change one. The redirect test shows it. |
| changed the session times | **Allow people to stay signed in** starts off, so your times still hold for everyone. Turn it on under **Security** if you want it. Where the times are still the default it starts on. |
| set the session times with a script | Send `allow_keep_signed_in` too. Without it the choice stays as it is, and shorter times alone don't end sessions that people chose to keep. |
| publish a static export behind a strict `Content-Security-Policy` | Allow `script-src 'self' 'wasm-unsafe-eval'` and `connect-src 'self'`, or the search page can't search. [Hosting](../guides/hosting.md) explains both. |
| run your own theme | Don't read the query on any page except the search page: it is empty there now. Don't send a `POST` to a site address. |
| have `PAGE_CACHE_TTL` in the API's environment, as every copy of the older `.env.example` does | Nothing, if you want to keep that one lifetime for every page. Remove the line to get the new [lifetime of each kind of page](../guides/caching-and-publishing.md#cache-lifetimes), such as one hour for entries. |
| save the site settings with a script that sends back what it read | Remove `cache_lifetime_default_seconds` before you send them, as you do with the other read-only fields. `PUT /api/v1/admin/settings` answers `422` to it. |
| have a CDN that Sill purges by tag, and no `PAGE_CACHE_TTL` | The CDN keeps entry pages for one hour instead of one minute. Purges remove what a publish changes, but not what a new theme or renderer changes: after you deploy one, use **Clear cached pages** in **Publishing**. |
| have several hundred thousand links in your entries | Upgrade while nobody edits. While migration 154 goes through the links, a save on a server that still runs waits, and after 10 seconds it answers `500`. Nothing saved before is lost, and saving again works. |
| change two-step verification or passkeys with your own client | In a session that a trusted browser signed in, send the current password with a current `code` or a `passkey` assertion to the routes for setting up the authenticator app, turning it off, new recovery codes, and adding or removing a passkey. The password alone is `401` there, unless the person has neither an app nor a passkey; outside such a session the proof stays as it was. |
| run single sign-on with your own sign-in page | The callback can now return `sso=two_factor_app`, beside `two_factor` and `two_factor_passkey`. Ask for a code from the authenticator app and offer no recovery code: the server refuses one there. |
| sign in with your own client | Read `method` in the `202` of `POST /api/v1/admin/session`: with `passkey`, continue with the passkey routes instead of a code, and send `"second_step": true` to `POST /api/v1/admin/session/passkey/finish`, so that a passkey of another account is refused. When `setup_required` is also true, first add the passkey with `POST /api/v1/admin/security/passkeys/register/begin` and `register/finish`, then continue the same way. An administrator who stops counting passkeys as a second step makes `session/passkey/finish` answer `202` as well. `POST /api/v1/admin/session/two-factor` can answer `202` too: the code of an app that no longer counts was right, and the passkey set-up in the answer is next. Offer a recovery code only while `can_use_recovery_code` is true. |
| require two-step sign-in and have people with only a passkey | Nothing. When their days are over, sign-in now asks for that passkey after the password. Before, it told them to set up an authenticator app. |
| declare a content type field with the key `comments_closed` | Give the field another key and add `Was("comments_closed")`, as in [Rename a field](../guides/content-types.md#rename-a-field). The key is reserved now, and the API does not start with it. A content type with that key needs another key too; move its entries first. |
| run several API servers | Each opens up to 20 database connections. Set `pool_max_conns` in `DATABASE_URL` when that is more than the database allows. |

## Replace a `TOTP_ENCRYPTION_KEY` the start check refuses

The start check refuses the same kinds of value as for `SESSION_ENCRYPTION_KEY`: a repeated pattern, fewer than four different characters, and a character run, keyboard row or common word that is at least half as long as the key. It checks the key also while `TWO_FACTOR_ENABLED` is off. If nobody has ever set up an authenticator app, replace the value and upgrade.

Otherwise, know what a new key does. It can't read the saved authenticator secrets, and no command re-encrypts them. A code from the app answers `409` `two-step verification key changed` until the person sets the app up again. Recovery codes and passkeys keep working.

While the old version still runs:

1. Ask everyone who uses an authenticator app to have unused recovery codes at hand. Whoever isn't sure can use **Generate new recovery codes** on their account's security page. Each code signs in once. Whoever may go without the app can **Turn off** it now instead, and set it up again after the upgrade.
2. Make sure one administrator can get in afterwards, with a recovery code or a passkey, or that someone can run `sill user reset-two-factor <email>` where the database is reachable.
3. Make the new key with `openssl rand -hex 32`.

Then stop every server, set the new key on all of them and start the new version.

After the upgrade, each person who still has the old app entry signs in with their password and a recovery code, or with a passkey. A browser they trust doesn't ask for either. There, someone without a passkey first chooses **Remove all** under **Trusted browsers** on **Account security**, then **Sign out**, and signs in again with **Use a recovery code**. Then they **Turn off** the authenticator app and set it up again. When their role requires two-step verification, an administrator uses **Reset two-step verification…** on the **Users** page instead; administrators can do this for their own account too. A reset of someone else also removes that person's passkeys. Before you reset someone, make sure the request really comes from that person. After the reset, their password alone opens the account, unless their role needs a second step and their days are over ([Help someone who lost their device](../guides/admin.md#help-someone-who-lost-their-device)). Whoever has no recovery code and no passkey needs the same reset. So does a person whose only method is an authenticator app that your two-step rules no longer count, because a recovery code can't stand in for it.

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
