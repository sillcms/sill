# Phase 3: Convert templates

Convert the in-scope PHP templates into Astro routes, layouts, and components. Read [the concept mapping](../references/concept-mapping.md) and [querying and rendering](../../building-cms-site/references/querying-and-rendering.md) first.

## Map the source hierarchy

Record each source template, its WordPress fallback, and its target. The current CMS uses `web/src/pages/[...path].astro` for home pages, ordinary pages, posts, and language blog indexes, plus `web/src/pages/404.astro` for not-found output. Keep that route model unless the requested URL structure requires an explicit route.

Move repeated header, footer, navigation, article, card, and pagination markup into components. Keep API queries and `X-Cache-Tags` in the route. Pass typed entry data into presentational components. Recreate observable behavior; do not port PHP helper abstractions with no Astro responsibility.

## Preserve runtime contracts

- Fetch public data with `web/src/lib/cms.ts`.
- Build links with `entryPath`, `homePath`, and `blogPath`.
- Render body content with `toHTML()` from the Portable Text renderer.
- Keep entry SEO in `Seo.astro` unless a verified requirement changes its central contract.
- Emit dependency tags with `web/src/lib/cache-tags.ts`.
- Keep `OUTPUT=static` route enumeration and data props equivalent to server rendering.

Do not add a content-selected component import path. If a fixed layout variant is needed, map a trusted, finite value in code; the current entry model has no page-template field.

Category and tag archives read `GET /api/public/v1/terms/:taxonomy/:lang/:slug/entries`. Search uses `GET /api/public/v1/search` through `searchEntries`; the active theme must export `Search` and can override its presentation with `search.astro`. Author archives, comments, custom types, and editor-selected templates have no shipped data API. Omit them or record them in the **Content features** epic.
