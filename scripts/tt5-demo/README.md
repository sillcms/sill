# Twenty Twenty-Five demo content

`seed.ts` fills a disposable database with demo content for the `twentytwentyfive` theme:
ten posts and two pages modelled on the WordPress theme unit test (long titles, posts with and
without a featured image, a post without content, several categories and tags, an empty category
and tag, and a page), plus the header and footer menus. The text was written for this demo.

It stops without changing anything when the site already has an entry or a menu. Without
`--existing-content` it only creates new objects; if a conflicting one appears after that check,
it stops instead of reusing or overwriting it. To run it again, or on a site with content, add
`--existing-content`: it then reuses the objects it finds by filename or slug, publishes the
matching entries that are drafts, and overwrites the main and footer menus.

```sh
CMS_API_URL=http://127.0.0.1:8795 CMS_ADMIN_TOKEN=<token> bun scripts/tt5-demo/seed.ts
```

Create the token with `sill user create --role administrator`, and render with
`SITE_THEME=twentytwentyfive` and `SITE_NAME="Twenty Twenty-Five"`.

## Images

All three are public domain (CC0 1.0, https://creativecommons.org/publicdomain/zero/1.0/), as
shipped with Twenty Twenty-Five 1.3.

- `northern-buttercups-flowers.webp`: Northern Buttercups. https://www.rawpixel.com/image/8802603
- `delphinium-flowers.webp`: Delphinium (Larkspur). https://www.rawpixel.com/image/2224378
- `campanula-alliariifolia-flower.webp`: Campanula Alliariifolia (Cornish Bellflower).
  https://www.rawpixel.com/image/2222755
