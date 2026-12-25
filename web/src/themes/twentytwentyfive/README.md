# Twenty Twenty-Five theme

A port of WordPress's Twenty Twenty-Five 1.3, default style only. Select it in
Settings → Theme or with `SITE_THEME=twentytwentyfive`. It has no options. `NOTICE.md` credits the design reference and lists the bundled
fonts and image.

## Templates

| Twenty Twenty-Five | Here | Route |
| --- | --- | --- |
| `page.html` | `singular.astro` | the home entry at `/` and every page |
| `single.html` | `singular.astro` | posts under `/blog/` |
| `home.html` (the posts page) | `archive.astro` | `/blog/` |
| `archive.html` | `archive.astro` | `/category/…/` and `/tag/…/` |
| `search.html` | `search.astro` | `/search/` |
| `404.html` | `404.astro` | any missing address |

WordPress shows the latest posts on `home.html`, which is the posts page when a static front page is
set. The CMS always serves a home entry at `/`, so the posts list lives at `/blog/`.

Posts show the cover image, the publish date, categories and tags. The source theme's author name,
comments, previous and next links and "More posts" list are left out: the first two have no data in
the CMS, and the last two would need another query per post page.

## Styles

Each template imports its stylesheet from this folder: `layout.css`, `singular.css`, `archive.css`
and `not-found.css`. There is one light palette, from the source theme's default style, served at
`/theme/twentytwentyfive.css`; the theme has no dark mode. Keep styles in these files; inline
`<style>` and `style` attributes fail `web/test/inline.test.ts`.
