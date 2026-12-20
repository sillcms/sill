# Changelog

Notable changes to Sill, newest first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Sill has no tagged release yet, so everything is under Unreleased.

API compatibility follows [docs/api/versioning.md](docs/api/versioning.md): additive changes land inside `/api/v1` and `/api/public/v1`, and a breaking change gets a new versioned path. A breaking change that skips that overlap is listed under Removed or Changed with a link to its migration in [docs/api/upgrading.md](docs/api/upgrading.md).

## Unreleased (early access)

### Added

- **Releases:** group entries and publish them together, schedule a release, recover from a failed scheduled run, compare a changed entry with its pinned version, and share a preview link for a whole release. In the admin: a Releases list and release detail, and "Add to release" in the entry editor with Undo. The publishing calendar shows scheduled releases with their entry count, next to scheduled posts and changes.
- **Editorial review:** send for review, approve or request changes, comment threads anchored to text, a Require approval setting that gates publishing, assignments, and an editorial board.
- **Publishing page in the admin:** deploy history with who made each change and what it was, run a past deploy again, republish, clear cached pages by address, and manage deploy hooks.
- **Analytics:** connect a Plausible site, a visits summary and top pages on Home, and the site's script settings.
- **Media:** replace a file in place while keeping its id, text and address; versioned resized-image URLs after a replace; a usage index with an unused filter; folders and search in the media picker; focal points.
- **WordPress import:** posts, pages, authors, categories and tags; media; navigation menus; permalinks preserved with 301 redirects; Gutenberg blocks converted to Portable Text; scans run in resumable passes.
- **Admin screens:** Home dashboard, review screen comparing a draft with the live entry, account security for two-step sign-in and passkeys, site settings, languages, invites, and the redesigned entry list, entry editor and media library.
- **Accounts:** user invitations, password reset and change with policy rules, and single sign-on with OpenID Connect.
- **Invitations:** join from an invite with single sign-on when the provider's verified email matches the invite, and ask the inviter for a new invite when the link has expired.
- **SEO and AI search:** the entry editor's SEO tab lists SEO issues and updates as you type. Site settings store the AI usage policy, allow and block rules per AI crawler, and switches for agent surfaces and JSON-LD (`agent_settings` in the admin and public settings APIs). On the Settings → Agents tab an administrator sets the three AI usage switches (AI search, AI input, AI training) and allows or blocks each AI crawler, sees the server default when nothing is stored (the read-only `ai_policy_default` in the settings API; a client that sends a GET response back in a PUT must drop it), and checks that the site's agent files can be reached. Its "Search and AI search" section lists the published entries with something to fix, with a filter and count per problem, and opens each one in the editor on its SEO tab; editors and authors open it at `/settings/agents`. In its Previews section administrators see a published entry as a search result and a social card, with the JSON-LD and Markdown copy the public site serves for that entry and the site-wide `llms.txt`. The API fetches those three from `SITE_URL` through `GET /api/v1/admin/agents/preview` (`settings:manage`; no redirects, at most 256 KB). Settings → Agents also switches Markdown copies, `llms.txt`, `llms-full.txt`, `AGENTS.md`, `sitemap.md`, each JSON-LD type and search for agents on or off. The public site follows the stored policy in `robots.txt`, the Content-Signal header and `tdmrep.json`, falling back to the `SITE_AI_*` environment settings.
- **AI usage for one page:** an entry's `seo.ai_usage` overrides the site's AI search, AI input and AI training choices for that page; the page and its Markdown copy send the resulting Content-Signal header. The editor's SEO tab sets each use to Follow the site, Allow or Don't allow; Follow the site clears that use's override, and the site's value is shown next to it for editors who can read site settings. See [Override the policy for one entry](docs/guides/ai-policy.md#override-the-policy-for-one-entry).
- **Agent readiness on Settings → Agents:** an administrator runs 15 checks against the live site at `SITE_URL` and sees a score out of 100, with the checks grouped by purpose, what each one means and how to fix a failure; **How to fix** takes you to the setting when it is on the same screen. One run a minute across all administrators, and the last result is kept in memory until the API restarts (`POST /api/v1/admin/agent-readiness/run`, `GET /api/v1/admin/agent-readiness`, `settings:manage`). The screen also explains Cloudflare's four agent features (Search for Agents, Markdown for Agents, AI Crawl Control and Pay per crawl) with what each costs, its risk and its sources. See [Check agent readiness](docs/guides/ai-policy.md#check-agent-readiness).
- **Signed bots:** the front door tracks the bots whose Web Bot Auth signature verifies on a public request, with first and last seen, a request count and the outcome of the last request; no address or header is stored. `GET /api/v1/admin/signed-bots` lists the last 30 days (`settings:manage`), and a Signed bots card on Settings → Agents shows them. A bot's name is the host of its own key directory, so the admin labels it unverified.
- **Page builder:** pages can be built from seven section types (hero, columns, cards, call to action, FAQ, quote and logos). The entry editor shows each section as a card you can add, drag or move with the keyboard, duplicate, collapse, hide from the site, and link to directly through its anchor; deleting a section with content asks first and can be undone. Sections render in the three bundled themes, in static builds and in the Markdown copy for agents, and the public API returns them, and the page's structured data combines the visible FAQ questions and answers. Hidden sections stay in the editor and are left out of the rendered page, the Markdown copy, search and the public API. See [the page sections guide](docs/guides/page-sections.md) and [the API reference](docs/reference/api.md).
- **Rate limits for search and saves:** the API accepts 60 public search requests a minute per client (`PUBLIC_SEARCH_RATE`), 120 admin search requests a minute per user (`ADMIN_SEARCH_RATE`) and 120 entry creates, saves and autosaves a minute per user (`ENTRY_SAVE_RATE`) by default; `0` means unlimited, and each API instance counts on its own. A refused request gets `429` with `Retry-After` and the `RateLimit` headers. Searches that come through the site's own front door are limited per visitor there, and the API does not count them again. See [Configuration](docs/reference/configuration.md).
- **Search for agents:** with `agent_settings.surfaces.search_for_agents` turned on (off by default), the site answers `GET /.well-known/search?q=&lang=` with the public search's published-only results, sharing its cache and rate limits, and `/.well-known/api-catalog` lists the address. Off, it answers `404`. See [Search for agents](docs/reference/public-api.md#search-for-agents).
- **Site check API:** `GET /api/v1/admin/seo-check` lists the published entries in active languages that have something hurting them in search or AI answers (missing or long SEO title and description, missing excerpt, image alt text or share image, left out of the sitemap or `llms.txt`, a noindex page linked from a menu), with counts per flag. It needs `entries:read`; a caller without permission to edit every author's entries sees only their own, in the list and the counts.
- **Shared page cache** on Redis or Valkey for more than one API instance.
- **Trash retention:** trashed entries are deleted after 30 days, with a countdown in the admin.
- **MCP:** a `search_entries` tool over the entry full-text index.
- **Guides:** server requirements for each service and deployment size.

### Changed

- The API now reads `SITE_NAME` (default `Sill`), as the site does, to check page titles. A custom name must be set on both the API and the site services.
- `SITE_NOINDEX=1` now wins over a custom `robots.txt` stored in Site settings: the site serves `Disallow: /` and `X-Robots-Tag: noindex, nofollow`. Set it on both the API and the site services.
- A static export now serves the stored custom `robots.txt`, as server mode does.
- The API refuses to start when `SITE_AI_SEARCH`, `SITE_AI_INPUT` or `SITE_AI_TRAIN` is set to a value other than `yes` or `no`, as the site renderer already did. An empty value takes the default.
- When the stored `agent_settings` can't be read (wrong type, or JSON `null`), the public settings leave the whole field out, so the site uses its defaults instead of the route failing.
- The public site now follows the stored `agent_settings` switches: a markdown copy, `/llms.txt`, `/llms-full.txt`, `/sitemap.md` or `/AGENTS.md` that is switched off answers `404`, and each JSON-LD node type (`WebSite`, `Organization`, the article node, `BreadcrumbList`) can be left out. With markdown copies off, entry pages drop the markdown `Link` header and a request for `text/markdown` gets the HTML page. Every switch is on unless stored settings turn it off. See [AI usage policy](docs/guides/ai-policy.md#switch-agent-files-and-structured-data).
- New row IDs are time-ordered v7 UUIDs, except media rows created by a signed upload, which keep random IDs so the upload address can't be guessed.
- Signed-in and preview responses are always private, and private responses strip CDN-specific cache headers.
- Resized images are cached for a year (`max-age=31536000`).
- Page responses send `stale-if-error`, so a CDN can keep serving a page while the front door answers with errors or not at all.
- Edit, status, assignee and delete routes for a single entry accept a token with only the matching `_any` scope, as bulk actions already did.
- `GET /api/v1/admin/session` also returns `capabilities` and `edits_own_published`. The admin decides which actions to show from them (preview links, each Publishing page section, Quick edit) instead of from role names, so it matches what the API allows for that role and token.
- Adding an entry that is already in a release keeps its pinned version and returns `created: false`; to pin the latest version, use `PUT` with `{"use":"latest"}`. The release detail also returns `can_publish`, and `GET /api/v1/admin/entries/:id/releases` lists the releases that hold an entry.
- Each upload is stored under its own new storage key, so a file recreated with the same id never shares a key with the one it replaced.
- Saving an entry body over the limits returns `422` with the field path: at most 2,000 top-level blocks, and 3,000 items across the whole body, counting nested blocks and call-to-action buttons. Within sections: 3 columns of up to 200 blocks each, 6 cards, 2 hero buttons, 100 FAQ items with up to 20 blocks per answer, and 100 logos. A WordPress import lists a post over the limits in the import report's `entry_errors` and imports the rest.
- The API's rate limiters (sign-in, password reset, invitations, two-step sign-in, passkeys, single sign-on, cache purge and the new search and save limits) each track up to 100,000 clients individually; further clients share 1,024 overflow buckets. The front door's own limits are unchanged.

### Removed

- **Breaking:** the private build API `/api/v1/public` and the `PUBLIC_TOKEN` setting. Read content from the public API at `/api/public/v1` instead; see [Removed `/api/v1/public` and `PUBLIC_TOKEN`](docs/api/upgrading.md#removed-apiv1public-and-public_token).

### Security

- Two-factor secrets use a key derived with a purpose label, and secrets sealed with the legacy key are re-sealed at startup.
- Restoring a backup and turning off Require approval need a browser session, not an API token.
- The reset-password page removes the token from the address bar.
- Secrets in the server configuration stay redacted when the configuration is encoded as JSON or logged whole.
- An invite from an administrator who was demoted while the request ran is refused.
- `GET /api/v1/admin/session` returns `can_publish`, the caller's effective permission, and the editor hides Publish, Publish now and Schedule when publishing was withdrawn from the user or their token lacks a publish scope.
- Demoting an administrator revokes the pending invites they sent. On upgrade, pending invites sent by users who are no longer administrators or are deactivated are revoked.
- Single sign-on from an invite is refused if the invite link was replaced after the sign-in started.
- Deleting a media file removes the stored object and purges caches in a retried job queued with the delete, so a storage failure no longer leaves the file publicly reachable while the API reports it deleted.
- A cache clear that runs in the same deploy batch as a media re-purge stays retryable, so a failed publish no longer leaves its addresses cached.
