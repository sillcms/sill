# Control AI use of public content

Configure how automated AI services may use the public site. The renderer applies one policy consistently to `robots.txt`, HTML and Markdown response headers, static-host headers, and the TDM Reservation Protocol endpoint.

## Choose the allowed uses

Each use is a yes-or-no switch. The site takes each switch from the first of these that sets it:

1. The stored agent settings (`agent_settings.ai_policy` in `PUT /api/v1/admin/settings`: `search`, `ai_input`, `ai_train`).
2. The environment variable (`SITE_AI_SEARCH`, `SITE_AI_INPUT`, `SITE_AI_TRAIN`).
3. The built-in default.

Settings → Agents sets the stored values: a switch per use and a rule per crawler. A switch with nothing stored says "Following the server default" and shows the value from the environment.

Set each policy variable to `yes` or `no`:

- `SITE_AI_SEARCH` controls search use. It is published as `search=` in Content-Signal, which covers ordinary search indexing as well as AI search, so `no` asks every compliant search engine, Google included, not to use the pages for search. It also blocks the AI search crawlers listed in `web/src/lib/aipolicy.ts`.
- `SITE_AI_INPUT` controls agents that fetch a page for a user's request.
- `SITE_AI_TRAIN` controls crawlers that collect content for model training.

The defaults allow AI search and user-requested access while reserving training use. An unset or empty variable takes its default. The server-mode renderer exits at startup (`node start.mjs`) on any other value than `yes` or `no`; a static build fails.

For example, this policy keeps the defaults explicit:

```dotenv title=".env"
SITE_AI_SEARCH=yes
SITE_AI_INPUT=yes
SITE_AI_TRAIN=no
```

## Rules for one crawler

`agent_settings.ai_crawlers` maps a crawler's user agent to `allow` or `block`, and that rule wins over the crawler's purpose. For example, `{"GPTBot": "block"}` with training allowed blocks GPTBot alone. When a training crawler is `allow` while the site-wide training setting is `no`, the rule lifts only that crawler's `Disallow` in `robots.txt`; `Content-Signal` and `tdmrep.json` keep the site-wide training setting. The names are the user agents listed in `web/src/lib/aipolicy.ts`; the API refuses any other.

A non-empty stored `robots_txt` replaces the whole `/robots.txt`, policy lines included.

## Override the policy for one entry

An entry can set its own value for any of the three uses in `seo.ai_usage` (`search`, `ai_input`, `ai_train`, each `true` or `false`; see the [API reference](../reference/api.md)). A value the entry sets wins over the site value in either direction; a use the entry leaves out follows the site. For example, `{"ai_train": false}` on one post while the site allows training sends `Content-Signal: search=yes, ai-input=yes, ai-train=no` on that post's page and its `.md` copy, and every other page keeps the site value.

In the admin, the editor's SEO tab sets these under "AI usage for this page", with the entry's own type in place of "page": each use is "Follow the site", "Allow" or "Don't allow", and "Follow the site" names the site value when you may read the site settings. Choosing "Follow the site" for every use removes `seo.ai_usage` from the entry.

An entry can also allow a use the site reserves: `{"ai_train": true}` on a site with training off sends `ai-train=yes` for that page. The site check does not flag that case yet (#679).

Only the page and its Markdown copy change. `robots.txt`, `tdmrep.json` and every other response keep the site policy, because `robots.txt` cannot express a per-page signal. In server mode the renderer sets the header on the page it rendered. A static build adds one block per overriding page to `dist/_headers`, including the pages a language shows by fallback from a default-language entry, for example:

```text title="dist/_headers"
/blog/no-training/
  Content-Signal: search=yes, ai-input=yes, ai-train=no

/blog/no-training.md
  Content-Signal: search=yes, ai-input=yes, ai-train=no
```

The front door applies such a block only to the one file its path names, and reads nothing from it but `Content-Signal`. A block spells an address in another script percent-encoded, in UTF-8 with uppercase hex, as the site's canonical addresses do: the page at `/blog/café/` has the block `/blog/caf%C3%A9/`. The front door decodes it to the file name. It ignores a path with a pattern (`*`, `:name`), with any character other than ASCII letters, digits, `-`, `_` and `%XX` escapes (and the `.md` ending), or with an escape that decodes to invalid UTF-8, `/`, `\`, `%`, a dot segment or a control character. With no entry setting `ai_usage`, `_headers` is the same as before.

A host that applies `_headers` itself (rather than the front door) adds a page block's headers to the `/*` block's, and may join the two `Content-Signal` values; check how your host merges headers before relying on per-entry values there.

## Switch agent files and structured data

`agent_settings.surfaces` and `agent_settings.json_ld` turn parts of the public site off. Every switch except `search_for_agents` is on unless the stored settings turn it off; no environment variable sets them. Settings → Agents has a switch for Markdown copies, `llms.txt`, `llms-full.txt`, `AGENTS.md`, `sitemap.md`, each JSON-LD type and search for agents, each with a note on what turning it off does; when the admin knows the site URL, the `llms.txt`, `llms-full.txt`, `AGENTS.md`, `sitemap.md` and search switches link to the live address. They save through the same form as the AI usage policy, so a stale save is refused, and only users with the `settings:manage` capability see the tab's controls.

| Switch | When off |
| --- | --- |
| `surfaces.markdown_copies` | Every `.md` copy of an entry answers `404`. Entry pages lose the markdown `Link` header and `Vary: Accept`, and a request that prefers `text/markdown` gets the HTML page. `/llms.txt` and `/sitemap.md` link the HTML pages, and `/AGENTS.md` drops its entry markdown section. |
| `surfaces.llms_txt` | `/llms.txt` answers `404`, and `/AGENTS.md` stops listing it. |
| `surfaces.llms_full_txt` | `/llms-full.txt` answers `404`, and `/AGENTS.md` stops listing it. |
| `surfaces.sitemap_md` | `/sitemap.md` answers `404`, and `/AGENTS.md` stops listing it. |
| `surfaces.agents_md` | `/AGENTS.md` answers `404`. |
| `json_ld.website` | Pages leave the `WebSite` node out of their JSON-LD. |
| `json_ld.organization` | Pages leave the `Organization` node out, and the `WebSite` and article nodes drop their `publisher` reference to it. |
| `json_ld.article` | Pages leave the `BlogPosting` or `WebPage` node out. |
| `json_ld.breadcrumbs` | Pages leave the `BreadcrumbList` node out. |

A save applies a switch the same way as the policy: it purges the `site` tag, so the front door renders the files and pages again, and in static mode the rebuild leaves out the files that are off.

### Search for agents

`surfaces.search_for_agents` is the one switch that is off unless the stored settings turn it on. When on, the site answers `GET /.well-known/search?q=<words>&lang=<code>` with the same published-only results as the public search, and `/.well-known/api-catalog` lists the address; when off, the address answers `404` and the catalog leaves it out. It shares the public search's cache and rate limits, so turning it on adds no load beyond more searches. A save applies it as soon as its purge reaches the front door. The [public API reference](../reference/public-api.md#search-for-agents) has the details.

## Check agent readiness

The readiness section at the top of Settings → Agents checks the live site at `SITE_URL` and scores the 15 checks that need only HTTP. Only users with the `settings:manage` capability see it. Before the first run it says "Not run yet"; select **Run**. After a run it shows the score out of 100, how many checks pass, when the run happened and the address it checked. The score is the share of passing checks, rounded to a whole number.

Each check shows pass or fail, what the run saw, what the check means and, for a failure, how to fix it. The checks are grouped under "What agents may do", "What agents can read" and "What agents can do". When the fix is a setting on the same screen, **How to fix** scrolls to that setting's card and focuses it. When the fix is outside that screen, such as in the front door, CDN, firewall or theme, the failure shows the fix text without a link.

Select **Run again** after changing a setting or the site. The button shows "Running…" while the scan runs. One run a minute is allowed across all administrators; an early retry says how many seconds to wait. A run can also be refused when `SITE_URL` is unusable or, in production, points at a private address; the screen shows the server's message. The last result is kept in memory until the API restarts. The [API reference](../reference/api.md) has the endpoints' response fields, limits and errors.

## Find entries to fix

"Search and AI search" lists the published entries whose page hurts search results or AI answers, from `GET /api/v1/admin/seo-check` (the flags are listed in the [API reference](../reference/api.md#site-check-flags)). It says how many entries to fix, has a filter for each problem with its count, and lists each entry's title, language, type and problems, 25 to a page. Select a row to open the entry in the editor with its SEO tab showing. An entry leaves the list once a published change fixes it.

The list needs the `entries:read` capability, not `settings:manage`, so editors and authors, who have no Settings menu link, open it at `/settings/agents`, where it sits below the note that only administrators manage settings. Authors and contributors see only their own entries. A session without `entries:read` sees why instead of the list.

## Preview what agents read

The Previews section at the bottom of Settings → Agents shows how one published entry looks from outside. Pick an entry, then a tab:

- **Search result** and **Social card** show the search title, description and share image as the entry's SEO tab sets them, with the same fallbacks: the entry title and the language's tagline.
- **JSON-LD** lists the types in the page's `application/ld+json` graph and the JSON itself. It shows what the public site serves now, so a type switched off above appears absent once the site has picked up the change.
- **Markdown copy** shows the entry's `.md` copy, and **llms.txt** the site's `llms.txt` for the language you pick.

The last three ask the public site through `GET /api/v1/admin/agents/preview`, so they show what `SITE_URL` serves now, with the status it answered. A file switched off in the stored settings says "Switched off in Agents settings", a site that does not answer says "Not reachable", and a file over 256 KB is cut off with a note. Fetched files are shown as text, never rendered. The section needs `settings:manage`, like the switches.

## Published signals

The renderer publishes the selected policy in these forms:

- `/robots.txt` includes a `Content-Signal` directive and blocks each crawler whose purpose is disabled or whose own rule is `block`.
- HTML and Markdown responses include the same `Content-Signal` value, or the entry's own when it [overrides the policy](#override-the-policy-for-one-entry).
- Static builds write `dist/_headers` for hosts that apply that file. It sets `Content-Signal` on every file, including CSS, scripts and images, while server mode sends it only on HTML and Markdown; crawlers ignore it on assets.
- `/.well-known/tdmrep.json` reserves text-and-data-mining rights when training is not allowed and releases the reservation when it is.

Training opt-out does not add `noai`, `noimageai`, `noindex`, or bot-scoped `X-Robots-Tag` directives. Those directives can make a page unavailable for uses that remain enabled. When `SITE_NOINDEX=1`, the site blocks all crawling in `robots.txt` and sends `X-Robots-Tag: noindex, nofollow` even when a custom `robots.txt` is stored; the deployment switch wins over the stored file in server mode and in static exports.

Saving the settings applies a stored change without a restart: the save purges the `site` tag, so cached pages, `robots.txt` and `tdmrep.json` render again with the new policy, and in static mode it queues a rebuild that writes new `_headers`, `robots.txt` and `tdmrep.json`. Changing a `SITE_AI_*` variable needs the new value on both the API (front door) and renderer services and a restart of both.

`SITE_NOINDEX` is read by both the API (front door) and the renderer. Set it on both services and restart both. With it on, the front door adds `X-Robots-Tag: noindex, nofollow` to every response itself, cached pages, static files and media included, even when the renderer's switch is off. The other way round, with only the renderer's switch on, the front door still serves a custom `robots.txt`.

A restart does not purge anything. After changing `SITE_NOINDEX` or `SITE_AI_*`, purge the `site` tag by hand: open Publishing in the admin and use **Clear cached pages**, or call `POST /api/v1/admin/cache/clear`. Until then a CDN can keep serving the old `robots.txt` and headers for their [cache lifetime](caching-and-publishing.md#cache-lifetimes), up to an hour by default. In static mode, also start a new build with **Republish site** in Publishing (or `POST /api/v1/admin/deploys`): purging the cache does not itself rewrite `_headers`, `robots.txt` or `tdmrep.json`.

When the renderer cannot read the settings, it publishes the last stored policy it read since it started, so your opt-outs hold through an outage, and falls back to the environment policy (then the default) only if it has not read the settings yet. It never fails, because some crawlers treat a failing `robots.txt` as "disallow everything". It logs a warning, and marks those responses `Cache-Control: no-store` so the current stored policy returns as soon as the API answers again. A custom `robots.txt` is kept through an outage in the same way.

If the stored agent settings are damaged, for example by a manual database edit, the API reports `agent_settings_unreadable` instead of leaving them out silently. Until they are saved again, the site reserves every use: `search`, `ai_input` and `ai_train` are all `no`, whatever was stored before, whatever the `SITE_AI_*` variables say, and without per-crawler rules. The site check follows the same rule. An entry's own `ai_usage` still applies to its page. The `surfaces` and `json_ld` switches stay as the renderer last read them, or at their own defaults if it has read none since it started: `search_for_agents` off and every other switch on. Settings → Agents says that the stored value cannot be read; saving there replaces it.
