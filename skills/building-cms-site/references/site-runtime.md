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

## Themes

`web/src/themes/index.ts` is the theme registry. `activeTheme(settings)` returns the theme an administrator chose in the site settings, or the one `SITE_THEME` names while none is chosen; an unknown or empty key falls back to `starter`. Each theme folder exports `meta`, `tokens`, `Layout`, `Entry`, `List`, `Search`, `NotFound` and optionally `options`; `web/src/lib/theme.ts` owns the token types, WCAG contrast helpers and CSS custom-property output.

Astro files in a theme also resolve by WordPress-style template name. The first file present wins:

| Request | Template order |
| --- | --- |
| post | `single-post-<slug>.astro`, `single-post.astro`, `single.astro`, `singular.astro`, `index.astro` |
| page | `page-<slug>.astro`, `page.astro`, `singular.astro`, `index.astro` |
| blog archive | `archive-post.astro`, `archive.astro`, `index.astro` |
| category or tag archive | `<taxonomy>-<slug>.astro`, `<taxonomy>.astro` (`category-news.astro`, `tag.astro`), `archive.astro`, `index.astro` |
| declared taxonomy's archive | `taxonomy-<key>-<slug>.astro`, `taxonomy-<key>.astro` (`taxonomy-topic.astro`), `archive.astro`, `index.astro` |
| search | `search.astro`, `index.astro` |
| 404 | `404.astro`, `index.astro` |

Entry templates receive the theme's `EntryProps`, archive and taxonomy templates `ListProps`, search templates `SearchProps`, and 404 templates `NotFoundProps` from `web/src/themes/index.ts`. The shipped themes provide `singular.astro`, `archive.astro`, `search.astro` and `404.astro`; add a more specific file only for a layout that differs.

Add or change a theme in its own `web/src/themes/<key>/` folder and preserve the registry contract verified by `web/src/themes/index.test.ts` and the contrast checks in `web/src/lib/theme.test.ts`. After a change to a theme's `meta`, `options` or light colours, run `UPDATE_THEMES=1 bun test src/themes/catalog.test.ts` in `web/`: the API checks theme settings against the file it writes. See [Themes](../../../docs/guides/themes.md#add-options-to-a-theme).

## Static export

`web/src/lib/mode.ts` treats only `OUTPUT=static` as static output. The catch-all route's `getStaticPaths()` fetches languages and all published entries, emits each entry path plus each language's blog index, and passes the fetched data as props. Sitemap and redirect routes also have static-output branches.

Search is the one page that differs. In server mode the search template renders the API's results; in a static export it renders `web/src/components/StaticSearch.astro`, whose script searches a Pagefind index in the browser. `web/src/lib/search-index.ts` writes that index after the pages are built, from the pages that carry the `sill:search` meta tag. Of each page it reads only the element with `data-pagefind-body`: a theme's `Layout` puts that attribute on its `<main>` in static mode. Mark text that is not the entry's own, such as a byline, with `data-pagefind-ignore` in static mode. See [Search in static mode](../../../docs/guides/hosting.md#search-in-static-mode).

Keep server and static output semantically equivalent. A new dynamic route needs an explicit static enumeration strategy or a documented reason that the export mode cannot include it. The `webhook` publisher can trigger a host's build; normal server mode purges cached pages without rebuilding the site.
