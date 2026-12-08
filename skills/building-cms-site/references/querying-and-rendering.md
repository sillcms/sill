# Query and render CMS content

`web/src/lib/cms.ts` is a read-only server client. In server mode Astro calls it during a request; in static mode Astro calls it during the build. The content API is anonymous; send no token, and keep all content fetches server-side.

## Public reads

| Client helper | Public route | Result |
| --- | --- | --- |
| `languages()` | `GET /api/public/v1/languages` | active languages |
| `entries(lang?, type?)` | `GET /api/public/v1/entries?lang=&type=` | published entries, newest first |
| `publishedEntry(type, lang, slug)` | `GET /api/public/v1/entries/:type/:lang/:slug` | one published entry and published translations, or `null` on 404 |
| `redirects()` | `GET /api/public/v1/redirects` on the private API listener only | managed redirects |

The helper throws for non-success responses other than the detail endpoint's 404. Keep request parameters URL-encoded and add result types beside any new helper.

The current catch-all route uses `languages()` to resolve a request. It then calls `publishedEntry()` for a detail page or `entries(lang, "post")` for a blog index. Static mode calls `entries()` once and filters the result locally while enumerating paths with `getStaticPaths()`.

## Portable Text

Pass an entry's `body` to `toHTML()` from `web/src/lib/portabletext.ts`. The returned HTML is suitable for Astro's `set:html` because the renderer escapes content and controls the supported marks and block output. Review that guarantee before adding a block or link attribute.

Do not fetch draft, private, or scheduled content from public pages. Preview is not a shipped public-site workflow. Navigation menus come from `GET /api/public/v1/menus/:location/:lang`; pages that render one carry the `site` cache tag. Do not add terms, settings, widgets, comments, or search calls: their public APIs are not built and belong in the **Content features** epic.
