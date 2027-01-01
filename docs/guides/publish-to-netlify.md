# Publish a static site to Netlify

Netlify serves Sill's exported files while Sill runs the editor and builds. An empty site must already exist at Netlify: Sill does not create it. Publishing replaces the site's files, including removing files absent from the new build.

The upload is tested against Netlify's published API description with a local stand-in. It has **not yet been tried with a real Netlify account**.

## Create the site and key

1. Create an empty site at Netlify and copy its site id (also called App ID or Project ID) and HTTPS address.
2. In your Netlify user settings, open **Applications > Personal access tokens** and choose **New access token**.
3. Give the token a description and an expiry date. Copy it while Netlify shows it.
4. If the team requires single sign-on, sign in to that team through it and grant the token access to it when creating the token.

A key acts for the person who created it. It reaches everything in every team they belong to, except teams that require single sign-on and that they did not allow; it cannot be restricted to one team or to publishing this site. Resetting the Netlify password invalidates all earlier keys. After a reset or expiry, create a replacement and replace the saved key in Sill.

A site that prevents non-Git production deploys cannot receive Sill uploads. Sill checks the site's `prevent_non_git_prod_deploys` flag and refuses it without creating a test deploy. Unlock publishing at Netlify if a deploy reaches ready but does not become the published deploy.

## Configure Sill

Use a checkout with Go, Bun, the site dependencies, and PostgreSQL, as in [Publish to Cloudflare Pages](publish-to-cloudflare-pages.md#configure-and-start-sill). The one-container image also includes the static builder. The separate API image does not.

Set `SITE_RENDER_MODE=static`, `PUBLISHERS=static,pages`, `STATIC_OUTPUT_DIR=./data/site`, and `WEB_DIR=../web`. Set `SITE_URL` to the site's public HTTPS address, and `CMS_MEDIA_URL` to the local front door so builds can read new uploads. Keep `SESSION_ENCRYPTION_KEY` unchanged: it protects the saved key.

No Netlify environment setting is needed. An existing Cloudflare environment connection still wins over the saved connection; remove that environment configuration to use Netlify.

## Connect on the Publishing screen

Sign in to Sill as an administrator after [configuring Sill](#configure-sill).

1. Open **Publishing** and choose **Connect Netlify** under **Connect a host**.
2. Follow the key steps in the dialog: open **User settings > Applications > Personal access tokens** at Netlify, choose **New access token**, and give it a name and an expiry date. If a team requires single sign-on, allow the token for that team. The key reaches everything in every team you belong to, except teams that require single sign-on and that you did not allow; Netlify offers no narrower one.
3. Paste the key and choose **Check key**. No account ID is needed. Sill keeps the key in the field if the check fails, with the error above the form or beside the field.
4. When Netlify accepts the key, choose the site and **Connect**. The list shows each site's address, and no site is chosen for you: publishing replaces what is online at all of that site's addresses. If the account has no site, create an empty one at Netlify, then choose **Check again**.
5. Choose **Publish now**. The first successful publish by hand turns on **Publish changes automatically**; you can switch it off on the card.

The Netlify card shows publishing progress and explains failures with a next step. **Replace key** opens a dialog for a replacement Netlify token; **Disconnect** deletes the saved key and stops uploading, but leaves the published copy at Netlify. After either one, delete the old token at Netlify too if it is still active: neither step ends it there, which matters most when it may have leaked.

## Connect through the API

Use an administrator session with fresh second-step proof. Scoped API tokens and OAuth tokens cannot submit publishing keys. The [API reference](../reference/api.md) describes authentication and version preconditions.

1. Send `POST /api/v1/admin/integrations/publishing/test` with `{"kind":"netlify","key":"<personal-access-token>"}`. Do not send `account_id`, or leave it empty. The response lists sites as `{id,name,address,production_branch}`. Netlify has no required production branch here.
2. Send `PUT /api/v1/admin/integrations/publishing/connection` with `{"kind":"netlify","key":"<personal-access-token>","project":"<site-id>"}`. Use the returned **id**, not the site name. The response's `project` is the display name and `project_id` is the site id. The key is saved encrypted and never returned.
3. Publish once by hand through Sill's publish action. The first successful manual publish enables automatic publishing. A changed or removed connection before upload prevents the queued publish from reaching a different site.

Use `POST /api/v1/admin/integrations/publishing/connection/test` to retest. To replace a key, send `POST /api/v1/admin/integrations/publishing/connection/replace-key` with `{"key":"<new-key>"}` and an `If-Match` header containing the quoted connection `version` from the latest status response. Settings writes and disconnects also require that version.

After restoring a backup, publishing remains off until the connection has been checked and enabled again. If the encryption key changes, replace the saved token.

## Limits and retries

Netlify permits 3 API deploys a minute and 100 a day. Sill leaves at least 20 seconds between deploy starts. A 429 records a fixed reason and keeps the collected changes for automatic retry. It uses `X-RateLimit-Reset`, clamped to 1 minute through 1 hour, or 15 minutes without a usable header. This does not consume a normal job attempt or prevent publishing by hand.

Netlify also permits 500 requests a minute. A large first publish reaches that limit; Sill then waits for the next minute and goes on with the same deploy, within the five minutes an upload may take.

Temporary GET and file PUT failures are retried a few times. Creating a deploy is not blindly retried, because it may already have succeeded. File content is hashed and streamed; unchanged content is not uploaded again. A build changing beneath the upload fails instead of sending bytes with a different digest. File names containing `#` or `?` are refused before any request.

## Redirects and headers

Sill translates `_redirects` only in the Netlify upload; the local build stays unchanged:

- 307 becomes 302, as Netlify does not support 307.
- Active rules before the import fallback section get `!` so redirects win over existing files. Import fallback rules stay unforced.
- Rules that only add or remove a trailing slash are omitted, including wildcard forms, because Netlify treats those addresses as identical and forcing the redirect would loop.
- Comments remain, and literal special characters are percent-encoded where needed.

`_headers` is uploaded unchanged. Netlify's documentation says these custom header names are typically ignored: `Accept-Ranges`, `Age`, `Allow`, `Alt-Svc`, `Connection`, `Content-Encoding`, `Content-Length`, `Content-Range`, `Date`, `Location`, `Server`, `Trailer`, `Transfer-Encoding`, and `Upgrade`. `Set-Cookie` may be overridden by Netlify's cookie handling. Use redirects instead of a `Location` header.

## Disconnect

Read `GET /api/v1/admin/integrations/publishing` for the latest connection version, then send `DELETE /api/v1/admin/integrations/publishing/connection` with its quoted version in `If-Match`. This requires an administrator session with fresh second-step proof. It deletes the saved token and stops uploads. It does not delete the copy at Netlify, earlier deploys, or the token at Netlify: remove those there if needed.

Switching Sill to live mode also stops uploading without deleting the Netlify copy. Pages unpublished afterwards remain in that copy until you replace or remove it.

Netlify serves files, not Sill's editor, draft previews, or comment handlers. See [Comment forms in static mode](hosting.md#comment-forms-in-static-mode) for a separately reachable interactive origin. New builds require Sill to be running; the uploaded copy remains available while it is off.
