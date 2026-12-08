# Cache, themes and static export

The Go front door checks redirects, then its page cache, and proxies a miss to the private Astro renderer. It stores only successful HTML responses and removes `X-Cache-Tags` before returning a response to a visitor.

## Cache tags

Astro and the publisher share these tag forms:

- `entry:<id>` for one entry;
- `group:<translation_group>` for all translations of an entry;
- `list:<type>:<lang>` for an entry index;
- `lang:<code>` for language navigation;
- `site` for site-wide output.

Use `entryCacheTags`, `listCacheTags`, `siteCacheTags`, and `cacheTagsHeader` from `web/src/lib/cache-tags.ts`. A detail route currently returns entry, group, language, and site tags. A blog index returns its typed language list, language, and site tags. A 404 returns `site` so broad public changes can invalidate it.

Every write that changes published output records affected tags through the deploy notifier inside the database transaction. The debounced River publisher drains them. The `cache` driver broadcasts a PostgreSQL notification to each in-memory cache; the optional `webhook` driver sends the same tags to a static-export or CI hook. A route with incomplete response tags can remain stale even when the write path emits the correct purge.

## Theme tokens

`web/src/themes/index.ts` is the theme registry. `SITE_THEME` selects a registered key, and an unknown or empty key falls back to `starter`. Each theme folder exports `meta`, `tokens`, `Layout`, `Entry`, `List` and `NotFound`; `web/src/lib/theme.ts` owns the token types, WCAG contrast helpers and CSS custom-property output.

Add or change a theme in its own `web/src/themes/<key>/` folder and preserve the registry contract verified by `web/src/themes/index.test.ts` and the contrast checks in `web/src/lib/theme.test.ts`. `SITE_THEME` is an environment variable. There is no CMS settings API or editor-controlled theme selection yet; that belongs in the **Content features** epic.

## Static export

`web/src/lib/mode.ts` treats only `OUTPUT=static` as static output. The catch-all route's `getStaticPaths()` fetches languages and all published entries, emits each entry path plus each language's blog index, and passes the fetched data as props. Sitemap and redirect routes also have static-output branches.

Keep server and static output semantically equivalent. A new dynamic route needs an explicit static enumeration strategy or a documented reason that the export mode cannot include it. The `webhook` publisher can trigger a host's build; normal server mode purges cached pages without rebuilding the site.
