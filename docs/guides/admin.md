# Admin app

The admin app in `admin/` is a React app that signs editors in with the `cms_session` cookie and calls `/api/v1/admin`. This page covers what an editor sees when the session runs out, a page fails to load, or the admin is redeployed while a tab is open.

## Return to the page after sign-in

Opening a signed-in admin page while signed out sends the browser to `/login?redirect=<path>`, where `<path>` is the page's path, query string and hash. Signed out on `/`, the browser goes to plain `/login`.

Every way of signing in returns to that path: a password, a password and a two-step code, and single sign-on with or without a two-step code. When single sign-on still needs a two-step code, the API's callback sends the browser to `/login?sso=two_factor&redirect=<path>`, so the code step returns there too. Choosing **Back** on the code step, or letting it expire, keeps `redirect` on the sign-in page.

The admin keeps a `redirect` value only when it is a path on the admin's own origin. These values fall back to `/`:

- a value that does not start with `/`, such as an absolute URL
- a protocol-relative path (`//host`), a backslash host (`/\host`) or a path whose dot segments resolve to one (`/.//host`)
- the sign-in page itself, in any case, percent-encoded or with a trailing slash (`/LOGIN/`, `/%6cogin`)

A backslash in the query string or hash is sent as `%5C`, because the API's single sign-on start refuses backslashes.

A single sign-on started with a return target on another origin in `OIDC_RETURN_ORIGINS` returns there when no code is needed. When a code is needed, the callback leaves `redirect` out and the code step ends on `/`.

## Page errors

When a route's loader, `beforeLoad` check or component throws, the admin shows a message with a **Retry** button instead of a blank page. An API error shows the `detail` from its problem response. Any other error, apart from a missing chunk after a deploy (below), shows `This page could not be loaded.` and does not show the JavaScript error text. **Retry** reruns the route loaders and renders the page again.

## Reload after a deploy

A deploy removes the old build's JavaScript and CSS chunks. A tab opened before the deploy fails when it asks for one of them, either through Vite's `vite:preloadError` event or a failed dynamic import that reaches the error screen. The admin then reloads the page once, which loads the new build.

The reload time is stored in `sessionStorage` under `cms.chunkReloadAt`, and the admin reloads at most once every 30 seconds, so a chunk that stays missing (the server is down, for example) does not reload the page in a loop. When a second chunk error comes within 30 seconds, or `sessionStorage` is blocked, the admin does not reload. The error screen shows `A new version of the admin is available. Reload to continue.` with a **Reload** button.

## Live preview

The entry editor's Preview pane draws your unsaved edits with the active theme at desktop, tablet and phone widths. Nothing is saved: the draft lives in the memory of one API process and goes when it expires, when you sign out or when the session is revoked.

- **The link is a bearer link.** The pane's address (`/preview/lp_…/`) shows the draft to anyone who holds it for as long as the session that sent it stays signed in, up to 30 minutes after the last send. The open pane sends again every few minutes, so it does not run out while you read. Do not paste the address elsewhere.
- **Limits.** A draft over 512 KB is refused (`413`). One session holds at most 20 drafts, one editor's sessions together at most 8 MiB and the process at most 64 MiB. Past the draft limit that session's oldest drafts are dropped first; past a byte limit that editor's own oldest drafts are, from any of their sessions. Another editor's drafts are never dropped.
- **Several API processes need sticky sessions.** Drafts are not shared between processes, so route the admin's `PUT .../live-preview` and the renderer's preview requests to the same process, or the frame shows "not found".
- If you lose the right to edit the entry while the pane is open, the frame says so (`403`) instead of showing the draft.

