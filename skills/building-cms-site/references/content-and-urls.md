# Content and URL rules

The shipped content model has two entry types, `post` and `page`, in the `entries` table. Each entry has:

- a UUID `id`, a lowercase hyphenated `slug`, a language code, and a UUID `translation_group`;
- `draft`, `scheduled`, `published`, `private`, or `trash` status;
- a title, a Portable Text `body`, an `seo` object, and publication timestamps;
- one unique `(type, lang, slug)` and one entry per `(translation_group, lang)`.

Only published entries appear through the public API. Entries in one translation group are language versions of the same content. Translation lookup deliberately spans languages; ordinary content lists and detail reads filter by language when one is requested.

## Languages and paths

Active languages have `code`, `url_prefix`, `is_default`, and `direction`. The default language has no URL prefix. `web/src/lib/paths.ts` is the canonical frontend implementation and `api/internal/redirects.EntryPath` mirrors it for redirects.

`entryPath` produces these paths:

| Entry | Default language | Prefixed language `de` |
| --- | --- | --- |
| home page (`page`, slug `home`) | `/` | `/de/` |
| other page, slug `about` | `/about/` | `/de/about/` |
| post, slug `hello` | `/blog/hello/` | `/de/blog/hello/` |
| category `news` (`termPath`) | `/category/news/` | `/de/category/news/` |
| tag `go` (`termPath`) | `/tag/go/` | `/de/tag/go/` |

Use `entryPath`, `homePath`, `blogPath`, and `termPath`; do not concatenate slugs in templates. The catch-all route resolves these paths in both server and static modes. A move of a published entry records a permanent redirect from its old path.

## Body and SEO

`body` is an array of Portable Text blocks. The local renderer supports the shapes implemented in `web/src/lib/portabletext.ts`; its fallback reports unsupported block types instead of trusting arbitrary HTML.

`seo` may contain `title`, `description`, `canonical`, `robots`, and `og_image`. `web/src/components/Seo.astro` owns canonical, alternate-language, Open Graph, and structured metadata for an entry. Keep that logic centralized so a theme cannot silently omit it.

The model does not accept arbitrary entry types or custom fields. Track custom content types, custom taxonomies, comments, and search in the **Content features** epic instead of extending documentation beyond shipped code.
