# Map WordPress theme concepts to this CMS

Use these mappings to assign responsibility, not to translate WordPress line by line. Read [building-cms-site](../../building-cms-site/SKILL.md) for exact content, URL, cache, and export behavior.

## Template hierarchy

Astro routes are explicit. The catch-all route currently resolves all CMS entries and language blog indexes.

| WordPress template | Current destination | Constraint |
| --- | --- | --- |
| `front-page.php` | `web/src/pages/[...path].astro`, home resolution | Home is a `page` with slug `home` |
| `home.php`, `archive.php` | catch-all blog resolution | Lists published `post` entries for one language |
| `single.php` | catch-all entry resolution | `post` path comes from `entryPath` |
| `page.php` | catch-all entry resolution | `page` path comes from `entryPath` |
| `page-{slug}.php` | `page-<slug>.astro` in the active theme | No editor-selected page-template field exists |
| `404.php` | `web/src/pages/404.astro` and the theme's `404.astro` | Return status 404 and `site` cache tag |
| `header.php`, `footer.php` | The theme's `Layout.astro` or components it calls | Keep shared SEO and theme contracts |
| category/tag archive | `GET /api/v1/public/terms/:taxonomy/:lang/:slug/entries` | Tag the page `term:<id>` and `list:post:<lang>` |
| search template | `search.astro` in the active theme | Uses the public search read; invalid or busy searches are not cached |
| author/date archive | explicit Astro route if fixed data suffices | No public author archive helper exists |
| `single-{post_type}.php`, custom-type archive | not built | Entry type is restricted to `post` and `page` |
| `comments.php` | not built | Track comments in **Content features** |

## Registrations and data

| WordPress concept | CMS destination |
| --- | --- |
| `register_post_type()` | No current equivalent; track custom types in **Content features** |
| `register_taxonomy()` | `category` (nested) and `tag` exist; custom taxonomies are tracked in **Content features** |
| post/page | Existing `entries` row with fixed type `post` or `page` |
| translation | Entries sharing `translation_group`, one per language |
| title/content | `entry.title` and Portable Text `entry.body` |
| excerpt/custom fields | No generic fields; derive presentation only when requirements allow it |
| featured image | No dedicated field; `seo.og_image` is metadata, not a general image model |
| `register_nav_menu()` / `wp_nav_menu()` | A menu per location and language from `PUT /api/v1/admin/menus/:location/:lang`, read with `GET /api/v1/public/menus/:location/:lang`; items link to an entry or a URL, up to 3 levels |
| Customizer value | Theme token or environment configuration when deployment-owned; editor settings are not built |
| sidebar/widget | Fixed Astro component; editor-managed widgets are not built |
| shortcode/block | Content migration plus a trusted Portable Text renderer for known shapes; extension API not built |

Media upload and metadata administration exist, but `web/src/lib/cms.ts` has no public media query helper. Do not present `seo.og_image` or a storage key as a complete WordPress attachment model.

## Template tags and queries

| WordPress | Astro/CMS equivalent |
| --- | --- |
| The Loop / `WP_Query` | `entries(lang, type)` and render the returned published entries |
| `get_post()` | `publishedEntry(type, lang, slug)` |
| `the_title()` | `entry.title` |
| `the_content()` | `toHTML(entry.body, fallback)` |
| `the_permalink()` | `entryPath(entry, languages)` |
| `get_the_date()` | `entry.published_at` or `entry.updated_at` |
| language switcher | detail translations plus `entryPath`; language indexes use `blogPath`/`homePath` |
| `get_terms()`, `get_the_terms()` | `GET /api/v1/public/terms`, and the `terms` array on each public entry |
| `get_search_form()` | fixed visual form only; search backend not built |

WordPress conditional tags become route knowledge. Use the resolved route kind for front page, entry, blog index, and 404 state instead of global flags or repeated pathname parsing.

## Hooks and runtime behavior

| WordPress behavior | Destination |
| --- | --- |
| static `wp_head` / `wp_footer` markup | Astro layout or component |
| metadata | `Seo.astro` |
| `the_content` presentation | Portable Text renderer or owning component |
| `pre_get_posts` | explicit arguments to the public client |
| browser interaction | scoped client script or framework component |
| authenticated REST behavior | Go API module |
| scheduled event | River job |
| `save_post` side effect or remote integration | native Go module/job when explicitly scoped; otherwise **Plugins** epic |

Every page must emit complete `X-Cache-Tags`. Every native write affecting public output must notify the publisher inside its transaction.

## Migration decisions

Resolve which page types and states are in scope, which behavior belongs to a plugin, which values must remain editor-controlled, how legacy URLs map, how shortcodes and widgets become content or fixed components, which assets may be redistributed, and whether production data needs a restartable importer rather than fixtures.
