---
name: building-cms-site
description: >-
  Add or change public-site features in Sill and its Astro frontend, including content queries,
  routes, cache tags, themes and static export. Do NOT use for porting a WordPress theme
  (wordpress-theme-port) or placing WordPress plugin behavior (wordpress-plugin-port).
---

# Build the CMS public site

Add public pages in `web/` without bypassing the content, URL, or cache invalidation contracts. Content types are declared in Go: the product ships `post` and `page`, and a site can add its own with custom fields. See [Define a content type](../../docs/guides/content-types.md).

## Read the current contracts

- Read [content and URLs](references/content-and-urls.md) before changing entry rendering, navigation, translations, or SEO.
- Read [querying and rendering](references/querying-and-rendering.md) before fetching API data or rendering Portable Text.
- Read [cache, themes and export](references/site-runtime.md) before adding a route, changing theme tokens, or supporting static output.

Check these references against the code when the repository has changed. `web/src/lib/cms.ts`, `web/src/lib/paths.ts`, `web/src/lib/cache-tags.ts`, and the public handlers are authoritative.

## Implement the page

1. Add the route, layout, or component under `web/src/`. The catch-all route currently owns CMS entry and blog-index rendering.
2. Fetch published content through `web/src/lib/cms.ts`. Add a public handler and typed client method together when a shipped resource needs a new read shape.
3. Build entry URLs with `entryPath(entry, languages, settings, model)`. It returns an empty string for an entry whose type has no pages; leave that entry out instead of linking it. Do not duplicate the language-prefix rules in a template.
4. Render `body` through `web/src/lib/portabletext.ts`. Add an explicit renderer for a new trusted block shape; do not emit arbitrary block markup.
5. Set `X-Cache-Tags` on every HTML response. Include every object and list that can change the response.
6. Keep server and `OUTPUT=static` paths equivalent. Static builds must enumerate every generated route and obtain the same content shape.
7. Put reusable presentation in components. Keep API reads and response headers in the route that owns them.
8. Render on the server and ship no JavaScript by default. Write `.astro` components; add a framework component with a `client:*` directive only for a part of the page that must respond to the reader, and prefer `client:visible` or `client:idle` to `client:load`. Content, navigation, language switching and SEO markup must work with JavaScript off. The site is content first, and the front door's page cache assumes the HTML is the whole page.
9. Put client code in a TypeScript module under `web/src/scripts/` that finds its elements by a data attribute (`[data-language-menu]`, `[data-theme-toggle]`), never a fixed id, so a component used twice works twice. Load it from the component with a processed `<script>` (no attributes) that imports the module; Astro type-checks, bundles and deduplicates it. Keep browser-free logic in exported functions with a `bun test` beside the module. Never write `is:inline`, a `<style>` element or a `style` attribute: `web/test/inline.test.ts` fails the check on any of them, in source and in built pages. Code that must run before first paint is a file in `web/public/` loaded with a classic `<script type="text/javascript" src>` in the head (Astro leaves a script with a `type` unbundled), like `/scheme.js`. Theme CSS lives in `.css` files beside the `.astro` file that imports them, and the token custom properties are served from `/theme/<name>.css`. The only inline script left is JSON-LD.

## Respect missing product surfaces

The CMS has no widgets or comments. Do not invent endpoints, tables, helpers, or seed formats for them. Track these gaps in the **Content features** GitHub epic. Categories, tags and [declared taxonomies](../../docs/guides/content-types.md#add-a-taxonomy) are built: `GET /api/public/v1/terms?taxonomy=&lang=` lists them with published counts, `GET /api/public/v1/terms/:taxonomy/:lang/:slug/entries` returns an archive (keyset cursor, `limit` up to 100), and each public entry carries a `terms` array. Tag an archive page `term:<id>` and `list:post:<lang>`. Navigation menus are built: read one with `GET /api/public/v1/menus/:location/:lang` (a tree of items with resolved `href`s; an unknown menu is empty) and tag the page `site`, because every menu change purges `site`. The plugin runtime is also not built; track extension work in the **Plugins** epic.

The theme and its options are site settings an administrator chooses; `SITE_THEME` decides only while none is chosen. Get the theme of a page with `activeTheme(settings)`, never from the variable. See [Themes](../../docs/guides/themes.md). Media uploads and revisions exist, but the public client exposes neither as a general page-building API.

## Verify

Run focused unit tests for changed helpers. Run `scripts/check.sh` before completing repository work when the task's test policy permits it.

For a cache-sensitive change, run the API, renderer, and front door against disposable data. Request the page twice through the front door and confirm the second response is a hit using the front-door logs or test store. Publish or update the dependency, let the publisher drain its tags, then confirm the next request renders fresh content. Also exercise `OUTPUT=static` when the change affects route enumeration or build-time fetching.

## Screenshots

A pull request that changes `web/` shows each affected page at desktop (1440×900) and mobile (390×844) size in its body, so a reviewer sees the result without running the stack. Capture pages through the front door. Show a changed page before and after, and a new page after only. Keep the viewport and content the same in each pair, give every image alt text that says what it shows, and put extra states (dark mode, a right-to-left language, an empty list) in a collapsed `<details>` block.

When a screen has a Claude design, the pull request shows the design screenshot on the left and the built screen on the right, at the same size, in light and in dark mode when the design has both.

`scripts/pr-screenshots.sh <pr-number> <list-file>` captures the pages, publishes the images to the `pr-screenshots` branch and prints the Markdown tables to paste. Its header describes the list file. For before images, run it on `main` with names ending in `-before`. Add `--color-scheme dark` for the dark set. For a page with a design, put `design=<file-or-url>` after the URL in its row and the script prints a two-column Claude design | Built table. The script works from a copy outside `scripts/`, as long as you run it inside the checkout. The branch is public and keeps every image, so capture only local seed content, never a real site. Turn off Astro's dev toolbar before you start `bun run dev`, or it appears in every capture: run `bunx astro preferences disable devToolbar` once in `web/`; the setting is stored in the ignored `.astro/` folder.
